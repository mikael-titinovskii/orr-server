package app

import (
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Password authentication. Hashes are bcrypt: pure Go, so the CGO-free build is
// unaffected, with a per-hash salt and a deliberately slow comparison. The raw
// password is never stored, logged, or returned.

// dummyPasswordHash is compared against when no account (or no hash) matched, so
// a sign-in attempt for an unknown email costs the same as one for a known email
// with a wrong password. It is a real bcrypt hash of a fixed phrase that nothing
// can authenticate with.
var dummyPasswordHash = func() string {
	hash, err := bcrypt.GenerateFromPassword([]byte("orr-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		// bcrypt only fails on an over-long input, which this is not.
		panic(err)
	}
	return string(hash)
}()

// hashPassword returns the stored form of a password.
func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// verifyPassword reports whether the password matches the stored hash. An empty
// hash, or one that is not valid bcrypt, is a non-match rather than an error.
func verifyPassword(hash, password string) bool {
	if hash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// normalizeEmail is the single canonical form both doors reduce an address to
// before any lookup or write, so a Dex sign-in cannot fork an identity the
// password door already created (or vice versa) over case or whitespace.
func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// authType is the configured door, defaulting to password so a config that never
// set one behaves as documented.
func (c config) authType() string {
	if c.Auth.Type == "" {
		return authTypePassword
	}
	return c.Auth.Type
}

// serveAuthConfig tells the login page which door to present. It is public (the
// page needs it before anyone is signed in) and carries no secret — only the
// mode and, in dex mode, the URL the browser should visit to begin.
func (a *managementAPI) serveAuthConfig(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{"type": a.p.cfg.authType()}
	if a.p.cfg.authType() == authTypeDex {
		body["dex_login_url"] = dexLoginPath
	}
	apiJSON(w, http.StatusOK, body)
}
