package guardrail

import "testing"

// TestCatalogListsRuleSetsAndRules pins what the Rule sets view reads: both
// compiled-in rule sets, on by default, each with rules that carry an id and a
// surface. Configure is reset first so the result does not depend on another
// test having switched something off.
func TestCatalogListsRuleSetsAndRules(t *testing.T) {
	Configure(nil, nil)

	byName := map[string]RuleSetInfo{}
	for _, ruleSet := range Catalog() {
		byName[ruleSet.Name] = ruleSet
	}
	for _, name := range []string{"rules", "secrets"} {
		ruleSet, ok := byName[name]
		if !ok {
			t.Fatalf("rule set %q missing from the catalog", name)
		}
		if !ruleSet.Enabled {
			t.Fatalf("rule set %q should be enabled by default", name)
		}
		if len(ruleSet.Rules) == 0 {
			t.Fatalf("rule set %q has no rules", name)
		}
		for _, rule := range ruleSet.Rules {
			if rule.ID == "" || rule.Surface == "" {
				t.Fatalf("rule set %q has a rule without id/surface: %+v", name, rule)
			}
		}
	}
}

// TestCatalogMarksDisabledRules proves a switched-off rule is still listed but
// flagged, so the page shows the whole policy rather than only the active slice.
func TestCatalogMarksDisabledRules(t *testing.T) {
	Configure(nil, map[string]bool{"input.unicode_tags": true})
	defer Configure(nil, nil)

	found := false
	for _, ruleSet := range Catalog() {
		for _, rule := range ruleSet.Rules {
			if rule.ID != "input.unicode_tags" {
				continue
			}
			found = true
			if rule.Enabled {
				t.Fatal("a disabled rule was reported enabled")
			}
		}
	}
	if !found {
		t.Fatal("a disabled rule was dropped from the catalog")
	}
}
