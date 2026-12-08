package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/mikael-titinovskii/orr-server/internal/sse"
)

// summarizeInto folds a response's usage and cost into the record and returns
// the summary so the caller can apply the model and provider fields its own
// routing context needs: forward always takes the reported provider, while a
// ping-pong round keeps the provider it asked for.
func summarizeInto(record *requestRecord, tail []byte) responseSummary {
	summary := extractResponseSummary(tail)
	record.PromptTokens = summary.promptTokens
	record.CompletionTokens = summary.completionTokens
	record.ReasoningTokens = summary.reasoningTokens
	record.CachedTokens = summary.cachedTokens
	record.CacheWriteTokens = summary.cacheWriteTokens
	if summary.hasCost {
		record.Cost = summary.cost
	}
	return summary
}

func extractResponseSummary(data []byte) responseSummary {
	var summary responseSummary
	consume := func(raw []byte) {
		var value map[string]any
		if json.Unmarshal(bytes.TrimSpace(raw), &value) != nil {
			return
		}
		if model, ok := value["model"].(string); ok && model != "" {
			summary.model = model
		}
		if provider, ok := value["provider"].(string); ok && provider != "" {
			summary.provider = provider
			summary.providerReported = true
		}
		usage, _ := value["usage"].(map[string]any)
		if usage == nil {
			return
		}
		if n, ok := number(usage["prompt_tokens"]); ok {
			summary.promptTokens = int(n)
		}
		if n, ok := number(usage["input_tokens"]); ok && summary.promptTokens == 0 {
			summary.promptTokens = int(n)
		}
		if n, ok := number(usage["completion_tokens"]); ok {
			summary.completionTokens = int(n)
		}
		if n, ok := number(usage["output_tokens"]); ok && summary.completionTokens == 0 {
			summary.completionTokens = int(n)
		}
		// Reasoning (thinking) tokens are a breakdown of the output tokens:
		// OpenAI chat shape uses completion_tokens_details, the Responses API
		// shape uses output_tokens_details.
		if details, ok := usage["completion_tokens_details"].(map[string]any); ok {
			if n, ok := number(details["reasoning_tokens"]); ok {
				summary.reasoningTokens = int(n)
			}
		}
		if details, ok := usage["output_tokens_details"].(map[string]any); ok {
			if summary.reasoningTokens == 0 {
				if n, ok := number(details["reasoning_tokens"]); ok {
					summary.reasoningTokens = int(n)
				}
			}
		}
		if details, ok := usage["prompt_tokens_details"].(map[string]any); ok {
			if n, ok := number(details["cached_tokens"]); ok {
				summary.cachedTokens = int(n)
			}
			if n, ok := number(details["cache_write_tokens"]); ok {
				summary.cacheWriteTokens = int(n)
			}
		}
		if details, ok := usage["input_tokens_details"].(map[string]any); ok {
			if summary.cachedTokens == 0 {
				if n, ok := number(details["cached_tokens"]); ok {
					summary.cachedTokens = int(n)
				}
			}
			if summary.cacheWriteTokens == 0 {
				if n, ok := number(details["cache_write_tokens"]); ok {
					summary.cacheWriteTokens = int(n)
				}
			}
		}
		// Anthropic-compatible /v1/messages usage shape.
		if summary.cachedTokens == 0 {
			if n, ok := number(usage["cache_read_input_tokens"]); ok {
				summary.cachedTokens = int(n)
			}
		}
		if summary.cacheWriteTokens == 0 {
			if n, ok := number(usage["cache_creation_input_tokens"]); ok {
				summary.cacheWriteTokens = int(n)
			}
		}
		if n, ok := number(usage["cost"]); ok {
			summary.cost, summary.hasCost = n, true
		}
	}
	trimmed := bytes.TrimSpace(data)
	fullJSON := json.Valid(trimmed)
	sawSSE := false
	// Only parse the whole tail as JSON when it is complete; for SSE streams
	// this would be a wasted parse of data that is never valid JSON.
	if fullJSON {
		consume(data)
	}
	sse.ForEachDataLine(data, func(chunk []byte) bool {
		sawSSE = true
		if !bytes.Equal(chunk, []byte("[DONE]")) {
			consume(chunk)
		}
		return true
	})
	// A large non-streaming JSON response may start before the bounded tail. Its
	// final usage object is still a complete JSON object, so extract it without
	// buffering or parsing the response body itself.
	if !fullJSON && !sawSSE {
		if usage := trailingJSONObject(data, "usage"); len(usage) > 0 && json.Valid(usage) {
			wrapped := append([]byte(`{"usage":`), usage...)
			consume(append(wrapped, '}'))
		}
		if value := trailingJSONString(data, "model"); value != "" {
			summary.model = value
		}
		if value := trailingJSONString(data, "provider"); value != "" {
			summary.provider = value
		}
		// A raw truncated tail cannot prove that provider is top-level metadata.
		// Do not authorize automatic pinning from this fallback.
		summary.providerReported = false
	}
	return summary
}

func trailingJSONObject(data []byte, key string) []byte {
	index := bytes.LastIndex(data, []byte(`"`+key+`"`))
	if index < 0 {
		return nil
	}
	rest := data[index+len(key)+2:]
	colon := bytes.IndexByte(rest, ':')
	if colon < 0 {
		return nil
	}
	rest = rest[colon+1:]
	start := bytes.IndexByte(rest, '{')
	if start < 0 {
		return nil
	}
	depth := 0
	inString, escaped := false, false
	for i, char := range rest[start:] {
		if inString {
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[start : start+i+1]
			}
		}
	}
	return nil
}

func trailingJSONString(data []byte, key string) string {
	index := bytes.LastIndex(data, []byte(`"`+key+`"`))
	if index < 0 {
		return ""
	}
	rest := data[index+len(key)+2:]
	colon := bytes.IndexByte(rest, ':')
	if colon < 0 {
		return ""
	}
	rest = bytes.TrimSpace(rest[colon+1:])
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	escaped := false
	for i := 1; i < len(rest); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch rest[i] {
		case '\\':
			escaped = true
		case '"':
			var value string
			if json.Unmarshal(rest[:i+1], &value) == nil {
				return value
			}
			return ""
		}
	}
	return ""
}

func number(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, true
	case json.Number:
		n, err := value.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(value, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func appendTail(tail, chunk []byte, limit int) []byte {
	if len(chunk) >= limit {
		return append(tail[:0], chunk[len(chunk)-limit:]...)
	}
	if overflow := len(tail) + len(chunk) - limit; overflow > 0 {
		copy(tail, tail[overflow:])
		tail = tail[:len(tail)-overflow]
	}
	return append(tail, chunk...)
}

func tokenText(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%dm", n/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}
