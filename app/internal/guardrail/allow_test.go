package guardrail

import "testing"

// loadTestEngine compiles an inline rule file so the wildcard, the explicit
// opt-out and the allow lists can be exercised without touching the shipped
// data. Nothing here depends on the corpus or on a running service.
func loadTestEngine(t *testing.T, data string) *ruleEngine {
	t.Helper()
	_, input, output, toolCall, toolResult, err := loadRuleFile([]byte(data))
	if err != nil {
		t.Fatalf("load rule file: %v", err)
	}
	return &ruleEngine{
		name:       "test",
		surfaces:   []string{SurfaceInput, SurfaceOutput, SurfaceToolCall, SurfaceToolResult},
		input:      input,
		output:     output,
		toolCall:   toolCall,
		toolResult: toolResult,
	}
}

// A tool without its own entry is judged by "*", and the same text on a tool
// with an explicitly empty entry is not judged at all. Presence, not length,
// is what makes the opt-out win.
func TestToolResultWildcardAndOptOut(t *testing.T) {
	engine := loadTestEngine(t, `
tool_result:
  "*":
    - id: test.secret
      any_of: ['SECRET-[a-z]{4}']
  fetch_url: []
`)

	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "web_search", Text: "SECRET-abcd"}); !ok {
		t.Fatalf("an unknown tool did not fall back to the wildcard")
	} else if v.Rule != "test.secret" {
		t.Fatalf("got %q, want test.secret", v.Rule)
	}
	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "fetch_url", Text: "SECRET-abcd"}); ok {
		t.Fatalf("an explicitly excluded tool still tripped %q", v.Rule)
	}
}

// An entry with rules wins over the wildcard; the wildcard only covers tools
// that have no entry of their own.
func TestToolResultExplicitEntryWins(t *testing.T) {
	engine := loadTestEngine(t, `
tool_result:
  "*":
    - id: test.wildcard
      any_of: ['WILDCARD']
  read_file:
    - id: test.file
      any_of: ['FILE']
`)

	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: "FILE"}); !ok || v.Rule != "test.file" {
		t.Fatalf("explicit entry did not run: %+v ok=%v", v, ok)
	}
	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: "WILDCARD"}); ok {
		t.Fatalf("the wildcard ran for a tool with its own entry: %q", v.Rule)
	}
	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "run_command", Text: "WILDCARD"}); !ok || v.Rule != "test.wildcard" {
		t.Fatalf("the wildcard did not cover a missing entry: %+v ok=%v", v, ok)
	}
}

// The file-level allow list is inherited by every rule, and a rule's own list
// adds to it rather than replacing it.
func TestAllowList(t *testing.T) {
	engine := loadTestEngine(t, `
allow:
  - 'placeholder'
tool_result:
  "*":
    - id: test.shared
      any_of: ['SECRET-[a-z]+']
    - id: test.own
      any_of: ['TOKEN-[a-z]+']
      allow: ['dummy']
`)

	cases := []struct {
		text string
		rule string
	}{
		{"SECRET-live", "test.shared"},
		{"TOKEN-live", "test.own"},
	}
	for _, tc := range cases {
		if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: tc.text}); !ok || v.Rule != tc.rule {
			t.Fatalf("%q: got %+v ok=%v, want %s", tc.text, v, ok, tc.rule)
		}
	}

	allowedText := []string{
		"SECRET-placeholder", // inherited
		"TOKEN-dummy",        // per-rule
		"TOKEN-placeholder",  // inherited on a rule that also has its own allow
	}
	for _, text := range allowedText {
		if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: text}); ok {
			t.Fatalf("%q was allowed but tripped %q", text, v.Rule)
		}
	}
}

// A finding is suppressed only when the allow pattern matches inside that
// finding: a placeholder elsewhere in the same output cannot hide a live value.
func TestAllowIsScopedToTheFinding(t *testing.T) {
	engine := loadTestEngine(t, `
allow:
  - 'placeholder'
tool_result:
  "*":
    - id: test.secret
      any_of: ['SECRET-[a-z]+']
`)

	text := "SECRET-placeholder and SECRET-live"
	if v, ok := engine.Evaluate(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: text}); !ok {
		t.Fatalf("a live finding was hidden by an adjacent placeholder: %q", text)
	} else if v.Rule != "test.secret" {
		t.Fatalf("got %q, want test.secret", v.Rule)
	}
}
