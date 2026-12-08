package app

import "testing"

// TestRefreshRunningReportsInFlightRefresh pins what the routing payload's
// `refreshing` flag is built from: a running refresh job for that model, never a
// finished one and never a benchmark. The job may belong to any key, because a
// refresh rewrites the shared provider order.
func TestRefreshRunningReportsInFlightRefresh(t *testing.T) {
	api := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", Status: "running"},
		{ID: "2", Kind: "refresh", Model: "a/b", Status: "succeeded"},
		{ID: "3", Kind: "refresh", Model: "c/d", Status: "running"},
	}}
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"a/b", false}, // an in-flight benchmark is not a refresh
		{"c/d", true},
		{"e/f", false},
	} {
		if got := api.refreshRunning(tc.model); got != tc.want {
			t.Fatalf("refreshRunning(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

// TestBenchmarkRunningReportsInFlightProviders pins the routing payload's
// per-row `testing` flag: a whole-model job (empty provider) marks every
// provider, a single-provider job marks only that one, and a finished job or a
// refresh job marks none. Like the refresh flag there is no key filter, so the
// state is instance-wide.
func TestBenchmarkRunningReportsInFlightProviders(t *testing.T) {
	api := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", Provider: "p1", Status: "running"},
		{ID: "2", Kind: "benchmarks", Model: "a/b", Provider: "p2", Status: "succeeded"},
		{ID: "3", Kind: "refresh", Model: "a/b", Status: "running"},
	}}
	all, providers := api.benchmarkRunning("a/b")
	if all {
		t.Fatal("a single-provider job was reported as a whole-model run")
	}
	if !providers["p1"] || providers["p2"] {
		t.Fatalf("providers = %v, want only p1", providers)
	}

	if all, providers = api.benchmarkRunning("c/d"); all || len(providers) != 0 {
		t.Fatalf("an unknown model = (%v, %v), want none", all, providers)
	}

	whole := &managementAPI{jobs: []apiJob{
		{ID: "4", Kind: "benchmarks", Model: "e/f", Status: "running"},
	}}
	if all, _ := whole.benchmarkRunning("e/f"); !all {
		t.Fatal("a whole-model job was not reported as running for every provider")
	}
}
