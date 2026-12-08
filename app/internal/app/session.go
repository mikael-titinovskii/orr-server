package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// Sign-in. Two doors reach the same account: a password (verified against the
// row's bcrypt hash) and Dex/OIDC. Whichever one authenticates, the browser is
// handed an opaque session token and only its hash is stored, so the cookie
// carries no identity and a leaked database cannot be replayed as a login. The
// account itself — and everything it owns — is the `users` row keyed on email.
//
// ORR_AUTH_TYPE picks which door the login page presents, but password
// verification always works when an account has a hash, so dex mode cannot lock
// an operator out and switching modes never strands anyone.

const sessionCookie = "orr_user"

const (
	// signInMaxAttempts is how many sign-in attempts one client address may make
	// per window before it is refused. It is generous enough that a person
	// mistyping a password is unaffected while a guessing loop is throttled.
	signInMaxAttempts = 10
	signInWindow      = time.Minute
)

// signInAttempt is one address's attempt count and when its window rolls over.
type signInAttempt struct {
	count int
	reset time.Time
}

// allowSignIn records one attempt from addr and reports whether it may proceed.
// An address over the limit is refused until its window rolls over. The map is
// swept on every call so it tracks the addresses seen this window, not every
// address ever seen.
func (a *managementAPI) allowSignIn(addr string) bool {
	a.signInMu.Lock()
	defer a.signInMu.Unlock()
	if a.signInAttempts == nil {
		a.signInAttempts = make(map[string]signInAttempt)
	}
	now := a.p.now()
	for key, at := range a.signInAttempts {
		if now.After(at.reset) {
			delete(a.signInAttempts, key)
		}
	}
	at := a.signInAttempts[addr]
	if now.After(at.reset) {
		at = signInAttempt{reset: now.Add(signInWindow)}
	}
	at.count++
	a.signInAttempts[addr] = at
	return at.count <= signInMaxAttempts
}

// clientAddress is the sign-in limiter's key: the direct peer's address with the
// port stripped. It reads RemoteAddr rather than a forwarded header, so a client
// cannot choose the bucket it is throttled in.
func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// userContextKey carries the request's already-resolved user, so the tenancy
// checks below do not hash the cookie and re-run the store lookup on every call.
type userContextKey struct{}

// withUser returns a context carrying the resolved user.
func withUser(ctx context.Context, user store.User) context.Context {
	return context.WithValue(ctx, userContextKey{}, user)
}

// currentUser resolves the signed-in account from the session cookie's token.
// When the request already carries the resolved user — the dispatcher stashes it
// once for a session route — that copy is returned instead of resolving again.
func (a *managementAPI) currentUser(r *http.Request) (store.User, bool) {
	if user, ok := r.Context().Value(userContextKey{}).(store.User); ok {
		return user, true
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return store.User{}, false
	}
	sessions := a.p.sessionStore()
	if sessions == nil {
		return store.User{}, false
	}
	user, ok, err := sessions.user(hashSessionToken(cookie.Value), a.p.now())
	if err != nil || !ok {
		return store.User{}, false
	}
	return user, true
}

// hashSessionToken is what the database stores for a token: the caller's raw
// token is never persisted, logged, or returned.
func hashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

// randomSessionToken mints a fresh opaque token. 32 bytes of entropy is well
// past guessing; the cookie only ever carries this value.
func randomSessionToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// sessionTTL is the configured lifetime, falling back to the default so a test
// config that never set one still issues a usable session.
func (a *managementAPI) sessionTTL() time.Duration {
	if ttl := a.p.cfg.Auth.SessionTTL; ttl > 0 {
		return ttl
	}
	return defaultSessionTTL
}

func (a *managementAPI) setSessionCookie(w http.ResponseWriter, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   true,
	})
}

func (a *managementAPI) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: true})
}

// issueSession records a session for the account and sets its cookie. It is the
// one place a login of either kind ends, so password and Dex share the shape.
func (a *managementAPI) issueSession(w http.ResponseWriter, email string) error {
	sessions := a.p.sessionStore()
	if sessions == nil {
		return fmt.Errorf("no session store")
	}
	token, err := randomSessionToken()
	if err != nil {
		return err
	}
	ttl := a.sessionTTL()
	now := a.p.now()
	if err := sessions.create(hashSessionToken(token), email, now, now.Add(ttl)); err != nil {
		return err
	}
	a.setSessionCookie(w, token, ttl)
	return nil
}

// requireDatabase returns the open database the identity and key writes need,
// answering 503 when none is open. Both the session sign-in and the key-scoped
// writes share it, so the "no database" refusal has one source.
func (a *managementAPI) requireDatabase(w http.ResponseWriter) (*store.Store, bool) {
	db := a.p.cfg.db
	if db == nil {
		writeError(w, http.StatusServiceUnavailable, "no database is open")
		return nil, false
	}
	return db, true
}

// requireUser resolves the signed-in user and the open database, writing the
// refusal itself: 401 without a session, 503 without a database. It is the
// preamble every key-scoped write shares, so tenancy is enforced in one place.
func (a *managementAPI) requireUser(w http.ResponseWriter, r *http.Request) (store.User, *store.Store, bool) {
	user, ok := a.currentUser(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return store.User{}, nil, false
	}
	db, ok := a.requireDatabase(w)
	if !ok {
		return store.User{}, nil, false
	}
	return user, db, true
}

func (a *managementAPI) userByEmail(email string) (store.User, bool) {
	if email == "" || a.p.cfg.db == nil {
		return store.User{}, false
	}
	user, ok, err := a.p.cfg.db.User(email)
	if err != nil || !ok {
		return store.User{}, false
	}
	return user, true
}

func userPayload(user store.User) map[string]any {
	return map[string]any{
		"email":         user.Email,
		"name":          user.Name,
		"role":          user.Role,
		"last_login_at": user.LastLoginAt,
	}
}

func (a *managementAPI) serveSession(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		user, ok := a.currentUser(r)
		if !ok {
			apiJSON(w, 200, map[string]any{"user": nil})
			return
		}
		apiJSON(w, 200, map[string]any{"user": userPayload(user)})
	case http.MethodPost:
		a.signIn(w, r)
	case http.MethodDelete:
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			if sessions := a.p.sessionStore(); sessions != nil {
				if err := sessions.delete(hashSessionToken(cookie.Value)); err != nil {
					writeError(w, 500, "could not sign out")
					return
				}
			}
		}
		a.clearSessionCookie(w)
		apiJSON(w, 200, map[string]any{"user": nil})
	default:
		writeError(w, 405, "method not allowed")
	}
}

// signIn verifies an email and password and issues a session. Both a missing
// account and a wrong password answer the same way, and a missing account still
// pays the cost of a bcrypt comparison, so the endpoint cannot be probed for
// which emails exist. An account with no password hash (a Dex-only user) is
// refused here the same as a wrong password; that person signs in through Dex.
func (a *managementAPI) signIn(w http.ResponseWriter, r *http.Request) {
	db, ok := a.requireDatabase(w)
	if !ok {
		return
	}
	// Throttle by the direct peer before doing any work: every attempt — a known
	// email or the dummy hash — costs a bcrypt comparison, so an unauthenticated
	// flood must be bounded per address.
	if !a.allowSignIn(clientAddress(r)) {
		writeError(w, http.StatusTooManyRequests, "too many sign-in attempts; try again later")
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if status, message := decodeJSONBody(w, r, &body); status != 0 {
		writeError(w, status, message)
		return
	}
	email := normalizeEmail(body.Email)
	if email == "" || !strings.Contains(email, "@") {
		writeError(w, 400, "a valid email is required")
		return
	}
	user, found, err := db.User(email)
	if err != nil {
		writeError(w, 500, "could not look up the account")
		return
	}
	if !found || user.PasswordHash == "" {
		// Spend the same time as a real comparison before refusing.
		_ = verifyPassword(dummyPasswordHash, body.Password)
		writeError(w, http.StatusUnauthorized, "email or password is incorrect")
		return
	}
	if !verifyPassword(user.PasswordHash, body.Password) {
		writeError(w, http.StatusUnauthorized, "email or password is incorrect")
		return
	}
	// Refresh the last-login stamp without touching the name or either credential.
	if updated, err := db.UpsertUser(email, user.Name, a.p.now()); err == nil {
		user = updated
	}
	if err := a.issueSession(w, email); err != nil {
		writeError(w, 500, "could not start the session")
		return
	}
	apiJSON(w, 200, map[string]any{"user": userPayload(user)})
}

// bearerToken is the API key a request carried, or "". The raw token is used
// only to derive the key's hash and its non-secret display fragment.
func bearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(prefix):])
}

// keyIdentity turns a raw key into the stored identity: the salted hash. The
// raw token is used only here and never persisted or logged. Without a database
// (tests) it hashes unsalted.
func (p *proxy) keyIdentity(token string) string {
	if p.cfg.db != nil {
		return p.cfg.db.KeyID(token)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

// keyID is the management API's view of the same identity.
func (a *managementAPI) keyID(token string) string {
	return a.p.keyIdentity(token)
}

// keyOwner resolves the signed-in user a claimed key belongs to, so an
// infraction can be logged against a person as well as a key. Empty when the key
// is unclaimed or no database is open (tests).
func (p *proxy) keyOwner(keyID string) string {
	if keyID == "" || p.cfg.db == nil {
		return ""
	}
	key, ok, err := p.cfg.db.Key(keyID)
	if err != nil || !ok {
		return ""
	}
	return key.OwnerEmail
}
