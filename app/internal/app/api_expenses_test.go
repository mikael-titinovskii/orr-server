package app

import (
	"testing"
	"time"
)

// TestExpensesPayloadReportsTheKeyBudget pins where the budget comes from: the
// selected key's own scope, which the per-key credit poll fills from traffic on
// that key. The instance key's figures must not leak into a tenant's page.
func TestExpensesPayloadReportsTheKeyBudget(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	p := &proxy{
		cfg:     config{},
		now:     func() time.Time { return now },
		stats:   newStats(),
		claimed: map[string]bool{"tenant": true},
	}
	p.scopes = newStatsSet(p.stats)
	api := &managementAPI{p: p}

	p.stats.budget = 10
	p.stats.creditSpend = 0.02
	p.stats.creditMonth = "2026-12"

	tenant := p.keyStats("tenant")
	tenant.budget = 1000
	tenant.creditSpend = 14.97
	tenant.creditMonth = "2026-12"

	got := api.expensesPayload("tenant")
	if got.Budget != 1000 {
		t.Fatalf("budget = %v, want the key's 1000", got.Budget)
	}
	if got.CreditSpend != 14.97 || got.CreditMonth != "2026-12" {
		t.Fatalf("credit = %v / %q, want the key's 14.97 for 2026-12", got.CreditSpend, got.CreditMonth)
	}
	if p.stats.snapshot().Budget != 10 {
		t.Fatalf("the instance scope changed to %v", p.stats.snapshot().Budget)
	}
}
