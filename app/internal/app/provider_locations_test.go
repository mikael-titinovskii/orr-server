package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestFetchProviderLocations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/providers" {
			t.Fatalf("path = %q, want /api/v1/providers", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"slug": "OpenAI", "headquarters": "us", "datacenters": []string{"US", "IE", "us", ""}},
				{"slug": "doubleword", "headquarters": "GB", "datacenters": []string{"KR", "JP", "DE"}},
				{"slug": "reka", "headquarters": "US", "datacenters": nil},
				{"slug": "", "headquarters": "US", "datacenters": []string{"US"}},
			},
		})
	}))
	defer server.Close()

	locations, err := fetchProviderLocations(context.Background(), server.Client(), server.URL+"/api/v1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(locations) != 3 {
		t.Fatalf("locations = %+v, want three entries with a slug", locations)
	}
	openai := locations["openai"]
	if openai.Headquarters != "US" {
		t.Fatalf("headquarters = %q, want US", openai.Headquarters)
	}
	if !reflect.DeepEqual(openai.Datacenters, []string{"IE", "US"}) {
		t.Fatalf("datacenters = %v, want uppercased, deduped and sorted", openai.Datacenters)
	}
	if got := locations["doubleword"].Datacenters; !reflect.DeepEqual(got, []string{"DE", "JP", "KR"}) {
		t.Fatalf("datacenters = %v, want sorted country codes", got)
	}
	if got := locations["reka"].Datacenters; len(got) != 0 {
		t.Fatalf("datacenters = %v, want none when the provider declares null", got)
	}
}

func TestProviderSlugFromEndpointTag(t *testing.T) {
	for _, test := range []struct {
		tag  string
		want string
	}{
		{"groq", "groq"},
		{"openai/default", "openai"},
		{"deepinfra/fp4/flex", "deepinfra"},
		{"amazon-bedrock/us-east-1", "amazon-bedrock"},
	} {
		if got := providerSlug(test.tag); got != test.want {
			t.Errorf("providerSlug(%q) = %q, want %q", test.tag, got, test.want)
		}
	}
}

func TestProviderLocationLookup(t *testing.T) {
	locations := providerLocations{
		"deepinfra": {Headquarters: "US", Datacenters: []string{"US"}},
	}
	if location, ok := locations.lookup("deepinfra/turbo"); !ok || location.Headquarters != "US" {
		t.Fatalf("lookup(deepinfra/turbo) = %+v, %v, want the provider's entry", location, ok)
	}
	if _, ok := locations.lookup("unknown/fp8"); ok {
		t.Fatal("lookup matched a provider the catalog does not list")
	}
}

func TestRoutingPayloadCarriesProviderLocations(t *testing.T) {
	const model = "author/model"
	now := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.Local)
	routing := newRoutingState(map[string]providerConfig{model: {Order: []string{"groq", "deepinfra/turbo"}}}, time.Hour)
	routing.now = func() time.Time { return now }
	routing.mu.Lock()
	routing.endpointCache[model] = []endpointMeta{{Tag: "groq"}, {Tag: "deepinfra/turbo"}}
	routing.endpointFetchedAt[model] = now
	routing.providerLocations = providerLocations{
		"groq":      {Headquarters: "US"},
		"deepinfra": {Headquarters: "US", Datacenters: []string{"US"}},
	}
	routing.locationsFetchedAt = now
	routing.qualityCache[model] = providerQualityCache{fetchedAt: now}
	routing.mu.Unlock()

	p := &proxy{
		cfg:     config{},
		now:     func() time.Time { return now },
		stats:   newStats(),
		routing: routing,
		client:  &http.Client{},
	}
	p.scopes = newStatsSet(p.stats)
	api := &managementAPI{p: p}

	payload, ok := api.routingPayload("", model)
	if !ok {
		t.Fatal("routing payload not assembled for a configured model")
	}
	if payload.LocationsPending {
		t.Fatal("a warm provider-location cache was reported pending")
	}
	rows := make(map[string]apiRoutingRow, len(payload.Rows))
	for _, row := range payload.Rows {
		rows[row.Tag] = row
	}
	if got := rows["groq"]; got.HQ != "US" || len(got.DC) != 0 {
		t.Fatalf("groq row = hq %q dc %v, want US and no declared datacenters", got.HQ, got.DC)
	}
	if got := rows["deepinfra/turbo"]; got.HQ != "US" || !reflect.DeepEqual(got.DC, []string{"US"}) {
		t.Fatalf("deepinfra/turbo row = hq %q dc %v, want the provider's entry by tag prefix", got.HQ, got.DC)
	}
}

func TestProviderLocationCacheReportsCacheState(t *testing.T) {
	now := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.Local)
	routing := newRoutingState(nil, time.Hour)
	routing.now = func() time.Time { return now }
	p := &proxy{
		cfg:     config{},
		now:     func() time.Time { return now },
		stats:   newStats(),
		routing: routing,
		client:  &http.Client{},
	}
	p.scopes = newStatsSet(p.stats)
	api := &managementAPI{p: p}

	routing.mu.Lock()
	routing.providerLocations = providerLocations{"groq": {Headquarters: "US"}}
	routing.locationsFetchedAt = now
	routing.mu.Unlock()
	got, pending := api.providerLocationCache()
	if pending {
		t.Fatal("a fresh provider-location cache was reported pending")
	}
	if got["groq"].Headquarters != "US" {
		t.Fatalf("cache = %+v, want the seeded entry", got)
	}

	stale := providerLocations{"groq": {Headquarters: "US"}}
	routing.mu.Lock()
	routing.providerLocations = stale
	routing.locationsFetchedAt = now.Add(-providerLocationsTTL)
	// Suppress the background refetch so the test never touches the network.
	routing.locationsRetryAt = now
	routing.mu.Unlock()
	_, pending = api.providerLocationCache()
	if !pending {
		t.Fatal("a stale provider-location cache was not reported pending")
	}
}
