package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// modelCatalogTTL bounds how long the metadata catalog is reused. It matches
// the endpoint cache: the Models page joins the two, so a shorter window would
// only refetch one half of the same row.
const modelCatalogTTL = 5 * time.Minute

// modelCatalogEntry is one model's metadata as the upstream catalog publishes
// it. Only what the Models page shows is kept: the display name and when the
// model entered the catalog (the page's "age").
type modelCatalogEntry struct {
	ID            string
	Name          string
	CanonicalSlug string
	Created       int64
}

// fetchModelCatalog reads the whole upstream catalog. The metadata the registry
// and the Models page need comes from the same one response; only the mapping
// differs.
func fetchModelCatalog(ctx context.Context, client *http.Client, upstream, apiKey string) ([]modelCatalogEntry, error) {
	var catalog struct {
		Data []registryCatalogEntry `json:"data"`
	}
	if err := fetchQualityJSON(ctx, client, strings.TrimRight(upstream, "/")+"/models", apiKey, &catalog); err != nil {
		return nil, err
	}
	entries := make([]modelCatalogEntry, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if strings.TrimSpace(entry.ID) == "" {
			continue
		}
		entries = append(entries, modelCatalogEntry{
			ID:            entry.ID,
			Name:          entry.Name,
			CanonicalSlug: entry.CanonicalSlug,
			Created:       entry.Created,
		})
	}
	// An empty answer is a failed refresh, not a catalog with no models: keep
	// whatever was cached rather than blanking every row.
	if len(entries) == 0 {
		return nil, errors.New("OpenRouter catalog contains no usable models")
	}
	return entries, nil
}

// modelCatalogFor returns the cached catalog and, like providerEndpoints,
// starts a background refill when it is missing or stale. The returned flag is
// true while the cache is not fresh, so the page can ask again shortly instead
// of waiting out its poll interval.
func (r *routingState) modelCatalogFor(client *http.Client, upstream, apiKey string) ([]modelCatalogEntry, bool) {
	r.mu.RLock()
	cached := r.catalogEntries
	last := r.catalogFetchedAt
	fetching := r.catalogFetching
	retryAt := r.catalogRetryAt
	r.mu.RUnlock()

	now := r.now()
	fresh := !last.IsZero() && now.Sub(last) < modelCatalogTTL
	if fresh || fetching {
		return cached, !fresh
	}
	if now.Before(retryAt) {
		return cached, true
	}
	go r.refreshModelCatalog(client, upstream, apiKey)
	return cached, true
}

// refreshModelCatalog fetches the catalog once. Concurrent callers collapse on
// the fetching marker, and a failure arms a short retry floor so a dead upstream
// is not refetched by every page read.
func (r *routingState) refreshModelCatalog(client *http.Client, upstream, apiKey string) {
	r.mu.Lock()
	if r.catalogFetching {
		r.mu.Unlock()
		return
	}
	r.catalogFetching = true
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	entries, err := fetchModelCatalog(ctx, client, upstream, apiKey)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.catalogFetching = false
	if err != nil {
		r.catalogRetryAt = r.now().Add(endpointFetchRetryDelay)
		log.Printf("refresh model catalog: %v", err)
		return
	}
	r.catalogEntries = entries
	r.catalogFetchedAt = r.now()
	r.catalogRetryAt = time.Time{}
}
