package app

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

const maxRequestRecords = 5000
const maxMetricsRecords = 5000
const maxWindowRecords = 10000

// logRetention keeps a week of the request log, which is the slice the app
// serves from its own database (Sentry/Loki stay the longer-term store).
const logRetention = 7 * 24 * time.Hour

// recordPruneMarginDivisor sizes each ring's slack above its own cap: a prune
// scans the whole ring, so the slack amortizes that scan over the appends that
// refill it.
const recordPruneMarginDivisor = 8

const measuredMetricsTTL = 30 * time.Minute
const spendWindowRetention = 8 * time.Hour

var diagnosticWindows = []time.Duration{
	1 * time.Minute,
	10 * time.Minute,
	60 * time.Minute,
}

// routingModel is the real model whose routing state this request touches: the
// base model for a virtual alias, the request model otherwise.
func (r requestRecord) routingModel() string {
	if r.RouteModel != "" {
		return r.RouteModel
	}
	return r.Model
}

type requestRecord struct {
	// KeyID is the API key the request arrived on. It scopes the record to the
	// user's key and never reaches the log payload verbatim.
	KeyID  string    `json:"-"`
	Time   time.Time `json:"time"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Model  string    `json:"model"`
	// RouteModel is the real model whose endpoints, pins, and measurements a
	// virtual alias routes against. It is empty for ordinary requests, where
	// Model is the route model too. It is persisted with the record so a
	// repointed alias keeps its history, and it never reaches the log payload
	// under this name.
	RouteModel       string        `json:"-"`
	Provider         string        `json:"provider"`
	Status           int           `json:"status"`
	Duration         time.Duration `json:"duration"`
	TTFT             time.Duration `json:"ttft"`
	PromptTokens     int           `json:"prompt_tokens"`
	CompletionTokens int           `json:"completion_tokens"`
	ReasoningTokens  int           `json:"reasoning_tokens"`
	ReasoningEffort  string        `json:"reasoning_effort"`
	CachedTokens     int           `json:"cached_tokens"`
	CacheWriteTokens int           `json:"cache_write_tokens"`
	Cost             float64       `json:"cost"`
	Err              bool          `json:"error"`
	ToolCalls        int           `json:"tool_calls"`
	// Benchmark marks a provider ping-pong round rather than client traffic.
	// Every provider answers the identical ping, so those rounds are the only
	// comparable first-token measurements; client requests differ in prompt
	// size, which would make the pinned provider look slower than a provider
	// that has only ever answered pings.
	Benchmark bool `json:"benchmark,omitempty"`
	// Blocked marks a request OpenRouter refused to route on policy grounds:
	// the provider's endpoint fails the account's data policy or a workspace
	// guardrail. It is tracked apart from Err because it is not a provider
	// fault and no amount of retrying can clear it — only changing the
	// setting the refusal names.
	Blocked bool `json:"blocked,omitempty"`
	// BlockedReason is OpenRouter's machine-readable ineligibility reason,
	// such as zdr-violation-by-guardrail.
	BlockedReason string `json:"blocked_reason,omitempty"`
	// RateLimited is transient request-path evidence used to trigger automatic
	// failover. It is deliberately not persisted; surfaced 429s retain their
	// status normally, while internally recovered attempts stay out of the
	// client-facing request record.
	RateLimited bool `json:"-"`
	// Loop marks a response that degenerated into a repetition loop: from some
	// point on the completion kept repeating the same unit of text instead of
	// answering. Only the shape of the repetition is recorded, never the
	// repeated text itself, so nothing a model generated can reach a log, the
	// dashboard, or a saved stat through these fields.
	Loop bool `json:"loop,omitempty"`
	// LoopAborted marks a loop orr cut: the stream was stopped there rather
	// than passing the rest of the repetition to the client.
	LoopAborted bool `json:"loop_aborted,omitempty"`
	// LoopRecovered marks a loop orr cut and then spliced a continuation over,
	// so the client still received a complete answer.
	LoopRecovered bool `json:"loop_recovered,omitempty"`
	// LoopPeriod is the length in bytes of the repeating unit and LoopRepeat
	// is how many times it repeated. They stand apart from the booleans so the
	// log can tell a two-word tic from a runaway essay without holding either
	// the text or a copy of it.
	LoopPeriod int `json:"loop_period,omitempty"`
	LoopRepeat int `json:"loop_repeat,omitempty"`
	// GuardPhase, GuardRail, GuardBlocked, and GuardObserved record a verdict
	// from the guardrails sidecar. They hold the rail's policy name and the
	// direction it checked, never any part of the text it inspected.
	GuardPhase       string `json:"guard_phase,omitempty"`
	GuardRail        string `json:"guard_rail,omitempty"`
	GuardBlocked     bool   `json:"guard_blocked,omitempty"`
	GuardObserved    bool   `json:"guard_observed,omitempty"`
	GuardUnavailable bool   `json:"guard_unavailable,omitempty"`
	// GuardSkipped marks a check an operator's allow window waived. Nothing
	// judged the request, so the row must say the check was skipped rather than
	// let it pass for an observed verdict.
	GuardSkipped bool `json:"guard_skipped,omitempty"`
	// GuardModel and GuardNonModel historically split a check into the
	// classifier's own share and everything else. With the in-process engine there
	// is no classifier, so GuardModel stays zero and GuardNonModel carries the
	// whole check's wall time; both stay zero when no check ran, which the log
	// renders blank.
	GuardModel    time.Duration `json:"guard_model,omitempty"`
	GuardNonModel time.Duration `json:"guard_non_model,omitempty"`
	// GuardText is what the check judged. It is set only when a verdict was
	// recorded, so a false positive can be reproduced instead of guessed at. It
	// rides the verdict into the retained record — that is what lets a restored
	// infraction show the same text — but it never reaches the stats payload: the
	// dashboard log is a metric list, not a place for prompt text.
	GuardText string `json:"-"`
	// GuardLabel is an optional short label for the sample, left empty by the
	// deterministic rule sets. Like the sample it stays out of the stats payload
	// and is kept with the verdict in the retained record.
	GuardLabel string `json:"-"`
	// GuardFP identifies the infraction a verdict recorded: a fingerprint of the
	// surface, the rail, and the text judged. It is what an infraction-scoped
	// allow targets, so the dashboard can allow the retry of one blocked request
	// without opening the gate for its key. Like the sample it never reaches the
	// stats payload.
	GuardFP string `json:"-"`
	// ProviderUnavailable marks OpenRouter reporting that the single selected
	// endpoint no longer serves the model. Like RateLimited, it is routing-only
	// evidence and is never persisted.
	ProviderUnavailable bool `json:"-"`
	// ProviderFailureHandled prevents a provider failure handled inside the
	// forwarding loop from being processed again after the request is stored.
	ProviderFailureHandled bool `json:"-"`
}

// maxMeasurableTokensPerSecond is the highest generated rate an observed
// generation window can support. Windows below the rate imply that the first and
// last bytes reached the proxy in the same instant — a non-streaming body, whose
// bytes arrive with generation already finished, or a response the client read
// back all at once — so the window measures the handoff rather than generation.
const maxMeasurableTokensPerSecond = 10_000

// minGenerationWindow is the shortest first-byte-to-last-byte span that can still
// be told apart from a buffered handoff. A sub-100ms window with a short answer is
// usually the provider flushing the whole reply at once — a tiny benchmark ping,
// a non-streaming body, or a client that read the answer back in one go — and the
// handoff then divides a full reply into an absurd rate. Such a record falls back
// to the whole request, which includes the wait and is the honest lower bound.
const minGenerationWindow = 100 * time.Millisecond

func (r requestRecord) tokensPerSecond() float64 {
	if r.Duration <= 0 || r.CompletionTokens <= 0 {
		return 0
	}
	generation := r.Duration - r.TTFT
	if generation <= 0 {
		return 0
	}
	minimumWindow := max(minGenerationWindow,
		time.Duration(float64(time.Second)*float64(r.CompletionTokens)/maxMeasurableTokensPerSecond))
	if generation < minimumWindow {
		// Fall back to the whole request as a lower bound. If even that exceeds
		// the ceiling, the request is too short to measure and stays blank rather
		// than reporting a fabricated rate.
		whole := float64(r.CompletionTokens) / r.Duration.Seconds()
		if whole > maxMeasurableTokensPerSecond {
			return 0
		}
		return whole
	}
	return float64(r.CompletionTokens) / generation.Seconds()
}

// benchmarkThroughput is a ping-pong round's generated tokens per second. It
// falls back to the whole round when the reply was too short to separate
// generating it from waiting for it, and floors the duration because a reply
// can arrive faster than the platform clock resolves — a round too fast to
// measure is a fast round, not a failed one.
func (r requestRecord) benchmarkThroughput() float64 {
	if r.CompletionTokens <= 0 {
		return 0
	}
	if tps := r.tokensPerSecond(); tps > 0 {
		return tps
	}
	return float64(r.CompletionTokens) / max(r.Duration, minMeasurableRound).Seconds()
}

func (r requestRecord) cachePercent() float64 {
	if r.PromptTokens <= 0 {
		return 0
	}
	return float64(r.CachedTokens) / float64(r.PromptTokens) * 100
}

// thinkingPercent is the share of output tokens spent on reasoning (thinking),
// as reported by providers that expose completion_tokens_details.reasoning_tokens.
// Some providers report reasoning tokens outside the completion count, so the
// share is clamped at 100%.
func (r requestRecord) thinkingPercent() float64 {
	if r.CompletionTokens <= 0 {
		return 0
	}
	pct := float64(r.ReasoningTokens) / float64(r.CompletionTokens) * 100
	if pct > 100 {
		return 100
	}
	return pct
}

func (r requestRecord) apiError() bool {
	return r.Err || r.Status < 200 || r.Status >= 300
}

// guardrailRefusal reports a request orr itself refused, or could not check and
// therefore refused. It never reached the provider, so it says nothing about
// that provider's health: counting it would convict a healthy provider of
// degradation for traffic it never served. An unavailable check in observe mode
// is not a refusal — the provider served the request and the client got the
// answer — so it stays in the provider's traffic.
func (r requestRecord) guardrailRefusal() bool {
	if r.GuardBlocked {
		return true
	}
	return r.GuardUnavailable && r.Status == 503
}

// clientAnswer reports an answered client request: a response the client
// actually received, on traffic the client sent, from a provider that served it.
// A benchmark ping is orr's own probe, a zero status is a request orr never
// answered, and a blocked or guardrail-refused request never reached a provider
// at all — none of them says anything about provider health. It is the shared
// entry predicate of the degradation watch.
func (r requestRecord) clientAnswer() bool {
	return r.Status != 0 && !r.Benchmark && !r.Blocked && !r.guardrailRefusal()
}

type diagnosticWindow struct {
	Total     int
	APIErrors int
	ToolReqs  int
	ToolErrs  int
}

type diagnosticsSnapshot struct {
	Windows []diagnosticWindow // 1m, 10m, 60m
}

func (d diagnosticsSnapshot) apiErrorRate(index int) float64 {
	if index < 0 || index >= len(d.Windows) {
		return -1
	}
	w := d.Windows[index]
	if w.Total == 0 {
		return -1
	}
	return float64(w.APIErrors) / float64(w.Total) * 100
}

func (d diagnosticsSnapshot) toolErrorRate(index int) float64 {
	if index < 0 || index >= len(d.Windows) {
		return -1
	}
	w := d.Windows[index]
	if w.ToolReqs == 0 {
		return -1
	}
	return float64(w.ToolErrs) / float64(w.ToolReqs) * 100
}

type persistedPin struct {
	Provider string    `json:"provider"`
	PinnedAt time.Time `json:"pinned_at"`
	Manual   bool      `json:"manual,omitempty"`
}

// benchmarkSample is one ping-pong round's measurement of a provider.
//
// These are kept per model and provider across benchmark runs and across
// restarts, because a single run cannot measure a provider well enough to rank
// it. Measured against this model's real providers, one run's median of three
// rounds still moves the selected provider on roughly a fifth of runs, while
// pooling five runs moves it on well under one in a hundred. Pooling is also
// the only way to get there inside the daily benchmark's deadline: enough
// rounds to be accurate in a single run takes far longer than the deadline
// allows, and running them concurrently measures the provider serving our own
// concurrent requests instead of the provider.
type benchmarkSample struct {
	Time   time.Time `json:"t"`
	TPS    float64   `json:"tps"`
	TTFTms float64   `json:"ttft_ms"`
}

// benchmarkSamplesPerProvider bounds the pool to the most recent rounds, which
// at providerTestRounds per run is about five runs' worth: enough to be stable,
// few enough that a provider that genuinely changes is re-ranked within a
// couple of runs. benchmarkSampleTTL drops samples too old to describe a
// provider at all.
const benchmarkSamplesPerProvider = 15
const benchmarkSampleTTL = 7 * 24 * time.Hour

type stats struct {
	// keyID is the scope this instance holds: the salted hash of the API key,
	// or "" for the instance's own key.
	keyID  string
	mu     sync.RWMutex
	saveMu sync.Mutex
	// virtualEditMu serializes this key's virtual alias edits through their
	// save/rollback, so a failed rollback cannot undo another edit's write.
	virtualEditMu    sync.Mutex
	records          []requestRecord
	metricsRecords   []requestRecord
	windowRecords    []requestRecord
	benchmarkSamples map[string]map[string][]benchmarkSample
	dailyCosts       map[string]float64
	dailyTokens      map[string]int64
	requestCount     uint64
	sessionCount     uint64
	observed         map[string]map[string]struct{}
	creditSpend      float64
	creditMonth      string
	budget           float64
	budgetReset      string
	providerPins     map[string]persistedPin
	benchmarkRuns    map[string]time.Time
	recoveryRuns     map[string]time.Time
	// benchmarkAborts is the last run per model that ended without measuring
	// anything. It is memory-only: a restart is itself a reason to try again.
	benchmarkAborts map[string]time.Time
	timeWeight      float64
	// degradation is the persisted watchdog switch. degradationSaved records
	// whether the database carried a value, so the .env default only seeds a
	// state the user has never toggled.
	degradation      bool
	degradationSaved bool
	// predictionTokens is the daily token volume the 'p' key last priced. Zero
	// means the choice has never been made, so the dashboard keeps its default
	// stop; the value is a view setting, but it outlives the process so a
	// restart keeps pricing the same day.
	predictionTokens int64
	// favorites is the models this key starred, in the order they were added.
	favorites []string
	// clientModels is the shortlist GET /v1/models is filtered to, in the order
	// it was built. Empty keeps the upstream passthrough.
	clientModels []string
	// virtualModels are this key's client-facing aliases, in creation order.
	virtualModels []virtualModel
	inFlight      int
	mutations     uint64
	// savedMutations is the mutations count at the last successful save, so a
	// scope with no traffic since then is skipped instead of rewriting its ring.
	savedMutations uint64
	now            func() time.Time
}

type statsSnapshot struct {
	Records             []requestRecord
	MetricsRecords      []requestRecord
	WindowRecords       []requestRecord
	DailyCosts          map[string]float64
	DailyTokens         map[string]int64
	RequestCount        uint64
	SessionRequestCount uint64
	Observed            map[string][]string
	Last                requestRecord
	HasLast             bool
	AverageTTFT         time.Duration
	AverageTPS          float64
	LatencyP50          time.Duration
	LatencyP95          time.Duration
	Diagnostics         diagnosticsSnapshot
	CreditSpend         float64
	CreditMonth         string
	Budget              float64
	BudgetReset         string
	InFlight            int
}

func newStats() *stats {
	return &stats{
		dailyCosts:       make(map[string]float64),
		dailyTokens:      make(map[string]int64),
		observed:         make(map[string]map[string]struct{}),
		providerPins:     make(map[string]persistedPin),
		benchmarkRuns:    make(map[string]time.Time),
		recoveryRuns:     make(map[string]time.Time),
		benchmarkAborts:  make(map[string]time.Time),
		benchmarkSamples: make(map[string]map[string][]benchmarkSample),
		timeWeight:       defaultBenchmarkTimeWeight,
		degradation:      true,
		now:              time.Now,
	}
}

// currentTimeWeight is the persisted speed/price exponent, which seeds the live
// value routing selects with on startup.
func (s *stats) currentTimeWeight() float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.timeWeight
}

func (s *stats) setTimeWeight(weight float64) {
	s.mu.Lock()
	s.timeWeight = clampTimeWeight(weight)
	s.mutations++
	s.mu.Unlock()
}

// degradationEnabled is the saved watchdog switch.
func (s *stats) degradationEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.degradation
}

func (s *stats) setDegradation(enabled bool) {
	s.mu.Lock()
	s.degradation = enabled
	s.degradationSaved = true
	s.mutations++
	s.mu.Unlock()
}

// currentPredictionTokens is the persisted daily token volume the 'p' key last
// priced, or zero when it has never been set.
func (s *stats) currentPredictionTokens() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.predictionTokens
}

func (s *stats) setPredictionTokens(tokens int64) {
	s.mu.Lock()
	s.predictionTokens = tokens
	s.mutations++
	s.mu.Unlock()
}

// favoritesSnapshot copies the key's starred models in the order they were added.
func (s *stats) favoritesSnapshot() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.favorites...)
}

// setFavorite adds model to the key's starred list or removes it, keeping the
// order the others were added in, and returns the resulting list. Re-starring an
// unstarred model moves it to the end, so the row reads as it was built.
func (s *stats) setFavorite(model string, favorite bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]string, 0, len(s.favorites)+1)
	for _, existing := range s.favorites {
		if existing != model {
			next = append(next, existing)
		}
	}
	if favorite {
		next = append(next, model)
	}
	s.favorites = next
	s.mutations++
	return append([]string(nil), next...)
}

// clientModelsSnapshot copies the key's client shortlist in the order it was
// built.
func (s *stats) clientModelsSnapshot() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.clientModels...)
}

// setClientModel adds model to the key's shortlist or removes it, keeping the
// order the others were added in, and returns the resulting list.
func (s *stats) setClientModel(model string, enabled bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]string, 0, len(s.clientModels)+1)
	for _, existing := range s.clientModels {
		if existing != model {
			next = append(next, existing)
		}
	}
	if enabled {
		next = append(next, model)
	}
	s.clientModels = next
	s.mutations++
	return append([]string(nil), next...)
}

// restoreClientModels puts back a previous shortlist after a failed save, so a
// write that could not be persisted leaves memory matching the database.
// clientModelPosition reports where model appears in the shortlist.
func (s *stats) clientModelPosition(model string) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i, existing := range s.clientModels {
		if existing == model {
			return i, true
		}
	}
	return -1, false
}

// rollbackClientModelEdit undoes only this edit's change to model in the client
// shortlist, restoring its previous position while preserving edits to other
// models. Callers serialize shortlist and alias edits on virtualEditMu.
func (s *stats) rollbackClientModelEdit(model string, previousIndex int, existed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]string, 0, len(s.clientModels)+1)
	for _, existing := range s.clientModels {
		if existing != model {
			kept = append(kept, existing)
		}
	}
	if existed {
		if previousIndex < 0 {
			previousIndex = 0
		}
		if previousIndex > len(kept) {
			previousIndex = len(kept)
		}
		kept = append(kept, "")
		copy(kept[previousIndex+1:], kept[previousIndex:])
		kept[previousIndex] = model
	}
	s.clientModels = kept
	s.mutations++
}

// virtualModelsSnapshot copies the key's virtual models in creation order.
func (s *stats) virtualModelsSnapshot() []virtualModel {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]virtualModel(nil), s.virtualModels...)
}

// virtualModel returns one alias by client-facing model id.
func (s *stats) virtualModel(model string) (virtualModel, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.virtualModels {
		if entry.Model == model {
			return entry, true
		}
	}
	return virtualModel{}, false
}

// setVirtualModel adds or updates one alias, keeping the creation order of the
// others and returning the resulting list.
func (s *stats) setVirtualModel(entry virtualModel) []virtualModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setVirtualModelLocked(entry)
}

func (s *stats) setVirtualModelLocked(entry virtualModel) []virtualModel {
	replaced := false
	for i := range s.virtualModels {
		if s.virtualModels[i].Model == entry.Model {
			s.virtualModels[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		s.virtualModels = append(s.virtualModels, entry)
	}
	s.mutations++
	return append([]virtualModel(nil), s.virtualModels...)
}

// updateVirtualModel replaces the alias named previous in place, or upserts by
// entry.Model when previous is empty. Renaming preserves the list position.
func (s *stats) updateVirtualModel(previous string, entry virtualModel) []virtualModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous != "" {
		for i := range s.virtualModels {
			if s.virtualModels[i].Model == previous {
				s.virtualModels[i] = entry
				s.mutations++
				return append([]virtualModel(nil), s.virtualModels...)
			}
		}
	}
	return s.setVirtualModelLocked(entry)
}

// renameAliasReferences keeps favorites and the client shortlist pointing at a
// renamed alias, and either moves the alias's persisted pin or drops it when
// the base model changed.
func (s *stats) renameAliasReferences(previous, next string, keepPin bool) {
	if previous == "" || next == "" || previous == next {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	if !keepPin {
		if _, ok := s.providerPins[previous]; ok {
			delete(s.providerPins, previous)
			changed = true
		}
		if _, ok := s.providerPins[next]; ok {
			delete(s.providerPins, next)
			changed = true
		}
	} else if pin, ok := s.providerPins[previous]; ok {
		delete(s.providerPins, previous)
		s.providerPins[next] = pin
		changed = true
	}
	replace := func(list []string) []string {
		for i, model := range list {
			if model == previous {
				list[i] = next
				changed = true
			}
		}
		return list
	}
	s.favorites = replace(s.favorites)
	s.clientModels = replace(s.clientModels)
	if changed {
		s.mutations++
	}
}

// pinForModel returns one model's persisted pin without copying the whole map.
func (s *stats) pinForModel(model string) (persistedPin, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pin, ok := s.providerPins[model]
	return pin, ok
}

// restoreAliasPin puts back one model's pin captured before a failed alias
// edit, leaving every other model's pin untouched.
func (s *stats) restoreAliasPin(model string, pin persistedPin, had bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if had {
		s.providerPins[model] = pin
	} else {
		delete(s.providerPins, model)
	}
	s.mutations++
}

// countModelInList counts how many entries in list name model.
func countModelInList(list []string, model string) int {
	count := 0
	for _, entry := range list {
		if entry == model {
			count++
		}
	}
	return count
}

// restoreRenamedReferences undoes only the previous→next replacement a failed
// rename performed in favorites and the client shortlist, preserving concurrent
// writes to other models.
func (s *stats) restoreRenamedReferences(previous, next string, favoriteCount, clientCount int) {
	revert := func(list []string, remaining int) []string {
		if remaining <= 0 {
			return list
		}
		for i, entry := range list {
			if entry == next && remaining > 0 {
				list[i] = previous
				remaining--
			}
		}
		return list
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.favorites = revert(s.favorites, favoriteCount)
	s.clientModels = revert(s.clientModels, clientCount)
	s.mutations++
}

// virtualModelAt returns one alias with its position in the list.
func (s *stats) virtualModelAt(model string) (virtualModel, int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i, entry := range s.virtualModels {
		if entry.Model == model {
			return entry, i, true
		}
	}
	return virtualModel{}, -1, false
}

func insertVirtualModelAt(list []virtualModel, entry virtualModel, index int) []virtualModel {
	if index < 0 {
		index = 0
	}
	if index > len(list) {
		index = len(list)
	}
	list = append(list, virtualModel{})
	copy(list[index+1:], list[index:])
	list[index] = entry
	return list
}

// rollbackVirtualModelEdit undoes only this edit's alias-list change after a
// failed save, leaving any alias another concurrent edit added or changed in
// place. Alias edits hold the key's virtualEditMu through save and rollback, so
// an entry matching newEntry can only be this edit's write.
func (s *stats) rollbackVirtualModelEdit(oldModel, newModel string, oldEntry virtualModel, oldIndex int, oldExisted bool, newEntry virtualModel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := false
	for i, entry := range s.virtualModels {
		if entry.Model == newModel && entry == newEntry {
			s.virtualModels = append(s.virtualModels[:i], s.virtualModels[i+1:]...)
			removed = true
			break
		}
	}
	if oldExisted {
		present := false
		for _, entry := range s.virtualModels {
			if entry.Model == oldModel {
				present = true
				break
			}
		}
		if !present {
			s.virtualModels = insertVirtualModelAt(s.virtualModels, oldEntry, oldIndex)
			removed = true
		}
	}
	if removed {
		s.mutations++
	}
}

// restoreDeletedVirtualModel puts back one alias after a failed delete, unless
// a concurrent edit already recreated it.
func (s *stats) restoreDeletedVirtualModel(entry virtualModel, index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.virtualModels {
		if existing.Model == entry.Model {
			return
		}
	}
	s.virtualModels = insertVirtualModelAt(s.virtualModels, entry, index)
	s.mutations++
}

// deleteVirtualModel removes one alias and returns the resulting list.
func (s *stats) deleteVirtualModel(model string) []virtualModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]virtualModel, 0, len(s.virtualModels))
	for _, entry := range s.virtualModels {
		if entry.Model != model {
			kept = append(kept, entry)
		}
	}
	if len(kept) != len(s.virtualModels) {
		s.virtualModels = kept
		s.mutations++
	}
	return append([]virtualModel(nil), s.virtualModels...)
}

func (s *stats) degradationValue() *bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.degradationSaved {
		return nil
	}
	value := s.degradation
	return &value
}

// seedDegradation applies the configured default only while the database has
// never recorded a toggle. A switch the user pressed is the last word, which is
// the same rule the speed/price stop follows.
func (s *stats) seedDegradation(value bool) {
	s.mu.Lock()
	if !s.degradationSaved {
		s.degradation = value
	}
	s.mu.Unlock()
}

// addBenchmarkSampleLocked appends one round's measurement to the model and
// provider's pool, dropping samples that are too old or beyond the cap. The
// caller holds s.mu.
func (s *stats) addBenchmarkSampleLocked(model, provider string, sample benchmarkSample) {
	if s.benchmarkSamples == nil {
		s.benchmarkSamples = make(map[string]map[string][]benchmarkSample)
	}
	if s.benchmarkSamples[model] == nil {
		s.benchmarkSamples[model] = make(map[string][]benchmarkSample)
	}
	cutoff := sample.Time.Add(-benchmarkSampleTTL)
	kept := make([]benchmarkSample, 0, benchmarkSamplesPerProvider)
	for _, existing := range s.benchmarkSamples[model][provider] {
		if !existing.Time.Before(cutoff) {
			kept = append(kept, existing)
		}
	}
	kept = append(kept, sample)
	if len(kept) > benchmarkSamplesPerProvider {
		kept = kept[len(kept)-benchmarkSamplesPerProvider:]
	}
	s.benchmarkSamples[model][provider] = kept
}

// benchmarkPool returns a copy of one model's pooled benchmark measurements.
func (s *stats) benchmarkPool(model string) map[string][]benchmarkSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pool := make(map[string][]benchmarkSample, len(s.benchmarkSamples[model]))
	for provider, samples := range s.benchmarkSamples[model] {
		pool[provider] = append([]benchmarkSample(nil), samples...)
	}
	return pool
}

// clearBenchmarkSamples forgets one provider's pooled rounds. The pool holds
// successes only, so once the provider itself answers with an error those
// successes describe a provider that no longer exists; keeping them would
// resurrect it in the next ranking the moment a test is cancelled rather than
// answered. A blocked provider's samples are not cleared here: the refusal
// list already excludes it, and its history is wanted back if the block lifts.
func (s *stats) clearBenchmarkSamples(model, provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	providers, ok := s.benchmarkSamples[model]
	if !ok {
		return
	}
	if _, ok := providers[provider]; !ok {
		return
	}
	delete(providers, provider)
	s.mutations++
}

func (s *stats) record(record requestRecord) {
	if record.Time.IsZero() {
		record.Time = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ingestLocked(record, record.Time)
	// Benchmark rounds also join the pool that ranking reads. Every provider
	// answers the identical ping, so these are the only measurements comparable
	// across providers.
	if !record.apiError() && record.Model != "" && record.Provider != "" && record.Benchmark && record.TTFT > 0 {
		if tps := record.benchmarkThroughput(); tps > 0 {
			s.addBenchmarkSampleLocked(record.Model, record.Provider, benchmarkSample{
				Time:   record.Time,
				TPS:    tps,
				TTFTms: float64(record.TTFT.Microseconds()) / 1000,
			})
		}
	}
	day := record.Time.Local().Format(time.DateOnly)
	s.dailyCosts[day] += record.Cost
	if record.PromptTokens > 0 {
		s.dailyTokens[day] += int64(record.PromptTokens)
	}
	if record.CompletionTokens > 0 {
		s.dailyTokens[day] += int64(record.CompletionTokens)
	}
	// Benchmark pings are orr's own probes, not client requests: they count in
	// spend and tokens, but the request counters describe what the client sent.
	if !record.Benchmark {
		s.requestCount++
		s.sessionCount++
	}
	s.mutations++
}

// ingestLocked appends one record to the three request rings and folds its
// provider into the observed index, then trims the rings. It is the single
// append path shared by the request path and the restart restore, so the rings
// and their retention cannot drift apart. at is the record's own time on the
// request path (the prune keys its cutoffs to it) and the load clock on restore.
// The caller holds s.mu and owns the counters, the daily aggregation, and the
// benchmark pooling that are not part of the rings.
func (s *stats) ingestLocked(record requestRecord, at time.Time) {
	// The ring grows to its cap plus one prune margin and is trimmed in
	// pruneRingsLocked, exactly like the sibling rings below. A hard cap here
	// would shift the whole slice on every append once full — an O(cap) memmove
	// per request — for no benefit, since the amortized trim keeps the same
	// effective bound.
	s.records = append(s.records, record)
	if !record.apiError() && record.Model != "" && record.Provider != "" {
		s.metricsRecords = append(s.metricsRecords, record)
	}
	s.windowRecords = append(s.windowRecords, record)
	if record.Model != "" && record.Provider != "" {
		models := []string{record.Model}
		if route := record.routingModel(); route != "" && route != record.Model {
			models = append(models, route)
		}
		for _, model := range models {
			providers := s.observed[model]
			if providers == nil {
				providers = make(map[string]struct{})
				s.observed[model] = providers
			}
			providers[record.Provider] = struct{}{}
		}
	}
	s.pruneRingsLocked(at)
}

// pruneRingsLocked trims each ring to its retention and cap, but only once the
// ring has grown past its cap by the slack margin: a prune scans the whole ring,
// so the slack amortizes that scan over the appends that refill it. The caller
// holds s.mu.
func (s *stats) pruneRingsLocked(now time.Time) {
	if len(s.records) > maxRequestRecords+maxRequestRecords/recordPruneMarginDivisor {
		s.records = pruneRecords(s.records, now.Add(-logRetention), maxRequestRecords)
	}
	if len(s.metricsRecords) > maxMetricsRecords+maxMetricsRecords/recordPruneMarginDivisor {
		s.metricsRecords = pruneRecords(s.metricsRecords, now.Add(-measuredMetricsTTL), maxMetricsRecords)
	}
	if len(s.windowRecords) > maxWindowRecords+maxWindowRecords/recordPruneMarginDivisor {
		s.windowRecords = pruneRecords(s.windowRecords, now.Add(-spendWindowRetention), maxWindowRecords)
	}
}

// pruneRecords keeps the records not older than cutoff, capped at cap entries.
func pruneRecords(records []requestRecord, cutoff time.Time, cap int) []requestRecord {
	kept := records[:0]
	for _, sample := range records {
		if !sample.Time.Before(cutoff) {
			kept = append(kept, sample)
		}
	}
	if len(kept) > cap {
		// Drop the oldest in place; a fresh slice would allocate the ring on every prune.
		copy(records[:cap], kept[len(kept)-cap:])
		kept = records[:cap]
	}
	return kept
}

// providerAPIErrorRates reports each provider's recent client-traffic API error
// share for model, keyed by provider tag, over the same window the dashboard's
// performance table shows.
//
// Benchmark rounds are excluded, not because a failed ping is uninformative but
// because it is already spent: a round that answers with an error fails its own
// run, where the result is an error and the pooled history is cleared, so the
// provider cannot hold the pin from that measurement. Counting the same round in
// this window only extends that verdict: one bad probe would veto every later
// run for half an hour even after the provider answered its pings cleanly, which
// is how the cheapest fast provider loses the pin to a provider that merely
// probes well. A run that still reaches its two-of-three quorum with one failed
// round is treated the same way: the quorum exists to tolerate one straggling
// round — a 429 or a timeout while probing is not a verdict about the provider's
// health — so a partial failure ranks the answered rounds and leaves the client
// error window alone.
//
// Account-policy refusals are excluded because they are routing restrictions,
// not provider health failures; the separate blocked-provider state handles
// them. Only answered records count, on either side of the ratio: a request with no
// response status was cancelled by orr itself — the benchmark gate's
// deadline, a client disconnect — and says nothing about the provider.
func providerAPIErrorRates(records []requestRecord, model string, now time.Time) map[string]float64 {
	cutoff := now.Add(-measuredMetricsTTL)
	totals := make(map[string]int)
	errs := make(map[string]int)
	for _, r := range records {
		if r.Model != model || r.Provider == "" || r.Time.Before(cutoff) || r.Status == 0 || r.Blocked || r.Benchmark {
			continue
		}
		totals[r.Provider]++
		if r.apiError() {
			errs[r.Provider]++
		}
	}
	if len(totals) == 0 {
		return nil
	}
	rates := make(map[string]float64, len(totals))
	for provider, total := range totals {
		rates[provider] = float64(errs[provider]) / float64(total)
	}
	return rates
}

func (s *stats) beginRequest() {
	s.mu.Lock()
	s.inFlight++
	s.mutations++
	s.mu.Unlock()
}

func (s *stats) endRequest() {
	s.mu.Lock()
	s.inFlight--
	if s.inFlight < 0 {
		s.inFlight = 0
	} else {
		s.mutations++
	}
	s.mu.Unlock()
}

// telemetry returns the retained request count and spend this scope's log
// holds. It reads the ring under the lock without copying it, because the keys
// list needs only those two sums, not the rows.
func (s *stats) telemetry() (uint64, float64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count uint64
	var spend float64
	for i := range s.records {
		count++
		spend += s.records[i].Cost
	}
	return count, spend
}

// guardrailRecords returns this scope's records that carry a guardrail verdict,
// scanning without copying the ring. Verdicts are rare, so the copy is bounded
// by the number of verdicts, not by the retained log.
func (s *stats) guardrailRecords() []requestRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []requestRecord
	for _, record := range s.records {
		if record.GuardPhase != "" && (record.GuardBlocked || record.GuardObserved || record.GuardUnavailable) {
			out = append(out, record)
		}
	}
	return out
}

// measurementRecords returns this scope's measurement rings filtered to one
// model: the metrics records mTp/mLAT read and the window records mApi/mTool
// read. It is the per-key input to statsSet.measurementSnapshot, copying only the
// records that matter rather than the whole ring.
func (s *stats) measurementRecords(model string) (metrics, window []requestRecord) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, record := range s.metricsRecords {
		if record.routingModel() == model {
			metrics = append(metrics, record)
		}
	}
	for _, record := range s.windowRecords {
		if record.routingModel() == model {
			window = append(window, record)
		}
	}
	return metrics, window
}

func (s *stats) snapshot() statsSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := statsSnapshot{
		Records:             append([]requestRecord(nil), s.records...),
		MetricsRecords:      append([]requestRecord(nil), s.metricsRecords...),
		WindowRecords:       append([]requestRecord(nil), s.windowRecords...),
		DailyCosts:          make(map[string]float64, len(s.dailyCosts)),
		DailyTokens:         make(map[string]int64, len(s.dailyTokens)),
		RequestCount:        s.requestCount,
		SessionRequestCount: s.sessionCount,
		Observed:            make(map[string][]string, len(s.observed)),
		CreditSpend:         s.creditSpend,
		CreditMonth:         s.creditMonth,
		Budget:              s.budget,
		BudgetReset:         s.budgetReset,
		InFlight:            s.inFlight,
		Diagnostics: diagnosticsSnapshot{
			Windows: make([]diagnosticWindow, len(diagnosticWindows)),
		},
	}
	for day, cost := range s.dailyCosts {
		snap.DailyCosts[day] = cost
	}
	for day, tokens := range s.dailyTokens {
		snap.DailyTokens[day] = tokens
	}
	for model, providers := range s.observed {
		for provider := range providers {
			snap.Observed[model] = append(snap.Observed[model], provider)
		}
		sort.Strings(snap.Observed[model])
	}
	if len(s.records) == 0 {
		return snap
	}
	snap.HasLast = true
	snap.Last = s.records[len(s.records)-1]
	latencies := make([]time.Duration, 0, len(s.records))
	var ttftTotal time.Duration
	var ttftCount int
	var tpsTotal float64
	var tpsCount int
	now := s.now()
	for _, record := range s.records {
		latencies = append(latencies, record.Duration)
		if record.TTFT > 0 {
			ttftTotal += record.TTFT
			ttftCount++
		}
		if tps := record.tokensPerSecond(); tps > 0 {
			tpsTotal += tps
			tpsCount++
		}
	}
	// Diagnostic windows are computed from the dedicated window ring so busy
	// proxies do not undercount the 60m window.
	for _, record := range s.windowRecords {
		for i, window := range diagnosticWindows {
			if !record.Time.Before(now.Add(-window)) {
				snap.Diagnostics.Windows[i].Total++
				if record.apiError() {
					snap.Diagnostics.Windows[i].APIErrors++
				}
				if record.ToolCalls > 0 {
					snap.Diagnostics.Windows[i].ToolReqs++
					if record.apiError() {
						snap.Diagnostics.Windows[i].ToolErrs++
					}
				}
			}
		}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	snap.LatencyP50 = percentile(latencies, .50)
	snap.LatencyP95 = percentile(latencies, .95)
	if ttftCount > 0 {
		snap.AverageTTFT = ttftTotal / time.Duration(ttftCount)
	}
	if tpsCount > 0 {
		snap.AverageTPS = tpsTotal / float64(tpsCount)
	}
	return snap
}

func percentile(values []time.Duration, p float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	index := int(math.Ceil(float64(len(values))*p)) - 1
	if index < 0 {
		index = 0
	}
	return values[index]
}

func (s *stats) save(db *store.Store) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.saveLocked(db)
}

// saveWithRollback holds saveMu across the save and a failed save's rollback,
// so no other writer can snapshot and persist the state the rollback undoes.
func (s *stats) saveWithRollback(db *store.Store, rollback func()) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if err := s.saveLocked(db); err != nil {
		if rollback != nil {
			rollback()
		}
		return err
	}
	return nil
}

func (s *stats) saveLocked(db *store.Store) error {
	s.mu.RLock()
	mutations := s.mutations
	if mutations == s.savedMutations {
		// Nothing changed since the last save: rewriting the whole ring would be
		// pure I/O. A scope that served no traffic and had no setting change has
		// nothing new to persist.
		s.mu.RUnlock()
		return nil
	}
	snapshot := store.Stats{
		KeyID:            s.keyID,
		DailyCosts:       make(map[string]float64, len(s.dailyCosts)),
		DailyTokens:      make(map[string]int64, len(s.dailyTokens)),
		RequestCount:     s.requestCount,
		SessionCount:     s.sessionCount,
		CreditSpend:      s.creditSpend,
		CreditMonth:      s.creditMonth,
		Budget:           s.budget,
		BudgetReset:      s.budgetReset,
		ProviderPins:     make(map[string]store.Pin, len(s.providerPins)),
		BenchmarkRuns:    make(map[string]time.Time, len(s.benchmarkRuns)),
		RecoveryRuns:     make(map[string]time.Time, len(s.recoveryRuns)),
		BenchmarkSamples: make(map[string]map[string][]store.Sample, len(s.benchmarkSamples)),
		Requests:         make([]store.RequestRecord, len(s.records)),
		Favorites:        append([]string(nil), s.favorites...),
		ClientModels:     append([]string(nil), s.clientModels...),
		VirtualModels:    toStoreVirtualModels(s.virtualModels),
	}
	for i, record := range s.records {
		stored := toStoreRecord(record)
		// File each record under the scope that owns it. An unclaimed key is
		// served by the default scope, so its record must carry that scope's id:
		// SaveStats deletes by the scope's id, and a record left under the
		// unclaimed key's own hash would never be cleared, so every save would
		// re-insert it and request_records would grow without bound.
		stored.KeyID = s.keyID
		snapshot.Requests[i] = stored
	}
	timeWeight := s.timeWeight
	snapshot.TimeWeight = &timeWeight
	predictionTokens := s.predictionTokens
	snapshot.PredictionTokens = &predictionTokens
	// Only a switch the user actually toggled is saved. Writing the seeded value
	// on every save would freeze it in the database on the first run and make
	// ORR_DEGRADATION unchangeable from then on.
	if s.degradationSaved {
		degradation := s.degradation
		snapshot.Degradation = &degradation
	}
	for day, cost := range s.dailyCosts {
		snapshot.DailyCosts[day] = cost
	}
	for day, tokens := range s.dailyTokens {
		snapshot.DailyTokens[day] = tokens
	}
	for model, pin := range s.providerPins {
		snapshot.ProviderPins[model] = store.Pin{Provider: pin.Provider, PinnedAt: pin.PinnedAt, Manual: pin.Manual}
	}
	for model, ranAt := range s.benchmarkRuns {
		snapshot.BenchmarkRuns[model] = ranAt
	}
	for model, ranAt := range s.recoveryRuns {
		snapshot.RecoveryRuns[model] = ranAt
	}
	for model, providers := range s.benchmarkSamples {
		pool := make(map[string][]store.Sample, len(providers))
		for provider, samples := range providers {
			converted := make([]store.Sample, len(samples))
			for i, sample := range samples {
				converted[i] = store.Sample{Time: sample.Time, TPS: sample.TPS, TTFTMs: sample.TTFTms}
			}
			pool[provider] = converted
		}
		snapshot.BenchmarkSamples[model] = pool
	}
	s.mu.RUnlock()

	if err := db.SaveStats(snapshot); err != nil {
		return fmt.Errorf("save stats: %w", err)
	}
	s.savedMutations = mutations
	return nil
}

func (s *stats) load(db *store.Store) error {
	saved, err := db.LoadStatsForKey(s.keyID)
	if err != nil {
		return fmt.Errorf("load stats: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dailyCosts = saved.DailyCosts
	if s.dailyCosts == nil {
		s.dailyCosts = make(map[string]float64)
	}
	s.dailyTokens = saved.DailyTokens
	if s.dailyTokens == nil {
		s.dailyTokens = make(map[string]int64)
	}
	s.requestCount = saved.RequestCount
	s.sessionCount = saved.SessionCount
	s.creditMonth = saved.CreditMonth
	if saved.CreditMonth == s.now().Local().Format("2006-01") {
		s.creditSpend = saved.CreditSpend
	} else {
		s.creditSpend = 0
		s.creditMonth = ""
	}
	s.budget = saved.Budget
	s.budgetReset = saved.BudgetReset
	s.providerPins = make(map[string]persistedPin, len(saved.ProviderPins))
	for model, pin := range saved.ProviderPins {
		s.providerPins[model] = persistedPin{Provider: pin.Provider, PinnedAt: pin.PinnedAt, Manual: pin.Manual}
	}
	s.benchmarkRuns = saved.BenchmarkRuns
	if s.benchmarkRuns == nil {
		s.benchmarkRuns = make(map[string]time.Time)
	}
	s.recoveryRuns = saved.RecoveryRuns
	if s.recoveryRuns == nil {
		s.recoveryRuns = make(map[string]time.Time)
	}
	// A recovery cooldown is read through a 30-second window, so anything older
	// than a day describes a failure that cannot recur; dropping it keeps the
	// database from accumulating one timestamp per model forever.
	recoveryCutoff := s.now().Add(-24 * time.Hour)
	for model, last := range s.recoveryRuns {
		if last.Before(recoveryCutoff) {
			delete(s.recoveryRuns, model)
		}
	}
	// Restore the benchmark pool, dropping samples that have aged out while
	// the proxy was not running.
	s.benchmarkSamples = make(map[string]map[string][]benchmarkSample, len(saved.BenchmarkSamples))
	cutoff := s.now().Add(-benchmarkSampleTTL)
	for model, providers := range saved.BenchmarkSamples {
		for provider, samples := range providers {
			kept := make([]benchmarkSample, 0, len(samples))
			for _, sample := range samples {
				if sample.Time.Before(cutoff) || sample.TPS <= 0 {
					continue
				}
				kept = append(kept, benchmarkSample{Time: sample.Time, TPS: sample.TPS, TTFTms: sample.TTFTMs})
			}
			if len(kept) == 0 {
				continue
			}
			if len(kept) > benchmarkSamplesPerProvider {
				kept = kept[len(kept)-benchmarkSamplesPerProvider:]
			}
			if s.benchmarkSamples[model] == nil {
				s.benchmarkSamples[model] = make(map[string][]benchmarkSample)
			}
			s.benchmarkSamples[model][provider] = kept
		}
	}
	// An absent value keeps the default; a present one is clamped into the
	// slider's range, so a hand-edited database cannot land the control on a
	// value it cannot be moved back from.
	if saved.TimeWeight != nil {
		s.timeWeight = clampTimeWeight(*saved.TimeWeight)
	}
	if saved.Degradation != nil {
		s.degradation = *saved.Degradation
		s.degradationSaved = true
	}
	if saved.PredictionTokens != nil {
		s.predictionTokens = *saved.PredictionTokens
	}
	s.favorites = append([]string(nil), saved.Favorites...)
	s.clientModels = append([]string(nil), saved.ClientModels...)
	s.virtualModels = fromStoreVirtualModels(saved.VirtualModels)
	records := make([]requestRecord, len(saved.Requests))
	for i, record := range saved.Requests {
		records[i] = fromStoreRecord(record)
	}
	s.restoreRecordsLocked(records)
	return nil
}

// toStoreRecord maps a live record to its persisted form. The two structs are
// kept apart so the request record can carry the machine-only routing fields
// (RateLimited, ProviderUnavailable) that must never reach the database. The
// verdict's judged sample and label do reach it: the Guardrails page rebuilds
// its rows from the stored records, and a restored infraction without them
// would expand to an empty panel.
func toStoreRecord(record requestRecord) store.RequestRecord {
	return store.RequestRecord{
		KeyID:            record.KeyID,
		Time:             record.Time,
		Method:           record.Method,
		Path:             record.Path,
		Model:            record.Model,
		RouteModel:       record.RouteModel,
		Provider:         record.Provider,
		Status:           record.Status,
		Duration:         record.Duration,
		TTFT:             record.TTFT,
		PromptTokens:     record.PromptTokens,
		CompletionTokens: record.CompletionTokens,
		ReasoningTokens:  record.ReasoningTokens,
		ReasoningEffort:  record.ReasoningEffort,
		CachedTokens:     record.CachedTokens,
		CacheWriteTokens: record.CacheWriteTokens,
		Cost:             record.Cost,
		Err:              record.Err,
		ToolCalls:        record.ToolCalls,
		Benchmark:        record.Benchmark,
		Blocked:          record.Blocked,
		BlockedReason:    record.BlockedReason,
		Loop:             record.Loop,
		LoopAborted:      record.LoopAborted,
		LoopRecovered:    record.LoopRecovered,
		LoopPeriod:       record.LoopPeriod,
		LoopRepeat:       record.LoopRepeat,
		GuardPhase:       record.GuardPhase,
		GuardRail:        record.GuardRail,
		GuardText:        record.GuardText,
		GuardLabel:       record.GuardLabel,
		GuardFP:          record.GuardFP,
		GuardBlocked:     record.GuardBlocked,
		GuardObserved:    record.GuardObserved,
		GuardUnavailable: record.GuardUnavailable,
		GuardSkipped:     record.GuardSkipped,
		GuardModel:       record.GuardModel,
		GuardNonModel:    record.GuardNonModel,
	}
}

func fromStoreRecord(record store.RequestRecord) requestRecord {
	return requestRecord{
		KeyID:            record.KeyID,
		Time:             record.Time,
		Method:           record.Method,
		Path:             record.Path,
		Model:            record.Model,
		RouteModel:       record.RouteModel,
		Provider:         record.Provider,
		Status:           record.Status,
		Duration:         record.Duration,
		TTFT:             record.TTFT,
		PromptTokens:     record.PromptTokens,
		CompletionTokens: record.CompletionTokens,
		ReasoningTokens:  record.ReasoningTokens,
		ReasoningEffort:  record.ReasoningEffort,
		CachedTokens:     record.CachedTokens,
		CacheWriteTokens: record.CacheWriteTokens,
		Cost:             record.Cost,
		Err:              record.Err,
		ToolCalls:        record.ToolCalls,
		Benchmark:        record.Benchmark,
		Blocked:          record.Blocked,
		BlockedReason:    record.BlockedReason,
		Loop:             record.Loop,
		LoopAborted:      record.LoopAborted,
		LoopRecovered:    record.LoopRecovered,
		LoopPeriod:       record.LoopPeriod,
		LoopRepeat:       record.LoopRepeat,
		GuardPhase:       record.GuardPhase,
		GuardRail:        record.GuardRail,
		GuardText:        record.GuardText,
		GuardLabel:       record.GuardLabel,
		GuardFP:          record.GuardFP,
		GuardBlocked:     record.GuardBlocked,
		GuardObserved:    record.GuardObserved,
		GuardUnavailable: record.GuardUnavailable,
		GuardSkipped:     record.GuardSkipped,
		GuardModel:       record.GuardModel,
		GuardNonModel:    record.GuardNonModel,
	}
}

// restoreRecordsLocked rebuilds the three request rings and the observed-provider
// index from the persisted log. The rings all derive from the same records, so
// restoring only the log would still leave the measured metrics and the spend
// windows empty after a restart. It deliberately touches nothing that is already
// persisted on its own — the daily totals, the counters, and the benchmark pool
// are not re-applied here, or a restart would double them. The caller holds s.mu.
func (s *stats) restoreRecordsLocked(records []requestRecord) {
	s.records = nil
	s.metricsRecords = nil
	s.windowRecords = nil
	s.observed = make(map[string]map[string]struct{})
	now := s.now()
	for _, record := range records {
		s.ingestLocked(record, now)
	}
}

// setPin records a provider pin in the key's scope. at is when the choice was
// made and zero means now; manual marks the user's own choice, which never
// moves on its own.
func (s *stats) setPin(model, provider string, at time.Time, manual bool) {
	if model == "" || provider == "" {
		return
	}
	if at.IsZero() {
		at = s.now()
	}
	s.mu.Lock()
	s.providerPins[model] = persistedPin{Provider: provider, PinnedAt: at, Manual: manual}
	s.mutations++
	s.mu.Unlock()
}

// clearPin removes a pin from the key's scope whether it was manual or not.
func (s *stats) clearPin(model string) {
	if model == "" {
		return
	}
	s.mu.Lock()
	delete(s.providerPins, model)
	s.mutations++
	s.mu.Unlock()
}

// setAutoPin records an automatic pin made now, as routing's own choice.
func (s *stats) setAutoPin(model, provider string) {
	s.setPin(model, provider, s.now(), false)
}

// setManualPin records the user's own provider choice in the key's scope.
func (s *stats) setManualPin(model, provider string) {
	s.setPin(model, provider, s.now(), true)
}

func (s *stats) setAutoPinAt(model, provider string, pinnedAt time.Time) {
	s.setPin(model, provider, pinnedAt, false)
}

func (s *stats) clearAutoPin(model string) {
	s.clearPin(model)
}

func (s *stats) benchmarkRanToday(model string, now time.Time) bool {
	if model == "" {
		return false
	}
	s.mu.RLock()
	last := s.benchmarkRuns[model]
	s.mu.RUnlock()
	return !last.IsZero() && last.Local().Format(time.DateOnly) == now.Local().Format(time.DateOnly)
}

// benchmarkedWithin reports whether model was benchmarked inside window. It is
// what the startup warm-up asks: a fresh process holds no measurements of its
// own, so a run minutes before the restart still leaves the routing pane and the
// pin resting on data this process has never seen. A latch ahead of the wall
// clock — a timestamp written before the clock was stepped back — is stale, not
// fresh: its negative age would otherwise sit inside every window until the
// clock caught up.
func (s *stats) benchmarkedWithin(model string, now time.Time, window time.Duration) bool {
	if model == "" || window <= 0 {
		return false
	}
	s.mu.RLock()
	last := s.benchmarkRuns[model]
	s.mu.RUnlock()
	return !last.IsZero() && !last.After(now) && now.Sub(last) < window
}

func (s *stats) markBenchmarkRun(model string, now time.Time) {
	if model == "" || now.IsZero() {
		return
	}
	s.mu.Lock()
	s.benchmarkRuns[model] = now
	delete(s.benchmarkAborts, model)
	s.mutations++
	s.mu.Unlock()
}

// benchmarkAbortedWithin reports whether model's last run ended without a usable
// catalog inside window. It is the abort floor: a failure is retried
// on it instead of on the freshness window, which would hide the model from
// measurement for five minutes over a one-minute outage.
func (s *stats) benchmarkAbortedWithin(model string, now time.Time, window time.Duration) bool {
	if model == "" || window <= 0 {
		return false
	}
	s.mu.RLock()
	last := s.benchmarkAborts[model]
	s.mu.RUnlock()
	return !last.IsZero() && !last.After(now) && now.Sub(last) < window
}

// markBenchmarkAbort records a run that measured nothing. It deliberately leaves
// the freshness record alone: an aborted run is not evidence that a real
// measurement got younger, and deleting it would let an abort pull the next run
// forward into the five-minute window. A real run supersedes the abort through
// markBenchmarkRun.
func (s *stats) markBenchmarkAbort(model string, now time.Time) {
	if model == "" || now.IsZero() {
		return
	}
	s.mu.Lock()
	s.benchmarkAborts[model] = now
	s.mutations++
	s.mu.Unlock()
}

// recoveryLastRun reports when a provider-recovery benchmark last ran for model.
// A timestamp ahead of the wall clock — written before the clock was stepped
// back — is reported as zero rather than as a cooldown that outlives the
// failure it belongs to.
func (s *stats) recoveryLastRun(model string) time.Time {
	if model == "" {
		return time.Time{}
	}
	s.mu.RLock()
	last := s.recoveryRuns[model]
	s.mu.RUnlock()
	if last.After(s.now()) {
		return time.Time{}
	}
	return last
}

func (s *stats) markRecoveryRun(model string, now time.Time) {
	if model == "" || now.IsZero() {
		return
	}
	s.mu.Lock()
	s.recoveryRuns[model] = now
	s.mutations++
	s.mu.Unlock()
}

func (s *stats) providerPinsSnapshot() map[string]persistedPin {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pins := make(map[string]persistedPin, len(s.providerPins))
	for model, pin := range s.providerPins {
		pins[model] = pin
	}
	return pins
}

// updateKeyInfo applies one key poll. usagePolled says whether the response
// carried usage_monthly: the cap updates either way, but spend keeps its last
// polled value only while the billing cycle it was polled in still stands. A
// payload that names a different reset starts a new cycle, so the old figure
// belongs to the old cycle and is dropped in favour of the local fallback; an
// answer that omits usage then cannot present a zero the key never reported.
func (s *stats) updateKeyInfo(usageMonthly float64, usagePolled bool, budget float64, reset string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cycleChanged := reset != "" && reset != s.budgetReset
	if reset != "" {
		s.budgetReset = reset
	}
	s.budget = budget
	switch {
	case usagePolled:
		s.creditSpend = usageMonthly
		s.creditMonth = creditMonthFor(reset, s.now())
	case cycleChanged:
		s.creditSpend = 0
		s.creditMonth = ""
	}
	s.mutations++
}

// creditMonthFor derives the billing-cycle month from the OpenRouter
// limit_reset timestamp when it can be parsed, falling back to the calendar
// month of now for non-timestamp values such as "monthly".
func creditMonthFor(reset string, now time.Time) string {
	if t, err := time.Parse(time.RFC3339, reset); err == nil {
		return t.Local().Format("2006-01")
	}
	return now.Local().Format("2006-01")
}

// mutationsCount reports how many times the stats changed, so consumers can
// skip recomputing snapshots when nothing new arrived.
func (s *stats) mutationsCount() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mutations
}

func monthSpend(daily map[string]float64, now time.Time) float64 {
	prefix := now.Local().Format("2006-01-")
	var total float64
	for day, cost := range daily {
		if len(day) >= len(prefix) && day[:len(prefix)] == prefix {
			total += cost
		}
	}
	return total
}
