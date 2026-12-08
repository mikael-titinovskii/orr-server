// Package sse holds the Server-Sent Events primitives orr reads upstream
// responses with. They live apart from the proxy so the frame reassemblers
// (internal/loop) and the line-based response parsers (blocked.go,
// guardrails_response_text.go, proxy_summary.go) share one definition of what a
// data line is. The two kinds of caller read the format differently on purpose —
// the reassemblers work a whole frame at a time and join multi-line data, the line
// parsers read a body one line at a time and tolerate a prefix cut mid-frame — so
// both are expressed over the same primitives rather than by duplicating the rules.
package sse

import (
	"bytes"
	"strings"
)

// Data is the data payload of one SSE frame, with multi-line data joined the
// way the event-stream format defines it.
func Data(frame []byte) []byte {
	var data []byte
	for _, line := range bytes.Split(frame, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		if len(data) > 0 {
			data = append(data, '\n')
		}
		data = append(data, bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" "))...)
	}
	return data
}

// CutFrame is the length of the first complete SSE event in data, including its
// terminating blank line, or 0 when data holds only part of one. Line endings may
// be LF or CRLF; a frame split by either is reassembled from the next read.
func CutFrame(data []byte) int {
	bare := bytes.Index(data, []byte("\n\n"))
	crlf := bytes.Index(data, []byte("\r\n\r\n"))
	switch {
	case bare < 0 && crlf < 0:
		return 0
	case crlf < 0 || (bare >= 0 && bare+2 <= crlf+4):
		return bare + 2
	default:
		return crlf + 4
	}
}

// fields are the field names an event stream can begin with, plus the comment
// prefix. A body that starts with one of them is a stream; a body that starts with
// a proper prefix of one is not decided yet.
var fields = [...][]byte{[]byte("data:"), []byte("event:"), []byte("id:"), []byte("retry:"), []byte(":")}

// Head decides from the first bytes of the body whether it is an event stream.
// It answers undecided while what has been read is a proper prefix of a field name,
// so a plain-text error that happens to start with "e" or "d" is not mistaken for a
// stream and held until EOF. The lookahead is bounded by the longest field name, so
// at most six bytes are ever held back to make the decision.
func Head(data []byte) (isStream, decided bool) {
	head := data[leadingSpace(data):]
	if len(head) == 0 {
		return false, false
	}
	for _, field := range fields {
		if bytes.HasPrefix(head, field) {
			return true, true
		}
		if len(head) < len(field) && bytes.HasPrefix(field, head) {
			return false, false
		}
	}
	return false, true
}

// leadingSpace is how many bytes of the body precede its first non-whitespace byte.
func leadingSpace(data []byte) int {
	for i, b := range data {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return i
	}
	return len(data)
}

// DataPayload is the trimmed payload of one SSE data: line, if the line is one.
// The line is trimmed before the field is matched, so a CRLF ending and any
// indentation do not hide it.
func DataPayload(line []byte) ([]byte, bool) {
	payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
	if !ok {
		return nil, false
	}
	return bytes.TrimSpace(payload), true
}

// ForEachDataLine calls fn with the trimmed payload of every data: line in body,
// in order, stopping early when fn returns false. It splits on LF and trims each
// line, so a CRLF body yields the same payloads as an LF one.
//
// The last line is yielded even without its terminating newline: the callers that
// read a body's prefix deliberately parse a body cut mid-frame, and their final
// line is exactly the one a mid-frame cut leaves behind. Such a line is usually not
// valid JSON and the caller skips it there, which is why the incomplete tail never
// changes a verdict — its own parse does that, not this split.
func ForEachDataLine(body []byte, fn func(payload []byte) bool) {
	for _, line := range bytes.Split(body, []byte("\n")) {
		payload, ok := DataPayload(line)
		if !ok {
			continue
		}
		if !fn(payload) {
			return
		}
	}
}

// IsEventStream reports whether upstream answered with an event stream. The
// detector aligns frames on the blank line that terminates an event, so a body
// that does not use one would be buffered whole and never detected against; it
// is left alone instead.
func IsEventStream(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
}
