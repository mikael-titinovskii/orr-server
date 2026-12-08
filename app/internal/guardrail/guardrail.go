// Package guardrail is orr's in-process guardrail engine: the NeMo-free
// replacement for the Python sidecar. A "rule set" judges the shaped text of a
// surface and answers with the rule that tripped. Rule sets are compiled in.
package guardrail

import "sync"

// Surface selects the rules that judge the text and is the phase a verdict is
// recorded under: it matches the request log's GuardPhase ("input",
// "tool_result", "output") plus the tool_call surface the output gate adds.
const (
	SurfaceInput      = "input"
	SurfaceToolCall   = "tool_call"
	SurfaceToolResult = "tool_result"
	SurfaceOutput     = "output"
)

// Input is what a rule set judges: pre-shaped, bounded text plus minimal meta.
// The host shapes and bounds; a rule set never sees the raw body or a token.
type Input struct {
	Surface string
	// Tool is the canonical tool class for a tool_call/tool_result surface
	// (run_command, read_file, write_file); empty for input and output.
	Tool string
	Text string
	// ToolCalls lets a tool_call surface hand over parsed calls instead of text.
	ToolCalls []ToolCall
}

// ToolCall is one parsed call, already canonicalised by the caller.
type ToolCall struct {
	Name      string
	Arguments string
}

// Verdict is a rule set's answer: it tripped Rule in RuleSet, and why.
type Verdict struct {
	RuleSet string
	Rule    string
	Reason  string
	// Label is an optional short value for the log (e.g. a matched snippet);
	// empty for the deterministic rule sets today.
	Label string
}

// RuleSet judges one or more surfaces.
type RuleSet interface {
	Name() string
	Surfaces() []string
	Evaluate(in Input) (Verdict, bool)
}

var (
	regMu sync.Mutex
	reg   []RuleSet
)

// Register installs a rule set; a rule set calls it from its init().
func Register(rs RuleSet) {
	regMu.Lock()
	reg = append(reg, rs)
	regMu.Unlock()
}

// Registered returns the rule sets in registration order.
func Registered() []RuleSet {
	regMu.Lock()
	defer regMu.Unlock()
	return append([]RuleSet(nil), reg...)
}

// Host runs rule sets over a surface. Order is registration order: cheap
// fail-closed rule sets first, model-backed last.
type Host struct{ ruleSets []RuleSet }

// NewHost builds a host over the registered rule sets.
func NewHost() *Host { return &Host{ruleSets: Registered()} }

// NewHostExcluding builds a host over the registered rule sets minus the named
// ones, so an operator can switch a rule set off without a rebuild. Mode and
// failure stay global for now; this is the per-rule-set enable set.
func NewHostExcluding(disabled map[string]bool) *Host {
	ruleSets := Registered()
	kept := make([]RuleSet, 0, len(ruleSets))
	for _, rs := range ruleSets {
		if disabled[rs.Name()] {
			continue
		}
		kept = append(kept, rs)
	}
	return &Host{ruleSets: kept}
}

// Run evaluates every rule set that serves the input's surface and returns the
// first verdict; ok is false when nothing tripped ("first block wins"). The text
// is normalized first, so every rule set judges what a reader sees.
func (h *Host) Run(in Input) (Verdict, bool) {
	in.Text = stripInvisibles(in.Text)
	if len(in.ToolCalls) > 0 {
		calls := make([]ToolCall, len(in.ToolCalls))
		for i, call := range in.ToolCalls {
			call.Arguments = stripInvisibles(call.Arguments)
			calls[i] = call
		}
		in.ToolCalls = calls
	}
	for _, rs := range h.ruleSets {
		if !serves(rs, in.Surface) {
			continue
		}
		if v, ok := rs.Evaluate(in); ok {
			return v, true
		}
	}
	return Verdict{}, false
}

func serves(rs RuleSet, surface string) bool {
	for _, s := range rs.Surfaces() {
		if s == surface {
			return true
		}
	}
	return false
}
