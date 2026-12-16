package app

import (
	"math"
	"sort"
	"time"
)

// percentileFloat returns the p-th percentile (0..1) of sorted values using
// linear interpolation between adjacent order statistics. Values of p outside
// [0,1] are clamped to the nearest endpoint; NaN is treated as 0.
func percentileFloat(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	if math.IsNaN(p) {
		p = 0
	} else {
		p = max(0, min(1, p))
	}
	position := p * float64(len(values)-1)
	lower := int(position)
	upper := min(len(values)-1, lower+1)
	fraction := position - float64(lower)
	return values[lower] + (values[upper]-values[lower])*fraction
}

// providerMeasuredMetrics reports the rolling 30-minute P50 throughput and P50
// time to first token shown in the routing table's mTp and mLat columns.
//
// Lat is the median time to first token, matching OpenRouter's latency
// definition (their "latency" is time to first token). The stamp comes from the
// first non-comment upstream frame, so the guardrail response gate's hold — up
// to 1.5s after the answer starts, or a thinking model's whole reasoning phase —
// is not charged to the provider, and the same origin leaves mTp's generation
// window intact.
//
// This is the lived-experience view: every successful client request counts.
// Benchmark pings do not, because their fixed tiny size and near-zero generation
// window describe the probe rather than the provider. Ranking deliberately does
// not use this view — see
// mergeMeasuredProviderResults, which compares providers only on the identical
// benchmark ping, because client traffic reaches whichever provider is pinned
// and so cannot be compared against another provider's ping.
func providerMeasuredMetrics(records []requestRecord, model, provider string, now time.Time) (tps, latency float64) {
	cutoff := now.Add(-measuredMetricsTTL)
	throughputs := make([]float64, 0)
	latencies := make([]float64, 0)
	for _, r := range records {
		// Benchmark pings are orr's own tiny probes, not client traffic. Their
		// generation window can be almost zero, which made a single round report
		// hundreds of thousands of tokens per second in mTp.
		if r.routingModel() != model || r.Provider != provider || r.Time.Before(cutoff) || r.apiError() || r.Benchmark {
			continue
		}
		if value := r.tokensPerSecond(); value > 0 {
			throughputs = append(throughputs, value)
		}
		if value := float64(r.TTFT.Milliseconds()); r.TTFT > 0 {
			latencies = append(latencies, value)
		}
	}
	sort.Float64s(throughputs)
	sort.Float64s(latencies)
	if len(throughputs) > 0 {
		tps = percentileFloat(throughputs, 0.5)
	}
	if len(latencies) > 0 {
		latency = percentileFloat(latencies, 0.5)
	}
	return tps, latency
}
