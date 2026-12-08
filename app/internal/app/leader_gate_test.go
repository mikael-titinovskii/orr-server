package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadyFollowsTheLease(t *testing.T) {
	p, err := newProxy(testConfig("https://upstream.test/api/v1"))
	if err != nil {
		t.Fatal(err)
	}
	gate := &leaderGate{}
	p.leadership = gate

	ready := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
		return rec
	}
	if got := ready().Code; got != http.StatusServiceUnavailable {
		t.Fatalf("/ready on a standby = %d, want 503", got)
	}
	gate.set(true)
	if got := ready().Code; got != http.StatusOK {
		t.Fatalf("/ready on the leader = %d, want 200", got)
	}

	// Liveness must not follow the lease: a standby is alive and must not be
	// restarted for standing by.
	gate.set(false)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/health on a standby = %d, want 200", rec.Code)
	}
}

func TestStandbyRefusesProxyRequests(t *testing.T) {
	p, err := newProxy(testConfig("https://upstream.test/api/v1"))
	if err != nil {
		t.Fatal(err)
	}
	p.leadership = &leaderGate{}

	// The context is already done, so the handover wait gives up at once
	// instead of holding the test for its full budget.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil).WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("standby /v1 = %d, want 503", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got == "" {
		t.Fatal("standby reply carries no Retry-After")
	}
}

func TestGateWaitsForTheHandover(t *testing.T) {
	gate := &leaderGate{}
	go func() {
		time.Sleep(10 * time.Millisecond)
		gate.set(true)
	}()
	if !gate.await(context.Background(), time.Second) {
		t.Fatal("the wait did not see the promotion")
	}
}

func TestGateGivesUpOnAPermanentStandby(t *testing.T) {
	gate := &leaderGate{}
	if gate.await(context.Background(), 20*time.Millisecond) {
		t.Fatal("the wait succeeded although the lease was never taken")
	}
}
