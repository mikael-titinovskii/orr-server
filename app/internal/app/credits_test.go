package app

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

func TestFetchCreditInfoReadsKeyLimit(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "upstream.test" || request.URL.Path != "/api/v1/key" {
			t.Fatalf("polled %s, want https://upstream.test/api/v1/key", request.URL)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Fatalf("authorization = %q", got)
		}
		body := `{"data":{"usage_monthly":12.5,"limit":75,"limit_reset":"monthly"}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	stats := newStats()
	fetchCreditInfo(context.Background(), client, "https://upstream.test/api/v1", "test-key", stats)
	snap := stats.snapshot()
	if snap.Budget != 75 || snap.BudgetReset != "monthly" {
		t.Fatalf("budget = %v / %q", snap.Budget, snap.BudgetReset)
	}
	if snap.CreditSpend != 12.5 {
		t.Fatalf("credit spend = %v, want 12.5", snap.CreditSpend)
	}
	if stats.creditMonth != time.Now().Local().Format("2006-01") {
		t.Fatalf("credit month = %q, want current month", stats.creditMonth)
	}
}

func TestPollKeyCreditsRefreshesTheKeysOwnScope(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		if got := request.Header.Get("Authorization"); got != "Bearer tenant-key" {
			t.Fatalf("authorization = %q, want the tenant key", got)
		}
		body := `{"data":{"usage_monthly":14.97,"limit":1000,"limit_reset":"monthly"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	p := &proxy{
		cfg:          config{Upstream: "https://upstream.test/api/v1", db: &store.Store{}},
		client:       client,
		stats:        newStats(),
		claimed:      map[string]bool{"tenant": true},
		creditPolled: make(map[string]time.Time),
		now:          func() time.Time { return now },
	}
	p.scopes = newStatsSet(p.stats)

	p.pollKeyCredits("tenant-key", "tenant")
	deadline := time.Now().Add(time.Second)
	for p.keyStats("tenant").snapshot().Budget != 1000 {
		if time.Now().After(deadline) {
			t.Fatal("the key's scope never received its limit")
		}
		time.Sleep(time.Millisecond)
	}
	snap := p.keyStats("tenant").snapshot()
	if snap.CreditSpend != 14.97 || snap.CreditMonth != "2026-12" {
		t.Fatalf("credit = %v / %q, want 14.97 for 2026-12", snap.CreditSpend, snap.CreditMonth)
	}
	if shared := p.stats.snapshot(); shared.Budget != 0 || shared.CreditSpend != 0 {
		t.Fatalf("the instance scope was written: %v / %v", shared.Budget, shared.CreditSpend)
	}
	if got := (&managementAPI{p: p}).expensesPayload("tenant"); got.Budget != 1000 {
		t.Fatalf("expenses budget = %v, want the polled 1000", got.Budget)
	}

	// The second call lands inside the throttle, so it must not poll again.
	p.pollKeyCredits("tenant-key", "tenant")
	time.Sleep(20 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("polled %d times inside one interval, want 1", n)
	}
}

func TestPollCreditsSkipsEmptyKey(t *testing.T) {
	called := false
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	pollCredits(context.Background(), client, "https://upstream.test/api/v1", " ", newStats(), nil)
	if called {
		t.Fatal("transport called without an API key")
	}
}

func TestPollCreditsWaitsForTheLease(t *testing.T) {
	previous := creditPollInterval
	creditPollInterval = time.Millisecond
	defer func() { creditPollInterval = previous }()

	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	gate := &leaderGate{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		pollCredits(ctx, client, "https://upstream.test/api/v1", "key", newStats(), gate)
	}()

	time.Sleep(20 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("a standby polled credits %d times", n)
	}
	gate.set(true)
	deadline := time.Now().Add(time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("the leader never polled credits")
	}
	cancel()
	<-done
}
