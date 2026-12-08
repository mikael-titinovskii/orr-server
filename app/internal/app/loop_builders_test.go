package app

import (
	"testing"

	"github.com/mikael-titinovskii/orr-server/internal/loop"
)

// These frame builders mirror the ones the loop package's own tests use, so the
// streaming tests here can spell an SSE stream without reaching into that
// package's unexported helpers.

func loopChatFrame(content string) string {
	return `data: {"choices":[{"delta":{"content":` + mustJSON(content) + `}}]}` + "\n\n"
}

func loopChatReasoningFrame(text string) string {
	return `data: {"choices":[{"delta":{"reasoning":` + mustJSON(text) + `}}]}` + "\n\n"
}

func loopResponsesFrame(text string) string {
	return `data: {"type":"response.output_text.delta","delta":` + mustJSON(text) + `}` + "\n\n"
}

func loopSplit(body string, size int) []string {
	var chunks []string
	for len(body) > size {
		chunks = append(chunks, body[:size])
		body = body[size:]
	}
	if body != "" {
		chunks = append(chunks, body)
	}
	return chunks
}

func loopCheckVerdictShape(t *testing.T, verdict *loop.Verdict, period int) {
	t.Helper()
	if verdict.Period != period {
		t.Fatalf("period = %d, want %d", verdict.Period, period)
	}
	if verdict.Suffix != verdict.Period*verdict.Repeat {
		t.Fatalf("suffix = %d, want %d repeats of %d", verdict.Suffix, verdict.Repeat, verdict.Period)
	}
	if verdict.Suffix < loop.MinSuffixBytes {
		t.Fatalf("suffix = %d, want at least %d", verdict.Suffix, loop.MinSuffixBytes)
	}
}
