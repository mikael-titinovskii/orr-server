package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQualityAdjustsAutomaticSelection(t *testing.T) {
	const model = "author/model"
	for _, metric := range []struct {
		name    string
		quality providerQuality
	}{
		{"gpqa", providerQuality{GPQA: floatPtr(1)}},
		{"fuzz", providerQuality{Fuzz: floatPtr(1)}},
		{"tool", providerQuality{ToolError: floatPtr(0)}},
		{"json", providerQuality{StructuredError: floatPtr(0)}},
	} {
		t.Run(metric.name, func(t *testing.T) {
			now := time.Now()
			r := newRoutingState(map[string]providerConfig{model: {Order: []string{"cheap", "quality"}}}, time.Hour)
			r.now = func() time.Time { return now }
			r.endpointCache[model] = []endpointMeta{
				{Tag: "cheap", Pricing: testPricing(1, 4, .1)},
				{Tag: "quality", Pricing: testPricing(1.01, 4.04, .101)},
			}
			results := []providerTestResult{benchmarkResult("cheap", 200, 400*time.Millisecond), benchmarkResult("quality", 200, 400*time.Millisecond)}
			r.qualityCache[model] = providerQualityCache{values: map[string]providerQuality{"quality": metric.quality}, fetchedAt: now}
			best, _, err := r.applyProviderTestResultsAtRevision(model, results, benchmarkReferenceProfile, r.modelRevision(model), nil)
			if err != nil || best != "quality" {
				t.Fatalf("best=%q err=%v, want quality to justify the small premium", best, err)
			}
			if err := r.setManualPin(model, "cheap"); err != nil {
				t.Fatal(err)
			}
			best, updated, err := r.applyProviderTestResultsAtRevision(model, results, benchmarkReferenceProfile, r.modelRevision(model), nil)
			if pin, manual := r.pinInfo(model); err != nil || best != "quality" || updated || pin != "cheap" || !manual {
				t.Fatalf("quality changed manual pin: best=%q updated=%v pin=%q manual=%v err=%v", best, updated, pin, manual, err)
			}
			if err := r.setManualPin(model, ""); err != nil {
				t.Fatal(err)
			}
			// A recent API error remains disqualifying even with better quality.
			best, _, err = r.applyProviderTestResultsAtRevision(model, results, benchmarkReferenceProfile, r.modelRevision(model), map[string]float64{"quality": .01})
			if err != nil || best != "cheap" {
				t.Fatalf("best=%q err=%v, want healthy cheap provider", best, err)
			}
			// Expired metadata cannot keep steering a new selection.
			r.unpin(model)
			now = now.Add(providerQualityTTL)
			best, _, err = r.applyProviderTestResultsAtRevision(model, results, benchmarkReferenceProfile, r.modelRevision(model), nil)
			if err != nil || best != "cheap" {
				t.Fatalf("best=%q err=%v, want cheap after quality expires", best, err)
			}
		})
	}
}

func TestQualityCannotOverrideLatencyTier(t *testing.T) {
	results := []providerTestResult{
		benchmarkResult("a", 200, 400*time.Millisecond),
		benchmarkResult("b", 200, 400*time.Millisecond),
		benchmarkResult("slow", 20, 8*time.Second),
	}
	meta := map[string]endpointMeta{}
	for _, result := range results {
		meta[result.provider] = endpointMeta{Pricing: testPricing(1, 4, .1)}
	}
	meta["slow"] = endpointMeta{Pricing: testPricing(.01, .04, .001)}
	qualities := map[string]providerQuality{"slow": {GPQA: floatPtr(1), Fuzz: floatPtr(1), ToolError: floatPtr(0), StructuredError: floatPtr(0)}}
	deals := rankProviderDeals(results, benchmarkReferenceProfile, meta, map[string]int{"a": 0, "b": 1, "slow": 2}, "", qualities, defaultBenchmarkTimeWeight)
	if deals[0].result.provider == "slow" || deals[2].viable {
		t.Fatal("quality bypassed latency ceiling")
	}
}

func TestHeadlessQualityFetchHonorsBenchmarkDeadline(t *testing.T) {
	p := newTestProxy(t, testConfig("https://openrouter.ai/api"))
	p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	p.dailyTestProvider = func(context.Context, string, string, int) (providerTestSample, error) {
		return providerTestSample{tps: 200, ttft: time.Millisecond}, nil
	}
	started := time.Now()
	_, complete := p.benchmarkProviders("author/model", []string{"a"}, p.now().Add(20*time.Millisecond), true, 1)
	if !complete || time.Since(started) > time.Second {
		t.Fatal("optional quality fetch delayed the run past its bounded deadline")
	}
	if _, cached := p.routing.qualityCache["author/model"]; cached {
		t.Fatal("cancelled quality fetch was cached as fresh")
	}
}

func TestQualityAdjustmentBoundsAndMissingData(t *testing.T) {
	for _, tt := range []struct {
		name    string
		quality providerQuality
		want    float64
	}{
		{"missing", providerQuality{}, 1},
		{"invalid", providerQuality{GPQA: floatPtr(math.NaN()), Fuzz: floatPtr(2), ToolError: floatPtr(-1), StructuredError: floatPtr(math.Inf(1))}, 1},
		{"best", providerQuality{GPQA: floatPtr(1), Fuzz: floatPtr(1), ToolError: floatPtr(0), StructuredError: floatPtr(0)}, .75},
		{"worst", providerQuality{GPQA: floatPtr(0), Fuzz: floatPtr(0), ToolError: floatPtr(100), StructuredError: floatPtr(100)}, 1.25},
		{"percentage units", providerQuality{ToolError: floatPtr(1)}, .93875},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := providerQualityMultiplier(tt.quality); math.Abs(got-tt.want) > 1e-10 {
				t.Fatalf("multiplier=%v, want %v", got, tt.want)
			}
		})
	}
}

func TestHeadlessBenchmarksFetchAndCacheQuality(t *testing.T) {
	const model = "author/model"
	// A configured key keeps this test hermetic: openRouterKey() must not fall
	// back to the ambient OPENROUTER_API_KEY, which CI does not set, or the
	// request carries no Authorization header and the assertion below fails.
	cfg := testConfig("https://openrouter.ai/api")
	cfg.OpenRouterAPIKey = "sk-or-test-quality"
	p := newTestProxy(t, cfg)
	p.upstream, _ = url.Parse("https://openrouter.ai/api")
	var calls atomic.Int32
	p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.Header.Get("Authorization") != "Bearer "+p.cfg.openRouterKey() {
			t.Error("missing configured key")
		}
		switch req.URL.Path {
		case "/api/v1/models":
			return response(200, `{"data":[{"id":"author/model","canonical_slug":"author/permanent"}]}`), nil
		case "/api/frontend/v1/stats/endpoint":
			return response(200, `{"data":[{"id":"a","provider_slug":"a","model_variant_slug":"author/model"}]}`), nil
		case "/api/frontend/v1/stats/benchmark-scores":
			return response(200, `{"data":{"scores":[{"endpoint_id":"a","benchmark_type":"gpqa_diamond_unsat","score":0.9}]}}`), nil
		default:
			return response(200, `{"data":[{"y":{"a":0}}]}`), nil
		}
	})
	p.dailyTestProvider = func(context.Context, string, string, int) (providerTestSample, error) {
		return providerTestSample{tps: 200, ttft: time.Millisecond}, nil
	}
	awaitQuality := func() providerQuality {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			p.routing.mu.RLock()
			cached, ok := p.routing.qualityCache[model]
			p.routing.mu.RUnlock()
			if ok {
				return cached.values["a"]
			}
			if time.Now().After(deadline) {
				t.Fatal("headless quality fetch never landed")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	for range 2 {
		_, complete := p.benchmarkProviders(model, []string{"a"}, p.now().Add(time.Second), true, 1)
		if !complete {
			t.Fatal("benchmark incomplete")
		}
		// The fetch runs beside the measurement now, so the ranking never waits
		// for it; the cache is what tells the fetch it landed.
		quality := awaitQuality()
		if quality.GPQA == nil || *quality.GPQA != .9 || quality.ToolError == nil || *quality.ToolError != 0 {
			t.Fatalf("missing headless quality: %+v", quality)
		}
	}
	if calls.Load() != 5 {
		t.Fatalf("quality requests=%d, want one cached fetch of 5", calls.Load())
	}
}

func TestProviderQualityMatchesExactEndpointsAndPreservesMissingValues(t *testing.T) {
	const model = "author/model"
	endpoints := []qualityEndpoint{
		{ID: "fp8", Tag: "provider/fp8", ModelVariant: model},
		{ID: "fp4", Tag: "provider/fp4", ModelVariant: model},
		{ID: "other", Tag: "other", ModelVariant: "other/model"},
		{ID: "a", Tag: "ambiguous", ModelVariant: model},
		{ID: "b", Tag: "ambiguous", ModelVariant: model},
	}
	scores := []qualityBenchmark{
		{EndpointID: "fp8", Type: "gpqa_diamond", Score: floatPtr(.901)},
		{EndpointID: "fp4", Type: "gpqa_diamond_unsat", Score: floatPtr(.892)},
		{EndpointID: "fp4", Type: "toolcall_schema_fuzz", Score: floatPtr(.76)},
		{Type: "gpqa_diamond", Score: floatPtr(.99)}, // Unpinned baseline.
		{EndpointID: "fp8", Type: "unknown", Score: floatPtr(.01)},
	}
	tools := []qualityChartPoint{
		{Values: map[string]*float64{"fp8": floatPtr(0), "fp4": floatPtr(.02)}},
		{Values: map[string]*float64{"fp8": floatPtr(.04), "fp4": nil}},
		{Values: map[string]*float64{"fp8": floatPtr(math.NaN())}},
	}
	quality := mergeProviderQuality(model, endpoints, scores, tools, nil)
	if len(quality) != 2 || quality["provider/fp8"].Fuzz != nil || quality["provider/fp4"].StructuredError != nil || quality["provider/fp4"].Fuzz == nil || *quality["provider/fp4"].Fuzz != .76 {
		t.Fatalf("wrong scope or missing-data handling: %+v", quality)
	}
	if *quality["provider/fp8"].GPQA != .901 || *quality["provider/fp4"].GPQA != .892 || *quality["provider/fp8"].ToolError != .02 {
		t.Fatalf("endpoint scores or daily average were mixed: %+v", quality)
	}
	if got := providerQualityCells(providerQuality{}); strings.Join(got, "") != "" {
		t.Fatalf("missing values must be blank: %q", got)
	}
	if got := providerQualityCells(providerQuality{GPQA: floatPtr(0), ToolError: floatPtr(0)}); got[0] != "0.0%" || got[2] != "" {
		t.Fatalf("reported zero score or zero error rate mishandled: %q", got)
	}
	if got := providerQualityCells(providerQuality{ToolError: floatPtr(.001)}); got[2] != "<0.01%" {
		t.Fatalf("small positive error rate rounded to zero: %q", got)
	}
}

func TestFetchProviderQualityUsesCanonicalModelAndParallelChartRequests(t *testing.T) {
	var arrivals atomic.Int32
	ready := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("configured API key missing")
		}
		switch r.URL.Path {
		case "/api/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"author/model","canonical_slug":"author/permanent"}]}`)
		case "/api/frontend/v1/stats/endpoint":
			fmt.Fprint(w, `{"data":[{"id":"endpoint","provider_slug":"provider/fp8","model_variant_slug":"author/model"}]}`)
		default:
			if arrivals.Add(1) == 3 {
				close(ready)
			}
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
			if r.URL.Query().Get("permaslug") != "author/permanent" {
				t.Error("alias used in place of canonical model")
			}
			switch r.URL.Path {
			case "/api/frontend/v1/stats/benchmark-scores":
				fmt.Fprint(w, `{"data":{"scores":[{"endpoint_id":"endpoint","benchmark_type":"toolcall_schema_fuzz","score":0.762}]}}`)
			case "/api/frontend/v1/stats/tool-call-error-rate":
				if r.URL.Query().Get("timeRange") != "1w" {
					t.Error("wrong chart window")
				}
				fmt.Fprint(w, `{"data":[{"y":{"endpoint":0}},{"y":{"endpoint":0.04}},{"y":{"endpoint":null}}]}`)
			case "/api/frontend/v1/stats/structured-output-error-rate":
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	quality, err := fetchProviderQuality(ctx, server.Client(), server.URL, "test-key", "author/model")
	if err != nil {
		t.Fatal(err)
	}
	value := quality["provider/fp8"]
	if value.Fuzz == nil || *value.Fuzz != .762 || value.ToolError == nil || *value.ToolError != .02 || value.StructuredError != nil {
		t.Fatalf("partial metrics or percentage units wrong: %+v", value)
	}
}

func TestQualityFetchHonorsDeadlineAndDoesNotExposeResponseBodies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "private-response-body")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	var target any
	if err := fetchQualityJSON(ctx, server.Client(), server.URL+"/slow", "test-key", &target); err == nil {
		t.Fatal("deadline did not abort fetch")
	}
	err := fetchQualityJSON(context.Background(), server.Client(), server.URL+"/invalid", "test-key", &target)
	if err == nil || strings.Contains(err.Error(), "private-response-body") || strings.Contains(err.Error(), "test-key") {
		t.Fatalf("decode error leaked private data: %v", err)
	}
}
