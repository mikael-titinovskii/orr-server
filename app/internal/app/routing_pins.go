// Pins, pending pins, manual pins, and the restore/resolve helpers.
package app

import (
	"fmt"
	"strings"
)

// pinsForLocked returns the pin table of one key. The empty key is the default
// scope, whose table is the same object the embedded routingPrefs exposes, so
// the single-tenant field names the TUI and the v1 tests read still resolve.
func (r *routingState) pinsForLocked(keyID string) map[string]pinnedProvider {
	return r.keyPrefsLocked(keyID).pins
}

// pinsForRead returns one key's pin table without creating it, for callers that
// hold only the read lock. A nil map reads as empty, so a key with no entry yet
// reports no pins rather than writing the map under RLock.
func (r *routingState) pinsForRead(keyID string) map[string]pinnedProvider {
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.pins
	}
	return nil
}

func (r *routingState) pendingForRead(keyID string) map[string]persistedPin {
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.pendingPins
	}
	return nil
}

func (r *routingState) pendingForLocked(keyID string) map[string]persistedPin {
	return r.keyPrefsLocked(keyID).pendingPins
}

// manualForLocked returns the manual provider of one key for model. The default
// scope keeps its manual pin on the persisted model row, which is why this one
// accessor still distinguishes it: a user key's manual pin is memory-only.
func (r *routingState) manualForLocked(keyID, model string) string {
	if keyID == "" {
		return r.models[model].ManualPin
	}
	if prefs, ok := r.prefs[keyID]; ok {
		return prefs.manualPins[model]
	}
	return ""
}

func (r *routingState) setManualForLocked(keyID, model, provider string) {
	if keyID == "" {
		cfg := r.models[model]
		cfg.ManualPin = provider
		r.models[model] = cfg
		return
	}
	prefs := r.keyPrefsLocked(keyID)
	if provider == "" {
		delete(prefs.manualPins, model)
		return
	}
	prefs.manualPins[model] = provider
}

// manualProvidersLocked lists the providers any key pins manually for model, so
// a catalog refresh keeps them in the order rather than dropping a route a user
// explicitly chose. The default scope's manual pin is on the model row; every
// other key's is in its prefs entry.
func (r *routingState) manualProvidersLocked(model string) []string {
	var providers []string
	if provider := r.models[model].ManualPin; provider != "" {
		providers = append(providers, provider)
	}
	for _, prefs := range r.prefs {
		if provider := prefs.manualPins[model]; provider != "" && !containsString(providers, provider) {
			providers = append(providers, provider)
		}
	}
	return providers
}

func (r *routingState) setManualPin(model, provider string) error {
	return r.setManualPinFor("", model, provider)
}

func (r *routingState) setManualPinFor(keyID, model, provider string) error {
	r.pinActionsMu.Lock()
	defer r.pinActionsMu.Unlock()
	if !validModelID(model) {
		return fmt.Errorf("model %q must use author/model format", model)
	}
	if keyID != "" {
		r.mu.Lock()
		if provider != "" {
			if resolved, ok := r.resolveProviderLocked(keyID, model, provider); ok {
				provider = resolved
			}
		}
		r.setManualForLocked(keyID, model, provider)
		prefs := r.keyPrefsLocked(keyID)
		delete(prefs.pendingPins, model)
		if provider == "" {
			if pin, ok := prefs.pins[model]; ok && pin.manual {
				delete(prefs.pins, model)
			}
		} else {
			prefs.pins[model] = pinnedProvider{provider: provider, pinnedAt: r.now(), manual: true}
		}
		r.mu.Unlock()
		return nil
	}
	// The default scope (the instance's own key and the TUI) persists and commits
	// under the shared transaction guard: a failed write must leave the previous
	// manual instruction authoritative, so the change is not applied on error.
	var resolveErr error
	_, persistErr := r.updateModels(func(models map[string]providerConfig) (map[string]providerConfig, bool, error) {
		if provider != "" {
			resolved, ok := r.resolveProviderLocked("", model, provider)
			if !ok {
				// Once the endpoint cache is populated it is authoritative for
				// the model's providers, so an unresolved whitespace-free tag
				// is a typo and must be rejected. Before that (startup, no
				// fetches yet) accept the tag so it can be resolved once
				// endpoints arrive. Display names are always rejected.
				if len(r.endpointCache[model]) > 0 || strings.ContainsAny(provider, " \t\r\n") {
					resolveErr = fmt.Errorf("provider %q could not be resolved for model %s", provider, model)
					return nil, false, nil
				}
				resolved = provider
			}
			provider = resolved
		}
		cfg := models[model]
		cfg.ManualPin = provider
		models[model] = cfg
		return models, true, nil
	}, false, func(r *routingState) {
		r.modelRevisions[model]++
		delete(r.pendingPins, model)
		if provider == "" {
			delete(r.pins, model)
		} else {
			r.pins[model] = pinnedProvider{provider: provider, pinnedAt: r.now(), manual: true}
		}
	})
	if resolveErr != nil {
		return resolveErr
	}
	if persistErr != nil {
		return fmt.Errorf("persist manual provider pin: %w", persistErr)
	}
	return nil
}

// pinnedProvider is the provider requests are routed to.
//
// A manual pin is an instruction, not a preference: it is returned even when
// the provider is known to be blocked, so the request goes there and the
// refusal comes back. Routing around it would answer a question the user did
// not ask and hide the one thing they were trying to see. An automatic pin is
// orr's own choice, so a blocked or temporarily unavailable one is dropped and
// the ranked order is used instead.
func (r *routingState) pinnedProvider(model string) string {
	return r.pinnedProviderFor("", model)
}

func (r *routingState) pinnedProviderFor(keyID, model string) string {
	provider, manual := r.pinInfoFor(keyID, model)
	if !manual && (r.isBlockedFor(keyID, model, provider) || r.isTemporarilyUnavailableFor(keyID, model, provider)) {
		return ""
	}
	return provider
}

func (r *routingState) pinInfo(model string) (string, bool) {
	return r.pinInfoFor("", model)
}

func (r *routingState) pinInfoFor(keyID, model string) (string, bool) {
	r.mu.RLock()
	pins := r.pinsForRead(keyID)
	pin, ok := pins[model]
	if !ok {
		r.mu.RUnlock()
		return "", false
	}
	if !pin.manual && r.now().Sub(pin.pinnedAt) > r.pinTTL {
		// Upgrade to a write lock only when an expired pin must be deleted.
		r.mu.RUnlock()
		r.mu.Lock()
		pins = r.pinsForLocked(keyID)
		pin, ok = pins[model]
		if !ok {
			r.mu.Unlock()
			return "", false
		}
		if !pin.manual && r.now().Sub(pin.pinnedAt) > r.pinTTL {
			delete(pins, model)
		}
		r.mu.Unlock()
		return "", false
	}
	r.mu.RUnlock()
	return pin.provider, pin.manual
}

// manualPin reports whether model's provider was chosen by the user rather than
// by orr. It is the one predicate every gate asks — the daily run, the watchdog,
// the 429 failover, and the refusal reroute — so none of them can disagree with
// the routing decision itself about whether a model is pinned.
func (r *routingState) manualPin(model string) bool {
	return r.manualPinFor("", model)
}

func (r *routingState) manualPinFor(keyID, model string) bool {
	if _, manual := r.pinInfoFor(keyID, model); manual {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.manualForLocked(keyID, model) != ""
}

func (r *routingState) resolveProvider(model, provider string) (string, bool) {
	if provider == "" {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveProviderLocked("", model, provider)
}

// resolveProviderFor resolves a response's provider against one key's own
// routing state. A response that carries only the display name ("Together")
// names several endpoint tags, and the key's pin decides which one answered;
// the default scope's order must not label another key's traffic.
func (r *routingState) resolveProviderFor(keyID, model, provider string) (string, bool) {
	if provider == "" {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveProviderLocked(keyID, model, provider)
}

func (r *routingState) pin(model, provider string) {
	r.pinFor("", model, provider)
}

func (r *routingState) pinFor(keyID, model, provider string) {
	if model == "" || provider == "" {
		return
	}
	r.mu.Lock()
	provider = r.providerTagLocked(keyID, model, provider)
	r.pinsForLocked(keyID)[model] = pinnedProvider{provider: provider, pinnedAt: r.now(), manual: true}
	r.mu.Unlock()
}

func (r *routingState) autoPin(model, provider string) bool {
	return r.autoPinFor("", model, provider)
}

func (r *routingState) autoPinFor(keyID, model, provider string) bool {
	if model == "" || provider == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pins := r.pinsForLocked(keyID)
	pending := r.pendingForLocked(keyID)
	resolved, ok := r.resolveProviderLocked(keyID, model, provider)
	if !ok {
		// Keep direct callers compatible with provider tags that have not been
		// observed yet. Proxy response handling checks resolution first.
		resolved = provider
	}
	// A manual user pin always overrides automatic sticky routing.
	if existing, ok := pins[model]; ok && existing.manual {
		return false
	}
	// Sticky routing to a provider this account cannot reach would turn every
	// following request into the same refusal.
	if r.isBlockedForLocked(keyID, model, resolved, r.now()) {
		return false
	}
	if providerUnavailableLocked(r.ensureUnavailableLocked(keyID, model), resolved, r.now()) {
		return false
	}
	delete(pending, model)
	pins[model] = pinnedProvider{provider: resolved, pinnedAt: r.now(), manual: false}
	return true
}

// ensureAutoPin turns the provider selected from the ranked order into the
// model's sticky automatic route when no live pin exists. Automatic selection
// is a real pin, not an implicit preference: callers can therefore render the
// same state that requests use, and the request that creates it can disable
// fallbacks before it is sent upstream.
func (r *routingState) ensureAutoPin(model, provider string) bool {
	return r.ensureAutoPinFor("", model, provider)
}

func (r *routingState) ensureAutoPinFor(keyID, model, provider string) bool {
	if model == "" || provider == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pins := r.pinsForLocked(keyID)
	pending := r.pendingForLocked(keyID)
	limited := r.ensureUnavailableLocked(keyID, model)
	now := r.now()
	if existing, ok := pins[model]; ok {
		if existing.manual {
			return false
		}
		if now.Sub(existing.pinnedAt) <= r.pinTTL && !r.isBlockedForLocked(keyID, model, existing.provider, now) && !providerUnavailableLocked(limited, existing.provider, now) {
			return false
		}
		delete(pins, model)
	}
	resolved, ok := r.resolveProviderLocked(keyID, model, provider)
	if !ok || r.isBlockedForLocked(keyID, model, resolved, now) || providerUnavailableLocked(limited, resolved, now) {
		return false
	}
	delete(pending, model)
	pins[model] = pinnedProvider{provider: resolved, pinnedAt: now}
	return true
}

func (r *routingState) unpin(model string) {
	r.unpinFor("", model)
}

func (r *routingState) unpinFor(keyID, model string) {
	if model == "" {
		return
	}
	r.mu.Lock()
	delete(r.pinsForLocked(keyID), model)
	delete(r.pendingForLocked(keyID), model)
	r.mu.Unlock()
}

// renameModelForKey moves one key's routing controls from a renamed alias to
// its new name: pins, manual override, refusals and transient exclusions.
func (r *routingState) renameModelForKey(keyID, from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if keyID == "" {
		if pin, ok := r.pins[from]; ok {
			delete(r.pins, from)
			r.pins[to] = pin
		}
		if pin, ok := r.pendingPins[from]; ok {
			delete(r.pendingPins, from)
			r.pendingPins[to] = pin
		}
		return
	}
	prefs := r.keyPrefsLocked(keyID)
	if pin, ok := prefs.pins[from]; ok {
		delete(prefs.pins, from)
		prefs.pins[to] = pin
	}
	if pin, ok := prefs.pendingPins[from]; ok {
		delete(prefs.pendingPins, from)
		prefs.pendingPins[to] = pin
	}
	if provider, ok := prefs.manualPins[from]; ok {
		delete(prefs.manualPins, from)
		prefs.manualPins[to] = provider
	}
	if blocked, ok := prefs.blocked[from]; ok {
		delete(prefs.blocked, from)
		prefs.blocked[to] = blocked
	}
	if unavailable, ok := prefs.temporarilyUnavailable[from]; ok {
		delete(prefs.temporarilyUnavailable, from)
		prefs.temporarilyUnavailable[to] = unavailable
	}
}

// forgetModelForKey clears one key's routing state for a model that no longer
// exists — its pins, manual override, refusals and transient exclusions. A
// deleted virtual alias recreated later starts clean even if its base changed.
func (r *routingState) forgetModelForKey(keyID, model string) {
	if model == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if keyID == "" {
		delete(r.pins, model)
		delete(r.pendingPins, model)
		if cfg, ok := r.models[model]; ok {
			cfg.ManualPin = ""
			cfg.Blocked = nil
			r.models[model] = cfg
		}
		return
	}
	prefs := r.keyPrefsLocked(keyID)
	delete(prefs.pins, model)
	delete(prefs.pendingPins, model)
	delete(prefs.manualPins, model)
	delete(prefs.blocked, model)
	delete(prefs.temporarilyUnavailable, model)
}

func (r *routingState) restorePins(pins map[string]persistedPin) {
	r.restorePinsFor("", pins)
}

func (r *routingState) restorePinsFor(keyID string, pins map[string]persistedPin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := r.pinsForLocked(keyID)
	pending := r.pendingForLocked(keyID)
	for model, pin := range pins {
		if model == "" || pin.Provider == "" {
			continue
		}
		if existing, ok := active[model]; ok && existing.manual {
			continue
		}
		if pin.PinnedAt.IsZero() {
			// A pin persisted without a timestamp (for example from an older
			// stats.json import) would otherwise look expired immediately.
			pin.PinnedAt = r.now()
		}
		provider, resolved := r.resolveProviderLocked(keyID, model, pin.Provider)
		if !resolved {
			// The endpoint cache is not populated yet at startup; keep the pin
			// pending and resolve it once endpoints for the model are fetched.
			// A pin the persisted refusal list already refuses is dropped
			// instead: restoring it would show a pin requests never use.
			if r.isBlockedForLocked(keyID, model, pin.Provider, r.now()) {
				continue
			}
			pending[model] = pin
			continue
		}
		if r.isBlockedForLocked(keyID, model, provider, r.now()) {
			continue
		}
		delete(pending, model)
		active[model] = pinnedProvider{provider: provider, pinnedAt: pin.PinnedAt, manual: pin.Manual}
	}
}

// restoreScopeSettings installs one key's persisted controls and manual pins.
// The default scope's manual pins are not restored here: they arrive on the
// persisted model row and are set by newRoutingState, so only a user key's are
// replayed from the persisted pin list.
func (r *routingState) restoreScopeSettings(keyID string, timeWeight float64, degradation *bool, pins map[string]persistedPin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prefs := r.keyPrefsLocked(keyID)
	prefs.timeWeight = clampTimeWeight(timeWeight)
	if degradation != nil {
		prefs.degradation = *degradation
	}
	if keyID == "" {
		return
	}
	for model, pin := range pins {
		if pin.Manual {
			r.setManualForLocked(keyID, model, pin.Provider)
		}
	}
}

func (r *routingState) resolvePendingPins(model string) {
	r.resolvePendingPinsFor("", model)
}

// resolvePendingPins moves a startup-restored automatic pin into the active
// pins once its provider can be resolved against the fetched endpoints.
func (r *routingState) resolvePendingPinsFor(keyID, model string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pins := r.pinsForLocked(keyID)
	pending := r.pendingForLocked(keyID)
	pin, ok := pending[model]
	if !ok {
		return
	}
	provider, resolved := r.resolveProviderLocked(keyID, model, pin.Provider)
	if !resolved {
		return
	}
	delete(pending, model)
	if existing, ok := pins[model]; ok && existing.manual {
		return
	}
	if r.isBlockedForLocked(keyID, model, provider, r.now()) {
		// The provider was refused while the pin waited for its endpoints.
		return
	}
	pins[model] = pinnedProvider{provider: provider, pinnedAt: pin.PinnedAt, manual: pin.Manual}
}

// providerTagLocked is the lock-free variant for callers that already hold r.mu.
func (r *routingState) providerTagLocked(keyID, model, provider string) string {
	tag, _ := r.resolveProviderLocked(keyID, model, provider)
	return tag
}

// resolveProviderLocked maps a provider name or tag to the tag of the endpoint
// that serves it, for one key. The key's own pin is preferred when the response
// only carries a display name; the default scope's pin must not steer a user
// key's resolution, because the two keys may route to different endpoints of the
// same provider.
func (r *routingState) resolveProviderLocked(keyID, model, provider string) (string, bool) {
	if provider == "" {
		return "", false
	}
	dataModel := r.dataModel(keyID, model)
	endpoints := r.endpointCache[dataModel]
	for _, ep := range endpoints {
		if ep.Tag == provider {
			return provider, true
		}
	}

	resolveByName := func(tags []string) (string, bool) {
		for _, tag := range tags {
			for _, ep := range endpoints {
				if ep.Tag == tag && strings.EqualFold(ep.ProviderName, provider) {
					return ep.Tag, true
				}
			}
			if tag == provider {
				return tag, true
			}
		}
		return "", false
	}

	// Prefer the endpoint used by the key's current pin when the response only
	// has the provider display name. Expired automatic pins must not steer
	// resolution.
	if pin, ok := r.pinsForRead(keyID)[model]; ok && pin.provider != "" && (pin.manual || r.now().Sub(pin.pinnedAt) <= r.pinTTL) {
		if tag, ok := resolveByName([]string{pin.provider}); ok {
			return tag, true
		}
	}
	if cfg, ok := r.models[dataModel]; ok {
		if tag, ok := resolveByName(cfg.Order); ok {
			return tag, true
		}
		if tag, ok := resolveByName(cfg.Only); ok {
			return tag, true
		}
	}
	if names, ok := r.nameMap[dataModel]; ok {
		if tag, ok := names[provider]; ok {
			return tag, true
		}
		for name, tag := range names {
			if strings.EqualFold(name, provider) {
				return tag, true
			}
		}
	}
	return provider, false
}
