package app

import (
	"encoding/json"

	"github.com/mikael-titinovskii/orr-server/internal/guardrail"
)

// guardrailEngine is the in-process host, built once from the registered rule
// sets. The rule sets are stateless, so one host serves every request and no
// per-request setup is needed. configureGuardrailEngine may replace it with a
// subset when the config disables a rule set.
var guardrailEngine = guardrail.NewHost()

// configureGuardrailEngine applies the per-rule-set and per-rule enable sets at
// startup.
func configureGuardrailEngine(cfg guardrailsConfig) {
	guardrail.Configure(cfg.Disabled, cfg.DisabledRules)
	guardrailEngine = guardrail.NewHost()
}

// verdictFrom turns a rule set verdict into the log-facing verdict. The rail is
// named "rule set:rule" so the log says which rule set tripped which rule — the
// "what tripped what" the operator reads.
func verdictFrom(v guardrail.Verdict) guardrailVerdict {
	return guardrailVerdict{
		Status: "blocked",
		Rail:   v.RuleSet + ":" + v.Rule,
		Reason: v.Reason,
		Label:  v.Label,
	}
}

// localGuardrailCheck evaluates the requested rail types in process, replacing
// the sidecar's /v1/checks call. Later rail types run only when the earlier ones
// pass, so the first blocking rule wins — the same "first block wins" the host
// gives across rule sets.
func localGuardrailCheck(messages []guardrailMessage, railTypes []string) guardrailVerdict {
	for _, railType := range railTypes {
		if verdict, ok := localCheckRail(messages, railType); ok {
			return verdict
		}
	}
	return guardrailVerdict{Status: "pass"}
}

func localCheckRail(messages []guardrailMessage, railType string) (guardrailVerdict, bool) {
	switch railType {
	case "input":
		for _, message := range messages {
			if message.Role != "user" {
				continue
			}
			if verdict, ok := runSurface(guardrail.SurfaceInput, "", guardrailMessageContent(message)); ok {
				return verdict, true
			}
		}
	case "output":
		for _, message := range messages {
			if verdict, ok := runSurface(guardrail.SurfaceOutput, "", guardrailMessageContent(message)); ok {
				return verdict, true
			}
		}
	case "tool_call":
		for _, message := range messages {
			for _, call := range guardrailToolCalls(message.ToolCalls) {
				name := canonicalToolName(call.name)
				// The per-tool rails judge the argument value the harness would act
				// on (the command, or the path), not the JSON that carries it: a rule
				// like `id_rsa$` is anchored to the value.
				if verdict, ok := runSurface(guardrail.SurfaceToolCall, name, toolCallArgumentValue(name, call.arguments)); ok {
					return verdict, true
				}
			}
		}
	case "tool_result":
		names := guardrailToolCallNames(messages)
		for _, message := range messages {
			if message.Role != "tool" {
				continue
			}
			name := canonicalToolName(names[message.ToolCallID])
			if verdict, ok := runSurface(guardrail.SurfaceToolResult, name, guardrailMessageContent(message)); ok {
				return verdict, true
			}
		}
	}
	return guardrailVerdict{}, false
}

// guardrailObserve is set only by tests, so a test can watch what the engine
// judged now that there is no sidecar to eavesdrop on. Production leaves it nil.
var guardrailObserve func(guardrail.Input)

// runSurface is the one call into the engine: empty text is never judged, so a
// check of nothing cannot trip a rule.
func runSurface(surface, tool, text string) (guardrailVerdict, bool) {
	if text == "" {
		return guardrailVerdict{}, false
	}
	if guardrailObserve != nil {
		guardrailObserve(guardrail.Input{Surface: surface, Tool: tool, Text: text})
	}
	verdict, ok := guardrailEngine.Run(guardrail.Input{Surface: surface, Tool: tool, Text: text})
	if !ok {
		return guardrailVerdict{}, false
	}
	return verdictFrom(verdict), true
}

// toolCallArgumentValue reads the argument a per-tool rail judges for a canonical
// tool class: the command for run_command, the path for the file classes. The
// value is what the harness would act on, so an anchored rule (`id_rsa$`) sees
// the path rather than the JSON around it. Non-JSON arguments pass through.
func toolCallArgumentValue(tool, arguments string) string {
	if arguments == "" {
		return arguments
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(arguments), &value); err != nil {
		return arguments
	}
	if raw, ok := value[toolArgumentTarget(tool)]; ok {
		if text, ok := raw.(string); ok {
			return text
		}
	}
	return arguments
}
