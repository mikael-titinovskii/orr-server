package app

import (
	"fmt"
	"strings"
)

// guardrailsConfig governs the in-process guardrail engine (the NeMo-free
// replacement). Mode on/off enables it, action off/observe/block decides what a
// blocked verdict does, and Stream is how a streamed response meets the output
// check.
const (
	guardrailsModeOff = "off"
	guardrailsModeOn  = "on"

	guardrailsActionOff     = "off"
	guardrailsActionObserve = "observe"
	guardrailsActionBlock   = "block"

	// guardrailsStreamPass forwards the thinking a streamed response produces
	// before its answer and holds only the answer prefix for the check.
	// guardrailsStreamHold buffers everything before the answer, so a refusal is a
	// clean HTTP error rather than a truncated stream.
	guardrailsStreamPass = "pass"
	guardrailsStreamHold = "hold"
)

// Action governs traffic: off skips checks, observe records verdicts without
// changing the response, block refuses a request the engine rejects.
type guardrailsConfig struct {
	Mode   string
	Action string
	// Stream is how a streamed response meets the output check: pass forwards the
	// reasoning that precedes the answer and withholds only the answer prefix,
	// hold buffers everything until the answer starts. It is not an operator
	// setting: parseGuardrailsConfig always leaves it at pass, and only a config
	// built in code reaches hold. An empty value is hold, so a config built
	// without it keeps the pre-check forwarding guarantee.
	Stream string
	// Disabled names rule sets switched off in this instance. Mode and failure are
	// global; this is the per-rule-set enable set.
	Disabled map[string]bool
	// DisabledRules names individual rules switched off, by rail id (e.g.
	// "secrets.aws-access-token"), so one noisy rule can be dropped without
	// editing the shipped data.
	DisabledRules map[string]bool
}

func defaultGuardrailsConfig() guardrailsConfig {
	return guardrailsConfig{Mode: guardrailsModeOn, Action: guardrailsActionBlock, Stream: guardrailsStreamPass}
}

// parseGuardrailsConfig reads the guardrails settings shared by serve and the
// guardrails subcommands.
func parseGuardrailsConfig(value func(string) string) (guardrailsConfig, error) {
	cfg := defaultGuardrailsConfig()
	if raw := strings.TrimSpace(value("ORR_GUARDRAILS")); raw != "" {
		mode := strings.ToLower(raw)
		switch mode {
		case guardrailsModeOff, guardrailsModeOn:
			cfg.Mode = mode
		default:
			return guardrailsConfig{}, fmt.Errorf("parse ORR_GUARDRAILS: must be %s or %s", guardrailsModeOff, guardrailsModeOn)
		}
	}
	if raw := strings.TrimSpace(value("ORR_GUARDRAILS_ACTION")); raw != "" {
		action := strings.ToLower(raw)
		switch action {
		case guardrailsActionOff, guardrailsActionObserve, guardrailsActionBlock:
			cfg.Action = action
		default:
			return guardrailsConfig{}, fmt.Errorf("parse ORR_GUARDRAILS_ACTION: must be %s, %s, or %s", guardrailsActionOff, guardrailsActionObserve, guardrailsActionBlock)
		}
	}
	cfg.Disabled = namesSet(value("ORR_GUARDRAILS_DISABLE"))
	cfg.DisabledRules = namesSet(value("ORR_GUARDRAILS_DISABLE_RULES"))
	return cfg, nil
}

// namesSet reads a comma-separated list of names into a set.
func namesSet(raw string) map[string]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	set := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			set[name] = true
		}
	}
	return set
}

// normalisedMode resolves the configured mode. An empty value is off: a config
// built without one — a zero value, as hand-built and test configs use — must
// not start guardrail checks. Production always goes through
// parseGuardrailsConfig, which writes on unless the operator sets ORR_GUARDRAILS.
func (g guardrailsConfig) normalisedMode() string {
	if g.Mode == "" {
		return guardrailsModeOff
	}
	return g.Mode
}

// normalisedAction resolves the configured action. An empty value is block, so
// a config built without one fails closed.
func (g guardrailsConfig) normalisedAction() string {
	if g.Action == "" {
		return guardrailsActionBlock
	}
	return g.Action
}

// activeAction is the one place the runtime decides whether guardrails run and
// how they act: a mode other than on, or an action of off, disables them, and an
// empty action is block. It is the gate every request surface shares.
func (g guardrailsConfig) activeAction() (string, bool) {
	if g.normalisedMode() != guardrailsModeOn {
		return guardrailsActionOff, false
	}
	action := g.normalisedAction()
	if action == guardrailsActionOff {
		return action, false
	}
	return action, true
}

// validate is deliberately lenient about zero values: serve always parses this
// through parseGuardrailsConfig, and a zero value means the defaults.
func (g guardrailsConfig) validate() error {
	switch g.normalisedMode() {
	case guardrailsModeOff, guardrailsModeOn:
	default:
		return fmt.Errorf("ORR_GUARDRAILS must be %s or %s", guardrailsModeOff, guardrailsModeOn)
	}
	switch g.normalisedAction() {
	case guardrailsActionOff, guardrailsActionObserve, guardrailsActionBlock:
	default:
		return fmt.Errorf("ORR_GUARDRAILS_ACTION must be %s, %s, or %s", guardrailsActionOff, guardrailsActionObserve, guardrailsActionBlock)
	}
	stream := g.Stream
	if stream == "" {
		stream = guardrailsStreamHold
	}
	switch stream {
	case guardrailsStreamPass, guardrailsStreamHold:
	default:
		return fmt.Errorf("guardrails stream must be %s or %s", guardrailsStreamPass, guardrailsStreamHold)
	}
	return nil
}
