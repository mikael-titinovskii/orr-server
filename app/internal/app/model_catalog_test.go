package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFetchModelCatalogMapsMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"data":[
			{"id":"meta/one","name":"One","canonical_slug":"meta/one-20260101","created":1700000000},
			{"id":"","name":"dropped"}
		]}`)
	}))
	defer server.Close()

	entries, err := fetchModelCatalog(context.Background(), server.Client(), server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want the one usable row", len(entries))
	}
	entry := entries[0]
	if entry.ID != "meta/one" || entry.Name != "One" || entry.Created != 1700000000 {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.CanonicalSlug != "meta/one-20260101" {
		t.Fatalf("canonical slug = %q", entry.CanonicalSlug)
	}
}

func TestRankingKeyKeepsTheVariantSuffix(t *testing.T) {
	if got := rankingKey("openai/gpt-6.1-sol", "openai/gpt-6.1-sol-20260929"); got != "openai/gpt-6.1-sol-20260929" {
		t.Fatalf("base key = %q", got)
	}
	if got := rankingKey("openai/gpt-6.1-sol:batch", "openai/gpt-6.1-sol-20260929"); got != "openai/gpt-6.1-sol-20260929:batch" {
		t.Fatalf("variant key = %q", got)
	}
	if got := rankingKey("stealth/tinsel-alpha", ""); got != "stealth/tinsel-alpha" {
		t.Fatalf("missing canonical slug fell back to %q", got)
	}
}

func TestFetchProviderCountsUsesTheDaysLastPoll(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2026-12-06.csv" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `ts,model,provider,endpoint_tag,endpoint_id,identity_ambiguous,state,status,up5m,up30m,up1d
2026-12-06T00:00:00+00:00,meta/one,A,a,a,False,up,0,100,100,100
2026-12-06T00:00:00+00:00,meta/one,B,b,b,False,up,0,100,100,100
2026-12-06T00:15:00+00:00,meta/one,A,a,a,False,up,0,100,100,100
2026-12-06T00:15:00+00:00,meta/one,A,a-eu,a-eu,False,up,0,100,100,100
2026-12-06T00:15:00+00:00,meta/one,C,c,c,False,up,0,100,100,100
2026-12-06T00:00:00+00:00,meta/two,A,a,a,False,up,0,100,100,100
`)
	}))
	defer server.Close()

	counts, err := fetchProviderCounts(context.Background(), server.Client(), server.URL, "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if counts["meta/one"] != 2 || counts["meta/two"] != 1 {
		t.Fatalf("counts = %v, want the last poll's roster (2 and 1)", counts)
	}

	missing, err := fetchProviderCounts(context.Background(), server.Client(), server.URL, "2026-12-01")
	if err != nil {
		t.Fatalf("a missing day is a gap, not an error: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("missing day counts = %v", missing)
	}
}

func TestFetchTokenUsageSumsTheDaysPublicTraffic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/datasets/rankings-daily" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Fatalf("authorization = %q", got)
		}
		if r.URL.Query().Get("start_date") == "" || r.URL.Query().Get("end_date") == "" {
			t.Fatal("window missing")
		}
		_, _ = io.WriteString(w, `{"data":[
			{"date":"2026-12-06","model_permaslug":"meta/one","total_tokens":"1000000"},
			{"date":"2026-12-06","model_permaslug":"meta/two","total_tokens":"3000000"},
			{"date":"2026-12-06","model_permaslug":"other","total_tokens":"6000000"},
			{"date":"2026-12-05","model_permaslug":"meta/one","total_tokens":"500000"},
			{"date":"2026-12-05","model_permaslug":"other","total_tokens":"500000"}
		]}`)
	}))
	defer server.Close()

	days, err := fetchTokenUsage(context.Background(), server.Client(), server.URL, "test-key", "2026-11-07", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if days["2026-12-06"].total != 10_000_000 {
		t.Fatalf("total = %d, want the top-50 plus other sum", days["2026-12-06"].total)
	}
	if days["2026-12-06"].tokens["meta/one"] != 1_000_000 {
		t.Fatalf("meta/one tokens = %d", days["2026-12-06"].tokens["meta/one"])
	}
	if days["2026-12-06"].ranks["meta/two"] != 1 || days["2026-12-06"].ranks["meta/one"] != 2 {
		t.Fatalf("ranks = %v, want meta/two first and meta/one second", days["2026-12-06"].ranks)
	}
	if _, ranked := days["2026-12-06"].ranks["other"]; ranked {
		t.Fatal("the aggregated other row must not have a rank")
	}
	if latestUsageDay(days) != "2026-12-06" {
		t.Fatalf("latest day = %q", latestUsageDay(days))
	}
}

func TestServeModelCatalogJoinsHistoryAndUsage(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	routing := newRoutingState(map[string]providerConfig{
		"meta/one":   {},
		"meta/two":   {},
		"meta/three": {},
	}, time.Hour)
	routing.now = func() time.Time { return now }
	routing.catalogEntries = []modelCatalogEntry{
		{ID: "meta/one", Name: "One", CanonicalSlug: "meta/one-20260101", Created: 1700000000},
		{ID: "meta/two", Name: "Two"},
		{ID: "meta/ranked", Name: "Ranked", CanonicalSlug: "meta/ranked-20260101"},
	}
	routing.catalogFetchedAt = now
	routing.endpointCache["meta/one"] = []endpointMeta{{Tag: "a"}, {Tag: "b"}}

	data := newModelsPageData(func() time.Time { return now })
	data.history["2026-12-05"] = map[string]int{"meta/one": 5}
	data.history["2026-12-06"] = map[string]int{"meta/one": 6, "meta/two": 3}
	data.historyLoaded["2026-12-05"] = true
	data.historyLoaded["2026-12-06"] = true
	data.historyNextAt = now.Add(time.Hour)
	data.usage = map[string]*tokenUsage{
		"2026-11-06": {
			tokens: map[string]int64{"meta/one-20260101": 500_000},
			total:  5_000_000,
			ranks:  map[string]int{"meta/one-20260101": 4},
		},
		"2026-11-29": {
			tokens: map[string]int64{"meta/one-20260101": 600_000},
			total:  6_000_000,
			ranks:  map[string]int{"meta/one-20260101": 3},
		},
		"2026-12-06": {
			tokens: map[string]int64{"meta/one-20260101": 1_000_000, "meta/ranked-20260101": 2_000_000},
			total:  10_000_000,
			ranks:  map[string]int{"meta/ranked-20260101": 1, "meta/one-20260101": 2},
		},
	}
	data.usageDay = "2026-12-06"
	data.usageNextAt = now.Add(time.Hour)

	p := &proxy{cfg: config{}, routing: routing, now: func() time.Time { return now }, client: http.DefaultClient}
	api := &managementAPI{p: p, modelsPage: data}

	w := httptest.NewRecorder()
	api.serveModelCatalog(w, httptest.NewRequest(http.MethodGet, "/api/v2/models/catalog", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}

	var body apiModelCatalogPayload
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.CatalogPending || body.UsagePending || !body.HistoryPending {
		t.Fatalf("pending flags = catalog:%v usage:%v history:%v", body.CatalogPending, body.UsagePending, body.HistoryPending)
	}
	if body.UsageDay != "2026-12-06" {
		t.Fatalf("usage day = %q", body.UsageDay)
	}
	// With the ranking loaded: the configured ranked model plus a ranked model
	// orr has never configured (the union), and nothing outside the top 50.
	if len(body.Models) != 2 {
		t.Fatalf("rows = %d, want the two ranked models", len(body.Models))
	}
	rows := make(map[string]apiModelCatalogRow, len(body.Models))
	for _, row := range body.Models {
		rows[row.ID] = row
	}

	one := rows["meta/one"]
	if one.Providers == nil || *one.Providers != 2 {
		t.Fatalf("meta/one providers = %v, want the live count 2", one.Providers)
	}
	if len(one.ProviderHistory) != 2 || one.ProviderHistory[1].Providers != 6 {
		t.Fatalf("meta/one history = %+v", one.ProviderHistory)
	}
	if one.Created == nil || *one.Created != 1700000000 {
		t.Fatalf("meta/one created = %v", one.Created)
	}
	if one.Tokens == nil || *one.Tokens != 1_000_000 || one.TokenShare == nil || *one.TokenShare != 0.1 {
		t.Fatalf("meta/one usage = %v/%v", one.Tokens, one.TokenShare)
	}
	if one.Rank == nil || *one.Rank != 2 {
		t.Fatalf("meta/one rank = %v, want #2", one.Rank)
	}
	if one.RankChange7d == nil || *one.RankChange7d != 1 {
		t.Fatalf("meta/one 7d change = %v, want +1", one.RankChange7d)
	}
	if one.RankChange30d == nil || *one.RankChange30d != 2 {
		t.Fatalf("meta/one 30d change = %v, want +2", one.RankChange30d)
	}

	ranked := rows["meta/ranked"]
	if ranked.Name != "Ranked" || ranked.Tokens == nil || *ranked.Tokens != 2_000_000 || ranked.TokenShare == nil || *ranked.TokenShare != 0.2 {
		t.Fatalf("meta/ranked row = %+v", ranked)
	}
	if ranked.Rank == nil || *ranked.Rank != 1 || ranked.RankChange7d != nil || ranked.RankChange30d != nil {
		t.Fatalf("meta/ranked rank = %v/%v/%v, want #1 with no previous rank", ranked.Rank, ranked.RankChange7d, ranked.RankChange30d)
	}
}

// While OpenRouter's ranking is still loading the payload keeps every
// configured model, so the page is not blank if the dataset is slow; the
// provider count falls back to the archive's newest day.
func TestServeModelCatalogKeepsAllModelsWhileRankingPending(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	routing := newRoutingState(map[string]providerConfig{
		"meta/one": {},
		"meta/two": {},
	}, time.Hour)
	routing.now = func() time.Time { return now }
	routing.catalogEntries = []modelCatalogEntry{{ID: "meta/one", Name: "One"}}
	routing.catalogFetchedAt = now

	data := newModelsPageData(func() time.Time { return now })
	data.history["2026-12-06"] = map[string]int{"meta/two": 3}
	data.historyLoaded["2026-12-06"] = true
	data.historyNextAt = now.Add(time.Hour)
	data.usageNextAt = now.Add(time.Hour)

	p := &proxy{cfg: config{}, routing: routing, now: func() time.Time { return now }, client: http.DefaultClient}
	api := &managementAPI{p: p, modelsPage: data}

	w := httptest.NewRecorder()
	api.serveModelCatalog(w, httptest.NewRequest(http.MethodGet, "/api/v2/models/catalog", nil))

	var body apiModelCatalogPayload
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.UsagePending {
		t.Fatal("a missing dataset did not report usage pending")
	}
	if len(body.Models) != 2 {
		t.Fatalf("rows = %d, want the whole catalog while pending", len(body.Models))
	}
	rows := make(map[string]apiModelCatalogRow, len(body.Models))
	for _, row := range body.Models {
		rows[row.ID] = row
	}
	two := rows["meta/two"]
	if two.Providers == nil || *two.Providers != 3 {
		t.Fatalf("meta/two providers = %v, want the archive fallback 3", two.Providers)
	}
	if two.Created != nil || two.Tokens != nil || two.TokenShare != nil {
		t.Fatalf("meta/two carried data the catalog did not publish: %+v", two)
	}
	if two.ProviderHistory == nil || len(two.ProviderHistory) != 1 {
		t.Fatalf("meta/two history = %v", two.ProviderHistory)
	}
}

func TestRefreshModelCatalogCachesEntries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"meta/one","name":"One"}]}`)
	}))
	defer server.Close()

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	routing := newRoutingState(nil, time.Hour)
	routing.now = func() time.Time { return now }
	routing.refreshModelCatalog(server.Client(), server.URL, "")

	routing.mu.RLock()
	defer routing.mu.RUnlock()
	if len(routing.catalogEntries) != 1 || routing.catalogEntries[0].ID != "meta/one" {
		t.Fatalf("catalog = %+v", routing.catalogEntries)
	}
	if routing.catalogFetchedAt != now || routing.catalogFetching {
		t.Fatalf("fetchedAt = %v fetching = %v", routing.catalogFetchedAt, routing.catalogFetching)
	}
}
