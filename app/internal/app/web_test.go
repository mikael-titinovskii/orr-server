package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeWebDirServesIndexAssetsAndFallback(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "index.html"), "<!doctype html><title>orr</title>")
	writeFile(t, filepath.Join(dir, "assets", "app.js"), "console.log('orr')")

	p := &proxy{cfg: config{WebDir: dir}}
	cases := []struct {
		name   string
		method string
		path   string
		status int
		body   string
	}{
		{"root", http.MethodGet, "/", http.StatusOK, "<!doctype html>"},
		{"asset", http.MethodGet, "/assets/app.js", http.StatusOK, "console.log"},
		{"hash route fallback", http.MethodGet, "/routing", http.StatusOK, "<!doctype html>"},
		{"missing asset stays a miss", http.MethodGet, "/assets/missing.js", http.StatusNotFound, ""},
		{"head", http.MethodHead, "/", http.StatusOK, ""},
		{"write method is not static", http.MethodPost, "/", http.StatusNotFound, "only /v1/*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			p.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
			if recorder.Code != tc.status {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.status)
			}
			if !strings.Contains(recorder.Body.String(), tc.body) {
				t.Fatalf("body = %q, want it to contain %q", recorder.Body.String(), tc.body)
			}
		})
	}
}

func TestServeWebDirDisabledLeavesAPIMisses(t *testing.T) {
	p := &proxy{}
	recorder := httptest.NewRecorder()
	p.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
