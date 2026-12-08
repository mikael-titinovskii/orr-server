// Provider location metadata: the countries OpenRouter's provider catalog
// declares for a provider's headquarters and datacenter locations.
package app

import (
	"context"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	// The provider catalog changes when a provider opens or closes a datacenter,
	// which is far slower than the endpoint list. A day keeps it warm across a
	// serve while still noticing a move within a day.
	providerLocationsTTL = 24 * time.Hour
	// A failed fetch should not be repeated on every answered request, but a
	// transient failure should not blank the columns for a day either.
	providerLocationsRetryDelay = time.Minute
)

// providerLocation is the part of a provider's catalog entry the routing table
// shows. The catalog also carries the provider's name and policy URLs, which the
// table does not use.
type providerLocation struct {
	Headquarters string
	Datacenters  []string
}

type providerLocations map[string]providerLocation

type providerCatalog struct {
	Data []providerCatalogEntry `json:"data"`
}

type providerCatalogEntry struct {
	Slug         string   `json:"slug"`
	Headquarters string   `json:"headquarters"`
	Datacenters  []string `json:"datacenters"`
}

func fetchProviderLocations(ctx context.Context, client *http.Client, apiBase, apiKey string) (providerLocations, error) {
	endpoint := strings.TrimRight(apiBase, "/") + "/providers"
	var catalog providerCatalog
	if err := fetchJSON(ctx, client, http.MethodGet, endpoint, apiKey, &catalog, 4<<20); err != nil {
		return nil, err
	}
	locations := make(providerLocations, len(catalog.Data))
	for _, entry := range catalog.Data {
		slug := strings.ToLower(strings.TrimSpace(entry.Slug))
		if slug == "" {
			continue
		}
		locations[slug] = providerLocation{
			Headquarters: strings.ToUpper(strings.TrimSpace(entry.Headquarters)),
			Datacenters:  countryCodes(entry.Datacenters),
		}
	}
	return locations, nil
}

// countryCodes normalizes a provider's declared country list: uppercase, no
// blanks, no duplicates, sorted so a row does not reorder between polls.
func countryCodes(codes []string) []string {
	seen := make(map[string]bool, len(codes))
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	sort.Strings(out)
	return out
}

// providerSlug returns the provider half of an endpoint tag. A tag has the shape
// provider[/variant][/region][/tier], so the segment before the first slash names
// the catalog entry; a plain tag is the slug itself.
func providerSlug(tag string) string {
	slug, _, _ := strings.Cut(tag, "/")
	return slug
}

// lookup returns the declared location for an endpoint tag. A tag whose provider
// the catalog does not list is simply absent, so the row stays blank.
func (l providerLocations) lookup(tag string) (providerLocation, bool) {
	location, ok := l[providerSlug(tag)]
	return location, ok
}

// refreshProviderLocations refills the shared provider-location cache. It is
// instance-wide — the catalog is not key-scoped — so one fetch serves every
// model and every tenant. The in-flight flag dedupes concurrent readers, and a
// failure arms a retry floor instead of retrying on every answered request.
func (r *routingState) refreshProviderLocations(client *http.Client, apiBase, apiKey string) {
	r.mu.Lock()
	now := r.now()
	if r.locationsFetching {
		r.mu.Unlock()
		return
	}
	if !r.locationsFetchedAt.IsZero() && now.Sub(r.locationsFetchedAt) < providerLocationsTTL {
		r.mu.Unlock()
		return
	}
	if !r.locationsRetryAt.IsZero() && !r.locationsRetryAt.After(now) && now.Sub(r.locationsRetryAt) < providerLocationsRetryDelay {
		r.mu.Unlock()
		return
	}
	r.locationsFetching = true
	r.mu.Unlock()

	locations, err := fetchProviderLocations(context.Background(), client, apiBase, apiKey)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.locationsFetching = false
	if err != nil {
		r.locationsRetryAt = r.now()
		log.Printf("refresh provider locations: %v", err)
		return
	}
	r.providerLocations = locations
	r.locationsFetchedAt = r.now()
	r.locationsRetryAt = time.Time{}
}
