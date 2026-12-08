package app

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type guardrailMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

type guardrailVerdict struct {
	Status string `json:"status"`
	Rail   string `json:"rail"`
	Reason string `json:"reason"`
	// Label is the classifier's own verdict, read from the response header
	// rather than the body. A sidecar that does not report one leaves it empty.
	Label string `json:"-"`
}

// guardrailInput picks the model and the last user message from a request body.
// Scanning the whole history on every turn would make the check grow with the
// conversation and re-check text already delivered to the client.
func guardrailInput(body []byte) (string, []guardrailMessage, bool, bool) {
	model, _, lastUser, _, undecodable := guardrailConversation(body)
	if lastUser == nil {
		return model, nil, false, undecodable
	}
	return model, []guardrailMessage{*lastUser}, true, undecodable
}

// checkGuardrailsInput runs the input check on the last user message. In
// observe mode the verdict is recorded and the request continues; in block mode
// the caller answers with a refusal instead of forwarding.
func (p *proxy) checkGuardrailsInput(ctx context.Context, body []byte, record *requestRecord) {
	action, enabled := p.cfg.Guardrails.activeAction()
	if !enabled {
		return
	}
	model, messages, ok, undecodable := guardrailInput(body)
	if undecodable {
		log.Printf("guardrails: request could not be normalised for the input check")
		if action == guardrailsActionBlock {
			markUnavailable(record, "input")
		}
		return
	}
	if !ok {
		return
	}
	verdict, err := p.guardrailCheck(ctx, record, model, messages, []string{"input"})
	if err != nil {
		log.Printf("guardrails: input check failed: %v", err)
		if action == guardrailsActionBlock {
			markUnavailable(record, "input")
		}
		return
	}
	if verdict.Status != "blocked" {
		return
	}
	p.recordGuardrailVerdict(record, "input", guardrailUnnamedRail(verdict.Rail, verdict.Reason), verdict.Label, guardrailInspectText(messages), action)
}

// checkGuardrailsToolResults applies the tool-result rails to a request that
// carries tool output. Tool output is where a compromised MCP or tool returns
// instructions to the harness, so it is checked as an input too.
func (p *proxy) checkGuardrailsToolResults(ctx context.Context, body []byte, record *requestRecord) {
	action, enabled := p.cfg.Guardrails.activeAction()
	if !enabled {
		return
	}
	model, _, _, toolRun, undecodable := guardrailConversation(body)
	if undecodable {
		log.Printf("guardrails: request could not be normalised for the tool result check")
		if action == guardrailsActionBlock {
			markUnavailable(record, "tool_result")
		}
		return
	}
	if len(toolRun) == 0 {
		return
	}
	messages, railTypes, judged := withToolResultInput(toolRun)
	if len(messages) == 0 {
		// Nothing linkable and no text: a check of nothing would only fail.
		return
	}
	verdict, err := p.guardrailCheck(ctx, record, model, messages, railTypes)
	if err != nil {
		log.Printf("guardrails: tool result check failed: %v", err)
		if action == guardrailsActionBlock {
			markUnavailable(record, "tool_result")
		}
		return
	}
	if verdict.Status != "blocked" {
		return
	}
	p.recordGuardrailVerdictJudged(record, "tool_result", guardrailUnnamedRail(verdict.Rail, verdict.Reason), verdict.Label, guardrailInspectText(toolRun), judged, action)
}

// guardrailLinkageRail names NeMo's tool-result linkage validator in the log.
const guardrailLinkageRail = "tool result validation"

// withToolResultInput sends the trailing tool output through both the tool-result
// rails (the per-tool secret patterns) and the input rails, so a compromised tool
// that returns instructions is judged as text too. The returned judged text is
// the tool output block the input rails read: it, not the rendered run, is the
// infraction's identity, because the run also carries the harness's own reminder
// turns and those change on every retry.
func withToolResultInput(toolRun []guardrailMessage) ([]guardrailMessage, []string, string) {
	// A result that names no call is paired with the call it answers by position,
	// so the tool_result rail can name the tool class it applies; one that cannot
	// be paired keeps its text in the input check and loses the per-tool rail.
	toolRun = linkToolResults(toolRun)
	linked := make([]guardrailMessage, 0, len(toolRun))
	hasTool := false
	for _, message := range toolRun {
		if message.Role == "tool" {
			if message.ToolCallID == "" {
				continue
			}
			hasTool = true
		}
		linked = append(linked, message)
	}
	text := guardrailToolResultText(toolRun)
	railTypes := make([]string, 0, 2)
	messages := make([]guardrailMessage, 0, len(linked)+1)
	if hasTool {
		railTypes = append(railTypes, "tool_result")
		messages = append(messages, linked...)
	}
	if text != "" {
		if content, err := json.Marshal(text); err == nil {
			railTypes = append(railTypes, "input")
			messages = append(messages, guardrailMessage{Role: "user", Content: content})
		}
	}
	return messages, railTypes, text
}

// linkToolResults pairs every tool message with a call in the assistant turn
// above it and blanks the id of one it cannot tie to a call. The tool_result rail
// is chosen by the call's canonical name, so a result with no id is paired by
// position; one that cannot be paired keeps its text in the input check and loses
// the per-tool rail.
func linkToolResults(run []guardrailMessage) []guardrailMessage {
	linked := append([]guardrailMessage{}, run...)
	available := map[string]bool{}
	var order []string
	for index, message := range linked {
		if message.Role == "assistant" {
			available, order = map[string]bool{}, nil
			var calls []rawToolCall
			if len(message.ToolCalls) > 0 && json.Unmarshal(message.ToolCalls, &calls) == nil {
				for _, call := range calls {
					if call.ID != "" && !available[call.ID] {
						available[call.ID] = true
						order = append(order, call.ID)
					}
				}
			}
			continue
		}
		if message.Role != "tool" {
			continue
		}
		if message.ToolCallID != "" {
			if available[message.ToolCallID] {
				available[message.ToolCallID] = false
				continue
			}
			linked[index].ToolCallID = ""
			continue
		}
		// Results arrive in call order, which is the only pairing such a client
		// gives; the next unanswered call is the one this result answers.
		next := ""
		for _, id := range order {
			if available[id] {
				next = id
				break
			}
		}
		if next == "" {
			continue
		}
		available[next] = false
		linked[index].ToolCallID = next
	}
	return linked
}

// guardrailToolResultText renders the trailing run's tool output as one block.
// Only role "tool" messages are included: the assistant's calls are judged as
// calls, and repeating their arguments here would present the model's own text
// as untrusted input. The block is bounded like a check's text, because a tool
// result can be arbitrarily large and the gate runs on every request.
func guardrailToolResultText(messages []guardrailMessage) string {
	var builder strings.Builder
	for _, message := range messages {
		if message.Role != "tool" || len(message.Content) == 0 {
			continue
		}
		content := strings.TrimSpace(guardrailRawText(message.Content))
		if content == "" {
			continue
		}
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString(content)
		if builder.Len() >= guardrailCheckTextLimit {
			break
		}
	}
	return truncateText(builder.String(), guardrailCheckTextLimit)
}

func (p *proxy) guardrailCheck(ctx context.Context, record *requestRecord, model string, messages []guardrailMessage, railTypes []string) (guardrailVerdict, error) {
	started := time.Now()
	verdict, modelTime, err := p.sendGuardrailCheck(ctx, model, messages, railTypes)
	accountGuardrailCheck(record, time.Since(started), modelTime)
	return verdict, err
}

// sendGuardrailCheck evaluates one check in process. The classifier is gone, so
// there is no model share to report: the whole cost is the rule evaluation the
// caller times, and a check answers in microseconds rather than a round trip to
// a sidecar.
func (p *proxy) sendGuardrailCheck(ctx context.Context, model string, messages []guardrailMessage, railTypes []string) (guardrailVerdict, time.Duration, error) {
	return localGuardrailCheck(messages, railTypes), 0, nil
}

// accountGuardrailCheck adds one check's wall time to the request, split into
// the classifier's share and everything else. The header cannot exceed the
// round trip it arrived in; clamping keeps a clock difference from crediting a
// request with time it never spent.
func accountGuardrailCheck(record *requestRecord, elapsed, modelTime time.Duration) {
	if record == nil {
		return
	}
	if elapsed < 0 {
		elapsed = 0
	}
	modelTime = max(0, min(modelTime, elapsed))
	record.GuardModel += modelTime
	record.GuardNonModel += elapsed - modelTime
}

// guardrailSampleLimit bounds the text a verdict keeps, so the appended log
// stays an audit trail rather than a recording of traffic. A sample longer than
// this is cut: it is the beginning of what was judged, which is what a false
// positive needs, and the file already rotates at 5 MiB.
const guardrailSampleLimit = 8 << 10

// guardrailCheckTextLimit bounds the text one check sends. It matches the
// classifier's window, so the rule rails read what the model reads rather than
// text the model never sees; the stored sample stays shorter than this.
const guardrailCheckTextLimit = 20 << 10

// guardrailSample returns the text a verdict carries for one check.
func guardrailSample(text string) string {
	return truncateText(text, guardrailSampleLimit)
}

// truncateText cuts text to at most limit bytes without splitting a rune.
func truncateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// guardrailInspectText renders the messages a check was given, so a verdict can
// name exactly what a rail saw. Each message is a block: the role, then the
// content indented, so a multi-line tool result stays readable. A tool call and
// its result carry the function name, because which call a block came from is
// the first thing an operator asks. Content that is JSON null or empty is
// skipped rather than printed as a word no rail read.
func guardrailInspectText(messages []guardrailMessage) string {
	var builder strings.Builder
	names := guardrailToolCallNames(messages)
	for _, message := range messages {
		content := guardrailMessageContent(message)
		switch message.Role {
		case "assistant":
			guardrailWriteBlock(&builder, "assistant", content)
			for _, call := range guardrailToolCalls(message.ToolCalls) {
				label := "tool call"
				if call.name != "" {
					label += " " + call.name
				}
				guardrailWriteBlock(&builder, label, call.arguments)
			}
		case "tool":
			label := "tool result"
			if name := names[message.ToolCallID]; name != "" {
				label += " (" + name + ")"
			}
			guardrailWriteBlock(&builder, label, content)
		default:
			guardrailWriteBlock(&builder, message.Role, content)
		}
		if builder.Len() >= guardrailSampleLimit {
			break
		}
	}
	return guardrailSample(builder.String())
}

// guardrailMessageContent unquotes a message's JSON content. A body that will
// not unquote is passed through as it arrived rather than dropped; JSON null
// carries no text and becomes empty.
func guardrailMessageContent(message guardrailMessage) string {
	content := strings.TrimSpace(string(message.Content))
	if unquoted, err := strconv.Unquote(content); err == nil {
		content = unquoted
	}
	if content == "null" {
		return ""
	}
	return content
}

func guardrailWriteBlock(builder *strings.Builder, label, content string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	builder.WriteString(label)
	builder.WriteString(":\n")
	for _, line := range strings.Split(strings.TrimRight(content, "\n"), "\n") {
		if line == "" {
			builder.WriteString("\n")
			continue
		}
		builder.WriteString("  ")
		builder.WriteString(line)
		builder.WriteString("\n")
	}
}

// guardrailToolCall is one parsed tool call, kept to name the call a result
// belongs to and to show the arguments a tool-call check judged.
type guardrailToolCall struct {
	id        string
	name      string
	arguments string
}

func guardrailToolCalls(raw json.RawMessage) []guardrailToolCall {
	if len(raw) == 0 {
		return nil
	}
	var calls []rawToolCall
	if err := json.Unmarshal(raw, &calls); err != nil {
		return nil
	}
	parsed := make([]guardrailToolCall, 0, len(calls))
	for _, call := range calls {
		parsed = append(parsed, guardrailToolCall{
			id:        call.ID,
			name:      call.Function.Name,
			arguments: call.Function.Arguments,
		})
	}
	return parsed
}

func guardrailToolCallNames(messages []guardrailMessage) map[string]string {
	names := map[string]string{}
	for _, message := range messages {
		for _, call := range guardrailToolCalls(message.ToolCalls) {
			if call.id != "" && call.name != "" {
				names[call.id] = call.name
			}
		}
	}
	return names
}

// previewLine is the one-line form of a body for a log line or a status list:
// whitespace collapsed and the text cut, so a sample or an error message stays
// one line however many lines it arrived with.
const previewLimit = 160

func previewLine(text string) string {
	preview := strings.Join(strings.Fields(text), " ")
	if runes := []rune(preview); len(runes) > previewLimit {
		return string(runes[:previewLimit]) + "…"
	}
	return preview
}
