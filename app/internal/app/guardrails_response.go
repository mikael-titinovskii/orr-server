package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/sse"
)

const (
	// guardResponseStreamPrime bounds the answer prefix checked before any of a
	// streamed response reaches the client. The rest of the stream is not checked.
	// It matches the classifier's own window: a larger prefix would only be read
	// by the rule rails.
	guardResponseStreamPrime = 20 << 10
	// guardResponseStreamPreAnswer bounds the reasoning and protocol bytes that
	// may be buffered while waiting for that answer prefix to start. It counts
	// wire bytes, and a reasoning model pays for the same thought repeatedly —
	// the text beside its structured details, a provider's encrypted signature —
	// so a bound sized for the judged text alone refused ordinary thinking: both
	// thinking models this installation uses reached the old 64 KiB bound before
	// their answer began, on every request.
	guardResponseStreamPreAnswer = 1 << 20
	// guardResponseBodyPrime bounds the non-streaming body checked before it is
	// forwarded. A larger body is checked on its prefix and then forwarded.
	guardResponseBodyPrime = 8 << 20
)

// errGuardAnswerLate marks a stream that grew past the pre-answer bound without
// an answer. It is the gate abandoning this response, not the sidecar failing to
// answer, so an operator window can waive it while a sidecar error stays fatal.
var errGuardAnswerLate = errors.New("answer not reached within the pre-answer bound")

// errGuardStreamBlocked ends a passed-through stream at the answer it refused.
// The bytes before the answer already reached the client, so a refusal has no
// status line left to answer with: the stream simply stops there.
var errGuardStreamBlocked = errors.New("guardrails blocked the answer of a streamed response")

// guardResponsePrimeBudget starts when the answer starts. A plain read to the
// limit would withhold the first token until the model had generated the whole
// prefix, so the budget ends the wait for an ordinary answer; the limit only
// stops a fast stream earlier. It is a variable so a test can shrink the wait;
// nothing in production changes it.
var guardResponsePrimeBudget = 1500 * time.Millisecond

// guardUpstreamResponse checks a successful upstream response before it reaches
// the client. In pass mode the check runs inside the response body instead, after
// the reasoning has been forwarded. It returns blocked with the rail that
// rejected it, or an error when the sidecar could not answer (fail-closed in
// block mode).
func (p *proxy) guardUpstreamResponse(ctx context.Context, resp *http.Response, record *requestRecord) (bool, string, error) {
	action, enabled := p.cfg.Guardrails.activeAction()
	if !enabled {
		return false, "", nil
	}

	streaming := sse.IsEventStream(resp.Header.Get("Content-Type"))
	if streaming && p.cfg.Guardrails.Stream == guardrailsStreamPass {
		// The answer is judged inside the body: the reasoning that precedes it
		// reaches the client as it arrives, and only the answer prefix waits for
		// the check. A refusal therefore ends the stream instead of answering with
		// an HTTP error — the response has already started by then, which is the
		// price this mode pays for not withholding the thinking.
		resp.Body = p.newGuardStreamBody(ctx, record, action, resp.Body)
		return false, "", nil
	}
	var prefix []byte
	var err error
	if streaming {
		primed := newPrimedResponseBody(resp.Body, guardResponseStreamPrime, guardResponseStreamPreAnswer)
		prefix, err = primed.Prime(guardResponsePrimeBudget)
		resp.Body = primed
		if err != nil {
			if errors.Is(err, errGuardAnswerLate) {
				return p.guardResponseUnanswered(record, action, err)
			}
			return p.guardResponseFailure(record, "output", action, err)
		}
	} else {
		prefix, err = io.ReadAll(io.LimitReader(resp.Body, guardResponseBodyPrime))
		resp.Body = prefixedBody{prefix: bytes.NewReader(prefix), rest: resp.Body}
	}
	if err != nil {
		// A body that failed mid-read is an upstream failure, not a guardrail
		// verdict: it is reported in every action mode, so observe mode does not
		// hand the client a truncated answer marked successful.
		return false, "", err
	}
	return p.judgeResponsePrefix(ctx, record, prefix, streaming, action)
}

// judgeResponsePrefix runs the output rails over the bytes a response has
// produced, and reports whether they must be refused. Both stream modes and the
// non-streaming path judge through here, so a verdict means the same thing
// whichever way the bytes were collected.
func (p *proxy) judgeResponsePrefix(ctx context.Context, record *requestRecord, prefix []byte, streaming bool, action string) (bool, string, error) {
	if len(prefix) == 0 {
		return false, "", nil
	}
	if text := responseGuardText(prefix, streaming); text != "" {
		content, err := json.Marshal(text)
		if err != nil {
			return false, "", err
		}
		verdict, err := p.guardrailCheck(ctx, record, record.Model, []guardrailMessage{{
			Role: "assistant", Content: content,
		}}, []string{"output"})
		if err != nil {
			return p.guardResponseFailure(record, "output", action, err)
		}
		if blocked, rail := p.recordGuardVerdict(record, verdict, action, text); blocked {
			return true, rail, nil
		}
	}
	// Tool calls are checked by the tool_call rails, on the arguments the harness
	// would execute. They are not part of the prose check above, which drops them
	// on purpose.
	if calls := completeToolCalls(responseToolCalls(prefix, streaming), streaming); len(calls) > 0 {
		arguments := encodeToolCalls(calls)
		verdict, err := p.guardrailCheck(ctx, record, record.Model, []guardrailMessage{{
			Role: "assistant", ToolCalls: arguments,
		}}, []string{"tool_call"})
		if err != nil {
			return p.guardResponseFailure(record, "output", action, err)
		}
		if blocked, rail := p.recordGuardVerdict(record, verdict, action, string(arguments)); blocked {
			return true, rail, nil
		}
	}
	return false, "", nil
}

// completeToolCalls makes every streamed call judgeable. The window ends
// wherever the answer had got to, so the last call in a prefix routinely holds
// half a JSON object; the sidecar cannot parse that and answers with a block
// that names no rail, which is what refused ordinary long writes. Dropping such
// a call instead would hand the harness an unjudged call whose arguments the
// window did not reach. So a truncated call is checked on what the window did
// see: the argument value the rails read, taken from the partial text. A
// non-streaming body is read in full, so a call there that still does not parse
// is a real anomaly and stays in the check as it arrived.
func completeToolCalls(calls []rawToolCall, streaming bool) []rawToolCall {
	if !streaming {
		return calls
	}
	judged := make([]rawToolCall, 0, len(calls))
	for _, call := range calls {
		if json.Valid([]byte(call.Function.Arguments)) {
			judged = append(judged, call)
			continue
		}
		arguments := partialToolArguments(canonicalToolName(call.Function.Name), call.Function.Arguments)
		if arguments == "" {
			// A tool outside the canonical classes has no rail of its own, so
			// there is nothing to answer for it either way.
			continue
		}
		call.Function.Arguments = arguments
		judged = append(judged, call)
	}
	return judged
}

// guardrailUnnamedRail names a block the sidecar reported without a rail. A
// tool call the sidecar cannot parse is blocked by its manager rather than by
// a declared rail, and an empty reason in the log would leave an operator with
// "GUARD BLOCKED" and nothing else to go on.
func guardrailUnnamedRail(rail, reason string) string {
	if rail != "" {
		return rail
	}
	if head, _, ok := strings.Cut(reason, ":"); ok && strings.TrimSpace(head) != "" {
		return strings.TrimSpace(head)
	}
	if strings.TrimSpace(reason) != "" {
		return strings.TrimSpace(reason)
	}
	return "check"
}

// guardRailUnavailable and guardRailSkipped name the two outcomes that are not
// rail verdicts: a check that could not answer, and one an operator's allow
// window waived. The request log reads both, so they are constants rather than
// repeated strings.
const (
	guardRailUnavailable = "check unavailable"
	guardRailSkipped     = "check skipped"
)

// recordGuardVerdict stores a blocked verdict, and reports whether the caller
// should answer with a refusal. In observe mode, or while an operator window
// from the dashboard's Guardrails page is open, the verdict is recorded and the
// response still reaches the client.
func (p *proxy) recordGuardVerdict(record *requestRecord, verdict guardrailVerdict, action, sample string) (bool, string) {
	if verdict.Status != "blocked" {
		return false, ""
	}
	rail := guardrailUnnamedRail(verdict.Rail, verdict.Reason)
	blocked := p.recordGuardrailVerdict(record, "output", rail, verdict.Label, sample, action)
	return blocked, rail
}

// recordGuardrailVerdict stores one blocked verdict and reports whether the
// caller refuses on it: the phase, rail, label and judged text, their
// fingerprint, and the enforce-or-observe decision. Every surface — input,
// tool result, and output — records through here, so a fingerprint and an allow
// window mean the same thing whichever rail fired. The action is read from the
// config rather than passed in, so the gate and the recorder cannot disagree.
func (p *proxy) recordGuardrailVerdict(record *requestRecord, phase, rail, label, text, action string) bool {
	return p.recordGuardrailVerdictJudged(record, phase, rail, label, text, text, action)
}

// recordGuardrailVerdictJudged is recordGuardrailVerdict for a verdict whose
// stored sample is more than what the rail judged. A tool-result check judges
// the tool output, but its sample also renders the turn around it — the call,
// and the harness's own reminder turns appended on every retry. Hashing that
// sample would give the same infraction a new id on every retry, so an
// infraction-scoped allow could never cover the retry it was opened for. The
// fingerprint therefore names `judged`, the text the firing rail actually read,
// while the sample stays the readable record of the turn.
func (p *proxy) recordGuardrailVerdictJudged(record *requestRecord, phase, rail, label, text, judged, action string) bool {
	if judged == "" {
		judged = text
	}
	record.GuardPhase = phase
	record.GuardRail = rail
	record.GuardLabel = label
	record.GuardText = guardrailSample(text)
	record.GuardFP = guardrailFingerprint(phase, rail, guardrailSample(judged))
	if p.guardrailsEnforce(action, record.KeyID, record.GuardFP) {
		record.GuardBlocked = true
	} else {
		record.GuardObserved = true
	}
	return record.GuardBlocked
}

// guardResponseFailure records a check that could not answer. It is fatal only
// in block mode: observe mode documents that the response is left untouched, so
// a completed upstream answer must not be traded for a 503 because the sidecar
// was restarting. The error is logged in both modes: the refusal alone says a
// check failed, not whether the sidecar answered with an error or never
// received the request.
func (p *proxy) guardResponseFailure(record *requestRecord, phase, action string, err error) (bool, string, error) {
	log.Printf("guardrails: %s check failed: %v", phase, err)
	markUnavailable(record, phase)
	if action == guardrailsActionBlock {
		return false, "", err
	}
	return false, "", nil
}

// guardResponseUnanswered handles a stream the gate gave up on before its answer
// started. Nothing was asked of the rails and the response is intact, but in
// block mode forwarding it would hand the client an answer nothing judged — so
// it fails closed, and an operator window from the dashboard's Guardrails page
// waives that refusal exactly as it waives a blocked verdict. The skip is recorded, so
// a window that is hiding checks stays visible in the log.
func (p *proxy) guardResponseUnanswered(record *requestRecord, action string, err error) (bool, string, error) {
	// Only a refusal the window is actually suppressing is waived; in observe
	// mode nothing was going to be refused, so the skip is still reported as the
	// unavailable check it is.
	if action == guardrailsActionBlock && p.guardrailsAllowedFor(record.KeyID, "") {
		log.Printf("guardrails: output check skipped under the allow window: %v", err)
		record.GuardPhase = "output"
		record.GuardRail = guardRailSkipped
		record.GuardSkipped = true
		return false, "", nil
	}
	log.Printf("guardrails: output check failed: %v", err)
	markUnavailable(record, "output")
	if action == guardrailsActionBlock {
		return false, "", err
	}
	return false, "", nil
}

// markUnavailable records a check that could not answer, so a fail-closed
// refusal names the surface it failed on. One helper for every phase: an
// unfingerprinted record leaves nothing for an allow window to waive, which is
// what a sidecar error must stay.
func markUnavailable(record *requestRecord, phase string) {
	record.GuardPhase = phase
	record.GuardRail = guardRailUnavailable
	record.GuardUnavailable = true
}

// prefixedBody lets the prefix be checked without consuming it: the first read
// serves the buffered bytes, then the rest of the upstream body.
type prefixedBody struct {
	prefix *bytes.Reader
	rest   io.ReadCloser
}

func (b prefixedBody) Read(p []byte) (int, error) {
	if b.prefix.Len() > 0 {
		return b.prefix.Read(p)
	}
	return b.rest.Read(p)
}

func (b prefixedBody) Close() error {
	return b.rest.Close()
}

// primedResponseBody reads a live stream in the background while the gate looks
// at its answer prefix. Prime waits for actual answer text or a tool call, not
// merely reasoning, and the stream then resumes from its first byte — nothing is
// dropped and nothing is buffered twice.
type primedResponseBody struct {
	mu       sync.Mutex
	buf      []byte
	off      int
	answerAt int
	done     bool
	primeErr error
	wake     chan struct{}
	rest     io.ReadCloser
}

func newPrimedResponseBody(rest io.ReadCloser, answerLimit, preAnswerLimit int) *primedResponseBody {
	body := &primedResponseBody{answerAt: -1, rest: rest, wake: make(chan struct{}, 1)}
	go body.fill(answerLimit, preAnswerLimit)
	return body
}

// fill reads until the answer-prefix limit or the end of the stream, then stops
// and leaves the rest of the body to Read. Before an answer starts, a separate
// limit keeps an endless reasoning stream from growing the buffer without bound.
func (b *primedResponseBody) fill(answerLimit, preAnswerLimit int) {
	chunk := make([]byte, 32<<10)
	var pending []byte
	total := 0
	answerAt := -1
	for {
		limit := preAnswerLimit
		if answerAt >= 0 {
			limit = answerAt + answerLimit
		}
		readInto := chunk
		if remaining := limit - total; remaining < len(readInto) {
			readInto = readInto[:remaining]
		}
		n, err := b.rest.Read(readInto)
		if n > 0 {
			total += n
			if answerAt < 0 {
				pending = append(pending, chunk[:n]...)
				at, consumed, found := findStreamAnswer(pending, false)
				if found {
					answerAt = total - len(pending) + at
					pending = nil
				} else if consumed > 0 {
					copy(pending, pending[consumed:])
					pending = pending[:len(pending)-consumed]
				}
			}
			b.mu.Lock()
			b.buf = append(b.buf, chunk[:n]...)
			b.answerAt = answerAt
			b.mu.Unlock()
			b.signal()
			if answerAt >= 0 && total >= answerAt+answerLimit {
				b.finish(nil)
				return
			}
			if answerAt < 0 && total >= preAnswerLimit {
				b.finish(fmt.Errorf("stream produced %d bytes without a complete answer or tool-call frame: %w", preAnswerLimit, errGuardAnswerLate))
				return
			}
		}
		if err != nil {
			if answerAt < 0 && len(pending) > 0 {
				at, _, found := findStreamAnswer(pending, true)
				if found {
					answerAt = total - len(pending) + at
					b.mu.Lock()
					b.answerAt = answerAt
					b.mu.Unlock()
				}
			}
			b.finish(nil)
			return
		}
	}
}

func (b *primedResponseBody) finish(err error) {
	b.mu.Lock()
	b.done = true
	b.primeErr = err
	b.mu.Unlock()
	b.signal()
}

func (b *primedResponseBody) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Prime returns the bytes the gate checks. They stay in the buffer: a response
// that passes is forwarded from its first byte, so priming must not consume it.
// Reasoning is awaited without a time budget; the budget starts only when answer
// text or a tool call arrives. Ending the response needs no answer check, while
// reaching the pre-answer limit makes the gate unavailable instead of opening it.
func (b *primedResponseBody) Prime(budget time.Duration) ([]byte, error) {
	for {
		b.mu.Lock()
		done, answered := b.done, b.answerAt >= 0
		b.mu.Unlock()
		if done {
			return b.result()
		}
		if answered {
			break
		}
		<-b.wake
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		b.mu.Lock()
		done := b.done
		b.mu.Unlock()
		if done {
			return b.result()
		}
		select {
		case <-b.wake:
		case <-timer.C:
			return b.result()
		}
	}
}

func (b *primedResponseBody) result() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...), b.primeErr
}

func (b *primedResponseBody) Read(p []byte) (int, error) {
	for {
		b.mu.Lock()
		if b.off < len(b.buf) {
			n := copy(p, b.buf[b.off:])
			b.off += n
			b.mu.Unlock()
			return n, nil
		}
		done := b.done
		b.mu.Unlock()
		if done {
			return b.rest.Read(p)
		}
		<-b.wake
	}
}

func (b *primedResponseBody) Close() error {
	return b.rest.Close()
}

// guardStreamBody forwards a streamed response while it waits for the answer to
// start, and holds only the answer prefix for the output check. Holding the
// reasoning bought nothing: it is never judged, and a byte bound on it refused
// ordinary long thoughts. What the pass gives up is the clean refusal — the
// response has started before the check runs, so a refused answer ends the
// stream instead of answering with an HTTP error.
type guardStreamBody struct {
	p      *proxy
	ctx    context.Context
	record *requestRecord
	action string
	rest   io.ReadCloser

	pending  []byte // read from rest, not yet handed to the caller
	held     []byte // the answer prefix, withheld while it is checked
	out      []byte // bytes ready for the next Read
	answered bool
	checked  bool
	tail     *primedResponseBody
	err      error
}

func (p *proxy) newGuardStreamBody(ctx context.Context, record *requestRecord, action string, rest io.ReadCloser) *guardStreamBody {
	return &guardStreamBody{p: p, ctx: ctx, record: record, action: action, rest: rest}
}

func (b *guardStreamBody) Read(p []byte) (int, error) {
	for {
		if len(b.out) > 0 {
			n := copy(p, b.out)
			b.out = b.out[n:]
			return n, nil
		}
		if b.err != nil {
			return 0, b.err
		}
		if b.tail != nil {
			return b.tail.Read(p)
		}
		if b.answered {
			if !b.checked {
				b.check()
			}
			continue
		}
		if err := b.fill(); err != nil {
			b.err = err
		}
	}
}

// fill reads one chunk and either releases the pre-answer bytes it carries or
// moves the answer prefix into held. A partial SSE line stays pending: the
// answer marker is a whole line, so the boundary cannot be found inside one.
func (b *guardStreamBody) fill() error {
	chunk := make([]byte, 32<<10)
	n, err := b.rest.Read(chunk)
	if n > 0 {
		b.pending = append(b.pending, chunk[:n]...)
		at, consumed, found := findStreamAnswer(b.pending, false)
		if found {
			b.hold(at)
			return nil
		}
		b.out = b.pending[:consumed]
		b.pending = append([]byte(nil), b.pending[consumed:]...)
		return nil
	}
	if err == nil {
		return nil
	}
	if err == io.EOF && len(b.pending) > 0 {
		// The last line may never get its newline, so it is scanned as complete
		// before the remainder is released.
		at, _, found := findStreamAnswer(b.pending, true)
		if found {
			b.hold(at)
			return nil
		}
		b.out, b.pending = b.pending, nil
	}
	return err
}

// hold splits pending at the answer start: everything before it is released,
// everything from it on waits for the check.
func (b *guardStreamBody) hold(at int) {
	b.out = b.pending[:at]
	b.held = append([]byte(nil), b.pending[at:]...)
	b.pending = nil
	b.answered = true
}

// check collects the answer prefix, runs the output rails over it, and either
// releases it — tail then serves the held bytes and the rest of the stream — or
// ends the response. A sidecar that cannot answer is fatal in block mode exactly
// as it is when nothing has been forwarded yet.
func (b *guardStreamBody) check() {
	tail := newAnsweredResponseBody(b.held, b.rest, guardResponseStreamPrime)
	prefix, _ := tail.Prime(guardResponsePrimeBudget)
	if len(prefix) > guardResponseStreamPrime {
		// A chunk can carry more than the answer-prefix limit; the check judges no
		// more than it would have with the gate's own window.
		prefix = prefix[:guardResponseStreamPrime]
	}
	blocked, _, err := b.p.judgeResponsePrefix(b.ctx, b.record, prefix, true, b.action)
	switch {
	case err != nil:
		b.err = err
	case blocked:
		b.err = errGuardStreamBlocked
	default:
		b.tail = tail
	}
	b.checked = true
}

func (b *guardStreamBody) Close() error {
	return b.rest.Close()
}

// newAnsweredResponseBody serves prefix and then rest, and stops reading once it
// holds as much of the stream after the prefix as the answer-prefix limit allows.
// Prime then waits for its budget exactly as it does for a stream whose answer it
// still had to find.
func newAnsweredResponseBody(prefix []byte, rest io.ReadCloser, limit int) *primedResponseBody {
	body := &primedResponseBody{answerAt: 0, rest: rest, wake: make(chan struct{}, 1), buf: append([]byte(nil), prefix...)}
	go body.fillPrefix(limit)
	return body
}

func (b *primedResponseBody) fillPrefix(limit int) {
	chunk := make([]byte, 32<<10)
	for {
		b.mu.Lock()
		have := len(b.buf)
		b.mu.Unlock()
		if have >= limit {
			b.finish(nil)
			return
		}
		readInto := chunk
		if remaining := limit - have; remaining < len(readInto) {
			readInto = readInto[:remaining]
		}
		n, err := b.rest.Read(readInto)
		if n > 0 {
			b.mu.Lock()
			b.buf = append(b.buf, chunk[:n]...)
			b.mu.Unlock()
			b.signal()
		}
		if err != nil {
			b.finish(nil)
			return
		}
	}
}

// sentinel
