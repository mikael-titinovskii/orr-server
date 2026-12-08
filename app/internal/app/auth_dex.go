package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Dex/OIDC sign-in, modelled on tenta's `App\Security\DexAuthenticator`: the
// authorization-code flow over a generic OIDC client (Dex's `/auth`, `/token`,
// `/userinfo`), a server-held `state` for CSRF, and the provider's userinfo
// endpoint as the source of truth for the identity.
//
// The ID token is deliberately not decoded or trusted. Verifying its signature
// needs a JWKS fetch and per-algorithm crypto, while the userinfo endpoint
// returns the same `sub`/`email` over TLS to a request only the code-holder can
// make. Reading the identity from userinfo is the smaller, still-safe surface,
// and it is what tenta's league `GenericProvider` does too.
//
// The account is anchored on Dex's `sub` claim (`external_id`) — the stable
// identifier — and never on the address, which can change or be handed to
// someone else. Name is overwritten from the claims on every sign-in: Dex is the
// source of truth for it. A session is then issued exactly as the password door
// does.

const (
	dexLoginPath = "/api/v2/auth/login"
	// dexStateTTL bounds how long a person may sit on the provider's page before
	// the pending sign-in is abandoned.
	dexStateTTL = 10 * time.Minute
	// dexDiscoveryTTL caches the provider's endpoints so one login does not fetch
	// discovery twice.
	dexDiscoveryTTL = time.Hour
	// dexStateCookie carries the pending sign-in's state to the browser, so the
	// callback can prove the response belongs to a flow this browser started and
	// not one an attacker began and handed over. It is short-lived and holds no
	// identity, only the same token the callback must echo back.
	dexStateCookie = "orr_dex_state"
)

// putDexState records a pending sign-in's state token so the callback can prove
// the response belongs to a flow this server started.
func (a *managementAPI) putDexState(state string, expires time.Time) {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.authStates == nil {
		a.authStates = make(map[string]time.Time)
	}
	// Reclaim the sign-ins nobody finished, so the map tracks the logins in
	// flight rather than every login ever started. This route needs no session,
	// so without a sweep a client could grow the map without bound.
	now := a.p.now()
	for token, expiresAt := range a.authStates {
		if !now.Before(expiresAt) {
			delete(a.authStates, token)
		}
	}
	a.authStates[state] = expires
}

// setDexStateCookie gives the browser the state token it must present at the
// callback, binding the pending sign-in to this browser.
func (a *managementAPI) setDexStateCookie(w http.ResponseWriter, state string) {
	http.SetCookie(w, &http.Cookie{
		Name:     dexStateCookie,
		Value:    state,
		Path:     "/",
		MaxAge:   int(dexStateTTL.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// dexStateCookieMatches reports whether the browser presenting the callback
// carries the state token this server handed it when the flow began. The
// comparison is constant-time and the cookie is required, so a callback URL
// routed to another browser cannot complete a sign-in for it.
func (a *managementAPI) dexStateCookieMatches(r *http.Request, state string) bool {
	cookie, err := r.Cookie(dexStateCookie)
	if err != nil || state == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) == 1
}

// clearDexStateCookie drops the binding cookie once the pending sign-in is spent.
func (a *managementAPI) clearDexStateCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: dexStateCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// takeDexState consumes a state token exactly once, refusing an unknown or
// expired one. Consuming it means a replayed callback finds nothing.
func (a *managementAPI) takeDexState(state string) bool {
	if state == "" {
		return false
	}
	a.authMu.Lock()
	defer a.authMu.Unlock()
	expires, ok := a.authStates[state]
	if !ok {
		return false
	}
	delete(a.authStates, state)
	return a.p.now().Before(expires)
}

type dexEndpoints struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Userinfo      string `json:"userinfo_endpoint"`
}

// serveAuthLogin begins the flow: it stores a fresh `state` and redirects the
// browser to the provider.
func (a *managementAPI) serveAuthLogin(w http.ResponseWriter, r *http.Request) {
	if a.p.cfg.authType() != authTypeDex {
		writeError(w, http.StatusNotFound, "dex sign-in is not enabled")
		return
	}
	ep, err := a.dexEndpoints(r.Context())
	if err != nil {
		logAuthError("discovery", err)
		writeError(w, http.StatusBadGateway, "could not reach the identity provider")
		return
	}
	state, err := randomSessionToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start the sign-in")
		return
	}
	a.putDexState(state, a.p.now().Add(dexStateTTL))
	a.setDexStateCookie(w, state)
	target, err := url.Parse(ep.Authorization)
	if err != nil {
		writeError(w, http.StatusBadGateway, "the identity provider returned an invalid authorization endpoint")
		return
	}
	query := target.Query()
	query.Set("response_type", "code")
	query.Set("client_id", a.p.cfg.Auth.DexClientID)
	query.Set("redirect_uri", a.p.cfg.Auth.DexRedirectURL)
	// `groups` is requested for the same reason tenta does: it is the claim that
	// would let a Workspace group drive roles later, and asking for it now keeps
	// the consent screen from changing when it does.
	query.Set("scope", "openid email profile groups")
	query.Set("state", state)
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// serveAuthCallback finishes the flow: it checks `state`, exchanges the code,
// reads the person from userinfo, links or creates the account, and issues a
// session. Every failure ends by sending the browser back to the app with an
// error, never by leaving it on a bare error page.
func (a *managementAPI) serveAuthCallback(w http.ResponseWriter, r *http.Request) {
	if a.p.cfg.authType() != authTypeDex {
		writeError(w, http.StatusNotFound, "dex sign-in is not enabled")
		return
	}
	query := r.URL.Query()
	if message := query.Get("error"); message != "" {
		a.dexFail(w, r, message)
		return
	}
	code := query.Get("code")
	state := query.Get("state")
	// The callback must come from the browser the flow was started in, proven by
	// the state cookie, and the state token must still be one this server issued
	// and has not yet consumed.
	if code == "" || !a.dexStateCookieMatches(r, state) || !a.takeDexState(state) {
		a.dexFail(w, r, "the sign-in expired or could not be verified")
		return
	}
	// The pending sign-in is spent; drop the binding cookie with it.
	a.clearDexStateCookie(w)
	db, ok := a.requireDatabase(w)
	if !ok {
		return
	}
	ep, err := a.dexEndpoints(r.Context())
	if err != nil {
		logAuthError("discovery", err)
		a.dexFail(w, r, "could not reach the identity provider")
		return
	}
	token, err := exchangeDexCode(r.Context(), a.p.client, ep, a.p.cfg.Auth, code)
	if err != nil {
		logAuthError("code exchange", err)
		a.dexFail(w, r, "the identity provider rejected the sign-in")
		return
	}
	sub, email, name, err := dexUserinfo(r.Context(), a.p.client, ep, token)
	if err != nil {
		logAuthError("userinfo", err)
		a.dexFail(w, r, "could not read the account from the identity provider")
		return
	}
	email = normalizeEmail(email)
	if sub == "" || email == "" || !strings.Contains(email, "@") {
		a.dexFail(w, r, "the identity provider returned no usable email address")
		return
	}

	// Anchor on the subject; the address only ever adopts a password-only row
	// that has no subject yet (orr's two doors), never one another subject owns.
	subjectUser, foundBySubject, err := db.UserByExternalID(sub)
	if err != nil {
		a.dexFail(w, r, "could not look up the account")
		return
	}
	emailUser, foundByEmail, err := db.User(email)
	if err != nil {
		a.dexFail(w, r, "could not look up the account")
		return
	}
	if dexAccountDecision(foundBySubject, foundByEmail, foundByEmail && emailUser.ExternalID != "") == dexRefuse {
		// The address already belongs to a different Dex identity. Adopting it
		// would be a takeover, so the sign-in is refused and nothing is written.
		a.dexFail(w, r, "an account already exists for this email address; sign in the way it was created")
		return
	}
	// The row to keep is the one already anchored on the subject, else the
	// password-only row being linked, else a fresh one on the claimed address.
	accountEmail := email
	if foundBySubject {
		accountEmail = subjectUser.Email
	} else if foundByEmail {
		accountEmail = emailUser.Email
	}
	// Dex is the source of truth for the name; an empty claim falls back to the
	// address inside the store, as tenta does.
	if _, err := db.UpsertExternalUser(accountEmail, name, sub, a.p.now()); err != nil {
		a.dexFail(w, r, "could not record the sign-in")
		return
	}
	if err := a.issueSession(w, accountEmail); err != nil {
		a.dexFail(w, r, "could not start the session")
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// dexLink is what a Dex sign-in does with an account, once the subject and the
// address have been looked up.
type dexLink int

const (
	// dexCreate writes a new account: the subject is unknown and the address free.
	dexCreate dexLink = iota
	// dexReuse signs in as an existing account: the subject is known, or the
	// address is a password-only row that this sign-in links to the subject.
	dexReuse
	// dexRefuse refuses: the address belongs to a different Dex subject, and
	// adopting it would hand that account to whoever now controls the address.
	dexRefuse
)

// dexAccountDecision is the whole rule, kept pure so it can be tested without a
// database. It mirrors tenta's AccountProvisioner: match on the subject, never
// on the address — an address already held by another Dex identity is refused,
// not merged. orr's one deliberate difference is the second door: an address
// held by a *password-only* row (no subject yet) is linked, so a password user
// who later signs in through Dex reaches the same account and its claimed keys.
func dexAccountDecision(foundBySubject, foundByEmail, emailHeldBySubject bool) dexLink {
	switch {
	case foundBySubject:
		return dexReuse
	case !foundByEmail:
		return dexCreate
	case emailHeldBySubject:
		return dexRefuse
	default:
		// The address exists but no subject owns it: a password-only account.
		return dexReuse
	}
}

// dexFail sends the browser back to the app with a short message. The detail is
// kept out of the URL: it may name a person or an issuer, and the page only
// needs to tell the person to try again.
func (a *managementAPI) dexFail(w http.ResponseWriter, r *http.Request, message string) {
	http.Redirect(w, r, "/?auth_error="+url.QueryEscape(message), http.StatusFound)
}

// dexEndpoints returns the provider's endpoints, discovering and caching them on
// first use.
func (a *managementAPI) dexEndpoints(ctx context.Context) (dexEndpoints, error) {
	a.dexMu.Lock()
	defer a.dexMu.Unlock()
	if a.dexCache.Authorization != "" && a.p.now().Before(a.dexCacheExp) {
		return a.dexCache, nil
	}
	ep, err := discoverDex(ctx, a.p.client, a.p.cfg.Auth.DexIssuer)
	if err != nil {
		return dexEndpoints{}, err
	}
	a.dexCache = ep
	a.dexCacheExp = a.p.now().Add(dexDiscoveryTTL)
	return ep, nil
}

func discoverDex(ctx context.Context, client *http.Client, issuer string) (dexEndpoints, error) {
	endpoint := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return dexEndpoints{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return dexEndpoints{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dexEndpoints{}, fmt.Errorf("discovery returned %d", resp.StatusCode)
	}
	var ep dexEndpoints
	if err := json.NewDecoder(resp.Body).Decode(&ep); err != nil {
		return dexEndpoints{}, fmt.Errorf("decode discovery: %w", err)
	}
	if ep.Authorization == "" || ep.Token == "" {
		return dexEndpoints{}, fmt.Errorf("discovery is missing the authorization or token endpoint")
	}
	return ep, nil
}

func exchangeDexCode(ctx context.Context, client *http.Client, ep dexEndpoints, auth authConfig, code string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", auth.DexRedirectURL)
	form.Set("client_id", auth.DexClientID)
	form.Set("client_secret", auth.DexClientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned %d", resp.StatusCode)
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if body.AccessToken == "" {
		return "", fmt.Errorf("token response carried no access token")
	}
	return body.AccessToken, nil
}

func dexUserinfo(ctx context.Context, client *http.Client, ep dexEndpoints, accessToken string) (sub, email, name string, err error) {
	if ep.Userinfo == "" {
		return "", "", "", fmt.Errorf("the provider exposes no userinfo endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.Userinfo, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("userinfo returned %d", resp.StatusCode)
	}
	var body struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", "", "", fmt.Errorf("decode userinfo: %w", err)
	}
	return body.Sub, body.Email, body.Name, nil
}

// logAuthError records the real reason a Dex step failed. It goes to the process
// log only: the person sees a short message and the URL never carries the detail.
func logAuthError(step string, err error) {
	log.Printf("dex sign-in %s failed: %v", step, err)
}
