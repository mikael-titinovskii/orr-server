package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const providerQualityTTL = 15 * time.Minute
const providerQualityRetryDelay = 30 * time.Second

type providerQualityCache struct {
	values     map[string]providerQuality
	fetchedAt  time.Time
	generation uint64
}

// Each metric contributes equally. Unknown metrics contribute the neutral
// midpoint rather than a fabricated zero. Quality adjusts the cost-delay score
// by at most 25% in either direction; it cannot bypass health or latency tiers.
func providerQualityMultiplier(quality providerQuality) float64 {
	total := 0.0
	for _, metric := range []struct {
		value     *float64
		maximum   float64
		errorRate bool
	}{
		{quality.GPQA, 1, false},
		{quality.Fuzz, 1, false},
		{quality.ToolError, 100, true},
		{quality.StructuredError, 100, true},
	} {
		value := 0.5
		if validQualityValue(metric.value, metric.maximum) {
			value = *metric.value / metric.maximum
			if metric.errorRate {
				value = 1 - value
			}
		}
		total += value
	}
	return 1.25 - 0.5*(total/4)
}

// Dashboard and benchmark fetches share a per-model cache and in-flight work.
// Only completed successful fetches get a freshness timestamp. Invalidation
// advances a generation so superseded fetches cannot repopulate the cache.
func (r *routingState) refreshProviderQuality(ctx context.Context, client *http.Client, origin, apiKey, model string) (providerQualityCache, error) {
	for {
		r.mu.Lock()
		generation := r.qualityGenerations[model]
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return providerQualityCache{generation: generation}, err
		}
		if cached, ok := r.qualityCache[model]; ok && r.now().Sub(cached.fetchedAt) < providerQualityTTL {
			r.mu.Unlock()
			return cached, nil
		}
		if done, ok := r.qualityLoading[model]; ok {
			r.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return providerQualityCache{generation: generation}, ctx.Err()
			}
		}
		done := make(chan struct{})
		r.qualityLoading[model] = done
		r.mu.Unlock()
		values, err := fetchProviderQuality(ctx, client, origin, apiKey, model)
		r.mu.Lock()
		delete(r.qualityLoading, model)
		close(done)
		if generation != r.qualityGenerations[model] {
			r.mu.Unlock()
			continue
		}
		cached := providerQualityCache{generation: generation}
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil {
			cached.values, cached.fetchedAt = values, r.now()
			r.qualityCache[model] = cached
		} else {
			delete(r.qualityCache, model)
		}
		r.mu.Unlock()
		return cached, err
	}
}

func (r *routingState) invalidateProviderQuality(model string) {
	r.mu.Lock()
	delete(r.qualityCache, model)
	r.qualityGenerations[model]++
	r.mu.Unlock()
}

// These are OpenRouter's published scores, independent of local request stats.
// Benchmark scores are fractions; chart error rates are already percentages.
type providerQuality struct {
	GPQA            *float64
	Fuzz            *float64
	ToolError       *float64
	StructuredError *float64
}

type qualityEndpoint struct {
	ID           string `json:"id"`
	Tag          string `json:"provider_slug"`
	ModelVariant string `json:"model_variant_slug"`
}

type qualityBenchmark struct {
	EndpointID string   `json:"endpoint_id"`
	Type       string   `json:"benchmark_type"`
	Score      *float64 `json:"score"`
}

type qualityChartPoint struct {
	Values map[string]*float64 `json:"y"`
}

// The website API is not part of OpenRouter's stable /api/v1 contract. Fetches
// are bounded and optional, shared by the dashboard and provider benchmarks.
func fetchProviderQuality(ctx context.Context, client *http.Client, origin, apiKey, model string) (map[string]providerQuality, error) {
	var catalog struct {
		Data []struct {
			ID        string `json:"id"`
			Canonical string `json:"canonical_slug"`
		} `json:"data"`
	}
	if err := fetchQualityJSON(ctx, client, origin+"/api/v1/models", apiKey, &catalog); err != nil {
		return nil, err
	}
	canonical := ""
	for _, entry := range catalog.Data {
		if entry.ID == model {
			canonical = entry.Canonical
			break
		}
	}
	if canonical == "" {
		return nil, fmt.Errorf("OpenRouter quality metadata unavailable")
	}
	query := url.Values{"permaslug": {canonical}}
	var endpoints struct {
		Data []qualityEndpoint `json:"data"`
	}
	endpointURL := origin + "/api/frontend/v1/stats/endpoint?" + query.Encode()
	if err := fetchQualityJSON(ctx, client, endpointURL, apiKey, &endpoints); err != nil {
		return nil, err
	}
	var benchmarks struct {
		Data struct {
			Scores []qualityBenchmark `json:"scores"`
		} `json:"data"`
	}
	var tools, structured struct {
		Data []qualityChartPoint `json:"data"`
	}
	var wg sync.WaitGroup
	wg.Add(3)
	var benchmarkErr, toolErr, structuredErr error
	benchmarkQuery := query.Encode()
	go func() {
		defer wg.Done()
		benchmarkErr = fetchQualityJSON(ctx, client, origin+"/api/frontend/v1/stats/benchmark-scores?"+benchmarkQuery, apiKey, &benchmarks)
	}()
	query.Set("timeRange", "1w")
	chartQuery := query.Encode()
	go func() {
		defer wg.Done()
		toolErr = fetchQualityJSON(ctx, client, origin+"/api/frontend/v1/stats/tool-call-error-rate?"+chartQuery, apiKey, &tools)
	}()
	go func() {
		defer wg.Done()
		structuredErr = fetchQualityJSON(ctx, client, origin+"/api/frontend/v1/stats/structured-output-error-rate?"+chartQuery, apiKey, &structured)
	}()
	wg.Wait()
	if benchmarkErr != nil && toolErr != nil && structuredErr != nil {
		return nil, fmt.Errorf("OpenRouter quality metrics unavailable")
	}
	if benchmarkErr != nil {
		benchmarks.Data.Scores = nil
	}
	if toolErr != nil {
		tools.Data = nil
	}
	if structuredErr != nil {
		structured.Data = nil
	}
	return mergeProviderQuality(model, endpoints.Data, benchmarks.Data.Scores, tools.Data, structured.Data), nil
}

func fetchQualityJSON(ctx context.Context, client *http.Client, endpoint, apiKey string, target any) error {
	// The website API is not part of OpenRouter's stable /api/v1 contract, so
	// this shares the one bounded fetch and never exposes the response body.
	return fetchJSON(ctx, client, http.MethodGet, endpoint, apiKey, target, 8<<20)
}

func mergeProviderQuality(model string, endpoints []qualityEndpoint, scores []qualityBenchmark, tools, structured []qualityChartPoint) map[string]providerQuality {
	result := make(map[string]providerQuality)
	tagCounts := make(map[string]int)
	for _, ep := range endpoints {
		if ep.ModelVariant == model && ep.Tag != "" {
			tagCounts[ep.Tag]++
		}
	}
	for _, ep := range endpoints {
		// Never copy a provider-wide or automatic-routing baseline to an exact
		// endpoint. Ambiguous deployment tags stay blank rather than guessing.
		if ep.ID == "" || ep.ModelVariant != model || tagCounts[ep.Tag] != 1 {
			continue
		}
		quality := providerQuality{ToolError: averageQualityChart(tools, ep.ID), StructuredError: averageQualityChart(structured, ep.ID)}
		for _, score := range scores {
			if score.EndpointID != ep.ID || !validQualityValue(score.Score, 1) {
				continue
			}
			// OpenRouter renames these benchmarks between releases, so match the
			// family rather than one exact type string.
			switch {
			case strings.HasPrefix(score.Type, "gpqa_diamond"):
				quality.GPQA = score.Score
			case strings.HasPrefix(score.Type, "toolcall_schema_fuzz"):
				quality.Fuzz = score.Score
			}
		}
		result[ep.Tag] = quality
	}
	return result
}

func validQualityValue(value *float64, maximum float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0 && *value <= maximum
}

// Match the website's legend: arithmetic mean of available daily percentages,
// including reported zeroes, without request-volume weighting or filling gaps.
func averageQualityChart(points []qualityChartPoint, id string) *float64 {
	var total float64
	count := 0
	for _, point := range points {
		value := point.Values[id]
		if validQualityValue(value, 100) {
			total += *value
			count++
		}
	}
	if count == 0 {
		return nil
	}
	average := total / float64(count)
	return &average
}

// providerQualityCells formats a provider's OpenRouter quality as the four
// percentage cells the routing view shows: two benchmark scores and the two
// error rates, blank when a value is missing or zero.
func providerQualityCells(quality providerQuality) []string {
	benchmark := func(value *float64) string {
		if !validQualityValue(value, 1) {
			return ""
		}
		return fmt.Sprintf("%.1f%%", *value*100)
	}
	errorRate := func(value *float64) string {
		if !validQualityValue(value, 100) || *value == 0 {
			return ""
		}
		if *value < .005 {
			return "<0.01%"
		}
		return fmt.Sprintf("%.2f%%", *value)
	}
	return []string{benchmark(quality.GPQA), benchmark(quality.Fuzz), errorRate(quality.ToolError), errorRate(quality.StructuredError)}
}
