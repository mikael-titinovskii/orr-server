// Endpoint cache and provider-order refresh.
package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

const endpointCacheTTL = 5 * time.Minute

// endpointFetchRetryDelay bounds how often the endpoint cache is refilled after
// a failed fetch. Clearing the TTL marker on failure is what lets the next
// request retry instead of waiting out the cache window; without a floor on that
// retry, an upstream that keeps failing turns every answered request into
// another catalog GET and another log line.
const endpointFetchRetryDelay = 30 * time.Second

// modelOrderRetryDelay bounds how often the once-per-day catalog refresh is
// retried after it fails. The schedule only knows that the catalog is still
// stale, which is exactly what a failure leaves behind, so without this the
// refresh — and the benchmark run it carries — is re-attempted per request.
const modelOrderRetryDelay = time.Minute

func (r *routingState) refreshEndpoints(model string, client *http.Client, upstream, apiKey string) {
	if isAliasModel(model) {
		// An alias id resolves to a model but exposes no endpoint list of its own,
		// so this request could never succeed. The guard matches the order refresh:
		// nothing is fetched, and the alias keeps whatever order and measurements it
		// already has.
		return
	}
	r.mu.Lock()
	if model == "" {
		r.mu.Unlock()
		return
	}
	now := r.now()
	if retryAt, ok := r.endpointRetryAt[model]; ok && !retryAt.After(now) && now.Sub(retryAt) < endpointFetchRetryDelay {
		r.mu.Unlock()
		return
	}
	if last, ok := r.endpointFetchedAt[model]; ok && now.Sub(last) < endpointCacheTTL {
		r.mu.Unlock()
		return
	}
	// Mark as fetched now so concurrent requests don't pile up.
	r.endpointFetchedAt[model] = now
	r.mu.Unlock()

	result, err := fetchEndpoints(context.Background(), client, upstream, apiKey, model)
	if err != nil {
		// Do not burn the TTL on a failed fetch: clear the marker so the next
		// request retries instead of waiting out the full cache window, but keep
		// the retry on a floor so a provider catalog that keeps failing does not
		// get a fresh GET from every answered request.
		r.mu.Lock()
		delete(r.endpointFetchedAt, model)
		r.endpointRetryAt[model] = r.now()
		r.mu.Unlock()
		log.Printf("refresh endpoints for %s: %v", model, err)
		return
	}
	meta, nameMap := endpointMetaFromList(result)
	r.mu.Lock()
	r.endpointCache[model] = meta
	r.nameMap[model] = nameMap
	r.endpointFetchedAt[model] = r.now()
	delete(r.endpointRetryAt, model)
	r.mu.Unlock()
	r.resolvePendingPins(model)
}

func (r *routingState) refreshModelOrder(model string, client *http.Client, upstream, apiKey string, maxProviders int, cacheOnly bool) error {
	if !validModelID(model) {
		return errors.New("invalid model")
	}
	if isAliasModel(model) {
		return nil
	}
	r.mu.RLock()
	refreshRevision := r.modelRevisions[model]
	r.mu.RUnlock()
	result, err := fetchEndpoints(context.Background(), client, upstream, apiKey, model)
	if err != nil {
		log.Printf("refresh provider order for %s: %v", model, err)
		return err
	}
	endpoints := compatibleEndpoints(result.Data.Endpoints)
	endpoints = rankEndpoints(endpoints, cacheOnly)
	if len(endpoints) == 0 {
		return errors.New("no compatible endpoints")
	}
	ranked := make([]string, len(endpoints))
	for i, endpoint := range endpoints {
		ranked[i] = endpoint.Tag
	}
	// Blocked providers are held out of the maxProviders budget rather than
	// counted against it. Letting them consume slots is how a model with a
	// strict guardrail ends up carrying a short list of mostly unreachable
	// providers while reachable ones are truncated away; they are appended
	// afterward so the dashboard can still show them, marked broken.
	r.mu.RLock()
	blocked := blockedSet(r.models[model], r.now())
	r.mu.RUnlock()
	routable, unroutable := partitionBlocked(ranked, blocked)
	if len(routable) == 0 {
		// Every endpoint this catalog offers is refused. Keep the ranking so
		// the dashboard has something to describe, and let the refusals be
		// re-probed when they expire.
		routable, unroutable = ranked, nil
	}
	limit := min(max(1, maxProviders), len(routable))
	order := append(append(make([]string, 0, limit+len(unroutable)), routable[:limit]...), unroutable...)

	meta, nameMap := endpointMetaFromList(result)

	// The commit and the providers-file write ride the shared model transaction.
	// The modelRevisions comparison is kept as the long-range guard — it catches
	// a refresh racing a concurrent change to this model between the fetch and
	// the commit — while a failed write only loses the refresh until the next
	// one, so the order is kept in memory and the error logged instead of
	// failing the request.
	changed, err := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		if r.modelRevisions[model] != refreshRevision {
			return nil, false, errors.New("model changed during refresh")
		}
		modelConfig := models[model]
		modelConfig.Order = order
		modelConfig.UpdatedAt = r.now()
		for _, provider := range r.manualProvidersLocked(model) {
			if !containsString(modelConfig.Order, provider) {
				modelConfig.Order = append(modelConfig.Order, provider)
			}
		}
		models[model] = modelConfig
		return models, true, nil
	}, true, func(r *routingState) {
		r.endpointCache[model] = meta
		r.endpointFetchedAt[model] = r.now()
		r.nameMap[model] = nameMap
		r.modelRevisions[model]++
	})
	if !changed {
		return err
	}

	r.resolvePendingPins(model)
	// Every key's startup pin may have been waiting on this model's endpoints.
	r.mu.RLock()
	scopeIDs := make([]string, 0, len(r.prefs))
	for keyID := range r.prefs {
		scopeIDs = append(scopeIDs, keyID)
	}
	r.mu.RUnlock()
	for _, keyID := range scopeIDs {
		r.resolvePendingPinsFor(keyID, model)
	}
	if err != nil {
		log.Printf("persist provider order for %s: %v", model, err)
		return err
	}
	return nil
}

func (r *routingState) maybeRefreshModelOrder(model string, client *http.Client, upstream, apiKey string, maxProviders int, cacheOnly bool) <-chan struct{} {
	if !validModelID(model) {
		return nil
	}
	r.mu.Lock()
	cfg, ok := r.models[model]
	if !ok {
		r.mu.Unlock()
		return nil
	}
	now := r.now()
	today := now.Format(time.DateOnly)
	if len(cfg.Order) > 0 && cfg.UpdatedAt.Format(time.DateOnly) == today {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()
	// The retry floor lives in launchModelOrderRefresh, so an automatic caller that
	// is backing off gets nil there rather than being checked twice.
	return r.launchModelOrderRefresh(model, client, upstream, apiKey, maxProviders, cacheOnly, false)
}

// forceRefreshModelOrder refreshes the provider order for model immediately,
// bypassing the once-per-day check. It is used for manual refreshes from the
// dashboard and still guards against concurrent refreshes of the same model.
func (r *routingState) forceRefreshModelOrder(model string, client *http.Client, upstream, apiKey string, maxProviders int, cacheOnly bool) {
	if !validModelID(model) {
		return
	}
	r.mu.Lock()
	if _, ok := r.models[model]; !ok {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.launchModelOrderRefresh(model, client, upstream, apiKey, maxProviders, cacheOnly, true)
}

// launchModelOrderRefresh starts one provider-order refresh for model unless one
// is already in flight, in which case the caller gets the running one's channel.
// An automatic launch (force false) also honors the retry delay a refresh that
// left the catalog stale put behind; a refresh the user asked for (force true)
// does not.
func (r *routingState) launchModelOrderRefresh(model string, client *http.Client, upstream, apiKey string, maxProviders int, cacheOnly bool, force bool) <-chan struct{} {
	r.mu.Lock()
	if r.modelOrderUpdating[model] {
		done := r.modelOrderDone[model]
		r.mu.Unlock()
		return done
	}
	if !force {
		now := r.now()
		if failedAt := r.modelOrderFailedAt[model]; !failedAt.IsZero() && !failedAt.After(now) && now.Sub(failedAt) < modelOrderRetryDelay {
			r.mu.Unlock()
			return nil
		}
	}
	done := make(chan struct{})
	r.modelOrderUpdating[model] = true
	r.modelOrderDone[model] = done
	r.mu.Unlock()

	r.refreshWG.Add(1)
	go func() {
		defer r.refreshWG.Done()
		defer func() {
			r.mu.Lock()
			delete(r.modelOrderUpdating, model)
			delete(r.modelOrderDone, model)
			r.mu.Unlock()
			close(done)
		}()
		err := r.refreshModelOrder(model, client, upstream, apiKey, maxProviders, cacheOnly)
		r.mu.Lock()
		// The floor is a statement about the catalog, so it is armed only while the
		// catalog is still stale. A refresh that committed its order and then failed
		// to write the file has nothing to retry, and a later per-model change that
		// made the fetch fail is not an outage either.
		cfg, known := r.models[model]
		stale := !known || cfg.UpdatedAt.Format(time.DateOnly) != r.now().Format(time.DateOnly)
		if err != nil && stale {
			r.modelOrderFailedAt[model] = r.now()
		} else {
			delete(r.modelOrderFailedAt, model)
		}
		r.mu.Unlock()
	}()
	return done
}

// waitForRefreshes blocks until in-flight provider-order refreshes finish, so
// shutdown does not race a database write.
func (r *routingState) waitForRefreshes() {
	r.refreshWG.Wait()
}

// endpointMetaFromList converts a fetched endpoint list into the routing cache
// shape, sorted by tag, with a provider-name -> tag map that prefers the
// slash-less base tag and otherwise the lexicographically first variant.
func endpointMetaFromList(result endpointList) ([]endpointMeta, map[string]string) {
	meta := make([]endpointMeta, 0, len(result.Data.Endpoints))
	for _, ep := range result.Data.Endpoints {
		throughput, latency := 0.0, 0.0
		if ep.Throughput != nil {
			throughput = ep.Throughput.P50
		}
		if ep.Latency != nil {
			latency = ep.Latency.P50
		}
		meta = append(meta, endpointMeta{
			Tag:                     ep.Tag,
			ProviderName:            ep.ProviderName,
			Pricing:                 ep.Pricing,
			SupportsImplicitCaching: ep.SupportsImplicitCaching,
			Throughput:              throughput,
			Latency:                 latency,
			Quantization:            ep.Quantization,
			Compatible:              ep.Status == 0 && supports(ep, "tools") && supports(ep, "tool_choice"),
		})
	}
	sort.SliceStable(meta, func(i, j int) bool {
		return meta[i].Tag < meta[j].Tag
	})
	nameMap := make(map[string]string, len(meta))
	for _, ep := range meta {
		existing, exists := nameMap[ep.ProviderName]
		if !exists || (!strings.Contains(ep.Tag, "/") && strings.Contains(existing, "/")) {
			nameMap[ep.ProviderName] = ep.Tag
		}
	}
	return meta, nameMap
}
