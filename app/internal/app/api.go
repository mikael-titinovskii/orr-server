package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/guardrail"
	"github.com/mikael-titinovskii/orr-server/internal/store"
)

type managementAPI struct {
	p      *proxy
	mu     sync.Mutex
	jobs   []apiJob
	nextID uint64
	closed bool
	wg     sync.WaitGroup
	// authMu guards the pending Dex sign-ins, held by their state token.
	authMu     sync.Mutex
	authStates map[string]time.Time
	// dexMu guards the cached discovery of the provider's endpoints.
	dexMu       sync.Mutex
	dexCache    dexEndpoints
	dexCacheExp time.Time
	// signInMu guards the per-address password sign-in limiter, which slows
	// password guessing and keeps a flood of bcrypt comparisons — each an
	// unauthenticated request — from stalling the proxy for every tenant.
	signInMu       sync.Mutex
	signInAttempts map[string]signInAttempt
	// benchmarkCooldownUntil records, per model, when a settled whole-model
	// benchmark stops blocking another Test all. Guarded by mu, like jobs.
	benchmarkCooldownUntil map[string]time.Time
	// modelsPageMu guards the lazily built Models-page histories: provider counts
	// from the community archive and OpenRouter's daily token share.
	modelsPageMu sync.Mutex
	modelsPage   *modelsPageData
}

type apiJob struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Model string `json:"model"`
	// RealModel is the base model captured when the job was submitted, so an
	// alias renamed, repointed, or deleted mid-run cannot change the job's
	// identity or cooldown key.
	RealModel string `json:"-"`
	// KeyID is the key scope that asked for the job. Two people testing the
	// same model are distinct jobs, and only the owner may read one.
	KeyID string `json:"-"`
	// Provider narrows a benchmark to one endpoint, which is the dashboard's
	// single-provider test; empty means every provider of the model.
	Provider   string     `json:"provider,omitempty"`
	Status     string     `json:"status"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Error      *string    `json:"error"`
}

type apiModel struct {
	ID             string   `json:"id"`
	Order          []string `json:"order"`
	Providers      []string `json:"providers"`
	ActiveProvider *string  `json:"active_provider"`
	ManualPin      *string  `json:"manual_pin"`
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalMeasurement(v float64) *float64 {
	if v <= 0 {
		return nil
	}
	return &v
}

func (a *managementAPI) model(keyID, id string) apiModel {
	return a.modelWith(keyID, id, a.p.keyStats(keyID).snapshot())
}

// modelWith is model against a snapshot the caller already took. Listing every
// model copies the key's stats once through a snapshot, not once per model: a
// catalog of hundreds of models would otherwise copy the whole log that many
// times for one request.
func (a *managementAPI) modelWith(keyID, id string, snap statsSnapshot) apiModel {
	cfg, _ := a.p.routing.configFor(keyID, id)
	manual := ""
	if provider, isManual := a.p.routing.pinInfoFor(keyID, id); isManual {
		manual = provider
	}
	return apiModel{ID: id, Order: append([]string{}, cfg.Order...),
		Providers:      append([]string{}, a.p.routing.providersFor(keyID, id, snap.Observed[id])...),
		ActiveProvider: optionalString(a.p.routing.activeFor(keyID, id, snap.Observed[id])),
		ManualPin:      optionalString(manual)}
}

func apiJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// route describes one management endpoint: the methods it accepts, whether it
// needs a signed-in user, and how it is served. A model-scoped route carries a
// modelHandler instead of a handler and is dispatched after the shared model and
// key validation below.
type route struct {
	methods      string
	needsSession bool
	handler      func(*managementAPI, http.ResponseWriter, *http.Request)
	modelHandler func(*managementAPI, http.ResponseWriter, *http.Request, string, string)
}

// jobsRoute serves the one prefix resource, /api/v2/jobs/<id>.
var jobsRoute = route{methods: "GET", needsSession: true, handler: (*managementAPI).serveJobStatus}

// managementRoutes is the dispatcher's whole surface. A path absent here is a
// 404, so a new read cannot be served without an explicit method set and
// tenancy decision, and the 404/405 answers stay uniform.
var managementRoutes = map[string]route{
	"stats":            {methods: "GET", needsSession: true, handler: (*managementAPI).serveStats},
	"user-stats":       {methods: "GET", needsSession: true, handler: (*managementAPI).serveUserStats},
	"models":           {methods: "GET", needsSession: true, handler: (*managementAPI).serveModels},
	"models/catalog":   {methods: "GET", needsSession: true, handler: (*managementAPI).serveModelCatalog},
	"models/refresh":   {methods: "POST", needsSession: true, handler: (*managementAPI).serveModelsRefresh},
	"log":              {methods: "GET", needsSession: true, handler: (*managementAPI).serveLog},
	"log/summary":      {methods: "GET", needsSession: true, handler: (*managementAPI).serveLogSummary},
	"expenses":         {methods: "GET", needsSession: true, handler: (*managementAPI).serveExpenses},
	"routing":          {methods: "GET", needsSession: true, handler: (*managementAPI).serveRouting},
	"active-models":    {methods: "GET", needsSession: true, handler: (*managementAPI).serveActiveModels},
	"keys":             {methods: "GET, PUT, DELETE", needsSession: true, handler: (*managementAPI).serveKeys},
	"keys/claim":       {methods: "POST", needsSession: true, handler: (*managementAPI).claimKey},
	"session":          {methods: "GET, POST, DELETE", handler: (*managementAPI).serveSession},
	"auth":             {methods: "GET", handler: (*managementAPI).serveAuthConfig},
	"auth/login":       {methods: "GET", handler: (*managementAPI).serveAuthLogin},
	"auth/callback":    {methods: "GET", handler: (*managementAPI).serveAuthCallback},
	"weight":           {methods: "PUT", needsSession: true, handler: (*managementAPI).serveWeight},
	"degradation":      {methods: "GET, PUT", needsSession: true, handler: (*managementAPI).serveDegradation},
	"favorites":        {methods: "PUT", needsSession: true, handler: (*managementAPI).serveFavorites},
	"client-models":    {methods: "GET, PUT", needsSession: true, handler: (*managementAPI).serveClientModels},
	"virtual-models":   {methods: "GET, PUT, DELETE", needsSession: true, handler: (*managementAPI).serveVirtualModels},
	"guardrails":       {methods: "GET", needsSession: true, handler: (*managementAPI).serveGuardrails},
	"rulesets":         {methods: "GET", needsSession: true, handler: (*managementAPI).serveRuleSets},
	"guardrails/allow": {methods: "POST, DELETE", needsSession: true, handler: (*managementAPI).guardrailsAllow},
	"model":            {methods: "GET", needsSession: true, modelHandler: (*managementAPI).serveModel},
	"pin":              {methods: "PUT, DELETE", needsSession: true, modelHandler: (*managementAPI).pin},
	"refresh":          {methods: "POST", needsSession: true, modelHandler: (*managementAPI).submitJob},
	"benchmarks":       {methods: "POST", needsSession: true, modelHandler: (*managementAPI).submitJob},
}

func (a *managementAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := strings.TrimPrefix(r.URL.Path, "/api/v2/")
	route, ok := managementRoutes[path]
	if !ok && strings.HasPrefix(path, "jobs/") {
		route, ok = jobsRoute, true
	}
	if !ok {
		writeError(w, 404, "unknown management resource")
		return
	}
	if !containsString(strings.Split(route.methods, ", "), r.Method) {
		w.Header().Set("Allow", route.methods)
		writeError(w, 405, "method not allowed")
		return
	}
	// Everything apart from signing in belongs to a user. Tenancy is enforced
	// here once rather than in each handler, so a new read cannot be added
	// without a session by accident: a request signs in and then sees only the
	// keys its owner has claimed.
	if route.needsSession {
		user, ok := a.currentUser(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}
		// Resolve the session once and carry it on the request, so the handlers
		// below (requestedKey, keysPayload, serveUserStats) read the same user
		// instead of hashing the cookie and re-running the store lookup.
		r = r.WithContext(withUser(r.Context(), user))
	}
	if route.modelHandler != nil {
		model, valid := singleModelParam(r)
		if !valid {
			writeError(w, 400, "one author/model parameter is required")
			return
		}
		keyID, keyOK := a.requestedKey(r)
		if !keyOK {
			writeError(w, 404, "unknown key")
			return
		}
		if _, ok := a.p.routing.configFor(keyID, model); !ok {
			writeError(w, 404, "unknown model")
			return
		}
		route.modelHandler(a, w, r, keyID, model)
		return
	}
	route.handler(a, w, r)
}

// singleModelParam reads the one `model` query parameter the model-scoped routes
// and the routing page share: exactly one value naming a valid author/model id.
// The raw value is returned alongside the verdict so a caller that tolerates an
// absent model (serveRouting) can tell absence from an invalid value.
func singleModelParam(r *http.Request) (string, bool) {
	model := r.URL.Query().Get("model")
	if !validModelID(model) || len(r.URL.Query()["model"]) != 1 {
		return model, false
	}
	return model, true
}

// serveStats answers the totals the React dashboard reads. No key selected
// means no counters: every counter belongs to a key.
func (a *managementAPI) serveStats(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	s := statsSnapshot{}
	if keyID != "" {
		s = a.p.keyStats(keyID).snapshot()
	}
	apiJSON(w, 200, statsJSON(s))
}

// statsJSON renders a snapshot as the one wire shape /api/v2/stats and
// /api/v2/user-stats share.
func statsJSON(s statsSnapshot) map[string]any {
	return map[string]any{
		"request_count": s.RequestCount, "session_request_count": s.SessionRequestCount,
		"in_flight": s.InFlight, "daily_costs_usd": s.DailyCosts, "daily_tokens": s.DailyTokens,
		"average_ttft_ms":           optionalMeasurement(float64(s.AverageTTFT) / float64(time.Millisecond)),
		"average_tokens_per_second": optionalMeasurement(s.AverageTPS),
		"latency_p50_ms":            optionalMeasurement(float64(s.LatencyP50) / float64(time.Millisecond)),
		"latency_p95_ms":            optionalMeasurement(float64(s.LatencyP95) / float64(time.Millisecond)),
	}
}

// serveUserStats answers the signed-in user's live totals summed across every
// key they have claimed. The sidebar's traffic indicator belongs to the person,
// not to one selected key or the whole instance: a request on any of their keys
// spins it, and traffic on a key that is not theirs never does. The per-key
// averages are left blank — averaging across separate rings would misstate each
// of them — so only the counters the indicator reads are combined.
func (a *managementAPI) serveUserStats(w http.ResponseWriter, r *http.Request) {
	user, ok := a.currentUser(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	payload := statsJSON(a.userStatsSnapshot(user))
	// The sidebar's warning dot, tab title and icon read this alongside the
	// counters: a block the user has not allowed or retried is the one thing
	// worth pulling them back to the dashboard for. It is the block's own time,
	// not a flag, so the dashboard can remember having seen that one and still
	// light up for a newer block. The ownership set is read once here rather
	// than inside the rule, since this answers every 2s.
	if at := a.guardrailAttentionAt(a.ownedKeyIDs(user)); !at.IsZero() {
		// Milliseconds, not RFC3339Nano: browsers parse this unambiguously, and
		// it is precise enough to tell one block from the next.
		payload["guardrail_attention_at"] = at.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	apiJSON(w, 200, payload)
}

// guardrailAttentionWindow bounds what the sidebar's warning dot counts as a
// live problem. It is a little wider than the window an infraction allow opens,
// so a block does not drop off the dot the moment its own allow would have
// expired; older blocks stay in the Guardrails list but no longer demand action.
const guardrailAttentionWindow = 15 * time.Minute

// guardrailAttentionAt reports the newest unresolved block among the owned keys,
// or the zero time when there is none. A fingerprint's newest verdict decides: a
// blocked verdict that no live allow window covers, while a later observed
// verdict for the same rail and text means the retry went through and the
// problem cleared itself. Verdicts on keys the user has not claimed never count.
// The time is what lets the dashboard acknowledge one block without hiding the
// next.
func (a *managementAPI) guardrailAttentionAt(owned map[string]bool) time.Time {
	newest := map[string]requestRecord{}
	for _, record := range a.p.scopes.guardrailRecords() {
		if !owned[record.KeyID] {
			continue
		}
		scope := record.KeyID + "\x00" + record.GuardFP
		if current, ok := newest[scope]; !ok || record.Time.After(current.Time) {
			newest[scope] = record
		}
	}
	now := a.p.guardrailNow()
	var at time.Time
	for _, record := range newest {
		if !record.GuardBlocked || now.Sub(record.Time) > guardrailAttentionWindow {
			continue
		}
		if record.GuardFP != "" && a.p.guardrailsAllowedFor(record.KeyID, record.GuardFP) {
			continue
		}
		if record.Time.After(at) {
			at = record.Time
		}
	}
	return at
}

// userStatsSnapshot sums a user's per-key scopes into one snapshot. Only the
// additive counters are combined; the rings behind the per-key averages are not
// merged.
func (a *managementAPI) userStatsSnapshot(user store.User) statsSnapshot {
	agg := statsSnapshot{DailyCosts: map[string]float64{}, DailyTokens: map[string]int64{}}
	db := a.p.cfg.db
	if db == nil {
		return agg
	}
	keys, err := db.KeysFor(user.Email)
	if err != nil {
		return agg
	}
	for _, key := range keys {
		s := a.p.keyStats(key.KeyID).snapshot()
		agg.InFlight += s.InFlight
		agg.RequestCount += s.RequestCount
		agg.SessionRequestCount += s.SessionRequestCount
		for day, cost := range s.DailyCosts {
			agg.DailyCosts[day] += cost
		}
		for day, tokens := range s.DailyTokens {
			agg.DailyTokens[day] += tokens
		}
	}
	return agg
}

// serveModels lists every known model as the client's catalog view.
func (a *managementAPI) serveModels(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	ids := make([]string, 0)
	for id := range a.p.routing.modelsSnapshot() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	models := make([]apiModel, 0, len(ids))
	snap := a.p.keyStats(keyID).snapshot()
	for _, id := range ids {
		models = append(models, a.modelWith(keyID, id, snap))
	}
	apiJSON(w, 200, map[string]any{"models": models})
}

// serveModel answers one model's routing view after the dispatcher has resolved
// its key and model.
func (a *managementAPI) serveModel(w http.ResponseWriter, r *http.Request, keyID, model string) {
	apiJSON(w, 200, a.model(keyID, model))
}

// submitJob queues a refresh or benchmark for the resolved key and model. The
// route path is the job kind, which is what the runner dispatches on.
func (a *managementAPI) submitJob(w http.ResponseWriter, r *http.Request, keyID, model string) {
	if r.ContentLength != 0 {
		writeError(w, 400, "job submission requires an empty body")
		return
	}
	if keyID == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider != "" && !containsString(a.model(keyID, model).Providers, provider) {
		writeError(w, 400, "unknown provider for model")
		return
	}
	a.submit(w, keyID, model, strings.TrimPrefix(r.URL.Path, "/api/v2/"), provider)
}

// serveJobStatus answers one job's record for its owner. An unowned or unknown
// id is a 404, so one tenant cannot read another's job.
func (a *managementAPI) serveJobStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v2/"), "jobs/")
	user, _ := a.currentUser(r)
	job, ok := a.jobByID(id)
	if !ok || (job.KeyID != "" && !a.userOwnsKey(user, job.KeyID)) {
		writeError(w, 404, "unknown job")
		return
	}
	apiJSON(w, 200, job)
}

// refreshRunning reports whether a provider-order refresh is in flight for the
// model, whoever started it. A refresh rewrites the shared provider order, so it
// is one operation on one model rather than a private action: the routing page
// reads this to show the indicator to every tenant watching that model, and
// because it comes from the server the indicator survives a reload. Only
// `refresh` jobs count; a benchmark is a separate, per-provider action.
func (a *managementAPI) refreshRunning(model string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.jobs {
		job := &a.jobs[i]
		if job.Status == "running" && job.Kind == "refresh" && a.jobRealModel(*job) == model {
			return true
		}
	}
	return false
}

// benchmarkRunning reports the providers a running benchmark job is measuring
// for the model: all of them for a whole-model job (the empty provider scope),
// otherwise the named ones. Like refreshRunning it ignores the owning key — a
// benchmark measures with the instance key and its result is shared — so the
// routing payload can show the row spinner to every tenant watching the model.
func (a *managementAPI) benchmarkRunning(model string) (all bool, providers map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	providers = make(map[string]bool)
	for i := range a.jobs {
		job := &a.jobs[i]
		if job.Status != "running" || job.Kind != "benchmarks" || a.jobRealModel(*job) != model {
			continue
		}
		if job.Provider == "" {
			all = true
			continue
		}
		providers[job.Provider] = true
	}
	return all, providers
}

// jobByID copies the job with the given id under the lock. The copy lets the
// caller's ownership check — a database read — run after the lock is released.
func (a *managementAPI) jobByID(id string) (apiJob, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, job := range a.jobs {
		if job.ID == id {
			return job, true
		}
	}
	return apiJob{}, false
}

// serveGuardrails adapts the verdict reader to the route handler signature.
func (a *managementAPI) serveGuardrails(w http.ResponseWriter, r *http.Request) {
	a.guardrailsVerdicts(w, r)
}

// pin installs or clears the manual provider pin for one model and key. PUT
// reads the provider from the body; DELETE clears it, idempotently and without
// dropping an existing automatic pin.
func (a *managementAPI) pin(w http.ResponseWriter, r *http.Request, keyID, model string) {
	if keyID == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	keyStats := a.p.keyStats(keyID)
	provider := ""
	if r.Method == http.MethodPut {
		var body struct {
			Provider string `json:"provider"`
		}
		if status, message := decodeJSONBody(w, r, &body, jsonBodyOptions{invalidMessage: "invalid pin body"}); status != 0 {
			writeError(w, status, message)
			return
		}
		provider = body.Provider
		if provider == "" || !containsString(a.model(keyID, model).Providers, provider) {
			writeError(w, 400, "unknown provider for model")
			return
		}
	}
	// DELETE is idempotent and must not clear an existing automatic pin.
	if provider != "" || a.p.routing.manualPinFor(keyID, model) {
		if err := a.p.routing.setManualPinFor(keyID, model, provider); err != nil {
			writeError(w, 500, "could not persist manual pin")
			return
		}
		if provider == "" {
			keyStats.clearPin(model)
			restoreAutomaticPinFor(a.p.routing, keyStats, keyID, model)
		} else {
			keyStats.setManualPin(model, provider)
		}
		// A pin is a request-path decision, so it is written immediately
		// rather than waiting for the periodic save: a restart must not
		// route the key somewhere the user did not choose.
		if db := a.p.cfg.db; db != nil {
			if err := keyStats.save(db); err != nil {
				writeError(w, 500, "could not persist manual pin")
				return
			}
		}
	}
	apiJSON(w, 200, a.model(keyID, model))
}

// submit queues a job, or reports the one already covering the same scope. Two
// single-provider tests for one model are distinct scopes and may run at once,
// the way v1's dashboard ran one test per provider; a whole-model job
// and a single-provider one also do not collide.
// "Test all" — a whole-model benchmark — additionally obeys the instance-wide
// limits in benchmarkGateLocked: a cap on whole-model runs in flight, one such
// run per model at a time across every tenant, and a per-model cooldown after a
// run settles. They are global because the measurement is taken with the
// instance key and shared. A single-provider test is exempt from all of them.
// A manual benchmark is an explicit request with nothing waiting on it, so its
// budget follows the work rather than one fixed window. The dashboard ran every
// provider concurrently with no bound at all; a fixed gate measured only the
// first few endpoints of a large model, left the rest blank, and reported the
// run as failed — the opposite of what "test all" asks for.
const manualBenchmarkConcurrency = 8

// manualBenchmarkBudget is the wall-clock ceiling for a manual run: the worst
// case for one provider is its rounds at the per-round timeout, and the batch
// runs them that many at a time. It only binds when endpoints hang, which is
// exactly when giving up is right.
func manualBenchmarkBudget(providers int) time.Duration {
	if providers < 1 {
		providers = 1
	}
	waves := (providers + manualBenchmarkConcurrency - 1) / manualBenchmarkConcurrency
	budget := time.Duration(waves) * providerTestRounds * providerTestTimeout
	if budget < manualBenchmarkGate {
		return manualBenchmarkGate
	}
	return budget
}

// apiJobRingCap bounds the retained job history. Older finished jobs fall off
// the front as new ones are appended, so a long-lived instance keeps only the
// recent tail. A running job is never evicted: the dedupe and the 409 check
// read the running jobs, and dropping one would let a client resubmit the work
// it already started in a loop.
const apiJobRingCap = 64

// evictFinishedJobs drops the oldest finished jobs, in order, until the slice
// is under cap. When every retained job is still running it returns them all
// rather than dropping one, so the slice can briefly exceed the cap by the
// running jobs the checks depend on.
func evictFinishedJobs(jobs []apiJob, cap int) []apiJob {
	for len(jobs) >= cap {
		victim := -1
		for i := range jobs {
			if jobs[i].Status != "running" {
				victim = i
				break
			}
		}
		if victim < 0 {
			break
		}
		jobs = append(jobs[:victim], jobs[victim+1:]...)
	}
	return jobs
}

// realModelFor resolves a model name to the real model a job measures: the base
// model for a virtual alias, the model itself otherwise. Job gates, cooldowns,
// and running indicators use it so an alias and its base share one slot.
func (a *managementAPI) realModelFor(keyID, model string) string {
	if a == nil || a.p == nil || a.p.routing == nil || a.p.scopes == nil {
		return model
	}
	return a.p.routing.dataModel(keyID, model)
}

// jobRealModel is the base model a job was submitted for. It prefers the base
// captured at submit time; jobs without one (tests, older in-memory jobs) fall
// back to resolving the name now.
func (a *managementAPI) jobRealModel(job apiJob) string {
	if job.RealModel != "" {
		return job.RealModel
	}
	return a.realModelFor(job.KeyID, job.Model)
}

func (a *managementAPI) submit(w http.ResponseWriter, keyID, model, kind, provider string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		writeError(w, 503, "server is shutting down")
		return
	}
	realModel := a.realModelFor(keyID, model)
	for _, job := range a.jobs {
		if job.Status != "running" || job.KeyID != keyID {
			continue
		}
		if job.Model == model && job.Kind == kind && job.Provider == provider {
			w.Header().Set("Location", "/api/v2/jobs/"+job.ID)
			apiJSON(w, 202, job)
			return
		}
		if a.jobRealModel(job) == realModel && job.Provider == "" {
			// Something is already measuring every provider of this model.
			writeError(w, 409, "another management job is running")
			return
		}
	}
	if kind == "benchmarks" && provider == "" {
		if status, message, retryAfter := a.benchmarkGateLocked(realModel, time.Now().UTC()); status != 0 {
			if retryAfter > 0 {
				w.Header().Set("Retry-After", strconv.FormatInt(int64((retryAfter+time.Second-1)/time.Second), 10))
			}
			writeError(w, status, message)
			return
		}
	}
	a.nextID++
	job := apiJob{ID: strconv.FormatUint(a.nextID, 10), KeyID: keyID, Model: model, RealModel: realModel, Kind: kind, Provider: provider, Status: "running", CreatedAt: time.Now().UTC()}
	a.jobs = evictFinishedJobs(a.jobs, apiJobRingCap)
	a.jobs = append(a.jobs, job)
	a.wg.Add(1)
	go a.run(job)
	w.Header().Set("Location", "/api/v2/jobs/"+job.ID)
	apiJSON(w, 202, job)
}

func (a *managementAPI) run(job apiJob) {
	defer a.wg.Done()
	var err error
	if job.Kind == "refresh" {
		err = a.runRefresh(job)
	} else {
		err = a.runBenchmark(job)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UTC()
	if job.Kind == "benchmarks" && job.Provider == "" {
		a.recordBenchmarkCooldownLocked(a.jobRealModel(job), now)
	}
	for i := range a.jobs {
		if a.jobs[i].ID != job.ID {
			continue
		}
		a.jobs[i].FinishedAt = &now
		a.jobs[i].Status = "succeeded"
		if err != nil {
			// The client gets a generic message; the real error is only useful
			// to an operator, so it goes to the process log, never the response.
			log.Printf("management job %s (%s %s) failed: %v", job.ID, job.Kind, job.Model, err)
			a.jobs[i].Status = "failed"
			a.jobs[i].Error = optionalString("operation failed; retry or inspect current model state")
		}
	}
}

// runRefresh re-fetches one model's endpoint order. Its error is logged but
// never returned to the client, which only ever sees the generic message. The
// shared refresh slot is taken for the upstream work, so a provider refresh and
// a catalog refresh never hit OpenRouter at the same time; a job that cannot
// start within the gate's window fails rather than queueing behind a long one.
func (a *managementAPI) runRefresh(job apiJob) error {
	if !a.p.refreshGate.acquire(context.Background(), refreshGateWait) {
		return errors.New("another refresh is already in progress")
	}
	defer a.p.refreshGate.release()
	client := *a.p.client
	client.Timeout = 30 * time.Second
	model := a.jobRealModel(job)
	return a.p.routing.refreshModelOrder(model, &client, a.p.cfg.Upstream, a.p.cfg.openRouterKey(), a.p.cfg.UpdateMaxProviders, a.p.cfg.UpdateCacheOnly)
}

// runBenchmark measures one model's providers (or a single provider) and applies
// the results. Like runRefresh, its error is logged rather than exposed.
func (a *managementAPI) runBenchmark(job apiJob) error {
	model := a.jobRealModel(job)
	revision := a.p.routing.modelRevision(model)
	providers := a.model(job.KeyID, job.Model).Providers
	if job.Provider != "" {
		providers = []string{job.Provider}
	}
	results, complete := a.p.benchmarkProviders(model, providers, a.p.now().Add(manualBenchmarkBudget(len(providers))), false, manualBenchmarkConcurrency)
	best, err := a.p.applyProviderTestResults(model, results, revision)
	// The measurement is the instance's — it is taken with the instance key
	// and shared — but the pin it justifies belongs to the key that asked, so
	// that key adopts the freshly ranked winner. autoPinFor replaces a live
	// automatic pin (a stale one this benchmark just superseded) and declines a
	// manual pin, which stays authoritative.
	if job.KeyID != "" && best != "" {
		scopeStats := a.p.keyStats(job.KeyID)
		if a.p.routing.autoPinFor(job.KeyID, job.Model, best) {
			scopeStats.setAutoPin(job.Model, best)
		}
	}
	success := false
	for _, result := range results {
		if result.err == nil {
			success = true
		}
	}
	if !complete || !success {
		return errors.New("benchmark incomplete")
	}
	return err
}

func (a *managementAPI) stop() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
}

// guardrailEvent is one guardrail verdict for the diagnostics view. It carries
// the rail's policy name and where it fired, and the text the check judged, cut
// to guardrailSampleLimit — without the sample a false positive cannot be
// reproduced, and a rail that blocks ordinary traffic is indistinguishable from
// one that works.
type guardrailEvent struct {
	Time     time.Time `json:"time"`
	Phase    string    `json:"phase"`
	Rail     string    `json:"rail"`
	Model    string    `json:"model"`
	Provider string    `json:"provider"`
	// Key is the API key the blocked request arrived on, which scopes the
	// infraction to its owner. Empty is the instance's own (default) scope.
	Key string `json:"key,omitempty"`
	// User is the signed-in owner the key is claimed by, so the persisted log
	// names a person as well as a key. Empty when nobody has claimed the key.
	User string `json:"user,omitempty"`
	// ID is the infraction's fingerprint: the surface, the rail, and the text
	// judged. It is what an "allow this one" window targets, so the same block
	// can be allowed without allowing every block on the key.
	ID     string `json:"id,omitempty"`
	Action string `json:"action"`
	Status int    `json:"status"`
	Text   string `json:"text,omitempty"`
	Label  string `json:"label,omitempty"`
	// Reason is the rule's own explanation of what it objects to, read from the
	// compiled-in rule data by rail: "why did this trip" in one line.
	Reason string `json:"reason,omitempty"`
}

func guardrailEventFor(record requestRecord) (guardrailEvent, bool) {
	if record.GuardPhase == "" || (!record.GuardBlocked && !record.GuardObserved && !record.GuardUnavailable) {
		return guardrailEvent{}, false
	}
	action := "observed"
	if record.GuardBlocked {
		action = "blocked"
	} else if record.GuardUnavailable {
		action = "unavailable"
	}
	return guardrailEvent{
		Time:     record.Time,
		Phase:    record.GuardPhase,
		Rail:     record.GuardRail,
		Model:    record.Model,
		Provider: record.Provider,
		Key:      record.KeyID,
		ID:       record.GuardFP,
		Action:   action,
		Status:   record.Status,
		Text:     record.GuardText,
		Label:    record.GuardLabel,
		Reason:   guardrail.ReasonForRail(record.GuardRail),
	}, true
}

// The verdict view is paged because its payload carries the text each rail
// judged: returning the whole retained window would be an unbounded download.
// The filters run over the retained window in memory, so a search reaches every
// verdict the instance still holds, not only the page on screen.
const (
	guardrailDefaultLimit = 20
	guardrailMaxLimit     = 500
)

// guardrailFilter is one read of the verdict view: the page to return and the
// filters it is narrowed by.
type guardrailFilter struct {
	query  string
	action string
	phase  string
	offset int
	limit  int
}

func (a *managementAPI) guardrailsVerdicts(w http.ResponseWriter, r *http.Request) {
	filter, err := guardrailFilterFrom(r)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	// A signed-in tenant sees only the keys they have claimed, narrowed to the
	// one `key` names when it does.
	user, signedIn := a.currentUser(r)
	owned := map[string]bool{}
	scoped := ""
	if signedIn {
		owned = a.ownedKeyIDs(user)
		key, ok := guardrailScopedKey(r.URL.Query().Get("key"), owned)
		if !ok {
			writeError(w, 404, "unknown key")
			return
		}
		scoped = key
	}
	records := a.p.scopes.guardrailRecords()
	sort.SliceStable(records, func(i, j int) bool { return records[i].Time.After(records[j].Time) })
	events := make([]guardrailEvent, 0, len(records))
	for _, record := range records {
		if signedIn && !guardrailScopeVisible(record.KeyID, owned, scoped) {
			continue
		}
		if event, ok := guardrailEventFor(record); ok {
			event.User = a.p.keyOwner(record.KeyID)
			events = append(events, event)
		}
	}
	page, total := guardrailPage(events, filter)
	allows := a.p.guardrailsAllows()
	if signedIn {
		allows = visibleGuardrailAllows(allows, owned, scoped)
	}
	apiJSON(w, 200, map[string]any{"verdicts": page, "total": total, "allows": allows})
}

// guardrailFilterFrom reads the view's page and narrowing parameters. Empty and
// "all" mean no filter; an unknown value is refused rather than silently
// matching nothing. A limit of 0 falls back to the default, and one above the
// maximum is capped — the payload's judged text is the reason for both.
func guardrailFilterFrom(r *http.Request) (guardrailFilter, error) {
	params := r.URL.Query()
	filter := guardrailFilter{limit: guardrailDefaultLimit}
	if raw := strings.TrimSpace(params.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return filter, errors.New("limit must be a non-negative integer")
		}
		if parsed > 0 {
			filter.limit = parsed
		}
	}
	if filter.limit > guardrailMaxLimit {
		filter.limit = guardrailMaxLimit
	}
	if raw := strings.TrimSpace(params.Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return filter, errors.New("offset must be a non-negative integer")
		}
		filter.offset = parsed
	}
	filter.query = params.Get("q")
	action, ok := guardrailFilterValue(params.Get("action"), "blocked", "observed", "unavailable")
	if !ok {
		return filter, errors.New("action must be one of blocked, observed, unavailable")
	}
	filter.action = action
	phase, ok := guardrailFilterValue(params.Get("phase"), "input", "tool_result", "output")
	if !ok {
		return filter, errors.New("phase must be one of input, tool_result, output")
	}
	filter.phase = phase
	return filter, nil
}

// guardrailFilterValue treats empty and "all" as no filter, and reports whether
// any other value is one the view knows.
func guardrailFilterValue(raw string, allowed ...string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || value == allKeysParam {
		return "", true
	}
	for _, candidate := range allowed {
		if value == candidate {
			return value, true
		}
	}
	return "", false
}

// guardrailPage narrows the newest-first verdict list to what the caller asked
// for, returning the requested page and the number of matches. The slice is
// always non-nil so an empty page marshals as [] rather than null.
func guardrailPage(events []guardrailEvent, filter guardrailFilter) ([]guardrailEvent, int) {
	needle := strings.ToLower(strings.TrimSpace(filter.query))
	matched := make([]guardrailEvent, 0, len(events))
	for _, event := range events {
		if filter.action != "" && event.Action != filter.action {
			continue
		}
		if filter.phase != "" && event.Phase != filter.phase {
			continue
		}
		if needle != "" && !strings.Contains(guardrailHaystack(event), needle) {
			continue
		}
		matched = append(matched, event)
	}
	total := len(matched)
	if filter.offset >= total {
		return []guardrailEvent{}, total
	}
	end := filter.offset + filter.limit
	if end > total {
		end = total
	}
	return matched[filter.offset:end], total
}

// guardrailHaystack is every field the view's search reads, lowercased once per
// event. The judged text is left out on purpose: it is the payload's expensive
// part, and the rule, model and fingerprint already name the verdict a search
// is looking for.
func guardrailHaystack(event guardrailEvent) string {
	return strings.ToLower(strings.Join([]string{
		event.Time.Local().Format("2006-01-02 15:04:05"),
		event.Key,
		event.User,
		event.Phase,
		event.Rail,
		event.Model,
		event.Provider,
		event.ID,
		event.Action,
		event.Label,
		event.Reason,
	}, "\n"))
}

// ownedKeyIDs is the set of key ids the signed-in user has claimed, which is
// what the guardrails view is scoped to. With no database (tests) nobody owns
// anything, so the view is empty rather than instance-wide.
func (a *managementAPI) ownedKeyIDs(user store.User) map[string]bool {
	owned := map[string]bool{}
	if a.p.cfg.db == nil || user.Email == "" {
		return owned
	}
	keys, err := a.p.cfg.db.KeysFor(user.Email)
	if err != nil {
		return owned
	}
	for _, key := range keys {
		owned[key.KeyID] = true
	}
	return owned
}

// guardrailScopedKey resolves the `key` parameter of the verdict view. Empty
// and the combined "all" both mean every key the viewer has claimed; any other
// value is accepted only when they own it.
func guardrailScopedKey(raw string, owned map[string]bool) (string, bool) {
	scoped := strings.TrimSpace(raw)
	if scoped == "" || scoped == allKeysParam {
		return "", true
	}
	if owned[scoped] {
		return scoped, true
	}
	return "", false
}

// guardrailScopeVisible reports whether a verdict or window on keyID belongs to
// the signed-in viewer: the key must be one they claimed, and — when a key was
// named — that key. The empty key is the instance's own scope and is never a
// tenant's.
func guardrailScopeVisible(keyID string, owned map[string]bool, scoped string) bool {
	if keyID == "" || !owned[keyID] {
		return false
	}
	return scoped == "" || scoped == keyID
}

// visibleGuardrailAllows drops the windows a signed-in tenant may not see,
// keeping only those on the keys they own.
func visibleGuardrailAllows(allows []guardrailAllow, owned map[string]bool, scoped string) []guardrailAllow {
	kept := make([]guardrailAllow, 0, len(allows))
	for _, allow := range allows {
		if guardrailScopeVisible(allow.KeyID, owned, scoped) {
			kept = append(kept, allow)
		}
	}
	return kept
}

// guardrailsAllow opens a window for a signed-in user on a key they own: over
// the whole key, or over one infraction on it. A key the caller does not own is
// refused rather than widened.
func (a *managementAPI) guardrailsAllow(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		a.revokeGuardrailsAllow(w, r)
		return
	}
	var body struct {
		Duration string `json:"duration"`
		Key      string `json:"key"`
		ID       string `json:"id"`
	}
	if status, message := decodeJSONBody(w, r, &body,
		jsonBodyOptions{allowEmpty: true, lenient: true, invalidMessage: "invalid allow body"}); status != 0 {
		writeError(w, status, message)
		return
	}
	key := strings.TrimSpace(body.Key)
	id := strings.TrimSpace(body.ID)
	span := guardrailAllowDefault
	if id != "" {
		// Allowing one infraction is a short window: it is meant to let the
		// client retry the request it lost, not to waive the rail.
		span = guardrailInfractionAllow
	}
	if strings.TrimSpace(body.Duration) != "" {
		parsed, err := parseGuardrailAllowDuration(body.Duration)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		span = parsed
	}
	user, signedIn := a.currentUser(r)
	if !signedIn {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	if key == "" {
		writeError(w, 400, "a key is required")
		return
	}
	if !a.userOwnsKey(user, key) {
		writeError(w, 404, "that key is not yours")
		return
	}
	until := a.p.allowGuardrailsScope(span, key, id)
	apiJSON(w, 200, map[string]any{
		"until": until.UTC().Format(time.RFC3339),
		"key":   key,
		"id":    id,
	})
}

// revokeGuardrailsAllow closes a window by scope: `?key=&id=`. It requires the
// signed-in owner of the key, so one tenant cannot close another's window.
func (a *managementAPI) revokeGuardrailsAllow(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	user, signedIn := a.currentUser(r)
	if !signedIn {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	if key == "" {
		writeError(w, 400, "a key is required")
		return
	}
	if !a.userOwnsKey(user, key) {
		writeError(w, 404, "that key is not yours")
		return
	}
	closed := a.p.revokeGuardrailAllow(key, id)
	allows := visibleGuardrailAllows(a.p.guardrailsAllows(), a.ownedKeyIDs(user), key)
	apiJSON(w, 200, map[string]any{
		"closed": closed,
		"allows": allows,
	})
}

// jsonBodyOptions tunes decodeJSONBody for the surfaces that are not the strict
// default. The guardrails-allow body predates the shared decoder: it may be
// absent (a default window), it tolerates fields it does not read, and
// an oversize body is an ordinary 400 rather than a 413. Each caller names the
// 400 message it reports so the shared decoder does not rename an error the
// client already knows.
type jsonBodyOptions struct {
	allowEmpty     bool
	lenient        bool
	invalidMessage string
}

// decodeJSONBody reads a small JSON body, rejecting unknown fields and trailing
// data. It returns a status and message to report when the body is unusable, and
// a zero status when it is fine.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, target any, opts ...jsonBodyOptions) (int, string) {
	options := jsonBodyOptions{}
	if len(opts) > 0 {
		options = opts[0]
	}
	if !options.lenient {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			return http.StatusUnsupportedMediaType, "expected application/json"
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	if !options.lenient {
		dec.DisallowUnknownFields()
	}
	err := dec.Decode(target)
	if err == nil && !options.lenient {
		var extra any
		if next := dec.Decode(&extra); next != io.EOF {
			err = next
			if err == nil {
				err = errors.New("trailing JSON")
			}
		}
	}
	if err != nil {
		if options.allowEmpty && errors.Is(err, io.EOF) {
			return 0, ""
		}
		if !options.lenient {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return http.StatusRequestEntityTooLarge, "body exceeds 4 KiB"
			}
		}
		if options.invalidMessage != "" {
			return http.StatusBadRequest, options.invalidMessage
		}
		return http.StatusBadRequest, "invalid body"
	}
	return 0, ""
}

// The v2 read surfaces. v1 exposed only totals and routing state, which is what
// v1's dashboard needed; the React client needs the per-request log, the
// spend breakdown, the provider table, and the keys themselves. Everything here
// is derived from state the proxy already keeps, so no new fetching or storage
// is involved beyond the key labels.

// keyPrefixLength is only a sanity floor for a pasted key: a value shorter than
// a real OpenRouter key is rejected before hashing. It is never an identity —
// identity is the salted hash (store.KeyID).
const keyPrefixLength = 13
