package app

import (
	"net/http"
	"sort"
	"time"
)

// --- expenses --------------------------------------------------------------

type apiDaySpend struct {
	Day    string  `json:"day"`
	Cost   float64 `json:"cost"`
	Tokens int64   `json:"tokens"`
}

type apiSpendWindow struct {
	M1  float64 `json:"m1"`
	M10 float64 `json:"m10"`
	M60 float64 `json:"m60"`
	M8h float64 `json:"m8h"`
}

type apiProviderSpend struct {
	Provider string         `json:"provider"`
	Spend    apiSpendWindow `json:"spend"`
}

type apiModelSpend struct {
	Model     string             `json:"model"`
	Providers []apiProviderSpend `json:"providers"`
}

type apiExpenses struct {
	Budget      float64         `json:"budget"`
	CreditSpend float64         `json:"credit_spend"`
	CreditMonth string          `json:"credit_month"`
	Days        []apiDaySpend   `json:"days"`
	Windows     []apiModelSpend `json:"windows"`
}

// expensesPayload rebuilds the Expenses page from the retained window records:
// the per-day history, the budget, and each model's providers over the four
// spend windows, ordered by the widest window first. Every model/provider pair
// with traffic in the window is listed — v1's dashboard dropped groups below a
// cent to keep a terminal table readable, but the web table renders sub-cent
// figures, which is what its provider rows are for.
func (a *managementAPI) expensesPayload(key string) apiExpenses {
	snap := a.p.keyStats(key).snapshot()
	// The budget and the monthly credit spend describe the selected key: the
	// poll runs with the key the traffic arrived on, so each tenant sees its own
	// OpenRouter limit. The default scope (the instance key) is polled on the
	// timer in serve.go.
	now := a.p.now()

	days := make([]apiDaySpend, 0, len(snap.DailyCosts))
	for day, cost := range snap.DailyCosts {
		days = append(days, apiDaySpend{Day: day, Cost: cost, Tokens: snap.DailyTokens[day]})
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })

	windows := []time.Duration{time.Minute, 10 * time.Minute, time.Hour, spendWindowRetention}
	sortWindows := []time.Duration{spendWindowRetention, time.Hour, 10 * time.Minute, time.Minute}
	groups := groupByModelProvider(snapshotWindowRecords(snap))
	sortSpendGroups(groups, now, sortWindows)

	models := make([]apiModelSpend, 0, len(groups))
	for _, group := range groups {
		providers := make([]apiProviderSpend, 0, len(group.providers))
		for _, provider := range group.providers {
			costs, _ := spendWindowTotals(provider.records, now, windows)
			providers = append(providers, apiProviderSpend{
				Provider: provider.provider,
				Spend:    apiSpendWindow{M1: costs[0], M10: costs[1], M60: costs[2], M8h: costs[3]},
			})
		}
		models = append(models, apiModelSpend{Model: group.model, Providers: providers})
	}

	return apiExpenses{
		Budget:      snap.Budget,
		CreditSpend: snap.CreditSpend,
		CreditMonth: snap.CreditMonth,
		Days:        days,
		Windows:     models,
	}
}

func (a *managementAPI) serveExpenses(w http.ResponseWriter, r *http.Request) {
	key, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	if key == "" {
		apiJSON(w, 200, apiExpenses{Days: []apiDaySpend{}, Windows: []apiModelSpend{}})
		return
	}
	apiJSON(w, 200, a.expensesPayload(key))
}
