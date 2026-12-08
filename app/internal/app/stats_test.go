package app

import (
	"encoding/json"
	"testing"
	"time"
)

// The startup warm-up asks a different question from the daily schedule: not
// "did it run today" but "is what this process holds recent". A run ten minutes
// old still counts as today, and that is exactly the case the warm-up must not
// skip after a restart.
func TestBenchmarkedWithinUsesTheWarmWindow(t *testing.T) {
	now := time.Date(2026, time.October, 18, 12, 0, 0, 0, time.Local)
	s := newStats()
	s.now = func() time.Time { return now }
	if s.benchmarkedWithin("author/model", now, 5*time.Minute) {
		t.Fatal("a model that never ran counted as recently benchmarked")
	}
	s.markBenchmarkRun("author/model", now.Add(-4*time.Minute))
	if !s.benchmarkedWithin("author/model", now, 5*time.Minute) {
		t.Fatal("a run four minutes old did not count as recent")
	}
	s.markBenchmarkRun("author/model", now.Add(-10*time.Minute))
	if s.benchmarkedWithin("author/model", now, 5*time.Minute) {
		t.Fatal("a run ten minutes old counted as recent, which is the daily rule the warm-up exists to avoid")
	}
	if !s.benchmarkedWithin("author/model", now, 15*time.Minute) {
		t.Fatal("a run ten minutes old did not count inside a fifteen-minute window")
	}
	// A latch ahead of the wall clock — a stats file written before the clock
	// was stepped back — is stale, not fresh.
	s.markBenchmarkRun("author/model", now.Add(time.Hour))
	if s.benchmarkedWithin("author/model", now, 5*time.Minute) {
		t.Fatal("a future latch counted as a fresh run")
	}
}

func TestStatsRecordAndSnapshot(t *testing.T) {
	now := time.Now()
	s := newStats()
	s.record(requestRecord{Time: now, Status: 200, Duration: 2 * time.Second, TTFT: 500 * time.Millisecond, PromptTokens: 125, CompletionTokens: 75, Cost: .25})
	s.record(requestRecord{Time: now, Status: 500, Duration: 4 * time.Second, Err: true, PromptTokens: 25, CompletionTokens: 10, Cost: .75})
	snap := s.snapshot()
	if snap.RequestCount != 2 || snap.SessionRequestCount != 2 || len(snap.Records) != 2 {
		t.Fatalf("unexpected counts: %#v", snap)
	}
	if got := snap.DailyCosts[now.Local().Format(time.DateOnly)]; got != 1 {
		t.Fatalf("daily cost = %v", got)
	}
	if got := snap.DailyTokens[now.Local().Format(time.DateOnly)]; got != 235 {
		t.Fatalf("daily tokens = %d, want 235", got)
	}
	if snap.LatencyP50 != 2*time.Second || snap.LatencyP95 != 4*time.Second {
		t.Fatalf("unexpected performance snapshot: %#v", snap)
	}
	if snap.Diagnostics.Windows[0].Total != 2 || snap.Diagnostics.Windows[0].APIErrors != 1 {
		t.Fatalf("unexpected diagnostics snapshot: %#v", snap.Diagnostics)
	}
	if snap.Last.Status != 500 {
		t.Fatalf("last record = %#v", snap.Last)
	}
}

func TestRequestMeasurementFormulasAndBoundaries(t *testing.T) {
	record := requestRecord{
		Duration:         2500 * time.Millisecond,
		TTFT:             500 * time.Millisecond,
		PromptTokens:     400,
		CompletionTokens: 100,
		CachedTokens:     300,
		ReasoningTokens:  25,
	}
	if got := record.tokensPerSecond(); got != 50 {
		t.Fatalf("tokens/s = %v, want 100 tokens / 2 generation seconds = 50", got)
	}
	if got := record.cachePercent(); got != 75 {
		t.Fatalf("cache percent = %v, want 75", got)
	}
	if got := record.thinkingPercent(); got != 25 {
		t.Fatalf("thinking percent = %v, want 25", got)
	}

	noGeneration := record
	noGeneration.TTFT = noGeneration.Duration
	if got := noGeneration.tokensPerSecond(); got != 0 {
		t.Fatalf("zero generation window produced %v tokens/s", got)
	}
	buffered := requestRecord{Duration: time.Second, TTFT: 999 * time.Millisecond, CompletionTokens: 100}
	if got := buffered.tokensPerSecond(); got != 100 {
		t.Fatalf("buffered response = %v tokens/s, want whole-request fallback 100", got)
	}
	unmeasurable := requestRecord{Duration: time.Millisecond, TTFT: 900 * time.Microsecond, CompletionTokens: 100}
	if got := unmeasurable.tokensPerSecond(); got != 0 {
		t.Fatalf("impossibly short generation window produced %v tokens/s, want blank", got)
	}
	tooMuchReasoning := record
	tooMuchReasoning.ReasoningTokens = 200
	if got := tooMuchReasoning.thinkingPercent(); got != 100 {
		t.Fatalf("thinking percent was not clamped: %v", got)
	}

	// A tiny reply whose bytes arrive in one burst has a full generation's tokens
	// but only the handoff's time: 55 tokens spanning 21ms would read as 2,619/s.
	// The window is below the minimum, so the whole request answers instead.
	burst := requestRecord{Duration: time.Second, TTFT: 979 * time.Millisecond, CompletionTokens: 55}
	if got := burst.tokensPerSecond(); got != 55 {
		t.Fatalf("burst reply = %v tokens/s, want the whole-request fallback 55", got)
	}
	// A window at the floor is still generation; just below it is a handoff.
	atFloor := requestRecord{Duration: time.Second, TTFT: 875 * time.Millisecond, CompletionTokens: 100}
	if got := atFloor.tokensPerSecond(); got != 800 {
		t.Fatalf("generation window at the floor = %v tokens/s, want 800", got)
	}
	belowFloor := requestRecord{Duration: time.Second, TTFT: 930 * time.Millisecond, CompletionTokens: 10}
	if got := belowFloor.tokensPerSecond(); got != 10 {
		t.Fatalf("generation window below the floor = %v tokens/s, want the whole-request fallback 10", got)
	}

	values := []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	if got := percentile(values, .50); got != 2*time.Second {
		t.Fatalf("P50 = %v, want 2s", got)
	}
	if got := percentile(values, .95); got != 4*time.Second {
		t.Fatalf("P95 = %v, want 4s", got)
	}
}

func TestStatsInFlight(t *testing.T) {
	s := newStats()
	s.beginRequest()
	s.beginRequest()
	if got := s.snapshot().InFlight; got != 2 {
		t.Fatalf("in-flight = %d, want 2", got)
	}
	s.endRequest()
	if got := s.snapshot().InFlight; got != 1 {
		t.Fatalf("in-flight = %d, want 1", got)
	}
	s.endRequest()
	if got := s.snapshot().InFlight; got != 0 {
		t.Fatalf("in-flight = %d, want 0", got)
	}
	s.endRequest()
	if got := s.snapshot().InFlight; got != 0 {
		t.Fatalf("in-flight went negative = %d", got)
	}
}

func TestUpdateKeyInfoKeepsUsageWhenThePollOmitsIt(t *testing.T) {
	s := newStats()
	s.updateKeyInfo(12.5, true, 75, "monthly")
	s.updateKeyInfo(0, false, 90, "monthly")
	snap := s.snapshot()
	if snap.CreditSpend != 12.5 {
		t.Fatalf("credit spend = %v after a limit-only poll, want 12.5", snap.CreditSpend)
	}
	if snap.CreditMonth == "" {
		t.Fatal("a limit-only poll cleared the month that marks a polled spend")
	}
	if snap.Budget != 90 {
		t.Fatalf("budget = %v, want the limit-only poll's 90", snap.Budget)
	}
}

// A reset that differs from the stored one opens a new cycle even inside the
// same calendar month. Spend polled under the old cycle must not be reported
// against the new cap, so the row falls back to the proxy's own accounting until
// a poll carries usage again.
func TestUpdateKeyInfoDropsSpendWhenANewCycleStartsWithoutUsage(t *testing.T) {
	s := newStats()
	s.updateKeyInfo(12.5, true, 75, "2026-10-01T00:00:00Z")
	s.updateKeyInfo(0, false, 50, "2026-10-18T00:00:00Z")
	snap := s.snapshot()
	if snap.CreditSpend != 0 || snap.CreditMonth != "" {
		t.Fatalf("old cycle's spend survived a new cycle: spend %v month %q", snap.CreditSpend, snap.CreditMonth)
	}
	if snap.Budget != 50 {
		t.Fatalf("budget = %v, want the new cycle's 50", snap.Budget)
	}
	// A usage answer for the new cycle restores the polled figure.
	s.updateKeyInfo(1.5, true, 50, "2026-10-18T00:00:00Z")
	if snap := s.snapshot(); snap.CreditSpend != 1.5 {
		t.Fatalf("credit spend = %v, want the new cycle's 1.5", snap.CreditSpend)
	}
}

func TestRestoredProviderPinIsActiveAndListed(t *testing.T) {
	routing := newRoutingState(map[string]providerConfig{"moonshotai/kimi-k3": {}}, time.Hour)
	routing.endpointCache["moonshotai/kimi-k3"] = []endpointMeta{{Tag: "fireworks"}}
	routing.restorePins(map[string]persistedPin{"moonshotai/kimi-k3": {Provider: "fireworks", PinnedAt: time.Now()}})
	providers := routing.providers("moonshotai/kimi-k3", nil)
	if len(providers) != 1 || providers[0] != "fireworks" {
		t.Fatalf("restored provider list = %#v", providers)
	}
	if got := routing.active("moonshotai/kimi-k3", nil); got != "fireworks" {
		t.Fatalf("active provider = %q", got)
	}
}

// A loop is recorded as its shape — flags and counts — and nothing else. The
// repetition itself never enters the record, so it can never reach a saved stat
// or a dashboard cell, and a request that answered normally keeps every loop
// field at its zero value, which is what lets the log stay blank for it.
func TestLoopRecordSurvivesSnapshotWithoutText(t *testing.T) {
	now := time.Date(2026, time.October, 18, 12, 0, 0, 0, time.UTC)
	s := newStats()
	s.now = func() time.Time { return now }
	s.record(requestRecord{Time: now, Model: "author/model", Provider: "provider", Status: 200})
	s.record(requestRecord{
		Time: now, Model: "author/model", Provider: "provider", Status: 200,
		Loop: true, LoopAborted: true, LoopRecovered: true, LoopPeriod: 12, LoopRepeat: 40,
	})

	snap := s.snapshot()
	normal, looped := snap.Records[0], snap.Records[1]
	if normal.Loop || normal.LoopAborted || normal.LoopRecovered || normal.LoopPeriod != 0 || normal.LoopRepeat != 0 {
		t.Fatalf("an ordinary request carries loop state: %#v", normal)
	}
	if !looped.Loop || !looped.LoopAborted || !looped.LoopRecovered || looped.LoopPeriod != 12 || looped.LoopRepeat != 40 {
		t.Fatalf("snapshot lost the loop's shape: %#v", looped)
	}
	if !snap.Last.Loop || snap.Last.LoopRepeat != 40 {
		t.Fatalf("snapshot's last record lost the loop: %#v", snap.Last)
	}

	// Only the request's own identifiers may be text in the record; every field
	// the loop path adds is a flag or a count.
	data, err := json.Marshal(looped)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	text := make(map[string]bool)
	for key, value := range fields {
		if _, ok := value.(string); ok {
			text[key] = true
		}
	}
	for _, identifier := range []string{"time", "method", "path", "model", "provider", "reasoning_effort"} {
		if !text[identifier] {
			t.Fatalf("record lost its %q identifier: %s", identifier, data)
		}
		delete(text, identifier)
	}
	if len(text) > 0 {
		t.Fatalf("loop record carries text beyond the request's identifiers: %v in %s", text, data)
	}
	for key, want := range map[string]any{
		"loop":           true,
		"loop_aborted":   true,
		"loop_recovered": true,
		"loop_period":    float64(12),
		"loop_repeat":    float64(40),
	} {
		if got, ok := fields[key]; !ok || got != want {
			t.Fatalf("%s = %v (present %v), want %v: %s", key, got, ok, want, data)
		}
	}
}

func TestStatsRingBuffer(t *testing.T) {
	s := newStats()
	// The log ring is amortized like its siblings: it grows to its cap plus one
	// prune margin, then trims to the cap. Appending past the margin proves the
	// bound without the O(cap) shift the old hard cap did on every append.
	total := maxRequestRecords + maxRequestRecords/recordPruneMarginDivisor + 1
	for i := 0; i < total; i++ {
		s.record(requestRecord{Status: 200})
	}
	if got := len(s.snapshot().Records); got != maxRequestRecords {
		t.Fatalf("records = %d, want %d", got, maxRequestRecords)
	}
}

func TestMetricsRingPrunesAtItsOwnCapSlack(t *testing.T) {
	now := time.Now()
	s := newStats()
	s.now = func() time.Time { return now }
	// Every record is inside the metrics TTL, so only the cap can trim them.
	for i := 0; i < maxMetricsRecords+maxMetricsRecords/recordPruneMarginDivisor+1; i++ {
		s.record(requestRecord{
			Time: now.Add(time.Duration(i) * time.Millisecond), Model: "author/model", Provider: "provider", Status: 200,
		})
	}
	if got := len(s.snapshot().MetricsRecords); got != maxMetricsRecords {
		t.Fatalf("metrics records = %d, want %d after crossing the ring's own slack", got, maxMetricsRecords)
	}
}

func TestWindowRecordsRetainEightHourSpendWindow(t *testing.T) {
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	s := newStats()
	// A full ring of expired records, plus one inside the window, appended past
	// the prune margin so the prune that drops the expired ones keeps it.
	s.windowRecords = make([]requestRecord, maxWindowRecords)
	s.windowRecords[0] = requestRecord{Time: now.Add(-2 * time.Hour)}
	appended := 0
	margin := maxWindowRecords / recordPruneMarginDivisor
	for ; appended <= margin; appended++ {
		s.record(requestRecord{Time: now})
	}

	windowRecords := s.snapshot().WindowRecords
	if len(windowRecords) != appended+1 {
		t.Fatalf("window records = %d, want the 2h-old and %d current records", len(windowRecords), appended)
	}
	if !windowRecords[0].Time.Equal(now.Add(-2 * time.Hour)) {
		t.Fatalf("2h-old spend record was pruned: %#v", windowRecords)
	}
	for i, record := range windowRecords[1:] {
		if !record.Time.Equal(now) {
			t.Fatalf("expired record at %d survived the prune: %#v", i+1, record)
		}
	}
}

func TestMetricsRecordsSurviveGeneralHistoryLimit(t *testing.T) {
	s := newStats()
	now := time.Now()
	// Both rings are amortized and prune at their own cap, so one ring's trim
	// never bounds the other: after crossing the general ring's slack the log
	// holds its cap, and the metrics ring — all records within its TTL — holds
	// its own cap rather than the log's.
	total := maxRequestRecords + maxRequestRecords/recordPruneMarginDivisor + 1
	for i := 0; i < total; i++ {
		s.record(requestRecord{
			Time:             now.Add(time.Duration(i) * time.Millisecond),
			Model:            "a/b",
			Provider:         "p",
			Status:           200,
			Duration:         time.Second,
			TTFT:             100 * time.Millisecond,
			CompletionTokens: 10,
		})
	}
	snap := s.snapshot()
	if len(snap.Records) != maxRequestRecords {
		t.Fatalf("general records = %d, want %d", len(snap.Records), maxRequestRecords)
	}
	if len(snap.MetricsRecords) != maxMetricsRecords {
		t.Fatalf("metrics records = %d, want %d", len(snap.MetricsRecords), maxMetricsRecords)
	}
}

func TestDiagnosticsWindows(t *testing.T) {
	now := time.Now()
	s := newStats()
	// One successful API request now.
	s.record(requestRecord{Time: now, Status: 200})
	s.record(requestRecord{Time: now, Status: 200})
	// One tool request that errored.
	s.record(requestRecord{Time: now, Status: 500, Err: true, ToolCalls: 2})
	// One successful tool request.
	s.record(requestRecord{Time: now, Status: 200, ToolCalls: 1})
	// One old request outside all windows.
	s.record(requestRecord{Time: now.Add(-61 * time.Minute), Status: 500, Err: true})

	snap := s.snapshot()
	if len(snap.Diagnostics.Windows) != 3 {
		t.Fatalf("expected 3 diagnostic windows, got %d", len(snap.Diagnostics.Windows))
	}
	for i, window := range snap.Diagnostics.Windows {
		if window.Total != 4 {
			t.Fatalf("window %d total = %d, want 4", i, window.Total)
		}
		if window.APIErrors != 1 {
			t.Fatalf("window %d api errors = %d, want 1", i, window.APIErrors)
		}
		if window.ToolReqs != 2 {
			t.Fatalf("window %d tool reqs = %d, want 2", i, window.ToolReqs)
		}
		if window.ToolErrs != 1 {
			t.Fatalf("window %d tool errs = %d, want 1", i, window.ToolErrs)
		}
	}
	if got := snap.Diagnostics.apiErrorRate(0); got != 25.0 {
		t.Fatalf("api error rate = %v, want 25", got)
	}
	if got := snap.Diagnostics.toolErrorRate(0); got != 50.0 {
		t.Fatalf("tool error rate = %v, want 50", got)
	}
}

func TestDiagnosticsEmptyWindows(t *testing.T) {
	s := newStats()
	snap := s.snapshot()
	if len(snap.Diagnostics.Windows) != 3 {
		t.Fatalf("expected 3 diagnostic windows, got %d", len(snap.Diagnostics.Windows))
	}
	for i := range snap.Diagnostics.Windows {
		if got := snap.Diagnostics.apiErrorRate(i); got >= 0 {
			t.Fatalf("empty api error rate = %v, want negative", got)
		}
		if got := snap.Diagnostics.toolErrorRate(i); got >= 0 {
			t.Fatalf("empty tool error rate = %v, want negative", got)
		}
	}
}
