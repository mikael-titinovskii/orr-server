package guardrail

import "sync"

// The enabled rule sets and the per-rule disable set are process-global: they
// are set once at startup from the parsed config and read by every check.
var (
	cfgMu            sync.Mutex
	disabledRuleSets = map[string]bool{}
	disabledRules    = map[string]bool{}
)

func init() {
	rebuild()
}

// Configure replaces the enabled rule sets and the per-rule disable set, then
// rebuilds the registry. A rule set is "rules" or "secrets"; a rule id is the
// verdict's rail, e.g. "secrets.aws-access-token".
func Configure(ruleSets, rules map[string]bool) {
	cfgMu.Lock()
	disabledRuleSets = ruleSets
	disabledRules = rules
	cfgMu.Unlock()
	rebuild()
}

// ruleSetSpecs is the compiled-in rule set: the name, the surfaces it serves,
// and its rule data. Every rule set is a rule engine over one embedded file.
var ruleSetSpecs = []struct {
	name     string
	surfaces []string
	data     []byte
}{
	{"rules", []string{SurfaceInput, SurfaceToolCall, SurfaceOutput}, defaultRulesYAML},
	{"secrets", []string{SurfaceToolResult}, defaultSecretsYAML},
}

// buildRuleSets compiles every rule set, minus any disabled rules.
func buildRuleSets(disabledRules map[string]bool) []RuleSet {
	ruleSets := make([]RuleSet, 0, len(ruleSetSpecs))
	for _, spec := range ruleSetSpecs {
		ruleSets = append(ruleSets, mustRuleEngine(spec.name, spec.surfaces, spec.data, disabledRules))
	}
	return ruleSets
}

func rebuild() {
	cfgMu.Lock()
	ruleSets := buildRuleSets(disabledRules)
	disabled := disabledRuleSets
	cfgMu.Unlock()

	regMu.Lock()
	kept := make([]RuleSet, 0, len(ruleSets))
	for _, rs := range ruleSets {
		if disabled[rs.Name()] {
			continue
		}
		kept = append(kept, rs)
	}
	reg = kept
	regMu.Unlock()
}

// RuleInfo is one rule as the catalog reports it: the verdict's rail id, its
// reason, the surface it judges, the canonical tool for a tool surface, and
// whether it is switched on.
type RuleInfo struct {
	ID      string
	Reason  string
	Surface string
	Tool    string
	Enabled bool
}

// RuleSetInfo is one rule set and its rules. Enabled is false when the rule set
// is switched off for this instance; its rules are still listed, with their own
// Enabled flag, so the catalog shows the whole policy.
type RuleSetInfo struct {
	Name     string
	Surfaces []string
	Enabled  bool
	Rules    []RuleInfo
}

// Catalog reports every compiled-in rule set and its rules, enabled or not, for
// the dashboard's read-only Rule sets view and the CLI status. Disabled rule
// sets and rules come back with Enabled false rather than being omitted, so a
// reader sees what is switched off as well as what runs.
func Catalog() []RuleSetInfo {
	cfgMu.Lock()
	offRuleSets := disabledRuleSets
	offRules := disabledRules
	cfgMu.Unlock()

	ruleSets := buildRuleSets(nil)
	out := make([]RuleSetInfo, 0, len(ruleSets))
	for _, rs := range ruleSets {
		engine, ok := rs.(*ruleEngine)
		if !ok {
			continue
		}
		out = append(out, RuleSetInfo{
			Name:     engine.name,
			Surfaces: append([]string(nil), engine.surfaces...),
			Enabled:  !offRuleSets[engine.name],
			Rules:    engine.rulesInfo(offRules),
		})
	}
	return out
}

// reasons and reasonOnce cache the rail-to-reason map. The compiled-in rules
// never change at runtime, so the map is built once and shared by every reader.
var (
	reasons    = map[string]string{}
	reasonOnce sync.Once
)

// ReasonForRail returns the human-readable reason of the rule a verdict's rail
// names ("rules:output.chat_tokens"), which is what tells an operator why the
// check fired. It is empty for a rail that names no compiled rule — a skipped
// or unavailable check, or a rule since removed — so a reader shows nothing
// rather than inventing an explanation.
func ReasonForRail(rail string) string {
	reasonOnce.Do(func() {
		for _, rs := range buildRuleSets(nil) {
			engine, ok := rs.(*ruleEngine)
			if !ok {
				continue
			}
			for _, info := range engine.rulesInfo(nil) {
				reasons[engine.name+":"+info.ID] = info.Reason
			}
		}
	})
	return reasons[rail]
}

// mustRuleEngine builds a rule set from embedded rule data, minus any disabled
// rules. A load error is a programming error in the shipped data, so it is fatal.
func mustRuleEngine(name string, surfaces []string, data []byte, disabled map[string]bool) RuleSet {
	_, input, output, toolCall, toolResult, err := loadRuleFile(data)
	if err != nil {
		panic("guardrail: load " + name + " rules: " + err.Error())
	}
	return &ruleEngine{
		name:       name,
		surfaces:   surfaces,
		input:      filterRules(input, disabled),
		output:     filterRules(output, disabled),
		toolCall:   filterRuleMap(toolCall, disabled),
		toolResult: filterRuleMap(toolResult, disabled),
	}
}

func filterRules(rules []rule, disabled map[string]bool) []rule {
	if len(disabled) == 0 {
		return rules
	}
	kept := make([]rule, 0, len(rules))
	for _, r := range rules {
		if disabled[r.id] {
			continue
		}
		kept = append(kept, r)
	}
	return kept
}

func filterRuleMap(rules map[string][]rule, disabled map[string]bool) map[string][]rule {
	if len(disabled) == 0 {
		return rules
	}
	out := make(map[string][]rule, len(rules))
	for tool, set := range rules {
		out[tool] = filterRules(set, disabled)
	}
	return out
}
