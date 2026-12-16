package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"
)

// --- routing ---------------------------------------------------------------

type apiRoutingRow struct {
	Tag        string   `json:"tag"`
	MonthCost  *float64 `json:"month_cost"`
	PriceIn    *float64 `json:"price_in"`
	PriceOut   *float64 `json:"price_out"`
	PriceCache *float64 `json:"price_cache"`
	// HQ and DC are the provider's declared headquarters country and datacenter
	// countries, read from OpenRouter's shared provider catalog. They are
	// provider-level metadata, not a per-endpoint or per-request destination, and
	// blank means the provider declares none.
	HQ      string   `json:"hq"`
	DC      []string `json:"dc"`
	Blocked *string  `json:"blocked"`
	Tp      *float64 `json:"tp"`
	Mtp     *float64 `json:"mtp"`
	Lat     *float64 `json:"lat"`
	Mlat    *float64 `json:"mlat"`
	Gpqa    *float64 `json:"gpqa"`
	Fuzz    *float64 `json:"fuzz"`
	Tool    *float64 `json:"tool"`
	JSON    *float64 `json:"json"`
	MApi    *float64 `json:"m_api"`
	MTool   *float64 `json:"m_tool"`
	// Testing is true while a benchmark is measuring this provider, whoever
	// started it. It is reported from the server — a benchmark measures with the
	// instance key and its result is shared — so the row spinner survives a
	// reload and every tenant watching the model sees it, not only the tab that
	// clicked Test all.
	Testing bool `json:"testing"`
}

type apiRoutingPayload struct {
	Model            string   `json:"model"`
	Models           []string `json:"models"`
	Favorites        []string `json:"favorites"`
	PredictionTokens int64    `json:"prediction_tokens"`
	Pin              *string  `json:"pin"`
	PinManual        bool     `json:"pin_manual"`
	Auto             *string  `json:"auto"`
	AutoTTL          string   `json:"auto_ttl"`
	TimeWeight       string   `json:"time_weight"`
	// Refreshing is true while a provider-order refresh is in flight for this
	// model, whoever started it. It is reported from the server so the page's
	// indicator survives a reload and every tenant watching the model sees the
	// same work rather than only the tab that asked for it.
	Refreshing bool `json:"refreshing"`
	// EndpointsPending is true while this model's endpoint list is still missing
	// or past its TTL, so the price, throughput, and latency columns are blank.
	// Reading the model is what kicks the fetch off; the flag tells the client to
	// ask again shortly instead of waiting out its poll interval.
	EndpointsPending bool `json:"endpoints_pending"`
	// QualityPending is true while this model's OpenRouter quality scores are
	// missing or past their TTL, so the GPQA, Fuzz, and error columns are blank
	// or stale. Same contract as EndpointsPending: the read starts the fetch and
	// the flag brings the client back before its next poll.
	QualityPending bool `json:"quality_pending"`
	// LocationsPending is true while the shared provider-location catalog is
	// missing or stale, so the HQ and DC columns are blank. Same contract: the
	// read starts the fetch and the flag brings the client back.
	LocationsPending bool            `json:"locations_pending"`
	Rows             []apiRoutingRow `json:"rows"`
}

// timeWeightLabel names the stop the exponent sits on. v1's scale is three
// stops, so the value is rounded to the nearest one rather than reported as a
// raw exponent no column can show.
func timeWeightLabel(weight float64) string {
	index := int(weight + 0.5)
	if index < 0 {
		index = 0
	}
	if index >= len(timeWeightStopNames) {
		index = len(timeWeightStopNames) - 1
	}
	return timeWeightStopNames[index]
}

// routingModels lists the configured models, sorted. The page picks one from
// this list; an unknown request simply has nothing to select.
func (a *managementAPI) routingModels() []string {
	ids := make([]string, 0)
	for id := range a.p.routing.modelsSnapshot() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// routingModelsForKey is the Routing page's model list for one key: every real
// model plus that key's virtual aliases, which are routed and pinned like any
// other model.
func (a *managementAPI) routingModelsForKey(keyID string) []string {
	ids := a.routingModels()
	for _, entry := range a.p.keyStats(keyID).virtualModelsSnapshot() {
		if !containsString(ids, entry.Model) {
			ids = append(ids, entry.Model)
		}
	}
	sort.Strings(ids)
	return ids
}

// providerQuality reads the cached OpenRouter scores for model. A missing or
// stale entry is refreshed in the background so the table fills in on a later
// poll; blocking the request on that round trip would let one slow fetch stall
// the whole routing view. The returned flag says the cache is not fresh, so the
// payload can tell the client to ask again shortly instead of waiting out its
// poll interval — the same contract as providerEndpoints below. A stale cache
// still answers with its values while the refetch runs, so the columns stay
// readable rather than blinking empty.
func (a *managementAPI) providerQuality(model string) (map[string]providerQuality, bool) {
	routing := a.p.routing
	now := a.p.now()

	routing.mu.RLock()
	cached, ok := routing.qualityCache[model]
	_, loading := routing.qualityLoading[model]
	routing.mu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < providerQualityTTL {
		return cached.values, false
	}
	if !loading {
		origin := "https://openrouter.ai"
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client := *a.p.client
			client.Timeout = 10 * time.Second
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			_, _ = routing.refreshProviderQuality(ctx, &client, origin, a.p.cfg.openRouterKey(), model)
		}()
	}
	return cached.values, true
}

// providerEndpoints reads the model's cached endpoint list and, when that cache
// is empty or past its TTL, refills it in the background — the same lazy pattern
// providerQuality uses above. It reports whether the cache is still missing or
// stale so the routing payload can carry that to the client, which then asks
// again in a second or two rather than waiting out its poll interval. The fetch
// runs with the instance key and is shared, exactly like the startup prefetch;
// refreshEndpoints dedupes concurrent callers on its own fetch marker.
func (a *managementAPI) providerEndpoints(model string) ([]endpointMeta, bool) {
	routing := a.p.routing
	now := a.p.now()

	routing.mu.RLock()
	cached := append([]endpointMeta(nil), routing.endpointCache[model]...)
	last, fetched := routing.endpointFetchedAt[model]
	routing.mu.RUnlock()

	fresh := len(cached) > 0 && fetched && now.Sub(last) < endpointCacheTTL
	if !fresh {
		go routing.refreshEndpoints(model, a.p.client, a.p.cfg.Upstream, a.p.cfg.openRouterKey())
	}
	return cached, !fresh
}

// providerLocationCache reads the shared provider catalog and, when it is
// missing or past its TTL, refills it in the background — the same lazy contract
// as providerEndpoints, so the routing payload can tell the client to ask again
// shortly while the HQ and DC columns are still blank. The catalog carries no
// key and no model: one fetch answers every row.
func (a *managementAPI) providerLocationCache() (providerLocations, bool) {
	routing := a.p.routing
	now := a.p.now()

	routing.mu.RLock()
	cached := routing.providerLocations
	last := routing.locationsFetchedAt
	routing.mu.RUnlock()

	fresh := !last.IsZero() && now.Sub(last) < providerLocationsTTL
	if !fresh {
		go routing.refreshProviderLocations(a.p.client, a.p.cfg.Upstream, a.p.cfg.openRouterKey())
	}
	return cached, !fresh
}

// measuredFor reports a provider's throughput and first-token latency. The
// baseline is the P50 of orr's own client traffic; a benchmark run taken after
// the newest of those samples replaces it. That is what makes a provider test
// visible: v1's dashboard showed its fresh 't' result in these same two
// columns for as long as the measurement stayed current, and a test whose number
// never appears is a test nobody can read.
//
// The run is summarized by its P50, not by its newest round. A round's reply can
// arrive in one burst — a tiny ping, or an answer the provider had already
// buffered — which leaves only the handoff between the first and last byte to
// divide the tokens by, and a single such round read as the provider's rate.
func (a *managementAPI) measuredFor(snap statsSnapshot, model, provider string, now time.Time) (float64, float64) {
	tps, latency := providerMeasuredMetrics(snap.MetricsRecords, model, provider, now)
	cutoff := now.Add(-measuredMetricsTTL)
	newest := time.Time{}
	for _, record := range snap.MetricsRecords {
		if record.routingModel() != model || record.Provider != provider || record.Benchmark || record.apiError() || record.Time.Before(cutoff) {
			continue
		}
		if record.Time.After(newest) {
			newest = record.Time
		}
	}
	fresh := make([]benchmarkSample, 0, benchmarkSamplesPerProvider)
	for _, sample := range a.p.stats.benchmarkPool(model)[provider] {
		if sample.Time.After(cutoff) && sample.Time.After(newest) {
			fresh = append(fresh, sample)
		}
	}
	if len(fresh) > 0 {
		throughputs := make([]float64, 0, len(fresh))
		latencies := make([]float64, 0, len(fresh))
		for _, sample := range fresh {
			throughputs = append(throughputs, sample.TPS)
			latencies = append(latencies, sample.TTFTms)
		}
		return medianFloat(throughputs), medianFloat(latencies)
	}
	return tps, latency
}

// autoPin reports the automatic pin and how long it has left. A manual pin
// replaces the entry, so nothing is reported while one is in force.
func (a *managementAPI) autoPin(keyID, model string) (string, string) {
	routing := a.p.routing
	routing.mu.RLock()
	pin, ok := routing.pinsForRead(keyID)[model]
	if !ok || pin.manual {
		routing.mu.RUnlock()
		return "", ""
	}
	if routing.pinTTL <= 0 {
		routing.mu.RUnlock()
		return pin.provider, ""
	}
	remaining := routing.pinTTL - routing.now().Sub(pin.pinnedAt)
	routing.mu.RUnlock()
	if remaining <= 0 {
		return "", ""
	}
	return pin.provider, shortDuration(remaining)
}

// routingPayload assembles one model's provider table: the routing state that
// governs it, and a row per endpoint with its prices, its projected month, the
// quality OpenRouter publishes for it, and the metrics orr measured itself.
func (a *managementAPI) routingPayload(keyID, model string) (apiRoutingPayload, bool) {
	if _, ok := a.p.routing.configFor(keyID, model); !ok {
		return apiRoutingPayload{}, false
	}
	scope := a.p.keyStats(keyID)
	snap := scope.snapshot()
	baseModel := model
	if entry, virtual := scope.virtualModel(model); virtual {
		baseModel = entry.Base
	}
	observed := snap.Observed[model]
	providers := a.p.routing.providersFor(keyID, model, observed)
	active := a.p.routing.activeFor(keyID, model, observed)
	blocked := a.p.routing.blockedProvidersFor(keyID, model)
	quality, qualityPending := a.providerQuality(baseModel)
	auto, autoTTL := a.autoPin(keyID, model)

	cachedEndpoints, endpointsPending := a.providerEndpoints(baseModel)
	endpoints := make(map[string]endpointMeta, len(cachedEndpoints))
	for _, endpoint := range cachedEndpoints {
		endpoints[endpoint.Tag] = endpoint
	}
	locations, locationsPending := a.providerLocationCache()
	benchmarkAll, benchmarking := a.benchmarkRunning(baseModel)
	rate := newPredictionRate(float64(predictionWorkloadSteps[defaultPredictionWorkloadStep]))
	now := a.p.now()
	cutoff := now.Add(-measuredMetricsTTL)
	// mTp/mLAT and mApi/mTool are shared across keys: they are read from every
	// key's traffic, so a provider test or client traffic one user generated is
	// visible to all rather than only to the key that produced it. Benchmark
	// pings are orr's own probes, so they never count toward the error rates.
	measured := a.p.scopes.measurementSnapshot(baseModel)
	records := make(map[string][]requestRecord, len(providers))
	for _, record := range measured.WindowRecords {
		if record.Benchmark || record.Provider == "" {
			continue
		}
		if !record.Time.IsZero() && record.Time.Before(cutoff) {
			continue
		}
		records[record.Provider] = append(records[record.Provider], record)
	}

	rows := make([]apiRoutingRow, 0, len(providers))
	for _, provider := range providers {
		row := apiRoutingRow{Tag: provider, Testing: benchmarkAll || benchmarking[provider]}
		if location, found := locations.lookup(provider); found {
			row.HQ = location.Headquarters
			row.DC = location.Datacenters
		}
		if endpoint, found := endpoints[provider]; found {
			row.PriceIn = optionalMeasurement(endpoint.Pricing.Prompt.float() * 1_000_000)
			row.PriceOut = optionalMeasurement(endpoint.Pricing.Completion.float() * 1_000_000)
			row.PriceCache = optionalMeasurement(endpoint.Pricing.InputCacheRead.float() * 1_000_000)
			row.Tp = optionalMeasurement(endpoint.Throughput)
			row.Lat = optionalMeasurement(endpoint.Latency)
			if cost, priced := rate.monthlyCost(endpoint.Pricing); priced {
				row.MonthCost = optionalMeasurement(cost)
			}
		}
		if blockedProvider, isBlocked := blocked[provider]; isBlocked {
			reason := strings.TrimSpace(blockedProvider.Reason)
			if reason == "" {
				reason = "blocked"
			}
			row.Blocked = &reason
		} else {
			// Measurements of an endpoint the account cannot route to no longer
			// describe an available route, so the table blanks them.
			mtp, mlat := a.measuredFor(measured, baseModel, provider, now)
			row.Mtp = optionalMeasurement(mtp)
			row.Mlat = optionalMeasurement(mlat)
			apiRate, toolRate := groupErrorRateValues(records[provider])
			if apiRate >= 0 {
				row.MApi = optionalMeasurement(apiRate)
			}
			if toolRate >= 0 {
				row.MTool = optionalMeasurement(toolRate)
			}
		}
		if scores, found := quality[provider]; found {
			if validQualityValue(scores.GPQA, 1) {
				row.Gpqa = optionalMeasurement(*scores.GPQA)
			}
			if validQualityValue(scores.Fuzz, 1) {
				row.Fuzz = optionalMeasurement(*scores.Fuzz)
			}
			if validQualityValue(scores.ToolError, 100) {
				row.Tool = optionalMeasurement(*scores.ToolError)
			}
			if validQualityValue(scores.StructuredError, 100) {
				row.JSON = optionalMeasurement(*scores.StructuredError)
			}
		}
		rows = append(rows, row)
	}

	return apiRoutingPayload{
		Model:            model,
		Models:           a.routingModelsForKey(keyID),
		Favorites:        scope.favoritesSnapshot(),
		PredictionTokens: predictionWorkloadSteps[defaultPredictionWorkloadStep],
		Pin:              optionalString(active),
		PinManual:        a.p.routing.manualPinFor(keyID, model),
		Auto:             optionalString(auto),
		AutoTTL:          autoTTL,
		TimeWeight:       timeWeightLabel(a.p.routing.currentTimeWeightFor(keyID)),
		Refreshing:       a.refreshRunning(baseModel),
		EndpointsPending: endpointsPending,
		QualityPending:   qualityPending,
		LocationsPending: locationsPending,
		Rows:             rows,
	}, true
}

// --- recent activity -------------------------------------------------------

type apiModelActivity struct {
	Model    string `json:"model"`
	Requests int    `json:"requests"`
	Last     string `json:"last"`
	// LastTS is Last as a full timestamp. The client compares it against when a
	// model was dismissed to decide whether new traffic has brought it back, and
	// a time of day cannot answer that across a day boundary.
	LastTS string `json:"last_ts"`
}

// serveActiveModels lists the models requests have recently been sent for, most
// recent first. The configured catalog is dozens of models nobody has asked for,
// so it cannot answer "what is in play"; this can. It is key-scoped like every
// other read, because what is in play depends on which key carried the traffic.
func (a *managementAPI) serveActiveModels(w http.ResponseWriter, r *http.Request) {
	key, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	models := make([]apiModelActivity, 0)
	if key != "" {
		scope := a.p.keyStats(key)
		entries := activeModelActivity(scope.snapshot(), a.p.now())
		for _, entry := range entries {
			models = append(models, apiModelActivity{
				Model:    entry.Model,
				Requests: entry.Requests,
				Last:     entry.Last.Local().Format("15:04:05"),
				LastTS:   entry.Last.UTC().Format(time.RFC3339),
			})
		}
	}
	apiJSON(w, 200, map[string]any{"models": models})
}

// defaultRoutingModel picks the model the routing page opens on when the client
// names none: the key's first favorite, so a starred model is what you see
// after a reload. With nothing starred it opens on the model the key last sent
// a request for, and only a key that has never carried traffic falls back to
// the first model of the catalog — otherwise a fresh page would open on an
// alphabetical model nobody has used.
func (a *managementAPI) defaultRoutingModel(keyID string, models []string) string {
	prefs := a.p.keyStats(keyID)
	for _, favorite := range prefs.favoritesSnapshot() {
		if containsString(models, favorite) {
			return favorite
		}
	}
	if last := lastRequestedModel(prefs.snapshot()); last != "" && containsString(models, last) {
		return last
	}
	return models[0]
}

// lastRequestedModel is the model the key most recently sent a real request for,
// whatever its age within the retained log, so a page opened after a quiet spell
// still lands on the model that was last used. Benchmark pings are orr's own
// probes and never count: a test run must not decide what the page opens on.
func lastRequestedModel(snap statsSnapshot) string {
	for index := len(snap.Records) - 1; index >= 0; index-- {
		record := snap.Records[index]
		if record.Model != "" && !record.Benchmark {
			return record.Model
		}
	}
	return ""
}

func (a *managementAPI) serveRouting(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	model, valid := singleModelParam(r)
	if model != "" && !valid {
		writeError(w, 400, "one author/model parameter is required")
		return
	}
	if keyID == "" {
		// No key selected: the catalog still helps the page pick one, but no
		// provider state belongs to nobody.
		apiJSON(w, 200, apiRoutingPayload{Model: model, Models: a.routingModelsForKey(keyID), Favorites: []string{}, Rows: []apiRoutingRow{}})
		return
	}
	if model == "" {
		models := a.routingModelsForKey(keyID)
		if len(models) == 0 {
			// An empty catalog still answers with an empty list, never a null one:
			// the picker maps over it, and a null unmounts the whole page.
			apiJSON(w, 200, apiRoutingPayload{Models: models, Favorites: []string{}, Rows: []apiRoutingRow{}})
			return
		}
		model = a.defaultRoutingModel(keyID, models)
	}
	payload, ok := a.routingPayload(keyID, model)
	if !ok {
		writeError(w, 404, "unknown model")
		return
	}
	apiJSON(w, 200, payload)
}

// --- model catalog ---------------------------------------------------------

// serveModelsRefresh fetches the upstream catalog and adds every model it
// publishes to the routing table, so the picker can offer a model nothing has
// requested yet. The catalog is shared, not key-scoped, but the write still sits
// behind a session like every other write and reports how many rows it added.
func (a *managementAPI) serveModelsRefresh(w http.ResponseWriter, r *http.Request) {
	if !a.p.refreshGate.acquire(r.Context(), refreshGateWait) {
		writeError(w, http.StatusTooManyRequests, "a refresh is already in progress; try again shortly")
		return
	}
	defer a.p.refreshGate.release()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	client := *a.p.client
	client.Timeout = 20 * time.Second
	catalog, err := fetchCatalogModels(ctx, &client, a.p.cfg.Upstream, a.p.cfg.openRouterKey())
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not fetch the model catalog")
		return
	}
	ids := make([]string, 0, len(catalog))
	for _, entry := range catalog {
		ids = append(ids, entry.ID)
	}
	added, err := a.p.routing.ensureModels(ids)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not persist the model list")
		return
	}
	apiJSON(w, 200, map[string]any{"added": added, "models": a.routingModels()})
}

// --- routing controls ------------------------------------------------------

// timeWeightFromLabel maps the three stops the client offers back onto the
// exponent the ranking uses.
func timeWeightFromLabel(label string) (float64, bool) {
	for index, name := range timeWeightStopNames {
		if name == label {
			return float64(index), true
		}
	}
	return 0, false
}

// controlUpdate is the shape both routing-control writes share: resolve the
// key, decode the small JSON body, let apply move the live routing state and the
// per-key stats, persist immediately, then answer. apply does the validation
// specific to its control and writes its own error, returning false to stop;
// only the persist-error message differs between the two.
func (a *managementAPI) controlUpdate(w http.ResponseWriter, r *http.Request, body any, persistError string, apply func(keyID string, st *stats) (any, bool)) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	if keyID == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	if status, message := decodeJSONBody(w, r, body); status != 0 {
		writeError(w, status, message)
		return
	}
	st := a.p.keyStats(keyID)
	payload, ok := apply(keyID, st)
	if !ok {
		return
	}
	if db := a.p.cfg.db; db != nil {
		if err := st.save(db); err != nil {
			writeError(w, 500, persistError)
			return
		}
	}
	apiJSON(w, 200, payload)
}

// serveWeight sets the speed/price exponent. The dashboard's stop is read on the
// next ranking, and the periodic stats save persists it, so a restart keeps it.
func (a *managementAPI) serveWeight(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Value string `json:"value"`
	}
	a.controlUpdate(w, r, &body, "could not persist weight", func(keyID string, st *stats) (any, bool) {
		weight, ok := timeWeightFromLabel(body.Value)
		if !ok {
			writeError(w, 400, "value must be price, balanced, or performance")
			return nil, false
		}
		a.p.routing.setTimeWeightFor(keyID, weight)
		st.setTimeWeight(weight)
		return map[string]any{"time_weight": timeWeightLabel(weight)}, true
	})
}

// serveDegradation reads or toggles the degradation watchdog. The switch is per
// key; the threshold and window are instance config, so the read carries them
// for the settings page that shows the rule beside the toggle. On a write both
// copies move: routing reads the live switch on the request path and stats owns
// the persisted one.
func (a *managementAPI) serveDegradation(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		keyID, ok := a.requestedKey(r)
		if !ok {
			writeError(w, 404, "unknown key")
			return
		}
		apiJSON(w, 200, map[string]any{
			"degradation":           a.p.routing.degradationEnabledFor(keyID),
			"degradation_threshold": a.p.cfg.DegradationThreshold,
			"degradation_window":    shortDuration(a.p.cfg.DegradationWindow),
		})
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	a.controlUpdate(w, r, &body, "could not persist degradation", func(keyID string, st *stats) (any, bool) {
		a.p.routing.setDegradationFor(keyID, body.Enabled)
		st.setDegradation(body.Enabled)
		return map[string]any{"degradation": body.Enabled}, true
	})
}

// serveFavorites stars or unstars one model for the key. Favorites are a
// per-key preference the Routing page reads back on its next poll, so the write
// is persisted immediately rather than waiting for the periodic stats save.
// serveClientModels reads or edits the key's client shortlist. When the list is
// non-empty the proxy filters GET /v1/models to it; an empty list keeps the
// upstream passthrough, so a key that never used this setting sees no change.
func (a *managementAPI) serveClientModels(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		keyID, ok := a.requestedKey(r)
		if !ok {
			writeError(w, 404, "unknown key")
			return
		}
		models := a.p.keyStats(keyID).clientModelsSnapshot()
		if models == nil {
			// An absent shortlist is an empty list on the wire, never null: the
			// dashboard treats a null payload as "still loading".
			models = []string{}
		}
		apiJSON(w, 200, map[string]any{"models": models})
		return
	}
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	if keyID == "" {
		writeError(w, 400, "a key parameter is required")
		return
	}
	var body struct {
		Model   string `json:"model"`
		Enabled bool   `json:"enabled"`
	}
	if status, message := decodeJSONBody(w, r, &body); status != 0 {
		writeError(w, status, message)
		return
	}
	if _, ok := a.p.routing.configFor(keyID, body.Model); !ok {
		writeError(w, 400, "unknown model")
		return
	}
	st := a.p.keyStats(keyID)
	st.virtualEditMu.Lock()
	defer st.virtualEditMu.Unlock()
	previousIndex, existed := st.clientModelPosition(body.Model)
	models := st.setClientModel(body.Model, body.Enabled)
	if db := a.p.cfg.db; db != nil {
		rollback := func() { st.rollbackClientModelEdit(body.Model, previousIndex, existed) }
		if err := st.saveWithRollback(db, rollback); err != nil {
			writeError(w, 500, "could not persist client models")
			return
		}
	}
	apiJSON(w, 200, map[string]any{"models": models})
}

func (a *managementAPI) serveFavorites(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string `json:"model"`
		Favorite bool   `json:"favorite"`
	}
	a.controlUpdate(w, r, &body, "could not persist favorites", func(keyID string, st *stats) (any, bool) {
		if _, ok := a.p.routing.configFor(keyID, body.Model); !ok {
			writeError(w, 400, "unknown model")
			return nil, false
		}
		return map[string]any{"favorites": st.setFavorite(body.Model, body.Favorite)}, true
	})
}
