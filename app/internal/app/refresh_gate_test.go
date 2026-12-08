package app

import (
	"context"
	"testing"
	"time"
)

func TestRefreshGateSerializesAndRefuses(t *testing.T) {
	g := newRefreshGate()

	// The slot starts free.
	if !g.acquire(context.Background(), time.Second) {
		t.Fatal("first acquire failed")
	}
	// A second caller waits for the deadline and is refused while the slot is held.
	start := time.Now()
	if g.acquire(context.Background(), 30*time.Millisecond) {
		t.Fatal("second acquire succeeded while the slot was held")
	}
	if waited := time.Since(start); waited < 25*time.Millisecond {
		t.Fatalf("second acquire returned after %v, want it to wait for the deadline", waited)
	}
	// Releasing lets the next caller in.
	g.release()
	if !g.acquire(context.Background(), 30*time.Millisecond) {
		t.Fatal("acquire after release failed")
	}
	g.release()

	// A cancelled context gives up without taking the slot. Hold the slot first so
	// only the context is ready — with both ready, select would pick either.
	if !g.acquire(context.Background(), time.Second) {
		t.Fatal("could not hold the slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if g.acquire(ctx, time.Second) {
		t.Fatal("acquire succeeded with a cancelled context")
	}
	g.release()
	if !g.acquire(context.Background(), time.Second) {
		t.Fatal("slot was lost after the cancelled acquire")
	}
	g.release()
}
