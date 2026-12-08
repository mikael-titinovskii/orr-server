package app

import (
	"testing"
	"time"
)

// newAttentionAPI builds the smallest API the attention rule reads: an empty
// stats set, an allow list, and a fixed clock.
func newAttentionAPI(clock time.Time) *managementAPI {
	api := newScopeAPI()
	api.p.now = func() time.Time { return clock }
	api.p.scopes.setClock(func() time.Time { return clock })
	return api
}

// verdict is one record shaped like the ones the verdict recorder stores.
func verdict(keyID, fingerprint string, at time.Time, blocked bool) requestRecord {
	record := requestRecord{
		KeyID:      keyID,
		Time:       at,
		GuardPhase: "tool_result",
		GuardRail:  "secrets:secrets.aws-access-token",
		GuardFP:    fingerprint,
	}
	if blocked {
		record.GuardBlocked = true
	} else {
		record.GuardObserved = true
	}
	return record
}

// TestGuardrailAttentionFollowsTheLatestVerdict pins the rule behind the
// sidebar's dot: a recent block on a claimed key asks for attention until a
// live allow window covers it or a retry of the same infraction went through,
// and a block on a key the user does not own never does.
func TestGuardrailAttentionFollowsTheLatestVerdict(t *testing.T) {
	clock := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := newAttentionAPI(clock)
	owned := map[string]bool{"a": true}
	st := api.p.scopes.get("a")
	blockedAt := clock.Add(-time.Minute)

	st.record(verdict("a", "fp1", blockedAt, true))
	if at := api.guardrailAttentionAt(owned); !at.Equal(blockedAt) {
		t.Fatalf("attention time = %s, want the block's own %s", at, blockedAt)
	}
	if at := api.guardrailAttentionAt(map[string]bool{"b": true}); !at.IsZero() {
		t.Fatalf("a block on a key the user does not own counted at %s", at)
	}

	api.p.allowGuardrailsScope(guardrailInfractionAllow, "a", "fp1")
	if at := api.guardrailAttentionAt(owned); !at.IsZero() {
		t.Fatalf("an allowed infraction asked for attention at %s", at)
	}

	// A retry inside the window records an observed verdict, which is the
	// newest for the fingerprint and outlives the window.
	api.p.revokeGuardrailAllow("a", "fp1")
	st.record(verdict("a", "fp1", clock, false))
	if at := api.guardrailAttentionAt(owned); !at.IsZero() {
		t.Fatalf("a retry that went through asked for attention at %s", at)
	}

	// A key-wide window covers infractions it did not name.
	newBlock := clock.Add(-time.Second)
	st.record(verdict("a", "fp2", newBlock, true))
	if at := api.guardrailAttentionAt(owned); !at.Equal(newBlock) {
		t.Fatalf("attention time = %s, want the newer block's %s", at, newBlock)
	}
	api.p.allowGuardrailsScope(guardrailAllowDefault, "a", "")
	if at := api.guardrailAttentionAt(owned); !at.IsZero() {
		t.Fatalf("a key-wide allow left attention at %s", at)
	}
}

// TestGuardrailAttentionIgnoresStaleBlocks proves the dot is a live signal: a
// block older than the window no longer demands action even with no window.
func TestGuardrailAttentionIgnoresStaleBlocks(t *testing.T) {
	clock := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := newAttentionAPI(clock)
	api.p.scopes.get("a").record(verdict("a", "fp1", clock.Add(-guardrailAttentionWindow-time.Minute), true))
	if at := api.guardrailAttentionAt(map[string]bool{"a": true}); !at.IsZero() {
		t.Fatalf("a block older than the attention window counted at %s", at)
	}
}
