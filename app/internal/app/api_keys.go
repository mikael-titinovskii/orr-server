package app

import (
	"net/http"
	"sort"
	"strings"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// --- keys ------------------------------------------------------------------

type apiKey struct {
	ID       string  `json:"id"`
	Short    string  `json:"short"`
	Name     string  `json:"name"`
	Color    string  `json:"color"` // palette name; empty until chosen
	Requests uint64  `json:"requests"`
	Spend    float64 `json:"spend"`
	Owner    string  `json:"owner,omitempty"`
}

// keyColorNames is the palette Settings offers. A colour is stored by name and
// turned into a theme token by the client, so the database never carries CSS.
// It is also the only thing PUT /api/v2/keys accepts, so a stray value cannot
// reach the browser.
var keyColorNames = map[string]bool{
	"blue":   true,
	"teal":   true,
	"green":  true,
	"amber":  true,
	"red":    true,
	"pink":   true,
	"purple": true,
	"gray":   true,
}

func validKeyColor(color string) bool {
	return color != "" && keyColorNames[color]
}

// shortID is the non-secret tag shown for a key: the first bytes of its hash.
// It is a display aid only, never an identity, so a collision merely makes two
// rows look similar — the full hash still distinguishes them.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// userOwnsKey reports whether the signed-in user has claimed keyID.
func (a *managementAPI) userOwnsKey(user store.User, keyID string) bool {
	if keyID == "" || user.Email == "" || a.p.cfg.db == nil {
		return false
	}
	key, ok, err := a.p.cfg.db.Key(keyID)
	return err == nil && ok && key.OwnerEmail == user.Email
}

// requestedKey resolves the key an endpoint was asked about. Empty means the
// caller has selected no key yet — the caller answers with an empty payload,
// never with another key's data. A key is accepted only when the
// signed-in user owns it: tenancy is the whole point, so there is no
// instance-wide view here.
func (a *managementAPI) requestedKey(r *http.Request) (string, bool) {
	requested := strings.TrimSpace(r.URL.Query().Get("key"))
	if requested == "" {
		return "", true
	}
	user, signedIn := a.currentUser(r)
	if !signedIn {
		return "", false
	}
	db := a.p.cfg.db
	if db == nil {
		return "", false
	}
	key, ok, err := db.Key(requested)
	if err != nil || !ok || key.OwnerEmail != user.Email {
		return "", false
	}
	return requested, true
}

// keysPayload lists the signed-in user's claimed keys. A key nobody has claimed
// has no row at all: traffic on it is refused before it reaches OpenRouter, and
// nothing is recorded.
func (a *managementAPI) keysPayload(r *http.Request) ([]apiKey, error) {
	db := a.p.cfg.db
	if db == nil {
		return nil, nil
	}
	user, signedIn := a.currentUser(r)
	if !signedIn {
		return nil, nil
	}
	owned, err := db.KeysFor(user.Email)
	if err != nil {
		return nil, err
	}

	counts, spends := a.keyTelemetry()
	keys := make([]apiKey, 0, len(owned))
	for _, key := range owned {
		keys = append(keys, apiKey{
			ID:       key.KeyID,
			Short:    shortID(key.KeyID),
			Name:     key.Label,
			Color:    key.Color,
			Requests: counts[key.KeyID],
			Spend:    spends[key.KeyID],
			Owner:    key.OwnerEmail,
		})
	}
	return keys, nil
}

// keyTelemetry sums the retained traffic per claimed key across every scope.
// It reads the same records the Log page does, so a key's request and spend
// figures agree with the rows beneath them.
func (a *managementAPI) keyTelemetry() (map[string]uint64, map[string]float64) {
	return a.p.scopes.telemetry()
}

// keysResponse reloads the signed-in user's keys and writes them, sorted by id.
// Listing, claiming, renaming and revoking all answer with the same view, so the
// client always sees the list it just changed.
func (a *managementAPI) keysResponse(w http.ResponseWriter, r *http.Request) {
	keys, err := a.keysPayload(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read keys")
		return
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].ID < keys[j].ID })
	apiJSON(w, 200, map[string]any{"keys": keys})
}

func (a *managementAPI) serveKeys(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPut:
		a.setKeyLabel(w, r)
		return
	case http.MethodDelete:
		a.revokeKey(w, r)
		return
	}
	a.keysResponse(w, r)
}

// setKeyLabel names and colours a key the signed-in user owns, claiming it
// first when the row is still unowned. The key itself is never sent here — only
// the identity the claim path derived — so the body carries nothing but display
// values. The colour is a palette name, empty when the caller is only renaming.
func (a *managementAPI) setKeyLabel(w http.ResponseWriter, r *http.Request) {
	user, db, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	var body struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if status, message := decodeJSONBody(w, r, &body); status != 0 {
		writeError(w, status, message)
		return
	}
	label := strings.TrimSpace(body.Name)
	color := strings.TrimSpace(body.Color)
	if color != "" && !validKeyColor(color) {
		writeError(w, 400, "unknown colour")
		return
	}
	existing, exists, err := db.Key(key)
	if err != nil {
		writeError(w, 500, "could not read key")
		return
	}
	switch {
	case !exists || existing.OwnerEmail == "":
		if err := db.ClaimKey(key, user.Email, label, a.p.now()); err != nil {
			writeError(w, 409, "that key is already claimed")
			return
		}
		if color != "" {
			if err := db.RenameKey(key, user.Email, label, color); err != nil {
				writeError(w, 500, "could not set the key colour")
				return
			}
		}
	case existing.OwnerEmail == user.Email:
		if err := db.RenameKey(key, user.Email, label, color); err != nil {
			writeError(w, 404, "that key is not yours")
			return
		}
	default:
		writeError(w, 404, "that key belongs to someone else")
		return
	}
	a.p.markClaimed(key)
	a.keysResponse(w, r)
}

// revokeKey removes a key the signed-in user owns. It leaves the allow-set and
// the database at once, so the next request on it is refused with 403 until it
// is claimed again. Historical request records are kept.
func (a *managementAPI) revokeKey(w http.ResponseWriter, r *http.Request) {
	user, db, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	if err := db.DeleteKey(key, user.Email); err != nil {
		writeError(w, 404, "that key is not yours to revoke")
		return
	}
	a.p.forgetClaimed(key)
	a.keysResponse(w, r)
}

// claimKey claims the key a person pasted into Settings → Keys. The raw key is
// reduced to its prefix on arrival and never stored; the claim is refused when
// the key already belongs to someone.
func (a *managementAPI) claimKey(w http.ResponseWriter, r *http.Request) {
	user, db, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if status, message := decodeJSONBody(w, r, &body); status != 0 {
		writeError(w, status, message)
		return
	}
	raw := strings.TrimSpace(body.Key)
	if len(raw) <= keyPrefixLength {
		writeError(w, 400, "enter a complete API key")
		return
	}
	keyID := a.keyID(raw)
	if err := db.ClaimKey(keyID, user.Email, strings.TrimSpace(body.Name), a.p.now()); err != nil {
		writeError(w, 409, "that key is already claimed")
		return
	}
	a.p.markClaimed(keyID)
	// Seed the key's OpenRouter limit now, while the claim still holds the raw
	// token; later traffic refreshes it on the throttle.
	a.p.pollKeyCredits(raw, keyID)
	a.keysResponse(w, r)
}
