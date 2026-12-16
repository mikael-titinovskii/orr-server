package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVirtualModelRewritesRequestAndUsesAliasRouting(t *testing.T) {
	const (
		base  = "deepseek/deepseek-chat"
		alias = "orr/ds-alias"
	)
	cfg := testConfig("https://upstream.test/api/v1")
	cfg.Models[base] = providerConfig{Order: []string{"fast", "cheap"}}
	p := newTestProxy(t, cfg)
	p.routing.mu.Lock()
	p.routing.endpointCache[base] = []endpointMeta{
		{Tag: "fast", ProviderName: "Fast", Compatible: true, Throughput: 1000, Latency: 50, Pricing: testPricing(10, 10, 10)},
		{Tag: "cheap", ProviderName: "Cheap", Compatible: true, Throughput: 10, Latency: 500, Pricing: testPricing(0.1, 0.1, 0.1)},
	}
	p.routing.mu.Unlock()
	p.stats.setVirtualModel(virtualModel{Model: alias, Base: base})

	upstreamModel := ""
	upstreamProvider := []string{}
	p.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		upstreamModel, _ = payload["model"].(string)
		provider, _ := payload["provider"].(map[string]any)
		only, _ := provider["only"].([]any)
		upstreamProvider = upstreamProvider[:0]
		for _, value := range only {
			if tag, ok := value.(string); ok {
				upstreamProvider = append(upstreamProvider, tag)
			}
		}
		return response(http.StatusOK, `{"model":"deepseek/deepseek-chat","provider":"fast","usage":{}}`), nil
	})

	res := serveTestRequest(p, "/v1/chat/completions", `{"model":"orr/ds-alias"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if upstreamModel != base {
		t.Fatalf("upstream model = %q, want base %q", upstreamModel, base)
	}
	if len(upstreamProvider) != 1 || upstreamProvider[0] != "fast" {
		t.Fatalf("initial provider = %v, want [fast] from the base order", upstreamProvider)
	}
	last := p.stats.snapshot().Last
	if last.Model != alias {
		t.Fatalf("recorded model = %q, want alias %q", last.Model, alias)
	}
	if provider, manual := p.routing.pinInfoFor("", alias); provider != "fast" || manual {
		t.Fatalf("alias automatic pin = %q manual=%v, want fast automatic", provider, manual)
	}
	api := &managementAPI{p: p}
	if models := api.routingModelsForKey(""); !containsString(models, alias) {
		t.Fatalf("routing model list = %v, missing alias %q", models, alias)
	}

	p.routing.pin(alias, "cheap")
	res = serveTestRequest(p, "/v1/chat/completions", `{"model":"orr/ds-alias"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if upstreamModel != base {
		t.Fatalf("upstream model = %q, want base %q", upstreamModel, base)
	}
	if len(upstreamProvider) != 1 || upstreamProvider[0] != "cheap" {
		t.Fatalf("pinned provider = %v, want [cheap]", upstreamProvider)
	}
}

func TestModelsAdvertisesVirtualAlias(t *testing.T) {
	const (
		base  = "model-a"
		alias = "orr/ds-fast"
	)
	p, _ := newProxy(testConfig("https://upstream.test/api/v1"))
	p.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return response(http.StatusOK, `{"data":[{"id":"model-b","name":"B"},{"id":"model-c"},{"id":"model-a","name":"A","context_length":123}]}`), nil
	})
	p.stats.setClientModel("model-b", true)
	p.stats.setVirtualModel(virtualModel{Model: alias, Base: base})

	req, _ := http.NewRequest(http.MethodGet, "http://proxy.test/v1/models", nil)
	res := newMemoryResponseWriter()
	p.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
	}
	var got struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ContextLength int    `json:"context_length"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Body.String()), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byID := map[string]int{}
	for i, entry := range got.Data {
		byID[entry.ID] = i
	}
	if _, present := byID[base]; present {
		t.Fatalf("shortlisted list still contains the hidden base model: %+v", got.Data)
	}
	index, present := byID["model-b"]
	if !present {
		t.Fatalf("shortlisted model missing: %+v", got.Data)
	}
	if index != 0 {
		t.Fatalf("shortlisted model moved from the upstream order: %+v", got.Data)
	}
	aliasIndex, present := byID[alias]
	if !present {
		t.Fatalf("virtual alias not advertised: %+v", got.Data)
	}
	aliasEntry := got.Data[aliasIndex]
	if aliasEntry.Name != alias || aliasEntry.ContextLength != 123 {
		t.Fatalf("virtual alias entry = %+v, want base metadata with alias id/name", aliasEntry)
	}
}

func TestRegistryAdvertisesVirtualAlias(t *testing.T) {
	catalog := `{"data":[{"id":"model-a","name":"A","supported_parameters":["tools"],"context_length":100},{"id":"model-b","name":"B"}]}`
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
	reg.virtuals = func(req *http.Request) []virtualModel {
		if req.URL.Query().Get("key") == "short" {
			return []virtualModel{{Model: "orr/ds-fast", Base: "model-a"}}
		}
		return nil
	}

	rec := httptest.NewRecorder()
	reg.ServeJSON(rec, httptest.NewRequest(http.MethodGet, "/registry.json?key=short", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var doc map[string]struct {
		Models map[string]registryModel `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	models := doc["openrouter"].Models
	if _, present := models["model-a"]; present {
		t.Fatalf("shortlist did not hide the base model: %+v", models)
	}
	if _, present := models["model-b"]; !present {
		t.Fatalf("shortlisted model missing: %+v", models)
	}
	alias, present := models["orr/ds-fast"]
	if !present {
		t.Fatalf("virtual alias missing from registry: %+v", models)
	}
	if alias.ID != "orr/ds-fast" || alias.Name != "orr/ds-fast" || !alias.ToolCall || alias.Limit == nil || alias.Limit.Context != 100 {
		t.Fatalf("virtual alias entry = %+v, want base metadata with alias id/name", alias)
	}
}

func TestValidateVirtualModel(t *testing.T) {
	valid := virtualModel{Model: "orr/ds-fast", Base: "deepseek/deepseek-chat"}
	if err := validateVirtualModel(valid); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}
	for _, bad := range []virtualModel{
		{Model: "", Base: "a/b"},
		{Model: "has space", Base: "a/b"},
		{Model: "fast", Base: "a/b"},
		{Model: "a/", Base: "x/y"},
		{Model: "/b", Base: "x/y"},
		{Model: "x/y", Base: "x/y"},
		{Model: "x/y", Base: "no-slash"},
	} {
		if err := validateVirtualModel(bad); err == nil {
			t.Fatalf("invalid entry accepted: %+v", bad)
		}
	}
}

// TestVirtualAliasTrafficFeedsRoutingMetricsAndHealth pins that records for a
// virtual alias count toward its base model's measurements, observed providers
// and degradation traffic, so alias traffic is not invisible to the dashboard.
func TestVirtualAliasTrafficFeedsRoutingMetricsAndHealth(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	const (
		base  = "deepseek/deepseek-chat"
		alias = "orr/ds-alias"
	)
	p := &proxy{cfg: config{}, now: func() time.Time { return now }, stats: newStats()}
	p.stats.now = p.now
	p.scopes = newStatsSet(p.stats)
	p.stats.setVirtualModel(virtualModel{Model: alias, Base: base})
	p.stats.record(requestRecord{
		Model: alias, RouteModel: base, Provider: "fast", Status: http.StatusOK,
		Duration: time.Second, TTFT: 500 * time.Millisecond,
		PromptTokens: 10, CompletionTokens: 100, Time: now,
	})

	metrics, window := p.stats.measurementRecords(base)
	if len(metrics) != 1 || len(window) != 1 {
		t.Fatalf("base measurements = %d metrics / %d window, want alias traffic included", len(metrics), len(window))
	}
	snap := p.stats.snapshot()
	for _, model := range []string{base, alias} {
		if !containsString(snap.Observed[model], "fast") {
			t.Fatalf("observed[%s] missing fast: %v", model, snap.Observed)
		}
	}
	api := &managementAPI{p: p}
	tps, lat := api.measuredFor(statsSnapshot{MetricsRecords: metrics}, base, "fast", now)
	if tps <= 0 || lat <= 0 {
		t.Fatalf("measuredFor = %v/%v, want alias traffic metrics", tps, lat)
	}
	recent, _ := p.stats.degradationRecords(base, "fast", now, time.Minute)
	if len(recent) != 1 {
		t.Fatalf("degradation recent = %d, want alias traffic included", len(recent))
	}
	if got := p.stats.lastProvider(base); got != "fast" {
		t.Fatalf("lastProvider = %q, want fast", got)
	}
}

func TestRenameVirtualModelMovesAliasState(t *testing.T) {
	const (
		base      = "deepseek/deepseek-chat"
		alias     = "orr/ds-old"
		renamed   = "orr/ds-new"
		untouched = "orr/other"
	)
	cfg := testConfig("https://upstream.test/api/v1")
	cfg.Models[base] = providerConfig{Order: []string{"fast", "cheap"}}
	p := newTestProxy(t, cfg)
	p.routing.mu.Lock()
	p.routing.endpointCache[base] = []endpointMeta{
		{Tag: "fast", ProviderName: "Fast", Compatible: true},
		{Tag: "cheap", ProviderName: "Cheap", Compatible: true},
	}
	p.routing.mu.Unlock()
	p.stats.setVirtualModel(virtualModel{Model: alias, Base: base})
	p.stats.setVirtualModel(virtualModel{Model: untouched, Base: base})
	p.routing.pin(alias, "cheap")
	p.stats.setAutoPin(alias, "cheap")

	list := p.stats.updateVirtualModel(alias, virtualModel{Model: renamed, Base: base})
	p.stats.renameAliasReferences(alias, renamed, true)
	p.routing.renameModelForKey("", alias, renamed)

	if _, ok := p.stats.virtualModel(alias); ok {
		t.Fatal("old alias still present after rename")
	}
	if entry, ok := p.stats.virtualModel(renamed); !ok || entry.Base != base {
		t.Fatalf("renamed alias = %+v, ok=%v", entry, ok)
	}
	if len(list) != 2 || list[0].Model != renamed || list[1].Model != untouched {
		t.Fatalf("rename did not keep creation order: %+v", list)
	}
	if provider, manual := p.routing.pinInfoFor("", renamed); provider != "cheap" || !manual {
		t.Fatalf("renamed alias pin = %q manual=%v, want cheap manual", provider, manual)
	}
	if _, ok := p.routing.pinInfoFor("", alias); ok {
		t.Fatal("old alias kept its pin after rename")
	}
	if pin, ok := p.stats.providerPinsSnapshot()[renamed]; !ok || pin.Provider != "cheap" {
		t.Fatalf("persisted pin was not renamed: %+v", pin)
	}
}

func TestRestoreAliasReferencesPutsBackFailedEditState(t *testing.T) {
	st := newStats()
	st.setFavorite("orr/ds-old", true)
	st.setClientModel("orr/ds-old", true)
	st.setPin("orr/ds-old", "fast", time.Now(), false)
	oldPin, hadOld := st.pinForModel("orr/ds-old")
	_, hadNew := st.pinForModel("orr/ds-new")
	favorites := countModelInList(st.favoritesSnapshot(), "orr/ds-old")
	clients := countModelInList(st.clientModelsSnapshot(), "orr/ds-old")

	st.renameAliasReferences("orr/ds-old", "orr/ds-new", true)
	// A concurrent write to another model during the failed save must survive.
	st.setFavorite("other/model", true)
	st.setPin("other/model", "cheap", time.Now(), false)

	st.restoreRenamedReferences("orr/ds-old", "orr/ds-new", favorites, clients)
	st.restoreAliasPin("orr/ds-old", oldPin, hadOld)
	st.restoreAliasPin("orr/ds-new", persistedPin{}, hadNew)

	gotFavorites := st.favoritesSnapshot()
	if !containsString(gotFavorites, "orr/ds-old") || !containsString(gotFavorites, "other/model") {
		t.Fatalf("favorites after restore = %v, want orr/ds-old and other/model", gotFavorites)
	}
	if containsString(gotFavorites, "orr/ds-new") {
		t.Fatalf("favorites after restore still contain orr/ds-new: %v", gotFavorites)
	}
	if got := st.clientModelsSnapshot(); len(got) != 1 || got[0] != "orr/ds-old" {
		t.Fatalf("client models after restore = %v, want orr/ds-old", got)
	}
	pins := st.providerPinsSnapshot()
	if pin, ok := pins["orr/ds-old"]; !ok || pin.Provider != "fast" {
		t.Fatalf("provider pins after restore = %+v, want orr/ds-old on fast", pins)
	}
	if pin, ok := pins["other/model"]; !ok || pin.Provider != "cheap" {
		t.Fatalf("concurrent pin was clobbered: %+v", pins)
	}
}

func TestRollbackVirtualModelEditPreservesConcurrentAlias(t *testing.T) {
	const base = "deepseek/deepseek-chat"
	otherBase := "deepseek/deepseek-reasoner"
	st := newStats()
	st.setVirtualModel(virtualModel{Model: "orr/old", Base: base})
	st.setVirtualModel(virtualModel{Model: "orr/unchanged", Base: base})
	oldEntry, oldIndex, existed := st.virtualModelAt("orr/old")
	edited := virtualModel{Model: "orr/new", Base: otherBase}
	st.updateVirtualModel("orr/old", edited)
	st.setVirtualModel(virtualModel{Model: "orr/concurrent", Base: base})

	st.rollbackVirtualModelEdit("orr/old", "orr/new", oldEntry, oldIndex, existed, edited)
	if _, ok := st.virtualModel("orr/new"); ok {
		t.Fatal("failed rename left orr/new in memory")
	}
	if entry, ok := st.virtualModel("orr/old"); !ok || entry != oldEntry {
		t.Fatalf("orr/old after rollback = %+v, ok=%v", entry, ok)
	}
	for _, keep := range []string{"orr/unchanged", "orr/concurrent"} {
		if _, ok := st.virtualModel(keep); !ok {
			t.Fatalf("rollback erased concurrent alias %s", keep)
		}
	}

	deleted, index, ok := st.virtualModelAt("orr/unchanged")
	if !ok {
		t.Fatal("setup: orr/unchanged missing")
	}
	st.deleteVirtualModel("orr/unchanged")
	st.setVirtualModel(virtualModel{Model: "orr/concurrent2", Base: base})
	st.restoreDeletedVirtualModel(deleted, index)
	if _, ok := st.virtualModel("orr/unchanged"); !ok {
		t.Fatal("failed delete did not restore orr/unchanged")
	}
	if _, ok := st.virtualModel("orr/concurrent2"); !ok {
		t.Fatal("failed delete rollback erased concurrent alias")
	}
}

func TestRollbackClientModelEditPreservesConcurrentEdits(t *testing.T) {
	st := newStats()
	st.setClientModel("model-a", true)
	st.setClientModel("model-b", true)
	before := st.mutations

	index, existed := st.clientModelPosition("model-a")
	st.setClientModel("model-a", false)
	st.setClientModel("model-c", true)
	st.rollbackClientModelEdit("model-a", index, existed)

	if st.mutations <= before {
		t.Fatalf("mutations = %d after rollback, want > %d", st.mutations, before)
	}
	got := st.clientModelsSnapshot()
	if len(got) != 3 || got[0] != "model-a" || got[1] != "model-b" || got[2] != "model-c" {
		t.Fatalf("client models after rollback = %v, want [model-a model-b model-c]", got)
	}

	// Rollback of an added model removes only that model.
	index, existed = st.clientModelPosition("model-d")
	st.setClientModel("model-d", true)
	st.setClientModel("model-e", true)
	st.rollbackClientModelEdit("model-d", index, existed)
	got = st.clientModelsSnapshot()
	if containsString(got, "model-d") || !containsString(got, "model-e") {
		t.Fatalf("client models after added-rollback = %v, want model-e kept and model-d gone", got)
	}
}
