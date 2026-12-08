package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// TestGuardrailScopeVisible pins the tenancy rule the verdicts and windows
// share: a tenant sees a verdict only on a key they own, and only the named key
// when one was asked for. The empty key is never theirs.
func TestGuardrailScopeVisible(t *testing.T) {
	owned := map[string]bool{"a": true}
	for _, tc := range []struct {
		keyID  string
		scoped string
		want   bool
	}{
		{keyID: "a", want: true},
		{keyID: "a", scoped: "a", want: true},
		{keyID: "a", scoped: "b", want: false},
		{keyID: "b", want: false},
		{keyID: "", want: false},
	} {
		if got := guardrailScopeVisible(tc.keyID, owned, tc.scoped); got != tc.want {
			t.Fatalf("guardrailScopeVisible(%q, owned, %q) = %v, want %v", tc.keyID, tc.scoped, got, tc.want)
		}
	}
}

// TestGuardrailScopedKey pins the verdict view's key parameter: empty and the
// combined "all" both mean every claimed key, and a key the viewer does not own
// is refused rather than widened to.
func TestGuardrailScopedKey(t *testing.T) {
	owned := map[string]bool{"a": true}
	for _, tc := range []struct {
		raw    string
		want   string
		wantOK bool
	}{
		{raw: "", want: "", wantOK: true},
		{raw: "all", want: "", wantOK: true},
		{raw: "a", want: "a", wantOK: true},
		{raw: "b", want: "", wantOK: false},
	} {
		got, ok := guardrailScopedKey(tc.raw, owned)
		if got != tc.want || ok != tc.wantOK {
			t.Fatalf("guardrailScopedKey(%q, owned) = %q,%v, want %q,%v", tc.raw, got, ok, tc.want, tc.wantOK)
		}
	}
}

// TestVisibleGuardrailAllows proves a tenant sees only the windows on their own
// keys: another key's window and the instance-wide one are both hidden.
func TestVisibleGuardrailAllows(t *testing.T) {
	allows := []guardrailAllow{{KeyID: "a"}, {KeyID: "b"}, {KeyID: ""}}
	got := visibleGuardrailAllows(allows, map[string]bool{"a": true}, "")
	if len(got) != 1 || got[0].KeyID != "a" {
		t.Fatalf("visibleGuardrailAllows = %+v, want only key a", got)
	}
}

// newScopeAPI builds the smallest management API the guardrails routes touch:
// the dispatcher, an empty stats set, and a clock. It has no database, so no
// session resolves and nobody owns a key — exactly the shape the auth gates do
// their work against.
func newScopeAPI() *managementAPI {
	p := &proxy{cfg: config{}, now: time.Now, stats: newStats()}
	p.scopes = newStatsSet(p.stats)
	return &managementAPI{p: p}
}

// TestGuardrailsRoutesRefuseWithoutSession proves the guardrails routes require a
// session whatever the caller's address: a remote request and a loopback one are
// both refused before any handler runs.
func TestGuardrailsRoutesRefuseWithoutSession(t *testing.T) {
	api := newScopeAPI()

	call := func(address, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v2/"+path, strings.NewReader(body))
		r.RemoteAddr = address
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	for _, address := range []string{"10.0.0.9:5555", "127.0.0.1:5555"} {
		if w := call(address, http.MethodGet, "guardrails", ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s GET /guardrails = %d, want 401", address, w.Code)
		}
		if w := call(address, http.MethodPost, "guardrails/allow", `{"duration":"5m"}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s POST /guardrails/allow = %d, want 401", address, w.Code)
		}
		if w := call(address, http.MethodDelete, "guardrails/allow", ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s DELETE /guardrails/allow = %d, want 401", address, w.Code)
		}
	}
	if allows := api.p.guardrailsAllows(); len(allows) != 0 {
		t.Fatalf("allows = %+v, want none opened without a session", allows)
	}
}

// TestGuardrailsAllowRefusesGlobalForSignedInUser is the flip side: a caller
// whose session resolves must name a key, so it can never open the global
// window even from loopback.
func TestGuardrailsAllowRefusesGlobalForSignedInUser(t *testing.T) {
	api := newScopeAPI()
	user := store.User{Email: "a@b.c"}
	r := httptest.NewRequest(http.MethodPost, "/api/v2/guardrails/allow", strings.NewReader(`{"duration":"5m"}`))
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(withUser(r.Context(), user))
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("signed-in global allow = %d, want 400: %s", w.Code, w.Body.String())
	}
}
