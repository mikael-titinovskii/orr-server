package app

import (
	"sort"
	"time"
)

// noScore marks a missing measurement so it never shades a cell or scores a
// column.
const noScore = -1

// providerGroup is one (model, provider) pair with its request records.
type providerGroup struct {
	model    string
	provider string
	records  []requestRecord
	latest   time.Time
}

// modelGroup is a model with its providers, ordered by most recent activity.
type modelGroup struct {
	model     string
	providers []providerGroup
	latest    time.Time
}

// providerGroupKey identifies one (model, provider) pair. A struct key avoids
// collisions from slashes inside model or provider names.
type providerGroupKey struct {
	model    string
	provider string
}

// groupByModelProvider groups records by (model, provider), ordered by most
// recent activity: models first, then providers within each model.
func groupByModelProvider(records []requestRecord) []modelGroup {
	byKey := make(map[providerGroupKey]*providerGroup)
	for _, r := range records {
		if r.Model == "" || r.Provider == "" {
			continue
		}
		key := providerGroupKey{model: r.Model, provider: r.Provider}
		pg, ok := byKey[key]
		if !ok {
			pg = &providerGroup{model: r.Model, provider: r.Provider}
			byKey[key] = pg
		}
		pg.records = append(pg.records, r)
		if r.Time.After(pg.latest) {
			pg.latest = r.Time
		}
	}
	byModel := make(map[string]*modelGroup)
	for _, pg := range byKey {
		mg, ok := byModel[pg.model]
		if !ok {
			mg = &modelGroup{model: pg.model}
			byModel[pg.model] = mg
		}
		mg.providers = append(mg.providers, *pg)
		if pg.latest.After(mg.latest) {
			mg.latest = pg.latest
		}
	}
	groups := make([]modelGroup, 0, len(byModel))
	for _, mg := range byModel {
		sort.Slice(mg.providers, func(i, j int) bool {
			pi, pj := mg.providers[i], mg.providers[j]
			if !pi.latest.Equal(pj.latest) {
				return pi.latest.After(pj.latest)
			}
			return pi.provider < pj.provider
		})
		groups = append(groups, *mg)
	}
	sort.Slice(groups, func(i, j int) bool {
		gi, gj := groups[i], groups[j]
		if !gi.latest.Equal(gj.latest) {
			return gi.latest.After(gj.latest)
		}
		return gi.model < gj.model
	})
	return groups
}

// groupErrorRateValues returns the API and tool error rates across records, as
// percentages, or noScore when there is nothing to judge.
func groupErrorRateValues(records []requestRecord) (api, tools float64) {
	var total, apiErrs, toolReqs, toolErrs int
	for _, r := range records {
		// A record with no response status was cancelled by orr — the
		// benchmark gate, a client disconnect — and is not the provider
		// failing, so it belongs to neither side of the ratio.
		if r.Status == 0 {
			continue
		}
		total++
		if r.apiError() {
			apiErrs++
		}
		if r.ToolCalls > 0 {
			toolReqs++
			if r.apiError() {
				toolErrs++
			}
		}
	}
	if total == 0 {
		return noScore, noScore
	}
	api = float64(apiErrs) / float64(total) * 100
	tools = noScore
	if toolReqs > 0 {
		tools = float64(toolErrs) / float64(toolReqs) * 100
	}
	return api, tools
}

// snapshotWindowRecords returns the larger rolling-window buffer in production.
// The fallback keeps direct statsSnapshot fixtures useful in focused tests.
func snapshotWindowRecords(snap statsSnapshot) []requestRecord {
	if len(snap.WindowRecords) > 0 {
		return snap.WindowRecords
	}
	return snap.Records
}

func spendWindowTotals(records []requestRecord, now time.Time, windows []time.Duration) ([]float64, []int) {
	costs := make([]float64, len(windows))
	counts := make([]int, len(windows))
	for _, record := range records {
		for i, window := range windows {
			if !record.Time.Before(now.Add(-window)) {
				costs[i] += record.Cost
				counts[i]++
			}
		}
	}
	return costs, counts
}

// sortSpendGroups orders both model groups and their provider rows by the
// supplied spend-window priority, descending at each window.
func sortSpendGroups(groups []modelGroup, now time.Time, windows []time.Duration) {
	providerTotals := make(map[providerGroupKey][]float64)
	modelTotals := make(map[string][]float64)
	for i := range groups {
		modelTotals[groups[i].model] = make([]float64, len(windows))
		for _, provider := range groups[i].providers {
			costs, _ := spendWindowTotals(provider.records, now, windows)
			providerTotals[providerGroupKey{model: provider.model, provider: provider.provider}] = costs
			for j, cost := range costs {
				modelTotals[groups[i].model][j] += cost
			}
		}
		sort.SliceStable(groups[i].providers, func(a, b int) bool {
			left := groups[i].providers[a]
			right := groups[i].providers[b]
			return spendTotalsGreater(
				providerTotals[providerGroupKey{model: left.model, provider: left.provider}],
				providerTotals[providerGroupKey{model: right.model, provider: right.provider}],
			)
		})
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return spendTotalsGreater(modelTotals[groups[i].model], modelTotals[groups[j].model])
	})
}

func spendTotalsGreater(left, right []float64) bool {
	for i := 0; i < min(len(left), len(right)); i++ {
		if left[i] != right[i] {
			return left[i] > right[i]
		}
	}
	return false
}
