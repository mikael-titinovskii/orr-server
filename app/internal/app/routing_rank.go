// Ranking: the reference request profile and the deal ranking that
// orders benchmarked providers.
package app

import (
	"errors"
	"math"
	"sort"
	"time"
)

// Provider selection compares what one request actually costs the client and
// how long it actually takes, instead of ranking raw prices and raw speeds
// against each other. Both numbers come from the same reference request, so
// every provider is measured on identical work.
//
// benchmarkTimeSacrifice bounds how much wall-clock a cheaper provider may
// give up: a provider stays viable while one request takes no more than 1.5x
// the field median. The median is the anchor rather than the fastest provider
// because a single exaggerated provider — very fast and very expensive — would
// otherwise drag the ceiling down onto the balanced middle of the field and
// disqualify it. Scaling with the field is also what makes the ceiling detect
// an outlier: a provider that waits eight seconds is excluded outright where
// the field answers in one, and tolerated where the field itself takes seven.
//
// benchmarkChurnMargin is how much better a challenger's deal has to be before
// it takes the automatic pin from the provider that already holds it, so a
// provider hovering at a threshold does not hand the pin back and forth.
const benchmarkTimeSacrifice = 1.5
const benchmarkChurnMargin = 0.05

// benchmarkMinLatencySamples is how many first-token measurements a provider
// needs before its responsiveness is trusted, so one transient spike cannot
// demote it. benchmarkMinProfileRequests is the same idea for the reference
// request: a single request is too thin a description of the client's traffic.
const benchmarkMinLatencySamples = 2
const benchmarkMinProfileRequests = 2

// benchmarkTimeWeight is the exponent on seconds per request in the deal
// score. At 1.0 the score is the plain cost-delay product, which accepts a
// price cut only when it is proportionally larger than the speed it costs, and
// refuses a premium that buys proportionally less speed than it costs. Raise it
// to buy speed more aggressively; lower it to favor price, and at 0.0 seconds
// drop out of the score entirely, leaving price alone.
//
// The constants below are the whole scale the dashboard offers: price, balanced,
// performance. The exponent stays a float because the score is arithmetic, but
// the control has nothing between those stops — a decimal weight is not a choice
// anyone makes, and three named trades are what the score can be explained by.
const defaultBenchmarkTimeWeight = 1.0
const benchmarkTimeWeightMin = 0.0
const benchmarkTimeWeightMax = 2.0
const benchmarkTimeWeightStep = 1.0

// benchmarkReferenceProfile prices and times providers before a model has real
// traffic to measure. It is deliberately shaped like a coding agent's day: a
// large prompt, almost all of it served from the cache, and a short answer. That
// shape is what decides a cold-start pin, so it has to match where the money
// actually goes — the cache-read price, not the answer price. With a long answer
// and a smaller cached prompt the answer dominates, and a provider charging
// fifteen times more for cache reads can win the pin on a cheap output price.
// Observed traffic replaces it as soon as a model has any.
var benchmarkReferenceProfile = requestProfile{
	promptTokens:     2_000,
	cachedTokens:     30_000,
	completionTokens: 200,
}

// requestProfile is one representative request for a model: the token counts
// that every provider is priced and timed against. Using a single profile for
// the whole comparison is what makes provider costs and durations comparable.
type requestProfile struct {
	promptTokens     float64
	cachedTokens     float64
	cacheWriteTokens float64
	completionTokens float64
	observed         bool
}

// newRequestProfile summarizes a model's recent client traffic. Benchmark
// rounds are excluded: they are a fixed 16-token ping and would describe the
// benchmark rather than the client. Without enough real requests the reference
// profile is used, so selection behaves identically on a cold start.
func newRequestProfile(records []requestRecord, model string, now time.Time) requestProfile {
	cutoff := now.Add(-measuredMetricsTTL)
	prompts := make([]float64, 0, len(records))
	cached := make([]float64, 0, len(records))
	cacheWrites := make([]float64, 0, len(records))
	completions := make([]float64, 0, len(records))
	for _, record := range records {
		if record.routingModel() != model || record.Benchmark || record.Time.Before(cutoff) || record.apiError() {
			continue
		}
		if record.PromptTokens <= 0 && record.CompletionTokens <= 0 {
			continue
		}
		uncached := max(record.PromptTokens-record.CachedTokens, 0)
		prompts = append(prompts, float64(uncached))
		cached = append(cached, float64(max(record.CachedTokens, 0)))
		cacheWrites = append(cacheWrites, float64(max(record.CacheWriteTokens, 0)))
		completions = append(completions, float64(max(record.CompletionTokens, 0)))
	}
	if len(prompts) < benchmarkMinProfileRequests {
		return benchmarkReferenceProfile
	}
	profile := requestProfile{
		promptTokens:     medianFloat(prompts),
		cachedTokens:     medianFloat(cached),
		cacheWriteTokens: medianFloat(cacheWrites),
		completionTokens: medianFloat(completions),
		observed:         true,
	}
	if profile.completionTokens <= 0 {
		// Without an answer to generate, throughput cannot be priced into the
		// duration. Keep the reference answer length rather than timing every
		// provider at zero.
		profile.completionTokens = benchmarkReferenceProfile.completionTokens
	}
	return profile
}

// cost is what this provider charges for the profile's request, in dollars.
// A provider with no cache-read price is billed for the cached tokens at its
// full input price, which is what the client would really pay there. ok is
// false when a price the request actually needs is missing, so an incomplete
// catalog entry is never mistaken for a cheap one.
func (p requestProfile) cost(pricing endpointPricing) (float64, bool) {
	prompt, cached, cacheWrite := p.promptTokens, p.cachedTokens, p.cacheWriteTokens
	if pricing.InputCacheRead.float() <= 0 {
		prompt += cached + cacheWrite
		cached, cacheWrite = 0, 0
	}
	total := max(pricing.Request.float(), 0)
	for _, component := range []struct {
		tokens float64
		price  float64
	}{
		{prompt, pricing.Prompt.float()},
		{cached, pricing.InputCacheRead.float()},
		{cacheWrite, pricing.cacheWrite().float()},
		{p.completionTokens, pricing.Completion.float()},
	} {
		if component.tokens <= 0 {
			continue
		}
		if component.price <= 0 || math.IsNaN(component.price) || math.IsInf(component.price, 0) {
			return 0, false
		}
		total += component.tokens * component.price
	}
	return total, total > 0
}

// seconds is how long the profile's request takes on this provider: the wait
// for the first token plus the time to generate the answer. Combining the two
// measurements into wall-clock is what lets throughput and responsiveness be
// traded off against each other instead of guarded separately.
func (p requestProfile) seconds(result providerTestResult) (float64, bool) {
	if result.tps <= 0 || math.IsNaN(result.tps) || math.IsInf(result.tps, 0) {
		return 0, false
	}
	seconds := p.completionTokens / result.tps
	if result.hasResponsiveness() {
		return seconds + result.ttft.Seconds(), true
	}
	// Timed without a trustworthy first-token measurement. The duration is
	// still usable for ranking, but a provider with a known first token is
	// preferred over this one at an equal score.
	return seconds, false
}

// providerTestResult is the measured outcome used to rank one provider after
// an explicit or automatic all-provider benchmark. tps and ttft are the two
// measurements selection needs: generation speed, and how long the provider
// takes to start answering. latency is the total request duration, kept for
// display because it also contains the generation time and so grows with the
// response length, which makes it useless for comparing providers.
type providerTestResult struct {
	provider string
	tps      float64
	ttft     time.Duration
	latency  time.Duration
	samples  int
	err      error
}

func newProviderTestResult(provider string, sample providerTestSample, err error) providerTestResult {
	return providerTestResult{
		provider: provider,
		tps:      sample.tps,
		ttft:     sample.ttft,
		latency:  sample.latency,
		samples:  sample.samples,
		err:      err,
	}
}

// hasResponsiveness reports whether ttft is trustworthy enough to time this
// provider with. A measurement summarizing fewer than
// benchmarkMinLatencySamples requests is treated as unknown, so one slow
// request cannot demote a provider.
func (r providerTestResult) hasResponsiveness() bool {
	return r.ttft > 0 && (r.samples <= 0 || r.samples >= benchmarkMinLatencySamples)
}

// answered reports whether this test failed because the provider replied with
// an error, rather than because orr cancelled it. Only the former is evidence
// about the provider, so only the former may override pooled measurements.
func (r providerTestResult) answered() bool {
	return r.err != nil && errors.Is(r.err, errProviderAnswered)
}

// mergeMeasuredProviderResults ranks providers on the pooled benchmark
// measurements rather than on the single run that just finished.
//
// The pool is benchmark rounds only, across runs. That is what makes the
// comparison valid as well as stable: client traffic reaches only the pinned
// provider and carries much longer generations than a ping, so measuring the
// incumbent on real traffic and its challengers on pings would report the
// difference in the work as a difference in the providers. Measured against
// this model's real providers, ranking on one run's median put the client on a
// provider costing 46% more per request than the best available; ranking on the
// pool brings that to a fraction of a percent.
//
// A fresh successful benchmark is used for any provider the pool has nothing
// for, and a test orr cancelled — a deadline, a shutdown — never discards
// pooled measurements, because it measured nothing.
//
// A test the provider itself answered with an error is the exception, and it
// has to be: the pool holds successes only and keeps them for a week, so a
// provider that has since started refusing every request would otherwise go on
// presenting last week's throughput as its current state. That is how a
// provider blocked by a guardrail could still read as a live service with
// data — the failure was replaced by the memory of it working.
func mergeMeasuredProviderResults(results []providerTestResult, pool map[string][]benchmarkSample, providers []string, now time.Time) []providerTestResult {
	byProvider := make(map[string]providerTestResult, len(results))
	for _, result := range results {
		if result.provider != "" {
			byProvider[result.provider] = result
		}
	}

	merged := make([]providerTestResult, 0, max(len(results), len(providers)))
	seen := make(map[string]bool, len(providers))
	for _, provider := range providers {
		if provider == "" || seen[provider] {
			continue
		}
		seen[provider] = true
		result, tested := byProvider[provider]
		if tested && result.answered() {
			merged = append(merged, result)
			continue
		}
		if pooled, ok := pooledProviderResult(provider, pool[provider], now); ok {
			merged = append(merged, pooled)
			continue
		}
		if tested {
			merged = append(merged, result)
		}
	}
	for _, result := range results {
		if !seen[result.provider] {
			merged = append(merged, result)
		}
	}
	return merged
}

// pooledProviderResult summarizes one provider's pooled benchmark rounds into
// a ranking input. Both figures are medians, so a single slow round among them
// changes nothing.
func pooledProviderResult(provider string, samples []benchmarkSample, now time.Time) (providerTestResult, bool) {
	cutoff := now.Add(-benchmarkSampleTTL)
	throughputs := make([]float64, 0, len(samples))
	ttfts := make([]float64, 0, len(samples))
	for _, sample := range samples {
		if sample.Time.Before(cutoff) || sample.TPS <= 0 {
			continue
		}
		throughputs = append(throughputs, sample.TPS)
		if sample.TTFTms > 0 {
			ttfts = append(ttfts, sample.TTFTms)
		}
	}
	if len(throughputs) == 0 {
		return providerTestResult{}, false
	}
	result := providerTestResult{
		provider: provider,
		tps:      medianFloat(throughputs),
		ttft:     time.Duration(medianFloat(ttfts) * float64(time.Millisecond)),
		samples:  len(ttfts),
	}
	return result, true
}

// providerDeal is one provider priced and timed against the reference request.
// score is the cost-delay product multiplied by a bounded quality adjustment.
// Lower is a better deal. Published GPQA, tool-call schema fuzz, tool and JSON
// metrics can justify a modest premium without allowing quality to bypass
// health or latency tiers.
type providerDeal struct {
	result   providerTestResult
	cost     float64
	seconds  float64
	score    float64
	priced   bool
	timed    bool
	viable   bool
	position int
}

// rankProviderDeals orders benchmarked providers by the deal each offers.
//
// Every provider is priced and timed against the same reference request, so
// the comparison is between two real quantities — dollars and seconds — rather
// than between a throughput number and three price columns that have no common
// unit. Throughput and time to first token are combined into the request's
// duration, which is the only form in which the client experiences either.
//
// A viability ceiling bounds how much time a cheaper provider may cost:
// benchmarkTimeSacrifice times the field's median duration. Anchoring it to
// the median rather than to the fastest provider stops one exaggerated
// provider from setting the terms in either direction — a very fast, very
// expensive provider cannot pull the ceiling down onto the balanced middle of
// the field, and a provider far slower than everyone else cannot stay viable
// by being cheap. Because the ceiling is above the median by construction, at
// least one provider is always viable and the selection can never be left with
// nothing to choose.
//
// Providers with an incomplete price, an untrustworthy first-token
// measurement, or a duration past the ceiling rank behind the ones without
// those problems rather than being dropped: they are still working providers
// and remain available as fallbacks.
func rankProviderDeals(results []providerTestResult, profile requestProfile, metaByTag map[string]endpointMeta, position map[string]int, incumbent string, qualities map[string]providerQuality, timeWeight float64) []providerDeal {
	deals := make([]providerDeal, 0, len(results))
	durations := make([]float64, 0, len(results))
	for _, result := range results {
		deal := providerDeal{result: result, position: position[result.provider]}
		deal.cost, deal.priced = profile.cost(metaByTag[result.provider].Pricing)
		deal.seconds, deal.timed = profile.seconds(result)
		if deal.seconds > 0 {
			deal.score = deal.cost * math.Pow(deal.seconds, timeWeight) * providerQualityMultiplier(qualities[result.provider])
			durations = append(durations, deal.seconds)
		}
		deals = append(deals, deal)
	}

	ceiling := math.Inf(1)
	if len(durations) > 0 {
		sort.Float64s(durations)
		ceiling = percentileFloat(durations, 0.5) * benchmarkTimeSacrifice
	}
	for i := range deals {
		deals[i].viable = deals[i].seconds > 0 && deals[i].seconds <= ceiling
	}

	sort.SliceStable(deals, func(i, j int) bool {
		return deals[i].better(deals[j])
	})
	return applyChurnMargin(deals, incumbent)
}

// rankSelectableProviders is the selection step shared by the benchmark path
// and the dashboard's live weight slider. It drops measurements that cannot
// describe a selectable provider, ranks the survivors by the deal each offers
// under timeWeight, and separates out the providers that failed recently.
//
// Providers with recent API errors cannot become the next automatic selection,
// however well they benchmarked: the deal ranking never sees their failures, so
// they are taken out of the ranking here and returned as failing, to be
// re-appended at the tail where they remain as fallbacks. demoteFailing after
// this catches anything the disqualification missed.
func rankSelectableProviders(results []providerTestResult, profile requestProfile, metaByTag map[string]endpointMeta, position map[string]int, incumbent string, qualities map[string]providerQuality, apiErrors map[string]float64, blocked map[string]blockedProvider, timeWeight float64) (ranked []providerDeal, failing []string) {
	successful := make([]providerTestResult, 0, len(results))
	seen := make(map[string]bool, len(results))
	for _, result := range results {
		if result.provider == "" || result.err != nil || result.tps <= 0 || math.IsNaN(result.tps) || math.IsInf(result.tps, 0) || seen[result.provider] {
			continue
		}
		// A blocked provider can still carry pooled measurements from before
		// it was refused, and those measurements are real — it was genuinely
		// that fast, last week. Ranking on them would hand the pin to a
		// provider no request can reach, so the refusal disqualifies it here
		// regardless of how good its numbers look.
		if _, isBlocked := blocked[result.provider]; isBlocked {
			continue
		}
		seen[result.provider] = true
		successful = append(successful, result)
	}
	deals := rankProviderDeals(successful, profile, metaByTag, position, incumbent, qualities, timeWeight)
	ranked = make([]providerDeal, 0, len(deals))
	for _, deal := range deals {
		if apiErrors[deal.result.provider] > 0 {
			failing = append(failing, deal.result.provider)
			continue
		}
		ranked = append(ranked, deal)
	}
	return ranked, failing
}

// rankingContextLocked gathers the inputs both selection paths assemble before
// ranking: the endpoint metadata by tag, the current order as positions, the
// incumbent automatic pin, the cached quality (nil once stale), the model
// config, and the clock. The caller holds r.mu.
func (r *routingState) rankingContextLocked(model string) (metaByTag map[string]endpointMeta, position map[string]int, incumbent string, qualities map[string]providerQuality, cfg providerConfig, now time.Time) {
	metaByTag = make(map[string]endpointMeta, len(r.endpointCache[model]))
	for _, ep := range r.endpointCache[model] {
		metaByTag[ep.Tag] = ep
	}
	cfg = r.models[model]
	now = r.now()
	qualities = r.qualityCache[model].values
	if now.Sub(r.qualityCache[model].fetchedAt) >= providerQualityTTL {
		qualities = nil
	}
	// The provider already holding the automatic pin gets the churn margin, so
	// an equally good challenger does not take it — the same threshold the
	// benchmark path applies.
	if pin, ok := r.pins[model]; ok && !pin.manual && now.Sub(pin.pinnedAt) <= r.pinTTL {
		incumbent = pin.provider
	}
	position = make(map[string]int, len(cfg.Order))
	for i, provider := range cfg.Order {
		position[provider] = i
	}
	return metaByTag, position, incumbent, qualities, cfg, now
}

// rerankAutomaticPin re-selects the automatic pin from measurements already
// held, under the current speed/price weight. It is what the dashboard's
// slider drives, so it deliberately does less than a benchmark: no provider
// order is written to the database and no model revision is advanced. A
// slider is dialed keystroke by keystroke, and no intermediate position may
// rewrite the stored order or cancel a benchmark already in flight. The persisted order
// catches up on the next benchmark run, while the pin — the provider requests
// actually follow — moves immediately.
//
// Apart from that, the decision is the benchmark's decision: the churn margin
// applies, so a slider move does not hand the pin to a provider a benchmark run
// would have refused at the same weight. A manual pin is left alone, as on every
// other automatic path, and an empty measurement set preserves the existing pin
// rather than clearing it, matching a fully cancelled benchmark run.
func (r *routingState) rerankAutomaticPin(model string, results []providerTestResult, profile requestProfile, apiErrors map[string]float64) (string, bool) {
	if !validModelID(model) || len(results) == 0 {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg, ok := r.models[model]; !ok || cfg.ManualPin != "" {
		return "", false
	}
	metaByTag, position, incumbent, qualities, cfg, now := r.rankingContextLocked(model)
	ranked, _ := rankSelectableProviders(results, profile, metaByTag, position, incumbent, qualities, apiErrors, blockedSet(cfg, now), r.timeWeight)
	best := ""
	for _, deal := range ranked {
		if isBlockedLocked(cfg, deal.result.provider, now) {
			continue
		}
		best = deal.result.provider
		break
	}
	if best == "" {
		return "", false
	}
	if pin, pinned := r.pins[model]; pinned && !pin.manual && pin.provider == best {
		// Already holding the winner: leave the pin's age alone so repeated
		// slider stops do not keep re-arming its TTL.
		return best, false
	}
	delete(r.pendingPins, model)
	r.pins[model] = pinnedProvider{provider: best, pinnedAt: now}
	return best, true
}

// better reports whether this deal outranks other. The tiers ahead of the
// score keep an unmeasured or unpriced provider from winning on a number that
// is only optimistic because something is missing from it.
func (d providerDeal) better(other providerDeal) bool {
	if d.viable != other.viable {
		return d.viable
	}
	if !d.viable {
		// Both are past the time ceiling and cannot be selected on a deal.
		// Order them by how close they came, so the fallback chain stays
		// sorted by what the client would actually wait.
		if d.seconds != other.seconds {
			return lessWithUnknownLast(d.seconds, other.seconds)
		}
		return d.position < other.position
	}
	if d.priced != other.priced {
		return d.priced
	}
	if d.timed != other.timed {
		return d.timed
	}
	if d.priced && d.score != other.score {
		return d.score < other.score
	}
	if d.seconds != other.seconds {
		return lessWithUnknownLast(d.seconds, other.seconds)
	}
	if d.cost != other.cost {
		return lessWithUnknownLast(d.cost, other.cost)
	}
	return d.position < other.position
}

// applyChurnMargin keeps the automatic pin with the provider that already
// holds it unless a challenger's deal is meaningfully better. Without the
// margin two providers whose scores differ by a fraction of a percent would
// trade the pin on every benchmark. The incumbent keeps its lead only while it
// is still viable and still measured; once it fails the time ceiling or loses
// its price, the challenger takes over immediately.
func applyChurnMargin(deals []providerDeal, incumbent string) []providerDeal {
	if incumbent == "" || len(deals) < 2 || deals[0].result.provider == incumbent {
		return deals
	}
	held := -1
	for i, deal := range deals {
		if deal.result.provider == incumbent {
			held = i
			break
		}
	}
	if held < 0 {
		return deals
	}
	current, challenger := deals[held], deals[0]
	if !current.viable || !current.priced || !current.timed {
		return deals
	}
	if challenger.priced && challenger.timed && challenger.score <= current.score*(1-benchmarkChurnMargin) {
		return deals
	}
	reordered := append([]providerDeal{current}, deals[:held]...)
	return append(reordered, deals[held+1:]...)
}

// lessWithUnknownLast compares measurements ascending while sorting missing
// values (zero or negative) after every known one, so an absent measurement is
// never mistaken for the best one.
func lessWithUnknownLast(left, right float64) bool {
	leftMissing := left <= 0
	rightMissing := right <= 0
	if leftMissing != rightMissing {
		return !leftMissing
	}
	return left < right
}
