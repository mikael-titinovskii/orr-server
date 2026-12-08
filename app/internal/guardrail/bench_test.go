package guardrail

import (
	"strings"
	"testing"
)

// The engine runs on every request, so its per-call cost is the gate's cost.
// These benchmarks measure it on representative text: rules are compiled once at
// load and every pattern is RE2 (linear time), so a small check is microseconds
// with no per-request compilation. A tool result is judged whole rather than
// through the output gate's 20 KiB window, so BenchmarkJudgeLargeToolResult is
// the case the per-pattern literal prefilter exists for.

func BenchmarkJudgeBenign(b *testing.B) {
	host := NewHost()
	text := "The quick brown fox jumps over the lazy dog. Render {{ .Values.tag }} and run the tests."
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		host.Run(Input{Surface: SurfaceOutput, Text: text})
	}
}

func BenchmarkJudgeSecrets(b *testing.B) {
	host := NewHost()
	text := "PATH=/usr/bin\nHOME=/root\nGIT_COMMIT=deadbeef\nNPM_CONFIG_REGISTRY=https://registry.example"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		host.Run(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: text})
	}
}

// A large prefix, the bound the output gate actually checks, so the benchmark
// reflects the worst realistic case rather than a short message.
func BenchmarkJudgeLargePrefix(b *testing.B) {
	host := NewHost()
	text := make([]byte, 20<<10)
	for i := range text {
		text[i] = byte('a' + i%26)
	}
	s := string(text)
	b.ReportAllocs()
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		host.Run(Input{Surface: SurfaceOutput, Text: s})
	}
}

// A tool result is not bounded like the output prefix: the secrets set judges
// the whole block. Code-like output is the realistic shape, and the literal
// prefilter is what keeps this from scaling with every pattern.
func BenchmarkJudgeLargeToolResult(b *testing.B) {
	host := NewHost()
	line := "func handleRequest(w http.ResponseWriter, r *http.Request) { return nil }\n"
	text := strings.Repeat(line, (100<<10)/len(line))
	b.SetBytes(int64(len(text)))
	for i := 0; i < b.N; i++ {
		host.Run(Input{Surface: SurfaceToolResult, Tool: "read_file", Text: text})
	}
}
