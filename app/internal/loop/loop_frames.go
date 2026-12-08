package loop

import "encoding/json"

// This file holds the wire shapes the loop detector reads and the loop reframer
// rewrites, one payload type per protocol. The two callers decode the same bytes
// into them but filter the result differently: extract lifts deltas out of a frame
// that is streaming past, while reframe keeps, drops and remaps frames of a
// continuation. Sharing the shapes keeps a provider field from having to be added
// in two places; the filtering stays with each caller.

// loopReasoningDetail is one structured reasoning item a chat delta can carry: the
// thought as text, as a summary, or as an encrypted blob. An encrypted item is opaque
// to everything but the provider that made it, so it is neither measured nor re-sent:
// text answers nothing for it.
type loopReasoningDetail struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Summary string `json:"summary"`
}

// text is the prose the item carries, if any.
func (d loopReasoningDetail) text() string {
	switch d.Type {
	case "reasoning.text":
		return d.Text
	case "reasoning.summary":
		return d.Summary
	}
	return ""
}

// loopChatToolCall is one tool call of a chat delta. Detection reads its index to
// keep parallel calls apart; reframe only needs the arguments it re-emits.
type loopChatToolCall struct {
	Index    int `json:"index"`
	Function struct {
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// loopChatDelta is the delta of one chat completions choice.
type loopChatDelta struct {
	Content          json.RawMessage       `json:"content"`
	Reasoning        string                `json:"reasoning"`
	ReasoningContent string                `json:"reasoning_content"`
	ReasoningDetails []loopReasoningDetail `json:"reasoning_details"`
	ToolCalls        []loopChatToolCall    `json:"tool_calls"`
}

// fragments appends the generated-text pieces of the delta to dst, in the order the
// model produced them, and returns the grown slice. Pieces with no text are left out
// — a caller that only needs to know a tool call is present reads ToolCalls itself,
// because the frame that opens a call carries its identity and no arguments yet.
func (d loopChatDelta) fragments(dst []loopDelta) []loopDelta {
	if text := contentText(d.Content); text != "" {
		dst = append(dst, loopDelta{channel: ChannelContent, text: text})
	}
	if d.ReasoningContent != "" {
		dst = append(dst, loopDelta{channel: ChannelReasoning, text: d.ReasoningContent})
	}
	if d.Reasoning != "" {
		dst = append(dst, loopDelta{channel: ChannelReasoning, text: d.Reasoning})
	}
	for _, detail := range d.ReasoningDetails {
		// An encrypted item keeps its thought to itself, so it is skipped rather than
		// fed to the ring: no verdict can be built from bytes no model wrote.
		if text := detail.text(); text != "" {
			dst = append(dst, loopDelta{channel: ChannelReasoning, text: text})
		}
	}
	for _, call := range d.ToolCalls {
		if call.Function.Arguments == "" {
			continue
		}
		dst = append(dst, loopDelta{
			channel: ChannelToolArgs, text: call.Function.Arguments,
			toolCall: call.Index, numbered: true,
		})
	}
	return dst
}

// loopChatChoice is one choice of a chat completions frame. Detection reads only its
// delta; reframe also reads the reason the leg stopped for.
type loopChatChoice struct {
	Delta        loopChatDelta `json:"delta"`
	FinishReason string        `json:"finish_reason"`
}

// loopChatEvent is a chat completions SSE frame.
type loopChatEvent struct {
	Choices []loopChatChoice `json:"choices"`
	Usage   json.RawMessage  `json:"usage"`
}

// loopResponsesEvent is a Responses API SSE frame. Detection reads the type, delta
// and output_index; reframe also reads the output item and the usage, which a
// completed event nests under its response.
type loopResponsesEvent struct {
	Type        string          `json:"type"`
	Delta       string          `json:"delta"`
	OutputIndex int             `json:"output_index"`
	Item        json.RawMessage `json:"item"`
	Usage       json.RawMessage `json:"usage"`
	Response    struct {
		Usage json.RawMessage `json:"usage"`
	} `json:"response"`
}

// loopMessagesDelta is the delta of a /v1/messages content_block_delta frame, named
// in that protocol's own way.
type loopMessagesDelta struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Thinking    string `json:"thinking"`
	PartialJSON string `json:"partial_json"`
}

// fragment is the generated text this delta carries and the channel it belongs to,
// with ok false for a delta type this package does not classify. The piece's tool
// call index comes from the enclosing frame, so it is filled in by the caller.
func (d loopMessagesDelta) fragment() (loopDelta, bool) {
	switch d.Type {
	case "text_delta":
		return loopDelta{channel: ChannelContent, text: d.Text}, true
	case "thinking_delta":
		return loopDelta{channel: ChannelReasoning, text: d.Thinking}, true
	case "input_json_delta":
		return loopDelta{channel: ChannelToolArgs, text: d.PartialJSON}, true
	}
	return loopDelta{}, false
}

// loopMessagesBlock is the content block a frame opens or closes.
type loopMessagesBlock struct {
	Type string `json:"type"`
}

// loopMessagesEvent is an Anthropic /v1/messages SSE frame.
type loopMessagesEvent struct {
	Type         string            `json:"type"`
	Index        int               `json:"index"`
	ContentBlock loopMessagesBlock `json:"content_block"`
	Delta        loopMessagesDelta `json:"delta"`
	Usage        json.RawMessage   `json:"usage"`
}
