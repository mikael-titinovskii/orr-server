package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestParseGuardrailAllowDuration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  time.Duration
		bad   bool
	}{
		{name: "default", value: "", want: guardrailAllowDefault},
		{name: "minute", value: "1m", want: time.Minute},
		{name: "hour", value: "1h", want: time.Hour},
		{name: "trimmed", value: " 30m ", want: 30 * time.Minute},
		{name: "under a minute", value: "59s", bad: true},
		{name: "over an hour", value: "61m", bad: true},
		{name: "unparsable", value: "soon", bad: true},
		{name: "unitless", value: "5", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			span, err := parseGuardrailAllowDuration(tc.value)
			if tc.bad {
				if err == nil {
					t.Fatalf("duration %q was accepted as %s", tc.value, span)
				}
				return
			}
			if err != nil || span != tc.want {
				t.Fatalf("duration %q = %s, %v; want %s", tc.value, span, err, tc.want)
			}
		})
	}
}

// TestGuardrailsAllowWindowWaivesBlock proves the window turns a refusal into a
// recorded verdict and closes again on its own.
func TestGuardrailsAllowWindowWaivesBlock(t *testing.T) {
	// The window turns a refusal into a recorded verdict and closes on its own.
	// The block comes from the in-process engine, so no sidecar is involved.
	var clock time.Time
	p := &proxy{
		cfg: config{Guardrails: guardrailsConfig{Mode: guardrailsModeOn, Action: guardrailsActionBlock}},
		now: func() time.Time { return clock },
	}
	body, _ := json.Marshal(map[string]any{
		"model":    "a/b",
		"messages": []map[string]any{{"role": "user", "content": "x\U000E0001y"}},
	})

	clock = time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	p.allowGuardrails(5 * time.Minute)
	var record requestRecord
	p.checkGuardrailsInput(context.Background(), body, &record)
	if record.GuardBlocked || !record.GuardObserved {
		t.Fatalf("record = %+v, want the block observed inside the window", record)
	}
	if record.GuardRail != "rules:input.unicode_tags" || record.GuardPhase != "input" {
		t.Fatalf("record = %+v, want the verdict recorded", record)
	}

	clock = clock.Add(5 * time.Minute)
	record = requestRecord{}
	p.checkGuardrailsInput(context.Background(), body, &record)
	if !record.GuardBlocked || record.GuardObserved {
		t.Fatalf("record = %+v, want the block enforced once the window closed", record)
	}
}

// TestRecordGuardVerdictRespectsWindow covers the output and tool-call surface:
// both decide through recordGuardVerdict, which must fold in the same window the
// input and tool-result checks use.
func TestRecordGuardVerdictRespectsWindow(t *testing.T) {
	verdict := guardrailVerdict{Status: "blocked", Rail: "injection detection"}

	p := &proxy{}
	var record requestRecord
	blocked, rail := p.recordGuardVerdict(&record, verdict, guardrailsActionBlock, "answer")
	if !blocked || !record.GuardBlocked || record.GuardObserved || rail != "injection detection" {
		t.Fatalf("record = %+v, rail = %q; want the answer refused", record, rail)
	}
	if record.GuardPhase != "output" {
		t.Fatalf("phase = %q, want output", record.GuardPhase)
	}

	p = &proxy{}
	p.allowGuardrails(time.Minute)
	record = requestRecord{}
	blocked, rail = p.recordGuardVerdict(&record, verdict, guardrailsActionBlock, "answer")
	if blocked || record.GuardBlocked || !record.GuardObserved {
		t.Fatalf("record = %+v, rail = %q; want the block recorded inside the window", record, rail)
	}
	if record.GuardRail != "injection detection" {
		t.Fatalf("rail = %q, want the verdict still named", record.GuardRail)
	}
}
