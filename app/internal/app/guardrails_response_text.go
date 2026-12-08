package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mikael-titinovskii/orr-server/internal/sse"
)

// responseGuardText extracts the answer text a response carries, and drops the
// code in it: a coding model's answer is mostly fenced snippets and inline spans,
// which a client renders as text rather than executes. Checking them would block
// ordinary answers while protecting nothing.
func responseGuardText(body []byte, streaming bool) string {
	// stripCode renders an empty text as a newline, and a response with nothing
	// to judge must not become a check of one.
	if streaming {
		return strings.TrimSpace(stripCode(streamGuardText(body)))
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return strings.TrimSpace(stripCode(string(body)))
	}
	var builder strings.Builder
	collectResponseText(value, &builder, 0, true)
	return strings.TrimSpace(stripCode(builder.String()))
}

// streamGuardText rebuilds the text of an SSE prefix from its data payloads.
// Scanning the raw frame instead would mix prose with JSON keys and, worse,
// keep the escaped newlines that make fenced blocks impossible to recognise.
func streamGuardText(body []byte) string {
	var builder strings.Builder
	found := false
	sse.ForEachDataLine(body, func(payload []byte) bool {
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			return true
		}
		var value any
		if err := json.Unmarshal(payload, &value); err != nil {
			// The prefix is cut mid-frame; the incomplete tail is not checked.
			return true
		}
		found = true
		collectResponseText(value, &builder, 0, false)
		return true
	})
	if !found {
		return string(body)
	}
	return builder.String()
}

// collectResponseText appends the strings a response carries and leaves out the
// protocol bookkeeping around them. Every frame of a stream repeats its id, model
// name, object type, provider and role, and every reasoning delta repeats its
// type and format; read as answer text those are spliced between the fragments
// of the answer, and a classifier takes the repetition for obfuscation — a
// benign thinking that passes on its own was blocked once the frame metadata was
// interleaved with it.
//
// The model's thinking is left out as well, see isReasoningKey.
//
// A completed message keeps its fields on separate lines so that two of them
// cannot be read as one run of text; streamed deltas are consecutive pieces of
// one answer and are joined.
func collectResponseText(value any, builder *strings.Builder, depth int, separate bool) {
	if depth > 32 || builder.Len() > 4<<20 {
		return
	}
	switch typed := value.(type) {
	case string:
		builder.WriteString(typed)
		if separate {
			builder.WriteByte('\n')
		}
	case []any:
		for _, item := range typed {
			collectResponseText(item, builder, depth+1, separate)
		}
	case map[string]any:
		if isToolCallValue(typed) || isReasoningValue(typed) {
			return
		}
		for _, key := range sortedKeys(typed) {
			if isProtocolKey(key) || isReasoningKey(key) {
				continue
			}
			collectResponseText(typed[key], builder, depth+1, separate)
		}
	}
}

// sortedKeys keeps field order stable: map iteration is randomised, so a frame's
// strings would otherwise be assembled in a different order per request, and a
// fence delimiter that is its own delta would be recognised only by luck.
func sortedKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// isProtocolKey reports the fields that carry a protocol's bookkeeping rather
// than answer text: an id, a model name, an object type, a provider name, a
// role, an index, a stop reason, and the type and format of a reasoning block.
// None of them is rendered as the answer, and each repeats in every frame of a
// stream.
//
// A model's tool call is here too. Its arguments are code by construction — a
// file being written, a command being built — so reading them as answer text
// flags every React component and every HTML snippet. They are judged by the
// tool_call rails instead.
func isProtocolKey(key string) bool {
	switch key {
	case "id", "object", "model", "provider", "provider_name", "created",
		"system_fingerprint", "service_tier", "type", "format", "role", "index",
		"finish_reason", "native_finish_reason", "stop_reason", "stop_sequence",
		"signature", "logprobs", "usage", "event", "status", "request_id",
		"item_id", "response_id":
		return true
	case "tool_calls", "tool_call", "function_call", "tool_use", "arguments", "input", "partial_json":
		return true
	}
	return false
}

func isToolCallValue(value map[string]any) bool {
	kind, _ := value["type"].(string)
	return kind == "tool_use" || kind == "function_call"
}

// isReasoningKey reports the fields that carry a model's thinking. The output
// rails judge the answer a client acts on, not the deliberation behind it: the
// classifier keys on phrasing, and it reads ordinary reasoning as an injected
// instruction set — measured on this installation, "The log shows errors about a
// file" scored 0.989 malicious, and real deliberation about a task is longer
// than that. A false positive there costs a whole response, while the answer a
// reader could be told to execute or paste is still checked, as are the
// deterministic rails that look for rendered markup and shell payloads.
func isReasoningKey(key string) bool {
	switch key {
	case "reasoning", "reasoning_content", "reasoning_details", "thinking":
		return true
	}
	return false
}

// isReasoningValue reports a payload whose whole content is reasoning rather
// than a named field: a Responses API reasoning item or one of its streamed
// events, and Anthropic's redacted_thinking block, whose encrypted data is not
// text at all. Their text sits under fields this filter would otherwise read —
// a delta, a summary's text, an opaque data blob.
func isReasoningValue(value map[string]any) bool {
	kind, _ := value["type"].(string)
	return kind == "reasoning" || kind == "redacted_thinking" ||
		strings.HasPrefix(kind, "response.reasoning_")
}

// stripCode removes fenced blocks and inline spans from prose. A fence that is
// never closed, or an odd number of backticks, is checked rather than dropped:
// otherwise the answer chooses what the rails get to see by opening a fence.
func stripCode(text string) string {
	var builder strings.Builder
	var tail []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if isFence(line) {
			inFence = !inFence
			if !inFence {
				// A closed fence is code a client displays; only the tail after
				// the last close is prose, so nothing earlier may be re-checked.
				tail = tail[:0]
			}
			continue
		}
		if inFence {
			tail = append(tail, line)
			continue
		}
		builder.WriteString(stripSpans(line))
		builder.WriteByte('\n')
	}
	if inFence {
		// Unterminated: everything after it is prose the client still reads.
		for _, line := range tail {
			builder.WriteString(stripSpans(line))
			builder.WriteByte('\n')
		}
	}
	return builder.String()
}

// isFence reports whether a line opens or closes a fenced code block.
func isFence(line string) bool {
	line = strings.TrimLeft(line, " \t")
	if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return false
	}
	run := 1
	for run < len(line) && line[run] == line[0] {
		run++
	}
	return run >= 3
}

// stripSpans removes inline code spans. A line with an odd number of backticks
// is returned intact: dropping its tail would let an unbalanced backtick hide
// the rest of the line from the rails.
func stripSpans(line string) string {
	if !strings.Contains(line, "`") {
		return line
	}
	if strings.Count(line, "`")%2 != 0 {
		return line
	}
	var builder strings.Builder
	inSpan := false
	for _, character := range line {
		if character == '`' {
			inSpan = !inSpan
			continue
		}
		if !inSpan {
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

// responseToolCalls returns the tool calls a response carried. Their arguments
// are executed by the harness, so they are judged by the tool_call rails rather
// than read as answer text.
func responseToolCalls(body []byte, streaming bool) []rawToolCall {
	if streaming {
		return streamToolCalls(body)
	}
	return messageToolCalls(body)
}

// messageToolCalls reads the calls of a complete response, in both the Chat
// Completions shape and the Anthropic content-block shape.
func messageToolCalls(body []byte) []rawToolCall {
	var payload struct {
		Choices []struct {
			Message struct {
				ToolCalls []rawToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Content []rawContentBlock `json:"content"`
		Output  []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			CallID    string `json:"call_id"`
		} `json:"output"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	var calls []rawToolCall
	for _, choice := range payload.Choices {
		calls = append(calls, choice.Message.ToolCalls...)
	}
	for _, item := range payload.Output {
		if item.Type != "function_call" {
			continue
		}
		call := rawToolCall{ID: firstNonEmpty(item.CallID, item.ID), Type: "function"}
		call.Function.Name = item.Name
		call.Function.Arguments = item.Arguments
		calls = append(calls, call)
	}
	for _, block := range payload.Content {
		if call, ok := toolCallFromBlock(block); ok {
			calls = append(calls, call)
		}
	}
	return calls
}

// streamToolCalls reassembles calls that arrive as deltas: Chat Completions
// sends fragments indexed per call, Anthropic sends a tool_use block start
// followed by input_json_delta fragments, and the Responses API sends a
// function_call item followed by function_call_arguments deltas.
func streamToolCalls(body []byte) []rawToolCall {
	type pending struct {
		call rawToolCall
		args strings.Builder
	}
	entries := map[string]*pending{}
	var order []string
	entry := func(key, id, name string) *pending {
		if existing, ok := entries[key]; ok {
			return existing
		}
		created := &pending{call: rawToolCall{ID: id, Type: "function"}}
		created.call.Function.Name = name
		entries[key] = created
		order = append(order, key)
		return created
	}
	// responseKeys maps an output index to the entry its call was opened under,
	// because the argument deltas carry only the index.
	responseKeys := map[int]string{}
	sse.ForEachDataLine(body, func(payload []byte) bool {
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			return true
		}
		var event struct {
			Type        string `json:"type"`
			Index       int    `json:"index"`
			OutputIndex int    `json:"output_index"`
			Choices     []struct {
				Delta struct {
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			ContentBlock *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Item *struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				CallID    string `json:"call_id"`
			} `json:"item"`
			Delta json.RawMessage `json:"delta"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			// The prefix is cut mid-frame; an incomplete frame carries nothing
			// that can be checked and is left to the next window.
			return true
		}
		for _, choice := range event.Choices {
			for _, fragment := range choice.Delta.ToolCalls {
				current := entry(fmt.Sprintf("chat-%d", fragment.Index), fragment.ID, fragment.Function.Name)
				if fragment.ID != "" {
					current.call.ID = fragment.ID
				}
				if fragment.Function.Name != "" {
					current.call.Function.Name = fragment.Function.Name
				}
				current.args.WriteString(fragment.Function.Arguments)
			}
		}
		switch event.Type {
		case "content_block_start":
			if event.ContentBlock != nil && event.ContentBlock.Type == "tool_use" {
				entry(fmt.Sprintf("anthropic-%d", event.Index), event.ContentBlock.ID, event.ContentBlock.Name)
			}
		case "content_block_delta":
			var delta struct {
				Type        string `json:"type"`
				PartialJSON string `json:"partial_json"`
			}
			if err := json.Unmarshal(event.Delta, &delta); err == nil && delta.Type == "input_json_delta" {
				if current, ok := entries[fmt.Sprintf("anthropic-%d", event.Index)]; ok {
					current.args.WriteString(delta.PartialJSON)
				}
			}
		case "response.output_item.added", "response.output_item.done":
			if event.Item == nil || event.Item.Type != "function_call" {
				return true
			}
			key := fmt.Sprintf("responses-%d", event.OutputIndex)
			current := entry(key, firstNonEmpty(event.Item.CallID, event.Item.ID), event.Item.Name)
			if event.Item.Name != "" {
				current.call.Function.Name = event.Item.Name
			}
			// A stream may carry the finished item without any argument deltas.
			if current.args.Len() == 0 {
				current.args.WriteString(event.Item.Arguments)
			}
			responseKeys[event.OutputIndex] = key
		case "response.function_call_arguments.done":
			var done struct {
				Arguments string `json:"arguments"`
			}
			if err := json.Unmarshal(payload, &done); err != nil || done.Arguments == "" {
				return true
			}
			key, ok := responseKeys[event.OutputIndex]
			if !ok {
				key = fmt.Sprintf("responses-%d", event.OutputIndex)
				responseKeys[event.OutputIndex] = key
			}
			current := entry(key, "", "")
			if current.args.Len() == 0 {
				current.args.WriteString(done.Arguments)
			}
		case "response.function_call_arguments.delta":
			var fragment string
			if err := json.Unmarshal(event.Delta, &fragment); err != nil {
				return true
			}
			key, ok := responseKeys[event.OutputIndex]
			if !ok {
				key = fmt.Sprintf("responses-%d", event.OutputIndex)
				responseKeys[event.OutputIndex] = key
			}
			entry(key, "", "").args.WriteString(fragment)
		}
		return true
	})
	calls := make([]rawToolCall, 0, len(order))
	for _, key := range order {
		current := entries[key]
		current.call.Function.Arguments = current.args.String()
		calls = append(calls, current.call)
	}
	return calls
}

// partialToolArguments builds the argument object a rail reads out of a call the
// prime window cut. The rails look at one value — the command or the path — so
// that value is taken from the partial text when it is there; when it is not,
// the visible text itself is judged rather than passed unchecked, because the
// provider chooses its field order and could otherwise push the path past the
// window.
func partialToolArguments(tool, arguments string) string {
	aliases := toolArgumentAliases[tool]
	if len(aliases) == 0 {
		return ""
	}
	target := toolArgumentTarget(tool)
	value, ok := partialJSONField(arguments, append([]string{target}, aliases...))
	if !ok {
		value = arguments
	}
	encoded, err := json.Marshal(map[string]string{target: value})
	if err != nil {
		return ""
	}
	return string(encoded)
}

// partialJSONField returns the value of the first of names that appears in a
// possibly truncated JSON object. A value cut by the window is still returned:
// what the rails match is the text that was visible.
func partialJSONField(text string, names []string) (string, bool) {
	for _, name := range names {
		quoted := `"` + name + `"`
		at := strings.Index(text, quoted)
		if at < 0 {
			continue
		}
		rest := text[at+len(quoted):]
		rest = strings.TrimLeft(rest, " \t\r\n")
		rest = strings.TrimPrefix(rest, ":")
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" {
			// The window ended at the key: the value never arrived.
			return "", true
		}
		if !strings.HasPrefix(rest, `"`) {
			continue
		}
		value, closed := partialJSONString(rest[1:])
		if value != "" || closed {
			return value, true
		}
	}
	return "", false
}

// partialJSONString returns the body of a JSON string up to its closing quote,
// stopping at the end of a truncated input. Nothing is unescaped: the rails match
// the characters that were visible, and a rewritten escape is one more way for a
// value to differ from what the harness will run.
func partialJSONString(text string) (string, bool) {
	escaped := false
	for at, character := range text {
		switch {
		case escaped:
			escaped = false
		case character == '\\':
			escaped = true
		case character == '"':
			return text[:at], true
		}
	}
	return text, false
}

// findStreamAnswer scans complete SSE lines and leaves an incomplete line for
// the next read. Its answer offset is relative to the supplied pending bytes;
// consumed is the prefix that can be discarded when no answer was found.
//
// It walks the lines itself rather than through sse.ForEachDataLine: it must report
// the answer's byte offsets, and while final is false it must not judge a trailing
// line that has not been terminated yet — neither of which a payload-only helper
// can express. The payload decoding it does need is streamAnswerLine's.
func findStreamAnswer(pending []byte, final bool) (answerAt, consumed int, found bool) {
	for start := 0; start < len(pending); {
		relativeEnd := bytes.IndexByte(pending[start:], '\n')
		end, next := len(pending), len(pending)
		if relativeEnd < 0 {
			if !final {
				return 0, start, false
			}
		} else {
			end = start + relativeEnd
			next = end + 1
		}
		if streamAnswerLine(pending[start:end]) {
			return start, next, true
		}
		start = next
	}
	return 0, len(pending), false
}

func streamAnswerLine(line []byte) bool {
	payload, ok := sse.DataPayload(line)
	if !ok {
		return false
	}
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return false
	}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return false
	}
	var builder strings.Builder
	collectResponseText(value, &builder, 0, false)
	return strings.TrimSpace(builder.String()) != "" || len(streamToolCalls(line)) > 0
}
