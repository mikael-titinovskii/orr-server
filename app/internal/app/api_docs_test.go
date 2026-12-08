package app

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIDocsPublicAndEmbedded(t *testing.T) {
	for _, path := range []string{"/api/docs", "/api/openapi.json"} {
		for _, method := range []string{"GET", "HEAD", "POST"} {
			w := httptest.NewRecorder()
			if !serveAPIDocs(w, httptest.NewRequest(method, path, nil)) {
				t.Fatal("docs not routed")
			}
			if method == "POST" {
				if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
					t.Fatalf("method response: %v", w)
				}
			} else if w.Code != 200 {
				t.Fatalf("docs: %d", w.Code)
			}
			if method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("HEAD returned a body")
			}
			if method == "GET" && path == "/api/openapi.json" && !json.Valid(w.Body.Bytes()) {
				t.Fatal("invalid schema JSON")
			}
			if method == "GET" && path == "/api/docs" && !strings.Contains(w.Body.String(), "Download OpenAPI JSON") {
				t.Fatal("missing reference page")
			}
		}
	}
	if serveAPIDocs(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v2/stats", nil)) {
		t.Fatal("docs intercepted management endpoint")
	}
}

// The served schema states the version the binary reports. The embedded JSON is
// the only copy, so it is pinned to Version here: a version bump that forgets the
// API docs fails this test instead of leaving the served schema lying.
func TestOpenAPIVersionMatchesBinary(t *testing.T) {
	var spec struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.Unmarshal(openAPISchema, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Info.Version != Version {
		t.Fatalf("schema version = %q, want the binary's %q", spec.Info.Version, Version)
	}
}
