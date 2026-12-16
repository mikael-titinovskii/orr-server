package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestToRegistryModel(t *testing.T) {
	entry := registryCatalogEntry{
		ID:            "deepseek/deepseek-v4.1-flash",
		Name:          "DeepSeek V4.1 Flash",
		ContextLength: 1048576,
		SupportedParameters: []string{
			"tools", "reasoning", "temperature",
		},
		Architecture: struct {
			InputModalities  []string `json:"input_modalities"`
			OutputModalities []string `json:"output_modalities"`
		}{
			InputModalities:  []string{"text", "image"},
			OutputModalities: []string{"text"},
		},
		Reasoning: struct {
			SupportedEfforts []string `json:"supported_efforts"`
			DefaultEffort    string   `json:"default_effort"`
		}{
			SupportedEfforts: []string{"low", "high", "max"},
			DefaultEffort:    "high",
		},
	}
	entry.TopProvider.MaxCompletionTokens = 384000

	model, ok := toRegistryModel(entry)
	if !ok {
		t.Fatal("expected entry to map")
	}
	if model.ID != entry.ID {
		t.Errorf("id = %v, want %s", model.ID, entry.ID)
	}
	if model.Limit == nil || model.Limit.Context != 1048576 || model.Limit.Output != 384000 {
		t.Errorf("limit = %+v, want context 1048576 output 384000", model.Limit)
	}
	if !model.ToolCall {
		t.Errorf("tool_call = %v, want true", model.ToolCall)
	}
	if !model.Reasoning {
		t.Errorf("reasoning = %v, want true", model.Reasoning)
	}
	if model.Modalities == nil || len(model.Modalities.Input) != 2 || model.Modalities.Input[0] != "text" || model.Modalities.Input[1] != "image" {
		t.Errorf("modalities.input = %+v", model.Modalities)
	}
	if len(model.SupportEfforts) != 3 || model.SupportEfforts[0] != "low" {
		t.Errorf("support_efforts = %v", model.SupportEfforts)
	}
	if model.DefaultEffort != "high" {
		t.Errorf("default_effort = %v, want high", model.DefaultEffort)
	}
}

func TestToRegistryModelDefaults(t *testing.T) {
	// No top_provider max_completion_tokens, no reasoning, no modalities.
	entry := registryCatalogEntry{ID: "x/y", Name: "X Y"}
	model, ok := toRegistryModel(entry)
	if !ok {
		t.Fatal("expected entry to map")
	}
	if model.Limit != nil {
		t.Error("unknown limits should be omitted rather than invented")
	}
	if model.ToolCall || model.Reasoning {
		t.Errorf("tool_call=%v reasoning=%v, want false/false", model.ToolCall, model.Reasoning)
	}
	if model.Modalities != nil {
		t.Error("modalities should be absent when no architecture data")
	}
	if model.SupportEfforts != nil {
		t.Error("support_efforts should be absent when no reasoning data")
	}
}

func TestToRegistryModelEmptyID(t *testing.T) {
	if _, ok := toRegistryModel(registryCatalogEntry{ID: ""}); ok {
		t.Error("expected empty id to be skipped")
	}
}

func TestRegistryBaseURL(t *testing.T) {
	for listen, want := range map[string]string{
		"127.0.0.1:8787": "http://127.0.0.1:8787/v1",
		":8787":          "http://127.0.0.1:8787/v1",
		"0.0.0.0:8787":   "http://127.0.0.1:8787/v1",
		"[::]:8787":      "http://[::1]:8787/v1",
		"[::1]:8787":     "http://[::1]:8787/v1",
		"localhost:8787": "http://localhost:8787/v1",
	} {
		if got := registryBaseURL(listen); got != want {
			t.Errorf("registryBaseURL(%q) = %q, want %q", listen, got, want)
		}
	}
}

// A deployment behind a proxy cannot be described by its listen address: a
// container binds a wildcard, and the loopback URL derived from it would send a
// remote client to itself. ORR_PUBLIC_URL is the operator's answer.
func TestRegistryClientBaseURL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		publicURL string
		listen    string
		want      string
	}{
		{"unset derives from the listen address", "", "127.0.0.1:8788", "http://127.0.0.1:8788/v1"},
		{"unset derives loopback from a wildcard bind", "", "0.0.0.0:8788", "http://127.0.0.1:8788/v1"},
		{"bare origin gains /v1", "https://orr.example.com", "0.0.0.0:8788", "https://orr.example.com/v1"},
		{"trailing slashes are trimmed", "https://orr.example.com//", "0.0.0.0:8788", "https://orr.example.com/v1"},
		{"surrounding space is trimmed", "  https://orr.example.com  ", "0.0.0.0:8788", "https://orr.example.com/v1"},
		{"an explicit /v1 is used as given", "https://orr.example.com/v1", "0.0.0.0:8788", "https://orr.example.com/v1"},
		{"an explicit subpath is kept", "https://example.com/tools/orr/v1", "0.0.0.0:8788", "https://example.com/tools/orr/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := registryClientBaseURL(tc.publicURL, tc.listen); got != tc.want {
				t.Errorf("registryClientBaseURL(%q, %q) = %q, want %q", tc.publicURL, tc.listen, got, tc.want)
			}
		})
	}
}

// The document's provider key is what kimi-code syncs, so a deployment that
// names itself something else must not land on the default provider.
func TestModelRegistryServeJSONProviderID(t *testing.T) {
	catalog := `{"data":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek V4.1 Flash"}]}`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return response(http.StatusOK, catalog), nil
	})}

	reg := newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "0.0.0.0:8788", "https://orr.example.com", "home", time.Minute)

	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	provider, ok := doc["home"]
	if !ok {
		t.Fatalf("document is not keyed by the configured provider id: %v", doc)
	}
	if provider["id"] != "home" {
		t.Errorf("id = %v, want home", provider["id"])
	}
	if provider["api"] != "https://orr.example.com/v1" {
		t.Errorf("api = %v, want the configured public URL", provider["api"])
	}
	if _, stale := doc["openrouter"]; stale {
		t.Error("document still carries the default provider id")
	}
}

// TestModelRegistryShortlistFiltersModelsPerRequest pins that a registry fetch
// naming a key advertises only that key's shortlist, and that the shared cached
// document is not narrowed for the next reader.
func TestModelRegistryShortlistFiltersModelsPerRequest(t *testing.T) {
	catalog := `{"data":[{"id":"model-a","name":"A"},{"id":"model-b","name":"B"}]}`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return response(http.StatusOK, catalog), nil
	})}
	reg := newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "127.0.0.1:8788", "", "openrouter", time.Minute)
	reg.shortlist = func(req *http.Request) []string {
		if req.URL.Query().Get("key") == "short" {
			return []string{"model-b"}
		}
		return nil
	}

	models := func(path string) map[string]json.RawMessage {
		t.Helper()
		rec := httptest.NewRecorder()
		reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		var doc map[string]struct {
			Models map[string]json.RawMessage `json:"models"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("%s: decode: %v", path, err)
		}
		return doc["openrouter"].Models
	}

	filtered := models("/registry.json?key=short")
	if len(filtered) != 1 {
		t.Fatalf("shortlisted fetch carries %d models, want 1", len(filtered))
	}
	if _, ok := filtered["model-b"]; !ok {
		t.Fatalf("shortlisted fetch is missing model-b: %v", filtered)
	}
	if full := models("/registry.json"); len(full) != 2 {
		t.Fatalf("the cached document was narrowed: %d models, want 2", len(full))
	}
}

func TestRegistryRefreshAndFailureBackoff(t *testing.T) {
	for _, badBody := range []string{`{"data":[]}`, `{}`, `null`, `{"data":[{"id":" "}]}`, `invalid JSON`} {
		t.Run(badBody, func(t *testing.T) {
			now := time.Now()
			calls := 0
			body := `{"data":[{"id":"old"}]}`
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				return response(http.StatusOK, body), nil
			})}
			reg := newModelRegistry(client, "https://example.com", "test", "localhost:8787", "", "openrouter", time.Minute)
			reg.now = func() time.Time { return now }
			request := func(want string) {
				t.Helper()
				rec := httptest.NewRecorder()
				reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"`+want+`"`) {
					t.Fatalf("status=%d body=%s, want model %s", rec.Code, rec.Body.String(), want)
				}
			}
			request("old")
			now = now.Add(time.Minute)
			body = badBody
			request("old")
			request("old")
			if calls != 2 {
				t.Fatalf("calls = %d, want 2", calls)
			}
			now = now.Add(registryRetryDelay)
			body = `{"data":[{"id":"new"}]}`
			request("new")
			request("new")
			if calls != 3 {
				t.Fatalf("calls = %d, want 3", calls)
			}
		})
	}
}

func TestRegistryConcurrentColdFailure(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return response(http.StatusServiceUnavailable, "unavailable"), nil
	})}
	reg := newModelRegistry(client, "https://example.com", "test", "localhost:8787", "", "openrouter", time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
			if rec.Code != http.StatusBadGateway {
				t.Errorf("status = %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestRegistryCancelledFetchDoesNotBackoff(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		return response(http.StatusOK, `{"data":[{"id":"a/b"}]}`), nil
	})}
	reg := newModelRegistry(client, "https://example.com", "test", "localhost:8787", "", "openrouter", time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := reg.documentFor(ctx); err == nil {
		t.Fatal("expected cancelled fetch to fail")
	}
	if _, err := reg.documentFor(context.Background()); err != nil {
		t.Fatalf("subsequent fetch: %v", err)
	}
}

func TestRegistryMethods(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return response(http.StatusOK, `{"data":[{"id":"a/b"}]}`), nil
	})}
	reg := newModelRegistry(client, "https://example.com", "test", "localhost:8787", "", "openrouter", time.Minute)
	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodPost, "/registry.json", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" || calls.Load() != 0 {
		t.Fatalf("POST status=%d allow=%q calls=%d", rec.Code, rec.Header().Get("Allow"), calls.Load())
	}
	rec = httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodHead, "/registry.json", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("HEAD status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestModelRegistryServeJSON(t *testing.T) {
	catalog := `{"data":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek V4.1 Flash","context_length":1048576,"supported_parameters":["tools","reasoning"],"top_provider":{"max_completion_tokens":384000},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},"reasoning":{"supported_efforts":["low","high","max"],"default_effort":"high"}}]}`
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Path != "/api/v1/models" {
			t.Errorf("unexpected path %q", req.URL.Path)
		}
		if auth := req.Header.Get("Authorization"); auth != "Bearer sk-test" {
			t.Errorf("Authorization = %q", auth)
		}
		return response(http.StatusOK, catalog), nil
	})}

	reg := newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "127.0.0.1:8787", "", "openrouter", time.Minute)

	// First request fetches.
	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	provider, ok := doc["openrouter"]
	if !ok {
		t.Fatal("missing openrouter key")
	}
	if provider["api"] != "http://127.0.0.1:8787/v1" {
		t.Errorf("api = %v", provider["api"])
	}
	if provider["type"] != "openai" {
		t.Errorf("type = %v", provider["type"])
	}
	models := provider["models"].(map[string]any)
	if _, ok := models["deepseek/deepseek-v4.1-flash"]; !ok {
		t.Error("missing model entry")
	}
	if calls.Load() != 1 {
		t.Errorf("fetch calls = %d, want 1", calls.Load())
	}

	// Second request within TTL serves from cache.
	reg.ServeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if calls.Load() != 1 {
		t.Errorf("fetch calls after cache = %d, want 1", calls.Load())
	}
}

func TestModelRegistryServeJSONStaleFallback(t *testing.T) {
	catalog := `{"data":[{"id":"a/b","name":"A B"}]}`
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return response(http.StatusOK, catalog), nil
		}
		return response(http.StatusInternalServerError, `{"error":"boom"}`), nil
	})}

	reg := newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "127.0.0.1:8787", "", "openrouter", time.Nanosecond)

	reg.ServeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	// TTL has elapsed, so the second request refetches and fails, but the stale
	// document is still served.
	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with stale fallback", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "a/b") {
		t.Errorf("stale body missing model: %s", rec.Body.String())
	}
}

func TestModelRegistryServeJSONFetchError(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return response(http.StatusInternalServerError, `{"error":"boom"}`), nil
	})}
	reg := newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "127.0.0.1:8787", "", "openrouter", time.Minute)
	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestProxyServeHTTPRegistryRoute(t *testing.T) {
	catalog := `{"data":[{"id":"a/b","name":"A B"}]}`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return response(http.StatusOK, catalog), nil
	})}
	p := &proxy{
		cfg:      config{Listen: "127.0.0.1:8787"},
		registry: newModelRegistry(client, "https://openrouter.ai/api/v1", "sk-test", "127.0.0.1:8787", "", "openrouter", time.Minute),
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/registry.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(body), `"openrouter"`) {
		t.Errorf("response missing openrouter: %s", body)
	}
}

// The dashboard's picker searches this list, so the catalog fetch must hit the
// models endpoint on the configured API base and keep ids and display names
// while dropping entries no request could name.
func TestFetchCatalogModelsListsSearchableIDs(t *testing.T) {
	catalog := `{"data":[{"id":"moonshotai/kimi-k3","name":"Kimi K3"},{"id":"","name":"no id"},{"id":"zai/glm-5","name":""}]}`
	requested := ""
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requested = req.URL.String()
		return response(http.StatusOK, catalog), nil
	})}
	models, err := fetchCatalogModels(context.Background(), client, "https://openrouter.ai/api/v1", "sk-test")
	if err != nil {
		t.Fatalf("fetch catalog models: %v", err)
	}
	if requested != "https://openrouter.ai/api/v1/models" {
		t.Fatalf("fetched %q, want the models catalog", requested)
	}
	want := []catalogModel{{ID: "moonshotai/kimi-k3", Name: "Kimi K3"}, {ID: "zai/glm-5"}}
	if len(models) != len(want) {
		t.Fatalf("models = %v, want %v", models, want)
	}
	for i := range want {
		if models[i] != want[i] {
			t.Fatalf("models = %v, want %v", models, want)
		}
	}
}

// TestRegistryKeyIDAcceptsRawTokenAndHash pins that a registry fetch can name
// the key either by its raw token (hashed like a Bearer credential) or by the
// management API's key hash.
func TestRegistryKeyIDAcceptsRawTokenAndHash(t *testing.T) {
	p := &proxy{cfg: config{}, claimed: map[string]bool{}}
	const raw = "sk-or-test-token"
	hash := p.keyIdentity(raw)
	p.claimed[hash] = true
	for _, target := range []string{"/registry.json?key=" + raw, "/registry.json?key=" + hash} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if got := p.registryKeyID(req); got != hash {
			t.Fatalf("%s resolved to %q, want %q", target, got, hash)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/registry.json", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	if got := p.registryKeyID(req); got != hash {
		t.Fatalf("Bearer token resolved to %q, want %q", got, hash)
	}
	unknown := httptest.NewRequest(http.MethodGet, "/registry.json?key=sk-unknown", nil)
	if got := p.registryKeyID(unknown); got != "" {
		t.Fatalf("unknown key resolved to %q, want the instance scope", got)
	}
}
