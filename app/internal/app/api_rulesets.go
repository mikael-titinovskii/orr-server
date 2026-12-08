package app

import (
	"net/http"

	"github.com/mikael-titinovskii/orr-server/internal/guardrail"
)

// --- rule sets (guardrail rule engines) ------------------------------------

type apiRuleSetRule struct {
	ID      string `json:"id"`
	Reason  string `json:"reason"`
	Surface string `json:"surface"`
	Tool    string `json:"tool"`
	Enabled bool   `json:"enabled"`
}

type apiRuleSet struct {
	Name     string           `json:"name"`
	Enabled  bool             `json:"enabled"`
	Surfaces []string         `json:"surfaces"`
	Rules    []apiRuleSetRule `json:"rules"`
}

type apiRuleSetsPayload struct {
	// Mode and Action are the engine settings the rules run under.
	Mode     string       `json:"mode"`
	Action   string       `json:"action"`
	RuleSets []apiRuleSet `json:"rule_sets"`
}

// serveRuleSets lists the compiled-in guardrail rule sets and their rules: what
// this instance ships, which rule sets and rules are switched off, and the
// mode/action the engine runs under. It is a read of compiled-in data — rule
// sets are instance-global, so no key scopes it.
func (a *managementAPI) serveRuleSets(w http.ResponseWriter, _ *http.Request) {
	g := a.p.cfg.Guardrails
	payload := apiRuleSetsPayload{
		Mode:     g.normalisedMode(),
		Action:   g.normalisedAction(),
		RuleSets: []apiRuleSet{},
	}
	for _, ruleSet := range guardrail.Catalog() {
		entry := apiRuleSet{
			Name:     ruleSet.Name,
			Enabled:  ruleSet.Enabled,
			Surfaces: append([]string{}, ruleSet.Surfaces...),
			Rules:    make([]apiRuleSetRule, 0, len(ruleSet.Rules)),
		}
		for _, rule := range ruleSet.Rules {
			entry.Rules = append(entry.Rules, apiRuleSetRule{
				ID:      rule.ID,
				Reason:  rule.Reason,
				Surface: rule.Surface,
				Tool:    rule.Tool,
				Enabled: rule.Enabled,
			})
		}
		payload.RuleSets = append(payload.RuleSets, entry)
	}
	apiJSON(w, 200, payload)
}
