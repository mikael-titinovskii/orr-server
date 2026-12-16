package app

import (
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

type pinnedProvider struct {
	provider string
	pinnedAt time.Time
	manual   bool
}

type endpointMeta struct {
	Tag                     string
	ProviderName            string
	Pricing                 endpointPricing
	SupportsImplicitCaching bool
	Throughput              float64
	Latency                 float64
	Quantization            string
	Compatible              bool
}

// routingPrefs is one key's routing state: its sticky pins and the controls it
// owns. The provider catalog, the endpoint cache, and the measured quality are
// properties of the model and the upstream account, so they stay shared; what a
// key pinned, how it weighs speed against price, and whether its watchdog runs
// are its own.
//
// The default scope — the instance's own key — is a
// routingPrefs entry like any other, keyed by "". Its blocked list and manual
// pin still live on the persisted model row (models[model].Blocked and
// .ManualPin), so its blocked and manualPins fields here are unused; those two
// are the only state that cannot fold into the shared shape, because a user
// key's version is deliberately memory-only while the default scope's is
// persisted with the model configuration.
type routingPrefs struct {
	pins        map[string]pinnedProvider
	pendingPins map[string]persistedPin
	// manualPins is one key's manual provider per model, mirroring the
	// keySettings table. It is separate from pins because a manual pin is a
	// preference that outlives the pin's timestamp.
	manualPins map[string]string
	// blocked is one key's in-memory refusals.
	blocked map[string]map[string]blockedProvider
	// temporarilyUnavailable is one key's transient provider exclusions. A 429
	// seen on one key's traffic says nothing about another key's route, so it
	// must not move that key's selection. The default scope's own exclusions
	// live here too.
	temporarilyUnavailable map[string]map[string]unavailableMark
	timeWeight             float64
	degradation            bool
}

func newRoutingPrefs() *routingPrefs {
	return &routingPrefs{
		pins:                   make(map[string]pinnedProvider),
		pendingPins:            make(map[string]persistedPin),
		manualPins:             make(map[string]string),
		blocked:                make(map[string]map[string]blockedProvider),
		temporarilyUnavailable: make(map[string]map[string]unavailableMark),
		timeWeight:             defaultBenchmarkTimeWeight,
		degradation:            true,
	}
}

type routingState struct {
	// routingPrefs is the default scope — the instance's own key. It is the same
	// object as prefs[""], embedded so the single-tenant field names the v1 tests
	// read (pins, pendingPins, temporarilyUnavailable, timeWeight, degradation)
	// keep resolving, while
	// every key, the default included, now reads one shared shape.
	*routingPrefs
	// Serializes manual-pin changes with restoration after an override is removed.
	pinActionsMu       sync.Mutex
	mu                 sync.RWMutex
	persistMu          sync.Mutex
	refreshWG          sync.WaitGroup
	currentModel       string
	pinTTL             time.Duration
	models             map[string]providerConfig
	persistModels      func(map[string]providerConfig) error
	endpointCache      map[string][]endpointMeta
	endpointFetchedAt  map[string]time.Time
	endpointRetryAt    map[string]time.Time
	catalogEntries     []modelCatalogEntry
	catalogFetchedAt   time.Time
	catalogRetryAt     time.Time
	catalogFetching    bool
	providerLocations  providerLocations
	locationsFetchedAt time.Time
	locationsRetryAt   time.Time
	locationsFetching  bool
	qualityCache       map[string]providerQualityCache
	qualityLoading     map[string]chan struct{}
	qualityGenerations map[string]uint64
	nameMap            map[string]map[string]string // ProviderName -> Tag per model
	modelRevisions     map[string]uint64
	modelOrderUpdating map[string]bool
	modelOrderDone     map[string]chan struct{}
	modelOrderFailedAt map[string]time.Time
	// prefs holds every key's pins and controls, the default scope included at
	// the empty key. prefs[""] is the embedded routingPrefs above, so a
	// single-arg accessor and its ...For variant write the same state.
	prefs    map[string]*routingPrefs
	revision uint64
	// virtualBase resolves a key's virtual alias to its base model, for the
	// routing data (endpoints, quality, benchmarks) that belongs to the base.
	// Pins, refusals and controls stay keyed by the alias itself.
	virtualBase func(keyID, model string) (string, bool)
	now         func() time.Time
}

func newRoutingState(models map[string]providerConfig, pinTTL time.Duration) *routingState {
	if pinTTL <= 0 {
		pinTTL = time.Hour
	}
	copied := cloneProviderConfigs(models)
	defaultScope := newRoutingPrefs()
	routing := &routingState{
		routingPrefs:       defaultScope,
		models:             copied,
		pinTTL:             pinTTL,
		endpointCache:      make(map[string][]endpointMeta),
		endpointFetchedAt:  make(map[string]time.Time),
		endpointRetryAt:    make(map[string]time.Time),
		providerLocations:  make(providerLocations),
		qualityCache:       make(map[string]providerQualityCache),
		qualityLoading:     make(map[string]chan struct{}),
		qualityGenerations: make(map[string]uint64),
		nameMap:            make(map[string]map[string]string),
		modelRevisions:     make(map[string]uint64),
		modelOrderUpdating: make(map[string]bool),
		modelOrderDone:     make(map[string]chan struct{}),
		modelOrderFailedAt: make(map[string]time.Time),
		prefs:              map[string]*routingPrefs{"": defaultScope},
		now:                time.Now,
	}
	for model, provider := range copied {
		if provider.ManualPin != "" {
			routing.pins[model] = pinnedProvider{provider: provider.ManualPin, pinnedAt: routing.now(), manual: true}
		}
	}
	return routing
}

// keyPrefsLocked returns one key's prefs, creating them on first use. The empty
// key is the default scope, whose entry always exists. The caller holds r.mu.
func (r *routingState) keyPrefsLocked(keyID string) *routingPrefs {
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs
	}
	prefs := newRoutingPrefs()
	r.prefs[keyID] = prefs
	return prefs
}

// prefsForRead returns one key's prefs without creating them, for callers that
// hold only the read lock. A key with no entry yet has no pins, refusals or
// controls, which is exactly what a reader must see; creating the entry under
// RLock would write the map concurrently, which the race detector flags and
// which can turn into "concurrent map writes".
func (r *routingState) prefsForRead(keyID string) (*routingPrefs, bool) {
	prefs, ok := r.prefs[keyID]
	return prefs, ok
}

// blockedListLocked returns one key's refusals for model. This is the one
// accessor that cannot fold into the shared prefs shape: the default scope's
// list is persisted with the model configuration (models[model].Blocked), while
// a user key's refusals are its own and memory-only, because a policy that
// refuses a provider for one OpenRouter account says nothing about another's.
func (r *routingState) blockedListLocked(keyID, model string) []blockedProvider {
	if keyID == "" {
		return r.models[model].Blocked
	}
	prefs, ok := r.prefs[keyID]
	if !ok {
		return nil
	}
	entries := prefs.blocked[model]
	list := make([]blockedProvider, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entry)
	}
	return list
}

func (r *routingState) blockedSetLocked(keyID, model string, now time.Time) map[string]blockedProvider {
	return blockedSet(providerConfig{Blocked: r.blockedListLocked(keyID, model)}, now)
}

// blockedListForRead copies one key's refusal list for callers that do not hold
// r.mu.
func (r *routingState) blockedListForRead(keyID, model string) []blockedProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.blockedListLocked(keyID, model)
}

func (r *routingState) isBlockedForLocked(keyID, model, provider string, now time.Time) bool {
	if provider == "" {
		return false
	}
	_, blocked := blockedEntryLocked(providerConfig{Blocked: r.blockedListLocked(keyID, model)}, provider, now)
	return blocked
}

func (r *routingState) isBlockedFor(keyID, model, provider string) bool {
	if provider == "" {
		return false
	}
	now := r.now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.isBlockedForLocked(keyID, model, provider, now)
}

func (r *routingState) blockedProvidersFor(keyID, model string) map[string]blockedProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.blockedSetLocked(keyID, model, r.now())
}

// markBlockedFor records a refusal in one key's scope. A user key's block is
// deliberately memory-only: it is a short-lived observation about that key's
// account, rediscovered on the next request after a restart, and it must not
// rewrite the shared provider order.
func (r *routingState) markBlockedFor(keyID, model, provider, reason string) (bool, error) {
	if keyID == "" {
		return r.markBlocked(model, provider, reason)
	}
	if provider == "" || !validModelID(model) {
		return false, nil
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	prefs := r.keyPrefsLocked(keyID)
	if prefs.blocked[model] == nil {
		prefs.blocked[model] = make(map[string]blockedProvider)
	}
	entries := prefs.blocked[model]
	if existing, ok := entries[provider]; ok && existing.Reason == reason && blockedFresh(existing, now) {
		return false, nil
	}
	entries[provider] = blockedProvider{Provider: provider, Reason: reason, DetectedAt: now}
	return true, nil
}

func (r *routingState) clearBlockedFor(keyID, model, provider string) error {
	if keyID == "" {
		return r.clearBlocked(model, provider)
	}
	if provider == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prefs := r.keyPrefsLocked(keyID)
	delete(prefs.blocked[model], provider)
	if len(prefs.blocked[model]) == 0 {
		delete(prefs.blocked, model)
	}
	return nil
}

func cloneProviderConfigs(models map[string]providerConfig) map[string]providerConfig {
	cloned := make(map[string]providerConfig, len(models))
	for model, provider := range models {
		provider.Order = append([]string(nil), provider.Order...)
		provider.Only = append([]string(nil), provider.Only...)
		provider.Ignore = append([]string(nil), provider.Ignore...)
		provider.Blocked = append([]blockedProvider(nil), provider.Blocked...)
		cloned[model] = provider
	}
	return cloned
}

// setPersistModels installs the writer that stores routing configuration. A nil
// writer leaves changes in memory only, which is what tests that do not care
// about persistence want.
func (r *routingState) setPersistModels(persist func(map[string]providerConfig) error) {
	r.mu.Lock()
	r.persistModels = persist
	r.mu.Unlock()
}

// containsString reports whether values holds wanted.
func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// persistModelsSnapshot hands models to the installed writer. A nil writer
// leaves the change in memory only.
func (r *routingState) persistModelsSnapshot(models map[string]providerConfig) error {
	r.mu.RLock()
	persist := r.persistModels
	r.mu.RUnlock()
	if persist == nil {
		return nil
	}
	return persist(models)
}

// currentTimeWeight is the live speed/price exponent for the default scope. It
// is read on every ranking, so a slider move reaches the next selection without
// restarting anything.
func (r *routingState) currentTimeWeight() float64 {
	return r.currentTimeWeightFor("")
}

func (r *routingState) currentTimeWeightFor(keyID string) float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.timeWeight
	}
	return defaultBenchmarkTimeWeight
}

func (r *routingState) setTimeWeight(weight float64) {
	r.setTimeWeightFor("", weight)
}

func (r *routingState) setTimeWeightFor(keyID string, weight float64) {
	r.mu.Lock()
	r.keyPrefsLocked(keyID).timeWeight = clampTimeWeight(weight)
	r.mu.Unlock()
}

// degradationEnabled is the live watchdog switch, read on the request path and
// by the dashboard.
func (r *routingState) degradationEnabled() bool {
	return r.degradationEnabledFor("")
}

func (r *routingState) degradationEnabledFor(keyID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.degradation
	}
	return true
}

func (r *routingState) setDegradation(enabled bool) {
	r.setDegradationFor("", enabled)
}

func (r *routingState) setDegradationFor(keyID string, enabled bool) {
	r.mu.Lock()
	r.keyPrefsLocked(keyID).degradation = enabled
	r.mu.Unlock()
}

// clampTimeWeight keeps the exponent on one of the control's three stops, so a
// hand-edited persisted value cannot land the pane somewhere it cannot be moved
// back from.
func clampTimeWeight(weight float64) float64 {
	if math.IsNaN(weight) {
		return defaultBenchmarkTimeWeight
	}
	if weight < benchmarkTimeWeightMin {
		weight = benchmarkTimeWeightMin
	}
	if weight > benchmarkTimeWeightMax {
		weight = benchmarkTimeWeightMax
	}
	steps := math.Round((weight - benchmarkTimeWeightMin) / benchmarkTimeWeightStep)
	return benchmarkTimeWeightMin + steps*benchmarkTimeWeightStep
}

func (r *routingState) modelConfig(model string) (providerConfig, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.models[model]
	return provider, ok
}

// virtualBaseFor maps one key's virtual alias to its base model.
func (r *routingState) virtualBaseFor(keyID, model string) (string, bool) {
	if r.virtualBase == nil {
		return "", false
	}
	return r.virtualBase(keyID, model)
}

// dataModel is the real model whose endpoints, quality, and benchmark pool a
// request for model reads from.
func (r *routingState) dataModel(keyID, model string) string {
	if base, ok := r.virtualBaseFor(keyID, model); ok {
		return base
	}
	return model
}

// configForLocked is the routing configuration governing model for keyID. A
// virtual alias inherits its base model's provider order and flags but not the
// base model's manual pin or refusal list: those belong to the alias itself.
// The caller holds r.mu.
func (r *routingState) configForLocked(keyID, model string) (providerConfig, bool) {
	if cfg, ok := r.models[model]; ok {
		return cfg, true
	}
	base, ok := r.virtualBaseFor(keyID, model)
	if !ok {
		return providerConfig{}, false
	}
	cfg, ok := r.models[base]
	cfg.ManualPin = ""
	cfg.Blocked = nil
	return cfg, ok
}

func (r *routingState) configFor(keyID, model string) (providerConfig, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.configForLocked(keyID, model)
}

func (r *routingState) modelRevision(model string) uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.modelRevisions[model]
}

func (r *routingState) modelConfigAtRevision(model string) (providerConfig, uint64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.models[model]
	return provider, r.modelRevisions[model], ok
}

// updateModels runs one model transaction: it clones the provider map, hands
// the clone to build, writes the result, and installs it under a revision guard
// that retries when a concurrent mutation landed first, so a stale write can
// never clobber a newer one. build returns the map to install, whether it
// changed anything, and an error that aborts the transaction untouched; a false
// changed aborts without writing and burns no revision, so a repeated no-op
// costs no disk write.
//
// persistFailedCommits decides what a failed write means. A refusal observed at
// runtime or a catalog refresh must take effect in memory even when it could not
// be saved — dropping it would send the next request straight back to a provider
// already known to refuse it — while an instruction that failed to save must
// leave the previous state authoritative. The write error is returned either
// way, for the caller to report.
//
// onCommit runs after the new map is installed, under the write lock, for the
// side effects that are not the models map itself: revisions, caches, pins.
func (r *routingState) updateModels(build func(models map[string]providerConfig) (map[string]providerConfig, bool, error), persistFailedCommits bool, onCommit func(*routingState)) (bool, error) {
	for {
		// persistMu serializes every providers-file write together with its
		// commit, so concurrent mutations cannot leave the on-disk file missing
		// a change that memory already has.
		r.persistMu.Lock()
		r.mu.Lock()
		next, changed, err := build(cloneProviderConfigs(r.models))
		if err != nil {
			r.mu.Unlock()
			r.persistMu.Unlock()
			return false, err
		}
		if !changed {
			r.mu.Unlock()
			r.persistMu.Unlock()
			return false, nil
		}
		revision := r.revision
		r.mu.Unlock()

		// Persist before committing so a failed write leaves no trace, but do
		// not hold the routing lock during disk I/O.
		persistErr := r.persistModelsSnapshot(next)
		if persistErr != nil && !persistFailedCommits {
			r.persistMu.Unlock()
			return true, persistErr
		}

		r.mu.Lock()
		if r.revision != revision {
			// A concurrent mutation committed while we were writing; retry
			// against the fresh state so we never clobber it.
			r.mu.Unlock()
			r.persistMu.Unlock()
			continue
		}
		r.models = next
		r.revision++
		if onCommit != nil {
			onCommit(r)
		}
		r.mu.Unlock()
		r.persistMu.Unlock()
		return true, persistErr
	}
}

// ensureModel adds model to the routing state and the database when it is
// not configured yet, returning whether the model was newly added.
func (r *routingState) ensureModel(model string) (bool, error) {
	if !validModelID(model) {
		return false, nil
	}
	added, err := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		if _, exists := models[model]; exists {
			return nil, false, nil
		}
		models[model] = providerConfig{}
		return models, true, nil
	}, false, nil)
	if err != nil {
		return false, fmt.Errorf("add model %s: %w", model, err)
	}
	return added, nil
}

// ensureModels adds every named model the routing state does not have yet in a
// single write, returning how many were added. It backs the catalog refresh:
// ensureModel one model at a time would rewrite the whole table once per model.
func (r *routingState) ensureModels(ids []string) (int, error) {
	added := 0
	_, err := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		for _, id := range ids {
			if !validModelID(id) {
				continue
			}
			if _, exists := models[id]; exists {
				continue
			}
			models[id] = providerConfig{}
			added++
		}
		return models, added > 0, nil
	}, false, nil)
	if err != nil {
		return added, err
	}
	return added, nil
}

// mutateModelConfig applies mutate to model's configuration and persists the
// result, retrying if a concurrent change lands between the read and the
// write. mutate reports whether it changed anything; when it did not, nothing
// is written and no revision is burned, so a repeated refusal from a provider
// already known to be blocked costs no disk writes.
//
// A failed write is reported but does not abandon the change: this carries
// refusals, and dropping one because the file could not be written would send
// the next request straight back to a provider already known to refuse it.
// modelRevisions is deliberately left alone. It guards a benchmark's results
// against a concurrent change to the provider order, and a refusal is not that
// kind of change: selection re-reads the refusal list when it commits, so
// letting a discovery invalidate the run in flight would only throw away good
// measurements — and a guardrail change is precisely when several discoveries
// land at once.
func (r *routingState) mutateModelConfig(model string, mutate func(*providerConfig) bool) (bool, error) {
	if !validModelID(model) {
		return false, fmt.Errorf("model %q must use author/model format", model)
	}
	changed, err := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		cfg := models[model]
		if !mutate(&cfg) {
			return nil, false, nil
		}
		models[model] = cfg
		return models, true, nil
	}, true, nil)
	if err != nil {
		return changed, fmt.Errorf("persist provider config for %s: %w", model, err)
	}
	return changed, nil
}

// blockedProviders returns the refusals currently in force for model, keyed by
// provider tag. Entries past blockedProviderTTL are omitted, so a stale block
// stops excluding its provider and the next benchmark probes it again.
func (r *routingState) blockedProviders(model string) map[string]blockedProvider {
	r.mu.RLock()
	cfg := r.models[model]
	blocked := append([]blockedProvider(nil), cfg.Blocked...)
	r.mu.RUnlock()
	return blockedSet(providerConfig{Blocked: blocked}, r.now())
}

// markBlocked records that OpenRouter refused to route to provider for model
// on policy grounds. An automatic pin resting on it moves to the first
// routable provider in the ranked order, preserving the cache affinity the
// pin was meant to provide after the refused request is re-routed. It reports
// whether this is a newly discovered block, so the caller can log the
// discovery once rather than on every refusal.
func (r *routingState) markBlocked(model, provider, reason string) (bool, error) {
	if provider == "" {
		return false, nil
	}
	now := r.now()
	changed, err := r.mutateModelConfig(model, func(cfg *providerConfig) bool {
		for i, entry := range cfg.Blocked {
			if entry.Provider != provider {
				continue
			}
			if entry.Reason == reason && blockedFresh(entry, now) {
				return false
			}
			cfg.Blocked[i] = blockedProvider{Provider: provider, Reason: reason, DetectedAt: now}
			// A stale refusal may have stopped affecting a subsequent catalog
			// refresh, allowing the provider back to the head of the order. Once
			// the refusal is observed again, restore the same demotion applied to
			// a newly discovered block.
			cfg.Order = demoteBlocked(cfg.Order, cfg.Blocked, now)
			return true
		}
		cfg.Blocked = append(cfg.Blocked, blockedProvider{Provider: provider, Reason: reason, DetectedAt: now})
		sort.Slice(cfg.Blocked, func(i, j int) bool { return cfg.Blocked[i].Provider < cfg.Blocked[j].Provider })
		// A blocked provider cannot hold the head of the routable order.
		// Moving it to the tail keeps it visible to the dashboard while the
		// providers ahead of it are the ones a request can actually reach.
		cfg.Order = demoteBlocked(cfg.Order, cfg.Blocked, now)
		return true
	})
	if !changed {
		return false, err
	}
	// The block is in force even if it could not be written to disk, so the
	// pin has to move regardless of err.
	//
	// An automatic pin is orr's own choice and must move. A manual pin is the
	// user's instruction and is left exactly where they put it: requests keep
	// going there and keep coming back refused, which is the answer to the
	// question they asked.
	r.mu.Lock()
	if pin, ok := r.pins[model]; ok && !pin.manual && pin.provider == provider {
		delete(r.pins, model)
		cfg := r.models[model]
		order := cfg.Order
		if len(order) == 0 {
			order = cfg.Only
		}
		for _, candidate := range order {
			if candidate == provider || isBlockedLocked(cfg, candidate, now) {
				continue
			}
			r.pins[model] = pinnedProvider{provider: candidate, pinnedAt: now}
			break
		}
	}
	// A startup-restored pin still waiting for its endpoints is dropped only
	// when it names the provider that was just refused; a pending pin for
	// another provider is unaffected by this block.
	if pending, ok := r.pendingPins[model]; ok {
		if tag, resolved := r.resolveProviderLocked("", model, pending.Provider); pending.Provider == provider || (resolved && tag == provider) {
			delete(r.pendingPins, model)
		}
	}
	r.mu.Unlock()
	return true, err
}

// unavailableMark records when a provider was excluded from automatic routing
// and why. The reason decides how long the exclusion lasts, so it has to be
// stored rather than inferred: the same map holds both kinds.
type unavailableMark struct {
	detectedAt time.Time
	rateLimit  bool
}

// rateLimitUnavailableCooldown is how long a provider-attributed 429 keeps a
// provider out of automatic selection, pins, and automatic benchmarks. It is
// deliberately far shorter than measuredMetricsTTL: a rate limit describes the
// last few seconds of capacity, not the endpoint's ability to serve the model.
// With the default threshold of one, a single transient 429 would otherwise
// remove a working provider from the order for half an hour. A provider that
// genuinely cannot serve the model keeps the full measuredMetricsTTL.
const rateLimitUnavailableCooldown = 2 * time.Minute

// unavailableCooldown is how long one mark excludes its provider.
func unavailableCooldown(mark unavailableMark) time.Duration {
	if mark.rateLimit {
		return rateLimitUnavailableCooldown
	}
	return measuredMetricsTTL
}

// markProviderUnavailableAndFailover records a transient provider failure and
// moves an automatic pin away from it. This covers an exhausted rate limit and
// an endpoint that disappeared from the model between catalog refreshes;
// rateLimited selects which of the two cooldowns the mark carries.
// persistMu serializes this health transition with
// benchmark commits: either the benchmark applies first and this method fixes
// its pin afterward, or this method applies first and the benchmark sees the
// exclusion. Manual pins remain authoritative.
//
// The boolean reports that the failure was accepted for automatic routing.
// The replacement may already be current when a concurrent benchmark changed
// the pin first. An empty replacement means no eligible fallback was available
// in the current order.
func (r *routingState) markProviderUnavailableAndFailover(model, provider string, rateLimited bool) (string, bool) {
	return r.markProviderUnavailableAndFailoverFor("", model, provider, rateLimited)
}

func (r *routingState) markProviderUnavailableAndFailoverFor(keyID, model, provider string, rateLimited bool) (string, bool) {
	if model == "" || provider == "" {
		return "", false
	}
	r.persistMu.Lock()
	defer r.persistMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg, _ := r.configForLocked(keyID, model)
	pins := r.pinsForLocked(keyID)
	pending := r.pendingForLocked(keyID)
	pin, pinned := pins[model]
	if pin.manual || r.manualForLocked(keyID, model) != "" {
		return "", false
	}
	now := r.now()
	limited := r.ensureUnavailableLocked(keyID, model)
	// A 429 says nothing about an endpoint OpenRouter has said no longer serves the
	// model, so it must not shorten that exclusion: only a claim at least as strong
	// as the one already in force replaces it. An entry whose cooldown has lapsed is
	// not in force and must not suppress a fresh mark either, or a provider that just
	// rate-limited is treated as available.
	if existing, ok := limited[provider]; !ok || existing.rateLimit || !rateLimited ||
		!providerUnavailableLocked(limited, provider, now) {
		limited[provider] = unavailableMark{detectedAt: now, rateLimit: rateLimited}
	}
	if pinned && pin.provider != provider && !providerUnavailableLocked(limited, pin.provider, now) && !r.isBlockedForLocked(keyID, model, pin.provider, now) {
		return pin.provider, true
	}
	order := cfg.Order
	if len(order) == 0 {
		order = cfg.Only
	}
	for _, candidate := range order {
		if candidate == "" || candidate == provider || providerUnavailableLocked(limited, candidate, now) || r.isBlockedForLocked(keyID, model, candidate, now) {
			continue
		}
		delete(pending, model)
		pins[model] = pinnedProvider{provider: candidate, pinnedAt: now}
		return candidate, true
	}
	delete(pins, model)
	delete(pending, model)
	return "", true
}

// peekUnavailableLocked reads the exclusion table without creating it, for
// callers that hold only the read lock. It therefore must not use
// keyPrefsLocked, which would write the map under a read lock.
func (r *routingState) peekUnavailableLocked(keyID, model string) map[string]unavailableMark {
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.temporarilyUnavailable[model]
	}
	return nil
}

func (r *routingState) ensureUnavailableLocked(keyID, model string) map[string]unavailableMark {
	prefs := r.keyPrefsLocked(keyID)
	limited := prefs.temporarilyUnavailable[model]
	if limited == nil {
		limited = make(map[string]unavailableMark)
		prefs.temporarilyUnavailable[model] = limited
	}
	return limited
}

// dropEmptyUnavailableLocked removes a model's empty exclusion table so a
// healthy key does not accumulate one map per model it once saw fail.
func (r *routingState) dropEmptyUnavailableLocked(keyID, model string) {
	prefs, ok := r.prefs[keyID]
	if !ok {
		return
	}
	if len(prefs.temporarilyUnavailable[model]) == 0 {
		delete(prefs.temporarilyUnavailable, model)
	}
}

func providerUnavailableLocked(providers map[string]unavailableMark, provider string, now time.Time) bool {
	mark, ok := providers[provider]
	return ok && now.Sub(mark.detectedAt) < unavailableCooldown(mark)
}

func (r *routingState) temporarilyUnavailableProviders(model string) map[string]bool {
	return r.temporarilyUnavailableProvidersFor("", model)
}

func (r *routingState) temporarilyUnavailableProvidersFor(keyID, model string) map[string]bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	providers := r.ensureUnavailableLocked(keyID, model)
	recent := make(map[string]bool, len(providers))
	for provider, mark := range providers {
		if now.Sub(mark.detectedAt) >= unavailableCooldown(mark) {
			delete(providers, provider)
			continue
		}
		recent[provider] = true
	}
	if len(providers) == 0 {
		r.dropEmptyUnavailableLocked(keyID, model)
	}
	return recent
}

// clearProviderUnavailable forgets the transient exclusion only when the
// successful request began after the exclusion was recorded. An older request
// can finish late after concurrent failures have already moved the provider
// out; that stale success must not immediately rehabilitate it.
func (r *routingState) clearProviderUnavailable(model, provider string, requestStarted time.Time) {
	r.clearProviderUnavailableFor("", model, provider, requestStarted)
}

func (r *routingState) clearProviderUnavailableFor(keyID, model, provider string, requestStarted time.Time) {
	if model == "" || provider == "" || requestStarted.IsZero() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	providers := r.ensureUnavailableLocked(keyID, model)
	mark, ok := providers[provider]
	if !ok || requestStarted.Before(mark.detectedAt) {
		return
	}
	delete(providers, provider)
	if len(providers) == 0 {
		r.dropEmptyUnavailableLocked(keyID, model)
	}
}

// clearBlocked forgets a recorded refusal because provider answered for model.
func (r *routingState) clearBlocked(model, provider string) error {
	if provider == "" {
		return nil
	}
	_, err := r.mutateModelConfig(model, func(cfg *providerConfig) bool {
		kept := make([]blockedProvider, 0, len(cfg.Blocked))
		for _, entry := range cfg.Blocked {
			if entry.Provider != provider {
				kept = append(kept, entry)
			}
		}
		if len(kept) == len(cfg.Blocked) {
			return false
		}
		cfg.Blocked = kept
		return true
	})
	return err
}

// clearAllBlocked forgets every recorded refusal for model, so the next
// benchmark re-probes all of them. A manual refresh calls it: re-reading the
// catalog is the point at which a user who just edited a guardrail expects
// orr to find out.
func (r *routingState) clearAllBlocked(model string) error {
	_, err := r.mutateModelConfig(model, func(cfg *providerConfig) bool {
		if len(cfg.Blocked) == 0 {
			return false
		}
		cfg.Blocked = nil
		return true
	})
	return err
}

// partitionStable splits order into the entries that keep their position
// (kept) and those the predicate demotes to the tail (rest), preserving the
// relative order of each group. It is the one loop behind every demotion —
// blocked, failing, temporarily unavailable — which differ only in the
// predicate.
func partitionStable(order []string, demote func(string) bool) (kept, rest []string) {
	for _, provider := range order {
		if demote(provider) {
			rest = append(rest, provider)
			continue
		}
		kept = append(kept, provider)
	}
	return kept, rest
}

// demoteBlocked moves blocked providers to the end of order, preserving the
// relative order within each group.
func demoteBlocked(order []string, blocked []blockedProvider, now time.Time) []string {
	set := blockedSet(providerConfig{Blocked: blocked}, now)
	if len(set) == 0 || len(order) == 0 {
		return order
	}
	kept, rest := partitionStable(order, func(provider string) bool {
		_, isBlocked := set[provider]
		return isBlocked
	})
	return append(kept, rest...)
}

// demoteFailing moves providers with any recent API error to the end of
// order, preserving the relative order within each group. They stay on the
// order as candidates — an erroring provider is still better than none — but
// they cannot become the next automatic selection.
func demoteFailing(order []string, apiErrors map[string]float64) []string {
	if len(apiErrors) == 0 || len(order) == 0 {
		return order
	}
	kept, rest := partitionStable(order, func(provider string) bool { return apiErrors[provider] > 0 })
	return append(kept, rest...)
}

func demoteTemporarilyUnavailable(order []string, unavailable map[string]bool) []string {
	if len(unavailable) == 0 || len(order) == 0 {
		return order
	}
	kept, rest := partitionStable(order, func(provider string) bool { return unavailable[provider] })
	return append(kept, rest...)
}

func (r *routingState) modelsSnapshot() map[string]providerConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneProviderConfigs(r.models)
}

func validModelID(model string) bool {
	parts := strings.SplitN(model, "/", 2)
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

func (r *routingState) setCurrentModel(model string) {
	if model == "" {
		return
	}
	r.mu.Lock()
	r.currentModel = model
	r.mu.Unlock()
}

func (r *routingState) current() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.currentModel
}

func (r *routingState) isTemporarilyUnavailable(model, provider string) bool {
	return r.isTemporarilyUnavailableFor("", model, provider)
}

func (r *routingState) isTemporarilyUnavailableFor(keyID, model, provider string) bool {
	if provider == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return providerUnavailableLocked(r.peekUnavailableLocked(keyID, model), provider, r.now())
}

// isBlocked reports whether provider is currently refused for model. It scans
// the recorded refusals in place: the list holds at most one entry per
// endpoint, and this sits on the request path.
func (r *routingState) isBlocked(model, provider string) bool {
	if provider == "" {
		return false
	}
	now := r.now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	return isBlockedLocked(r.models[model], provider, now)
}

func isBlockedLocked(cfg providerConfig, provider string, now time.Time) bool {
	_, blocked := blockedEntryLocked(cfg, provider, now)
	return blocked
}

func blockedEntryLocked(cfg providerConfig, provider string, now time.Time) (blockedProvider, bool) {
	for _, entry := range cfg.Blocked {
		if entry.Provider == provider {
			return entry, blockedFresh(entry, now)
		}
	}
	return blockedProvider{}, false
}

func (r *routingState) providers(model string, observed []string) []string {
	return r.providersFor("", model, observed)
}

func (r *routingState) providersFor(keyID, model string, observed []string) []string {
	configured, _ := r.configFor(keyID, model)
	base := configured.Order
	if len(base) == 0 {
		base = configured.Only
	}
	if len(base) > 0 {
		providers := append([]string(nil), base...)
		providers = demoteBlocked(providers, r.blockedListForRead(keyID, model), r.now())
		providers = demoteTemporarilyUnavailable(providers, r.temporarilyUnavailableProvidersFor(keyID, model))
		return includeProvider(providers, r.pinnedProviderFor(keyID, model))
	}
	// No ranked Order yet: rank compatible endpoints from the cached catalog
	// when available so the TUI shows the same order as a manual `r` refresh.
	// Fall back to observation order only when the catalog hasn't been
	// fetched yet.
	if ranked := r.rankedTagsFromCache(r.dataModel(keyID, model)); len(ranked) > 0 {
		return includeProvider(ranked, r.pinnedProviderFor(keyID, model))
	}
	providers := append([]string(nil), observed...)
	return includeProvider(providers, r.pinnedProviderFor(keyID, model))
}

// rankedTagsFromCache returns the cached endpoint tags for model ordered by
// throughput, cache-read price, and latency — the same ranking used by `r`,
// restricted to compatible endpoints. Returns nil when the cache is empty or
// holds no compatible endpoints so the caller can fall back to the observed
// provider list.
func (r *routingState) rankedTagsFromCache(model string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rankedTagsLocked(model)
}

// rankedTagsLocked is rankedTagsFromCache for a caller that already holds r.mu.
func (r *routingState) rankedTagsLocked(model string) []string {
	cached := r.endpointCache[model]
	if len(cached) == 0 {
		return nil
	}
	compatible := make([]endpointMeta, 0, len(cached))
	for _, ep := range cached {
		if ep.Compatible {
			compatible = append(compatible, ep)
		}
	}
	if len(compatible) == 0 {
		return nil
	}
	sort.SliceStable(compatible, func(i, j int) bool {
		return rankLess(metaRankFields(compatible[i]), metaRankFields(compatible[j]))
	})
	tags := make([]string, len(compatible))
	for i, ep := range compatible {
		tags[i] = ep.Tag
	}
	return tags
}

// previousProvidersLocked returns the provider list a benchmark is updating: the
// persisted order, else a legacy "only" list, else the cached catalog ranking the
// dashboard has been showing, else the providers recent traffic observed. It
// mirrors providersFor so a run writes back the list it started from instead of
// shrinking an unpersisted order to whatever the run measured. The caller holds
// r.mu.
func (r *routingState) previousProvidersLocked(model string, cfg providerConfig, discovered []string) []string {
	previous := append([]string(nil), cfg.Order...)
	if len(previous) == 0 {
		previous = append(previous, cfg.Only...)
	}
	if len(previous) == 0 {
		previous = r.rankedTagsLocked(model)
	}
	if len(previous) == 0 {
		previous = append(previous, discovered...)
	}
	return previous
}

// metaRankFields adapts a cached endpoint to the shared ranking fields.
func metaRankFields(ep endpointMeta) rankFields {
	cachePrice := ep.Pricing.InputCacheRead.float()
	return rankFields{
		throughput: ep.Throughput,
		cachePrice: cachePrice,
		hasCache:   cachePrice > 0,
		latency:    ep.Latency,
	}
}

func (r *routingState) active(model string, observed []string) string {
	return r.activeFor("", model, observed)
}

func (r *routingState) activeFor(keyID, model string, observed []string) string {
	if selected := r.pinnedProviderFor(keyID, model); selected != "" {
		return selected
	}
	providers := r.providersFor(keyID, model, observed)
	if len(providers) > 0 {
		return providers[0]
	}
	return ""
}

func includeProvider(providers []string, provider string) []string {
	if provider == "" {
		return providers
	}
	for _, existing := range providers {
		if existing == provider {
			return providers
		}
	}
	return append([]string{provider}, providers...)
}

func (r *routingState) endpoints(model string) []endpointMeta {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]endpointMeta(nil), r.endpointCache[model]...)
}

// applyProviderTestResults replaces the configured order with successful
// benchmark results first, ranked by the deal each provider offers on one
// reference request: its cost in dollars against its duration in seconds. See
// rankProviderDeals. Failed or unfinished providers keep their previous
// relative order. The automatic pin follows the winner; a manual pin is never
// changed. The boolean result reports that the automatic pin was either set or
// cleared, allowing callers to mirror the update into persisted stats.
func (r *routingState) applyProviderTestResults(model string, results []providerTestResult) (string, bool, error) {
	return r.applyProviderTestResultsAtRevision(model, results, benchmarkReferenceProfile, r.modelRevision(model), nil)
}

// applyProviderTestResultsAtRevision applies results only while the provider
// configuration is still the one that was benchmarked. A concurrent refresh
// or manual-pin change wins instead of being overwritten by stale samples.
//
// apiErrors carries each provider's recent API error share (0..1) as the
// dashboard reports it. Automatic mode only selects providers that answer: a
// single failed response in the window disqualifies a provider from the pin,
// however good its pooled benchmark looks, because the pool holds successes
// only and would otherwise keep presenting an erroring provider by its last
// good week. A disqualified provider keeps its measured place in the fallback
// order, and a manual pin is untouched — it is the user's instruction, and
// its failures are the answer to the question they asked.
func (r *routingState) applyProviderTestResultsAtRevision(model string, results []providerTestResult, profile requestProfile, expectedRevision uint64, apiErrors map[string]float64) (string, bool, error) {
	return r.applyProviderTestResultsOnOrder(model, nil, results, profile, expectedRevision, apiErrors)
}

// applyProviderTestResultsOnOrder is applyProviderTestResultsAtRevision with the
// provider list the run started from made explicit. A model's order is not
// always persisted yet — the table can be showing the cached catalog ranking, or
// the providers recent traffic observed — and rebuilding the order from results
// alone would then shrink it to the providers this run happened to measure. A
// single-provider test of such a model would leave only that provider.
func (r *routingState) applyProviderTestResultsOnOrder(model string, discovered []string, results []providerTestResult, profile requestProfile, expectedRevision uint64, apiErrors map[string]float64) (string, bool, error) {
	if !validModelID(model) || len(results) == 0 {
		return "", false, nil
	}
	var (
		now           time.Time
		ranked        []providerDeal
		effectiveErrs map[string]float64
		best          string
		autoUpdated   bool
	)
	changed, err := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		if _, ok := models[model]; !ok || r.modelRevisions[model] != expectedRevision {
			return nil, false, nil
		}
		metaByTag, position, incumbent, qualities, cfg, ctxNow := r.rankingContextLocked(model)
		now = ctxNow
		previous := r.previousProvidersLocked(model, cfg, discovered)
		effectiveErrs = make(map[string]float64, len(apiErrors)+len(r.temporarilyUnavailable[model]))
		for provider, rate := range apiErrors {
			effectiveErrs[provider] = rate
		}
		for provider, mark := range r.temporarilyUnavailable[model] {
			if now.Sub(mark.detectedAt) < unavailableCooldown(mark) {
				effectiveErrs[provider] = 1
			}
		}
		blocked := blockedSet(cfg, now)
		var failing []string
		ranked, failing = rankSelectableProviders(results, profile, metaByTag, position, incumbent, qualities, effectiveErrs, blocked, r.timeWeight)
		// Say why a provider is not in the running. Without this the only visible
		// trace of an exclusion is a pin that went to a provider nobody expected,
		// which reads as a bug in the ranking rather than a verdict about errors.
		if len(failing) > 0 {
			log.Printf("automatic selection for %s skipped %s: recent client API errors", model, strings.Join(failing, ", "))
		}
		if len(ranked) > 0 {
			viable, ceilingSkipped := 0, make([]string, 0, len(ranked))
			for _, deal := range ranked {
				if deal.viable {
					viable++
					continue
				}
				ceilingSkipped = append(ceilingSkipped, deal.result.provider)
			}
			if len(ceilingSkipped) > 0 {
				log.Printf("automatic selection for %s: %d viable of %d measured; past the duration ceiling: %s",
					model, viable, len(ranked), strings.Join(ceilingSkipped, ", "))
			}
		}
		if len(ranked) == 0 && len(failing) == 0 {
			hasRecentErrors := false
			for _, rate := range effectiveErrs {
				if rate > 0 {
					hasRecentErrors = true
					break
				}
			}
			if !hasRecentErrors {
				// A fully cancelled run measured nothing and learned nothing about
				// provider health. Preserve the current order and automatic pin.
				return nil, false, nil
			}
		}

		order := make([]string, 0, len(previous))
		for _, deal := range ranked {
			order = append(order, deal.result.provider)
		}
		for _, provider := range previous {
			if !containsString(order, provider) && !containsString(failing, provider) {
				order = append(order, provider)
			}
		}
		order = append(order, failing...)
		// A provider any key pins manually stays in the shared order: the pin is a
		// strict route with fallbacks disabled, and a refresh that dropped it would
		// make a later restart unable to resolve the choice.
		for _, provider := range r.manualProvidersLocked(model) {
			if !containsString(order, provider) {
				order = append(order, provider)
			}
		}
		// Demote against the refusal list as it stands now, not as it stood when
		// the benchmark started: a refusal discovered during the run has to reach
		// the tail of the order it is about to write. Erroring providers follow:
		// they are kept on the order as fallbacks, but a provider failing every
		// recent request cannot be the head requests start from.
		cfg.Order = demoteBlocked(order, cfg.Blocked, now)
		if len(effectiveErrs) > 0 {
			cfg.Order = demoteFailing(cfg.Order, effectiveErrs)
		}
		models[model] = cfg
		return models, true, nil
	}, false, func(rs *routingState) {
		rs.modelRevisions[model]++
		committed := rs.models[model]
		// The winner is the best deal among providers that were routable when the
		// run was ranked; ranked already excludes every provider with a recent API
		// error. A refusal that arrived since — the benchmark itself is what
		// discovers them — disqualifies it here too, rather than pinning the
		// client to a provider already known to be unreachable.
		best = ""
		for _, deal := range ranked {
			if isBlockedLocked(committed, deal.result.provider, now) {
				continue
			}
			best = deal.result.provider
			break
		}
		autoUpdated = best != "" && committed.ManualPin == ""
		if autoUpdated {
			delete(rs.pendingPins, model)
			rs.pins[model] = pinnedProvider{provider: best, pinnedAt: now}
		} else if committed.ManualPin == "" {
			// A strict automatic pin overrides the fallback order. If its provider
			// has become ineligible and there is no clean measured replacement,
			// remove it so requests can use the newly demoted order and fallbacks.
			// Keep an otherwise-clean incumbent when this run merely failed to
			// measure a challenger.
			if pin, ok := rs.pins[model]; ok && !pin.manual && (effectiveErrs[pin.provider] > 0 || isBlockedLocked(committed, pin.provider, now)) {
				delete(rs.pins, model)
				autoUpdated = true
			}
		}
	})
	if err != nil {
		return "", false, fmt.Errorf("persist benchmarked provider order for %s: %w", model, err)
	}
	if !changed {
		return "", false, nil
	}
	return best, autoUpdated, nil
}
