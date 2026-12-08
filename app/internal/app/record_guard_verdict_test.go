package app

import "testing"

// TestRequestRecordMirrorCopiesGuardVerdict pins everything the Guardrails page
// builds a row from: the fingerprint behind its id and its Allow this one, and
// the judged sample and label its expanded detail shows. Any of them declared on
// both record structs but dropped by the converters would silently come back
// empty after a restart, leaving the row with no id, no action, or an empty
// "Judged text" panel.
func TestRequestRecordMirrorCopiesGuardVerdict(t *testing.T) {
	live := requestRecord{
		GuardPhase:   "tool_result",
		GuardRail:    "secrets:secrets.aws-access-token",
		GuardText:    `{ "aws_access_key_id": "AKIAEXAMPLE0000000000" }`,
		GuardLabel:   "SECRET 0.998",
		GuardFP:      "c0c321f41d1062f",
		GuardBlocked: true,
	}
	back := fromStoreRecord(toStoreRecord(live))
	if back.GuardFP != live.GuardFP {
		t.Fatalf("restored fingerprint = %q, want %q", back.GuardFP, live.GuardFP)
	}
	if back.GuardText != live.GuardText || back.GuardLabel != live.GuardLabel {
		t.Fatalf("restored sample = %q / %q, want %q / %q",
			back.GuardText, back.GuardLabel, live.GuardText, live.GuardLabel)
	}
	if !back.GuardBlocked || back.GuardRail != live.GuardRail {
		t.Fatalf("restored verdict = %+v, want the blocked rail kept", back)
	}
}
