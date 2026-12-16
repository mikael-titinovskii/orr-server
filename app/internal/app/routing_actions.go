package app

import "time"

// restoreAutomaticPin reveals the automatic route hidden by a manual override.
func restoreAutomaticPin(routing *routingState, stats *stats, model string) {
	restoreAutomaticPinFor(routing, stats, "", model)
}

func restoreAutomaticPinFor(routing *routingState, stats *stats, keyID, model string) {
	routing.pinActionsMu.Lock()
	defer routing.pinActionsMu.Unlock()
	// Another client may have installed a new override after the caller cleared
	// its own. Never replace that newer manual choice with the saved automatic pin.
	if _, ok := routing.configFor(keyID, model); !ok || routing.manualPinFor(keyID, model) {
		return
	}
	if pin, ok := stats.providerPinsSnapshot()[model]; ok && !pin.Manual {
		routing.restorePinsFor(keyID, map[string]persistedPin{model: pin})
		if provider, manual := routing.pinInfoFor(keyID, model); provider != "" && !manual {
			return
		}
		stats.clearAutoPin(model)
		// Do not let an unresolved saved pin replace the fallback selected below
		// if endpoint discovery completes later.
		routing.unpinFor(keyID, model)
	}

	cfg, ok := routing.configFor(keyID, model)
	if !ok {
		return
	}
	providers := cfg.Order
	if len(providers) == 0 {
		providers = cfg.Only
	}
	pool := stats.benchmarkPool(routing.dataModel(keyID, model))
	now := routing.now()
	cutoff := now.Add(-routing.pinTTL)
	blocked := routing.blockedProvidersFor(keyID, model)
	apiErrors := providerAPIErrorRates(stats.snapshot().Records, model, now)
	for _, provider := range providers {
		if _, refused := blocked[provider]; refused || apiErrors[provider] > 0 {
			continue
		}
		var measuredAt time.Time
		for _, sample := range pool[provider] {
			if sample.TPS > 0 && !sample.Time.Before(cutoff) && sample.Time.After(measuredAt) {
				measuredAt = sample.Time
			}
		}
		if measuredAt.IsZero() {
			continue
		}
		pin := persistedPin{Provider: provider, PinnedAt: measuredAt}
		stats.setAutoPinAt(model, provider, measuredAt)
		routing.restorePinsFor(keyID, map[string]persistedPin{model: pin})
		return
	}

	provider := routing.activeFor(keyID, model, stats.snapshot().Observed[model])
	if routing.ensureAutoPinFor(keyID, model, provider) {
		stats.setAutoPin(model, provider)
	}
}
