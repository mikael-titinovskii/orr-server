package app

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

// TestDefaultRoutingModelOpensOnLastUsedModel pins what the routing page lands
// on with no explicit pick and no favorite: the model the key last sent a real
// request for, never the catalog's first (alphabetically) model, which nobody
// has used. A cold key still gets the catalog's first so the page has a table.
func TestDefaultRoutingModelOpensOnLastUsedModel(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	p := &proxy{
		cfg:     config{},
		now:     func() time.Time { return now },
		stats:   newStats(),
		claimed: map[string]bool{"tenant": true},
	}
	p.scopes = newStatsSet(p.stats)
	api := &managementAPI{p: p}

	const (
		unused = "aion-labs/aion-2.0"
		used   = "deepseek/deepseek-v4.1-flash-1017"
	)
	models := []string{unused, used}

	if got := api.defaultRoutingModel("tenant", models); got != unused {
		t.Fatalf("a cold key opened on %q, want the catalog's first model", got)
	}

	st := p.keyStats("tenant")
	st.record(requestRecord{Model: used, Provider: "nebius", Status: 200, Duration: time.Second})
	if got := api.defaultRoutingModel("tenant", models); got != used {
		t.Fatalf("the page opened on %q, want the last used model %q", got, used)
	}

	// A benchmark ping for another model must not decide what the page opens on.
	st.record(requestRecord{Model: unused, Provider: "aion-labs", Status: 200, Duration: time.Second, Benchmark: true})
	if got := api.defaultRoutingModel("tenant", models); got != used {
		t.Fatalf("a benchmark ping moved the default to %q", got)
	}

	// A favorite is an explicit choice and still wins over traffic.
	st.setFavorite(unused, true)
	if got := api.defaultRoutingModel("tenant", models); got != unused {
		t.Fatalf("a starred model %q did not win, got %q", unused, got)
	}
}

// TestMeasuredForSummarizesTheBenchmarkRunByItsMedian pins what a fresh provider
// test shows in mTp/mLAT. The pool holds one sample per round, and a round whose
// tiny reply arrived in a single burst reports a rate that is an artifact of the
// handoff (55 tokens over 21 ms reads as 2,619/s). The dashboard must show the
// run's median, not whichever round happened to be newest.
func TestMeasuredForSummarizesTheBenchmarkRunByItsMedian(t *testing.T) {
	now := time.Date(2026, 12, 7, 21, 0, 0, 0, time.Local)
	p := &proxy{cfg: config{}, now: func() time.Time { return now }, stats: newStats()}
	api := &managementAPI{p: p}
	const model, provider = "author/model", "relace/fp4"

	p.stats.mu.Lock()
	for _, sample := range []benchmarkSample{
		{Time: now.Add(-4 * time.Second), TPS: 157, TTFTms: 900},
		{Time: now.Add(-3 * time.Second), TPS: 210, TTFTms: 800},
		{Time: now.Add(-2 * time.Second), TPS: 190, TTFTms: 850},
		{Time: now.Add(-time.Second), TPS: 2619, TTFTms: 1007},
	} {
		p.stats.addBenchmarkSampleLocked(model, provider, sample)
	}
	p.stats.mu.Unlock()

	tps, latency := api.measuredFor(statsSnapshot{}, model, provider, now)
	if tps != 200 || latency != 875 {
		t.Fatalf("mTp/mLAT = %v/%v, want the run median 200/875", tps, latency)
	}

	// A client request newer than the run keeps the lived-experience P50.
	p.stats.now = func() time.Time { return now.Add(-500 * time.Millisecond) }
	p.stats.record(requestRecord{
		Model: model, Provider: provider, Status: http.StatusOK,
		Duration: 2 * time.Second, TTFT: time.Second, CompletionTokens: 300,
	})
	metrics, _ := p.stats.measurementRecords(model)
	tps, latency = api.measuredFor(statsSnapshot{MetricsRecords: metrics}, model, provider, now)
	if tps != 300 || latency != 1000 {
		t.Fatalf("mTp/mLAT = %v/%v, want the client P50 300/1000", tps, latency)
	}
}

// TestProviderQualityReportsPendingFetch pins the lazy contract the routing page
// relies on: a missing cache reports the columns pending while it starts the
// fetch, a stale cache reports pending but still answers with the previous
// values, and a fresh cache reports nothing pending. Without this flag the page
// would show blank quality columns until its next 15 s poll.
func TestProviderQualityReportsPendingFetch(t *testing.T) {
	p := newTestProxy(t, testConfig("https://openrouter.ai/api"))
	// The background fetch must never reach the network from a test.
	p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	api := &managementAPI{p: p}
	const model = "author/model"

	if _, pending := api.providerQuality(model); !pending {
		t.Fatal("a missing quality cache was not reported pending")
	}
	awaitQualityFetch := func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			p.routing.mu.RLock()
			_, loading := p.routing.qualityLoading[model]
			p.routing.mu.RUnlock()
			if !loading {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("quality fetch never ended")
			}
			time.Sleep(time.Millisecond)
		}
	}
	awaitQualityFetch()

	// A failed fetch leaves nothing cached, so the next read starts another.
	values := map[string]providerQuality{"a": {GPQA: floatPtr(.9)}}
	p.routing.mu.Lock()
	p.routing.qualityCache[model] = providerQualityCache{values: values, fetchedAt: p.now()}
	p.routing.mu.Unlock()
	got, pending := api.providerQuality(model)
	if pending {
		t.Fatal("a fresh cache was reported pending")
	}
	if got["a"].GPQA == nil || *got["a"].GPQA != .9 {
		t.Fatalf("fresh cache answered %+v", got)
	}

	p.routing.mu.Lock()
	p.routing.qualityCache[model] = providerQualityCache{values: values, fetchedAt: p.now().Add(-providerQualityTTL - time.Minute)}
	p.routing.mu.Unlock()
	got, pending = api.providerQuality(model)
	if !pending {
		t.Fatal("a stale cache was not reported pending")
	}
	if got["a"].GPQA == nil {
		t.Fatal("a stale cache stopped answering with its values while refetching")
	}
	awaitQualityFetch()
}
