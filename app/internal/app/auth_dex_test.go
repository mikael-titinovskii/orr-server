package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The identity rule tenta's AccountProvisioner encodes: anchor on the subject,
// never on the address, and refuse an address another Dex identity already owns.
func TestDexAccountDecision(t *testing.T) {
	cases := []struct {
		name                                 string
		foundBySubject, foundByEmail, bySubj bool
		want                                 dexLink
	}{
		{"subject already known", true, true, true, dexReuse},
		{"new subject, free address", false, false, false, dexCreate},
		{"new subject, password-only address links", false, true, false, dexReuse},
		{"new subject, address owned by another subject is refused", false, true, true, dexRefuse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dexAccountDecision(tc.foundBySubject, tc.foundByEmail, tc.bySubj); got != tc.want {
				t.Fatalf("decision = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiscoverDex(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 "https://dex.example",
			"authorization_endpoint": "https://dex.example/auth",
			"token_endpoint":         "https://dex.example/token",
			"userinfo_endpoint":      "https://dex.example/userinfo",
		})
	}))
	defer server.Close()

	ep, err := discoverDex(context.Background(), server.Client(), server.URL)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if ep.Authorization != "https://dex.example/auth" || ep.Token != "https://dex.example/token" || ep.Userinfo != "https://dex.example/userinfo" {
		t.Fatalf("endpoints = %#v", ep)
	}
}

// A discovery document missing the endpoints is an error, not an empty flow.
func TestDiscoverDexRejectsIncompleteDocument(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": "https://dex.example"})
	}))
	defer server.Close()

	if _, err := discoverDex(context.Background(), server.Client(), server.URL); err == nil {
		t.Fatal("incomplete discovery was accepted")
	}
}

func TestExchangeDexCode(t *testing.T) {
	var form url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "access-1"})
	}))
	defer server.Close()

	token, err := exchangeDexCode(context.Background(), server.Client(), dexEndpoints{Token: server.URL},
		authConfig{DexClientID: "orr", DexClientSecret: "secret", DexRedirectURL: "http://localhost/api/v2/auth/callback"}, "code-1")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if token != "access-1" {
		t.Fatalf("token = %q", token)
	}
	for field, want := range map[string]string{
		"grant_type":    "authorization_code",
		"code":          "code-1",
		"client_id":     "orr",
		"client_secret": "secret",
		"redirect_uri":  "http://localhost/api/v2/auth/callback",
	} {
		if got := form.Get(field); got != want {
			t.Errorf("form %s = %q, want %q", field, got, want)
		}
	}
}

func TestDexUserinfo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"sub": "sub-1", "email": "a@example.com", "name": "A B"})
	}))
	defer server.Close()

	sub, email, name, err := dexUserinfo(context.Background(), server.Client(), dexEndpoints{Userinfo: server.URL}, "access-1")
	if err != nil {
		t.Fatalf("userinfo: %v", err)
	}
	if sub != "sub-1" || email != "a@example.com" || name != "A B" {
		t.Fatalf("identity = %q %q %q", sub, email, name)
	}
}

// A userinfo endpoint that refuses the token is an error, not an empty identity.
func TestDexUserinfoRejectsBadToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	if _, _, _, err := dexUserinfo(context.Background(), server.Client(), dexEndpoints{Userinfo: server.URL}, "nope"); err == nil {
		t.Fatal("a refused token was accepted")
	}
}
