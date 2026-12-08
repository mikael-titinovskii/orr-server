package app

import (
	"encoding/json"
	"log"
	"strings"
	"time"
)

// prepareDailyModel starts the catalog refresh and benchmark a request for model
// asks for. Work is asynchronous with respect to user requests. The returned
// channel is used by tests and closes when every provider has finished or the
// gate has elapsed, whichever happens first; unfinished benchmark requests are
// then canceled.
//
// A manually pinned model has no daily run at all. The order underneath a manual
// pin decides nothing — orr is not choosing — so measuring the field would only
// spend provider requests on a pin that cannot move. The catalog refresh this
// run would carry is not lost by that: unpinning the model re-enters this path on
// the next request and refreshes then.
func (p *proxy) prepareDailyModel(model string) <-chan struct{} {
	// An alias id resolves to a model but exposes no endpoint list of its own, so a
	// run for it could never refresh or measure anything. Skipping it here keeps it
	// from cycling a no-op run for as long as a client uses the alias.
	if p.routing.manualPin(model) || isAliasModel(model) {
		return nil
	}
	p.dailyMu.Lock()
	if p.dailyClosed {
		p.dailyMu.Unlock()
		return nil
	}
	if ready, ok := p.dailyReady[model]; ok {
		p.dailyMu.Unlock()
		return ready
	}
	// The catalog keeps its own once-per-day schedule, independent of the benchmark
	// freshness window; a request only waits on it when a run is due anyway.
	refreshDone := p.routing.maybeRefreshModelOrder(model, p.client, p.cfg.Upstream, p.cfg.openRouterKey(), p.cfg.UpdateMaxProviders, p.cfg.UpdateCacheOnly)
	key := strings.TrimSpace(p.cfg.OpenRouterAPIKey) != ""
	now := p.now()
	measured := p.stats.benchmarkedWithin(model, now, benchmarkFreshness)
	// A run that could not get a usable catalog is retried on its own short floor.
	// Without it the next request would relaunch it, and with the freshness window
	// instead of the floor a model would stay unmeasured for five minutes over a
	// one-minute outage.
	retrying := p.stats.benchmarkAbortedWithin(model, now, benchmarkRetryAfterAbort)
	// Measurement follows the models clients actually use: a model measured inside
	// the freshness window needs no new run. With a key, that window is the whole
	// trigger. Without one there is nothing to ping, and only a refreshed catalog
	// can move the provisional automatic pin, so a stale catalog is the trigger.
	due := !measured && !retrying && (key || refreshDone != nil)
	if !due {
		p.dailyMu.Unlock()
		return nil
	}
	if refreshDone == nil {
		// The catalog and its endpoint metadata were already refreshed today,
		// but that does not prove a benchmark ran. Refresh it again to hydrate
		// this process's endpoint cache before pricing the measurements, while
		// keeping the benchmark schedule independent from the catalog date.
		refreshDone = p.routing.launchModelOrderRefresh(model, p.client, p.cfg.Upstream, p.cfg.openRouterKey(), p.cfg.UpdateMaxProviders, p.cfg.UpdateCacheOnly, false)
	}
	if refreshDone == nil {
		p.dailyMu.Unlock()
		return nil
	}
	ready := make(chan struct{})
	p.dailyReady[model] = ready
	p.dailyWG.Add(1)
	p.dailyMu.Unlock()

	go p.runDailyBenchmark(model, refreshDone, ready)
	return ready
}

// startProviderRecovery runs the same bounded catalog refresh and benchmark
// used for automatic discovery, bypassing the once-per-day schedule. dailyReady
// coalesces it with any other automatic run for this model, while the recovery
// cooldown prevents repeated provider failures from starting billable benchmark
// storms. That cooldown lives in the database, so a restart does not hand the
// same failure a fresh allowance.
//
// Recovery is deliberately not held back by the abort floor: a provider failure
// is an active fault, and waiting a minute to look at it is the wrong trade. A
// recovery run that measures nothing still arms the floor, so a storm of 429s
// that leaves nothing to ping also keeps the daily and degradation paths quiet.
func (p *proxy) startProviderRecovery(model string) <-chan struct{} {
	p.dailyMu.Lock()
	if p.dailyClosed {
		p.dailyMu.Unlock()
		return nil
	}
	if ready, ok := p.dailyReady[model]; ok {
		p.recoveryWanted[model] = true
		p.dailyMu.Unlock()
		return ready
	}
	now := p.now()
	if last := p.stats.recoveryLastRun(model); !last.IsZero() && !last.After(now) && now.Sub(last) < providerRecoveryCooldown {
		p.dailyMu.Unlock()
		return nil
	}
	refreshDone := p.routing.launchModelOrderRefresh(model, p.client, p.cfg.Upstream, p.cfg.openRouterKey(), p.cfg.UpdateMaxProviders, p.cfg.UpdateCacheOnly, false)
	if refreshDone == nil {
		p.dailyMu.Unlock()
		return nil
	}
	ready := make(chan struct{})
	p.dailyReady[model] = ready
	p.dailyWG.Add(1)
	p.dailyMu.Unlock()

	go p.runAutomaticBenchmark(model, refreshDone, ready, true, p.dailyGate)
	return ready
}

// runDailyBenchmark is prepareDailyModel's scheduled run.
func (p *proxy) runDailyBenchmark(model string, refreshDone <-chan struct{}, ready chan struct{}) {
	p.runAutomaticBenchmark(model, refreshDone, ready, false, p.dailyGate)
}

// runAutomaticBenchmark performs one bounded catalog refresh and provider
// benchmark. recovery says the run was started by a provider failure, so it
// consumes the recovery cooldown and also honors a recovery that arrived while it
// was running. A degradation conviction is carried in degradationWanted instead.
//
// The run settles the schedule on the state of its catalog rather than on what it
// managed to measure: with today's catalog in hand, the run has already paid for
// its refresh, so the five-minute freshness window applies whatever the pings
// returned. A run that could not get a usable catalog never reached the pings, is
// cheap to attempt again, and takes the short retry floor instead — that is what
// keeps a one-minute outage from hiding a model for five minutes, while still
// bounding the retries. A conviction is answered by the run that cleared the
// convicted provider's pooled rounds, and only that run consumes the cooldown.
func (p *proxy) runAutomaticBenchmark(model string, refreshDone <-chan struct{}, ready chan struct{}, recovery bool, gate time.Duration) {
	// catalogFresh records that the run started with today's catalog, which is what
	// decides whether its cost was spent or it failed cheaply.
	catalogFresh := false
	// convicted is the provider this run was asked to re-measure. It is popped once,
	// before the pings, because clearing the pool after the measurement would defeat
	// the ranking the clear exists to fix.
	var convicted string
	defer func() {
		now := p.now()
		if catalogFresh {
			p.stats.markBenchmarkRun(model, now)
		} else {
			p.stats.markBenchmarkAbort(model, now)
		}
		p.dailyMu.Lock()
		delete(p.dailyReady, model)
		wanted := p.recoveryWanted[model]
		delete(p.recoveryWanted, model)
		// A conviction that arrived after this run cleared its pool cannot be answered
		// by it: the run measured while the stale rounds were still in place. Dropping
		// it is safe — the watch re-convicts from unchanged vitals on its next scan,
		// and that run clears the pool before its own pings.
		delete(p.degradationWanted, model)
		if recovery || wanted {
			p.stats.markRecoveryRun(model, now)
		}
		p.dailyMu.Unlock()
		if convicted != "" {
			// The pooled rounds of the convicted provider are gone and this run has
			// re-measured the field, so the state the cooldown is about was addressed —
			// whether or not the provider itself answered.
			p.degradationMu.Lock()
			p.degradationLast[model] = now
			p.degradationMu.Unlock()
		}
		p.dailyWG.Done()
	}()
	if gate <= 0 {
		gate = dailyBenchmarkGate
	}
	// The refresh gets the gate first and the pings get a fresh one afterwards:
	// catalog latency is not provider latency, and spending the whole budget on a
	// refresh is how a model ends up with a refreshed order and no measurement at
	// all. The gate is still released when the refresh budget expires, so
	// coalesced callers are not held behind a slow catalog.
	refreshTimer := time.NewTimer(time.Until(time.Now().Add(gate)))
	defer refreshTimer.Stop()
	released := false
	release := func() {
		if !released {
			close(ready)
			released = true
		}
	}
	select {
	case <-refreshDone:
	case <-refreshTimer.C:
		release()
		<-refreshDone
	}
	deadline := time.Now().Add(gate)
	cfg, revision, ok := p.routing.modelConfigAtRevision(model)
	catalogFresh = ok && cfg.UpdatedAt.Format(time.DateOnly) == p.now().Format(time.DateOnly)
	if !catalogFresh {
		release()
		return
	}
	providers := append([]string(nil), cfg.Order...)
	if len(providers) == 0 {
		release()
		return
	}
	// The request that launched this work pinned the order that existed before
	// the refresh. Without an API key there is no benchmark to replace it, so
	// move the automatic pin to the refreshed catalog head now. autoPin keeps a
	// manual override authoritative.
	if p.cfg.openRouterKey() == "" {
		if p.routing.autoPin(model, providers[0]) {
			p.stats.setAutoPin(model, providers[0])
		}
		release()
		return
	}

	// A conviction this run was asked to answer is popped and acted on here, before
	// any ping: the provider's pooled rounds are stale evidence by definition, and
	// dropping them before the measurement is what keeps the run that answers the
	// conviction from merging them back in.
	p.dailyMu.Lock()
	convicted = p.degradationWanted[model]
	delete(p.degradationWanted, model)
	p.dailyMu.Unlock()
	if convicted != "" {
		p.stats.clearBenchmarkSamples(model, convicted)
	}

	completed, reachedThreshold := p.benchmarkProviders(model, providers, deadline, true, len(providers))
	if !reachedThreshold {
		// The request deadline is strict: release it before the providers-file
		// write. The measured partial order can finish persisting afterward.
		release()
	}
	p.applyProviderTestResults(model, completed, revision)
	release()
}

func (p *proxy) applyProviderTestResults(model string, results []providerTestResult, revision uint64) (string, error) {
	snap := p.stats.snapshot()
	providers := p.routing.providers(model, snap.Observed[model])
	now := p.now()
	results = mergeMeasuredProviderResults(results, p.stats.benchmarkPool(model), providers, now)
	profile := newRequestProfile(snap.MetricsRecords, model, now)
	apiErrs := providerAPIErrorRates(snap.Records, model, now)
	best, autoUpdated, err := p.routing.applyProviderTestResultsOnOrder(model, providers, results, profile, revision, apiErrs)
	if err != nil {
		log.Printf("apply provider benchmarks for %s: %v", model, err)
		return "", err
	}
	if best != "" {
		// A manual pin may currently override this winner. Persist it anyway so
		// removing the manual override restores the latest measured route.
		p.stats.setAutoPin(model, best)
	} else if autoUpdated {
		p.stats.clearAutoPin(model)
		fallback := p.routing.active(model, snap.Observed[model])
		if p.routing.ensureAutoPin(model, fallback) {
			p.stats.setAutoPin(model, fallback)
		}
	}
	if best != "" || autoUpdated {
		syncPersistedAutomaticPinForKey(p.routing, p.stats, "", model)
	}
	return best, nil
}

// benchmarkPayload is the minimal streaming chat completion a provider test
// sends: a one-word ping that asks for usage and bounds the reply. A non-empty
// provider pins the request to it with fallbacks off, so a refusal or a 429
// names that provider unambiguously; an empty provider leaves the block out so
// OpenRouter's default routing picks the endpoint (the dashboard's `O` probe).
func benchmarkPayload(model, provider string) ([]byte, error) {
	payload := map[string]any{
		"model":      model,
		"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
		"max_tokens": providerTestMaxTokens,
		"stream":     true,
		"usage":      map[string]any{"include": true},
	}
	if provider != "" {
		payload["provider"] = map[string]any{"only": []string{provider}, "allow_fallbacks": false}
	}
	return json.Marshal(payload)
}
