package app

import (
	"net/http"
	"strings"
	"time"
)

// apiModelCatalogRow is one configured model's published metadata and history:
// its current provider count, the provider-count trend, when the model entered
// OpenRouter's catalog, and its share of public OpenRouter token traffic.
type apiModelCatalogRow struct {
	ID              string               `json:"id"`
	Name            string               `json:"name"`
	Providers       *int                 `json:"providers"`
	ProviderHistory []providerCountPoint `json:"provider_history"`
	// Created is the catalog's creation timestamp, in Unix seconds; null when it
	// published none.
	Created *int64 `json:"created"`
	// Tokens and TokenShare describe the most recent completed UTC day and stay
	// null when the model was outside OpenRouter's public top 50 that day.
	Tokens     *int64   `json:"tokens"`
	TokenShare *float64 `json:"token_share"`
	// Rank is the model's position in that day's public top 50; the two changes
	// are how far it moved over the previous 7 and 30 days (positive is up).
	Rank          *int `json:"rank"`
	RankChange7d  *int `json:"rank_change_7d"`
	RankChange30d *int `json:"rank_change_30d"`
}

type apiModelCatalogPayload struct {
	Models []apiModelCatalogRow `json:"models"`
	// CatalogPending is true while the upstream metadata is still being fetched.
	CatalogPending bool `json:"catalog_pending"`
	// ProvidersPending is true while at least one configured model's endpoint
	// list is missing, so its live provider count is not known yet.
	ProvidersPending bool `json:"providers_pending"`
	// HistoryPending is true while the archive trend is still filling in.
	HistoryPending bool `json:"history_pending"`
	// UsagePending is true while OpenRouter's token dataset is being fetched.
	UsagePending bool `json:"usage_pending"`
	// UsageDay is the UTC day the token share describes; empty until it lands.
	UsageDay string `json:"usage_day"`
}

// catalogSources is the joined snapshot one catalog read works from: the shared
// metadata, the ranking map, live provider counts, and the lazily filled data.
type catalogSources struct {
	catalog       map[string]modelCatalogEntry
	catalogByRank map[string]modelCatalogEntry
	counts        map[string]int
	data          *modelsPageData
	usagePending  bool
}

// serveModelCatalog lists the models in OpenRouter's latest public daily top 50
// with their provider count, the provider-count trend from the community
// endpoint archive, their catalog age, token share, and rank movement. The
// catalog is instance-wide and covers real configured models; per-key virtual
// aliases are intentionally omitted (they appear in the Log and their traffic
// is accounted under the alias).
func (a *managementAPI) serveModelCatalog(w http.ResponseWriter, _ *http.Request) {
	ids := a.routingModels()
	entries, catalogPending := a.p.routing.modelCatalogFor(a.p.client, a.p.cfg.Upstream, a.p.cfg.openRouterKey())

	data := a.pageData()
	data.startHistoryRefresh(a.p.client)
	data.startUsageRefresh(a.p.client, a.p.cfg.Upstream, a.p.cfg.openRouterKey())

	usageDay, usagePending := data.usageInfo()
	sources := a.catalogSources(ids, entries, data, usagePending)
	rows, providersPending := sources.rows(ids)

	apiJSON(w, 200, apiModelCatalogPayload{
		Models:           rows,
		CatalogPending:   catalogPending,
		ProvidersPending: providersPending,
		HistoryPending:   data.historyPending(),
		UsagePending:     usagePending,
		UsageDay:         usageDay,
	})
}

// catalogSources joins the model list with the shared metadata, the ranking
// map, and live provider counts.
func (a *managementAPI) catalogSources(
	ids []string,
	entries []modelCatalogEntry,
	data *modelsPageData,
	usagePending bool,
) *catalogSources {
	sources := &catalogSources{
		catalog:       make(map[string]modelCatalogEntry, len(entries)),
		catalogByRank: make(map[string]modelCatalogEntry, len(entries)),
		counts:        a.liveProviderCounts(ids),
		data:          data,
		usagePending:  usagePending,
	}
	for _, entry := range entries {
		sources.catalog[entry.ID] = entry
		key := rankingKey(entry.ID, entry.CanonicalSlug)
		if _, exists := sources.catalogByRank[key]; !exists {
			sources.catalogByRank[key] = entry
		}
	}
	return sources
}

// liveProviderCounts reads the endpoint cache once per served id. The cache
// answers first; the archive's newest day is the fallback for models it has not
// fetched yet.
func (a *managementAPI) liveProviderCounts(ids []string) map[string]int {
	routing := a.p.routing
	routing.mu.RLock()
	defer routing.mu.RUnlock()
	counts := make(map[string]int, len(ids))
	for _, id := range ids {
		if count := providerCount(routing.endpointCache[id]); count > 0 {
			counts[id] = count
		}
	}
	return counts
}

// rows builds the configured-model rows, then appends ranked models orr has not
// configured. Once the ranking is loaded, a model outside the top 50 is dropped;
// while it is still loading the list stays whole so the page is never blank.
func (s *catalogSources) rows(ids []string) ([]apiModelCatalogRow, bool) {
	rows := make([]apiModelCatalogRow, 0, len(ids))
	rowIDs := make(map[string]bool, len(ids))
	seenRank := make(map[string]bool, len(ids))
	var providersPending bool
	for _, id := range ids {
		key := id
		if entry, known := s.catalog[id]; known {
			key = rankingKey(id, entry.CanonicalSlug)
		}
		seenRank[key] = true
		row, ok := s.configuredRow(id, key)
		if !ok {
			continue
		}
		rows = append(rows, row)
		rowIDs[id] = true
		if row.Providers == nil && !isAliasModel(id) {
			providersPending = true
		}
	}
	for _, key := range s.data.usageKeys() {
		if seenRank[key] {
			continue
		}
		row, ok := s.rankedRow(key, rowIDs)
		if !ok {
			continue
		}
		rows = append(rows, row)
		rowIDs[row.ID] = true
	}
	return rows, providersPending
}

// configuredRow assembles one configured model. It returns false when the model
// fell outside the loaded ranking.
func (s *catalogSources) configuredRow(id, key string) (apiModelCatalogRow, bool) {
	entry, known := s.catalog[id]
	tokens, share := lookupUsage(s.data, key, id)
	rank, change7, change30 := lookupRank(s.data, key, id)
	if !s.usagePending && tokens == nil {
		return apiModelCatalogRow{}, false
	}
	row := apiModelCatalogRow{
		ID:              id,
		ProviderHistory: s.data.historyFor(id),
		Tokens:          tokens,
		TokenShare:      share,
		Rank:            rank,
		RankChange7d:    change7,
		RankChange30d:   change30,
		Providers:       s.providers(id),
	}
	if known {
		row.Name = entry.Name
		row.Created = optionalUnix(entry.Created)
	}
	return row, true
}

// rankedRow appends a ranked model the routing table does not configure, using
// the shared catalog for its id, name and age.
func (s *catalogSources) rankedRow(key string, rowIDs map[string]bool) (apiModelCatalogRow, bool) {
	entry, ok := s.catalogByRank[key]
	if !ok || rowIDs[entry.ID] {
		return apiModelCatalogRow{}, false
	}
	tokens, share := s.data.usageFor(key)
	if tokens == nil {
		return apiModelCatalogRow{}, false
	}
	rank, change7, change30 := s.data.rankFor(key)
	return apiModelCatalogRow{
		ID:              entry.ID,
		Name:            entry.Name,
		Created:         optionalUnix(entry.Created),
		ProviderHistory: s.data.historyFor(entry.ID),
		Tokens:          tokens,
		TokenShare:      share,
		Rank:            rank,
		RankChange7d:    change7,
		RankChange30d:   change30,
		Providers:       s.providers(entry.ID),
	}, true
}

func (s *catalogSources) providers(id string) *int {
	if count, ok := s.counts[id]; ok {
		n := count
		return &n
	}
	if count, ok := s.data.latestProviders(id); ok {
		n := count
		return &n
	}
	return nil
}

// lookupUsage and lookupRank try the ranking key first, then the friendly id, so
// a catalog entry with no canonical slug still resolves.
func lookupUsage(data *modelsPageData, key, id string) (*int64, *float64) {
	tokens, share := data.usageFor(key)
	if tokens == nil && key != id {
		tokens, share = data.usageFor(id)
	}
	return tokens, share
}

func lookupRank(data *modelsPageData, key, id string) (*int, *int, *int) {
	rank, change7, change30 := data.rankFor(key)
	if rank == nil && key != id {
		rank, change7, change30 = data.rankFor(id)
	}
	return rank, change7, change30
}

// providerCount counts distinct provider names, not endpoints: one provider can
// expose several regional endpoints for the same model.
func providerCount(endpoints []endpointMeta) int {
	names := make(map[string]struct{}, len(endpoints))
	for _, endpoint := range endpoints {
		name := endpoint.ProviderName
		if name == "" {
			name = endpoint.Tag
		}
		if name != "" {
			names[name] = struct{}{}
		}
	}
	return len(names)
}

// rankingKey maps a configured model id onto OpenRouter's rankings key: the
// catalog's canonical permaslug, keeping a :variant suffix because variants are
// ranked as their own entries.
func rankingKey(id, canonicalSlug string) string {
	if canonicalSlug == "" {
		return id
	}
	if index := strings.LastIndex(id, ":"); index >= 0 {
		return canonicalSlug + id[index:]
	}
	return canonicalSlug
}

// optionalUnix keeps a missing timestamp blank.
func optionalUnix(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}

// pageData returns the process-wide Models-page history cache, creating it on
// first read.
func (a *managementAPI) pageData() *modelsPageData {
	a.modelsPageMu.Lock()
	defer a.modelsPageMu.Unlock()
	if a.modelsPage == nil {
		now := a.p.now
		if now == nil {
			now = time.Now
		}
		a.modelsPage = newModelsPageData(now)
	}
	return a.modelsPage
}
