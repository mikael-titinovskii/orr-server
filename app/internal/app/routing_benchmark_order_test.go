package app

import (
	"testing"
	"time"
)

// A model's order is not persisted until something writes it; while the
// dashboard shows the cached catalog ranking, a single-provider test must not
// shrink that list to the one measured endpoint.
func TestSingleProviderTestKeepsCachedRankingWhenOrderIsEmpty(t *testing.T) {
	const model = "author/model"
	routing := newRoutingState(map[string]providerConfig{model: {}}, time.Hour)
	routing.endpointCache[model] = []endpointMeta{
		{Tag: "first", Compatible: true, Throughput: 300},
		{Tag: "second", Compatible: true, Throughput: 200},
		{Tag: "third", Compatible: true, Throughput: 100},
	}

	if _, _, err := routing.applyProviderTestResults(model, []providerTestResult{
		benchmarkResult("second", 250, 10*time.Millisecond),
	}); err != nil {
		t.Fatal(err)
	}

	cfg, _ := routing.modelConfig(model)
	for _, tag := range []string{"first", "second", "third"} {
		if !containsString(cfg.Order, tag) {
			t.Fatalf("order = %v, lost the unmeasured provider %q", cfg.Order, tag)
		}
	}
	if cfg.Order[0] != "second" {
		t.Fatalf("order = %v, want the measured provider first", cfg.Order)
	}
}

// A model configured with the legacy `only` list has no Order either; the same
// run must keep every provider from that list.
func TestSingleProviderTestKeepsLegacyOnlyList(t *testing.T) {
	const model = "author/model"
	routing := newRoutingState(map[string]providerConfig{model: {Only: []string{"a", "b"}}}, time.Hour)

	if _, _, err := routing.applyProviderTestResults(model, []providerTestResult{
		benchmarkResult("a", 100, 5*time.Millisecond),
	}); err != nil {
		t.Fatal(err)
	}

	cfg, _ := routing.modelConfig(model)
	if len(cfg.Order) != 2 || cfg.Order[0] != "a" || cfg.Order[1] != "b" {
		t.Fatalf("order = %v, want the legacy only list with the measured provider first", cfg.Order)
	}
}

// With neither an order nor a cached catalog, the providers the table showed
// come from recent observation; the caller passes that list in.
func TestSingleProviderTestKeepsObservedProviders(t *testing.T) {
	const model = "author/model"
	routing := newRoutingState(map[string]providerConfig{model: {}}, time.Hour)

	if _, _, err := routing.applyProviderTestResultsOnOrder(model, []string{"x", "y"}, []providerTestResult{
		benchmarkResult("x", 100, 5*time.Millisecond),
	}, benchmarkReferenceProfile, routing.modelRevision(model), nil); err != nil {
		t.Fatal(err)
	}

	cfg, _ := routing.modelConfig(model)
	if len(cfg.Order) != 2 || cfg.Order[0] != "x" || cfg.Order[1] != "y" {
		t.Fatalf("order = %v, want the observed providers with the measured one first", cfg.Order)
	}
}
