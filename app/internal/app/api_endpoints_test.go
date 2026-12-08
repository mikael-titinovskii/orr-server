package app

import (
	"net/http"
	"testing"
	"time"
)

// TestProviderEndpointsReportsCacheState pins the lazy endpoint load: a fresh
// cache is returned as-is and is not reported pending, while an empty one is
// reported pending so the client knows to ask again. The retry floor is armed in
// the pending case, which makes the background refresh a no-op, so the test
// never touches the network.
func TestProviderEndpointsReportsCacheState(t *testing.T) {
	now := time.Now()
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

	fresh := "author/fresh"
	routing.mu.Lock()
	routing.endpointCache[fresh] = []endpointMeta{{Tag: "provider/a"}}
	routing.endpointFetchedAt[fresh] = now
	routing.mu.Unlock()
	got, pending := api.providerEndpoints(fresh)
	if pending {
		t.Fatal("a fresh endpoint cache was reported pending")
	}
	if len(got) != 1 || got[0].Tag != "provider/a" {
		t.Fatalf("fresh endpoints = %+v, want the cached one", got)
	}

	empty := "author/empty"
	routing.mu.Lock()
	routing.endpointRetryAt[empty] = now
	routing.mu.Unlock()
	got, pending = api.providerEndpoints(empty)
	if !pending {
		t.Fatal("an empty endpoint cache was not reported pending")
	}
	if len(got) != 0 {
		t.Fatalf("empty endpoints = %+v, want none", got)
	}
}
