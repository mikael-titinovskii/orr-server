package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeLeases stands in for the leader_lease row, so the campaign's behaviour is
// tested without a database. The row semantics themselves are proved in Docker.
type fakeLeases struct {
	mu      sync.Mutex
	holder  string
	until   time.Time
	acquire int
	renew   int
	release int
	// acquireErr and renewErr inject the database's failures.
	acquireErr error
	renewErr   error
}

func (f *fakeLeases) AcquireLease(_ context.Context, _, holder string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquire++
	if f.acquireErr != nil {
		return false, f.acquireErr
	}
	if f.holder != "" && f.holder != holder && time.Now().Before(f.until) {
		return false, nil
	}
	f.holder = holder
	f.until = time.Now().Add(ttl)
	return true, nil
}

func (f *fakeLeases) RenewLease(_ context.Context, _, holder string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.renewErr != nil {
		return false, f.renewErr
	}
	f.renew++
	if f.holder != holder {
		return false, nil
	}
	f.until = time.Now().Add(ttl)
	return true, nil
}

func (f *fakeLeases) ReleaseLease(_ context.Context, _, holder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.release++
	if f.holder == holder {
		f.holder = ""
	}
	return nil
}

func (f *fakeLeases) currentHolder() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holder
}

// fastCampaign keeps the intervals short enough for a test to observe a full
// acquisition, renewal and handover without a multi-second wait.
func fastCampaign(store leaseStore, holder string, gate *leaderGate, promote func() error) *campaign {
	c := newCampaign(store, holder, gate, promote)
	c.ttl = 200 * time.Millisecond
	c.renew = 10 * time.Millisecond
	c.poll = 5 * time.Millisecond
	return c
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCampaignServesOnceItHoldsTheLease(t *testing.T) {
	leases := &fakeLeases{}
	gate := &leaderGate{}
	var promoted atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		fastCampaign(leases, "pod-a", gate, func() error {
			promoted.Add(1)
			return nil
		}).run(ctx)
	}()

	waitFor(t, "pod-a to serve", gate.serving)
	if got := promoted.Load(); got != 1 {
		t.Fatalf("promoted %d times, want 1", got)
	}
	waitFor(t, "a renewal", func() bool {
		leases.mu.Lock()
		defer leases.mu.Unlock()
		return leases.renew > 2
	})

	cancel()
	<-done
	if gate.serving() {
		t.Fatal("still serving after the campaign stopped")
	}
	if holder := leases.currentHolder(); holder != "" {
		t.Fatalf("lease still held by %q after shutdown", holder)
	}
	if leases.release == 0 {
		t.Fatal("shutdown did not release the lease")
	}
}

func TestOnlyOneCampaignServes(t *testing.T) {
	leases := &fakeLeases{}
	gates := []*leaderGate{{}, {}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	for i, gate := range gates {
		go func(i int, gate *leaderGate) {
			defer func() { done <- struct{}{} }()
			holder := "pod-a"
			if i == 1 {
				holder = "pod-b"
			}
			fastCampaign(leases, holder, gate, func() error { return nil }).run(ctx)
		}(i, gate)
	}

	waitFor(t, "a leader", func() bool {
		return gates[0].serving() || gates[1].serving()
	})
	time.Sleep(50 * time.Millisecond)
	if gates[0].serving() && gates[1].serving() {
		t.Fatal("both processes served at once")
	}

	cancel()
	for range gates {
		<-done
	}
}

func TestCampaignStandsDownWhenTheLeaseIsTaken(t *testing.T) {
	leases := &fakeLeases{}
	gate := &leaderGate{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fastCampaign(leases, "pod-a", gate, func() error { return nil }).run(ctx)
	}()

	waitFor(t, "pod-a to serve", gate.serving)
	leases.mu.Lock()
	leases.holder = "pod-b"
	leases.until = time.Now().Add(time.Minute)
	leases.mu.Unlock()

	waitFor(t, "pod-a to stand down", func() bool { return !gate.serving() })
	cancel()
	<-done
}

func TestCampaignStaysStandbyWhenPromotionFails(t *testing.T) {
	leases := &fakeLeases{}
	gate := &leaderGate{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fastCampaign(leases, "pod-a", gate, func() error {
			return errors.New("database is gone")
		}).run(ctx)
	}()

	waitFor(t, "the release after a failed promotion", func() bool {
		leases.mu.Lock()
		defer leases.mu.Unlock()
		return leases.release > 0
	})
	if gate.serving() {
		t.Fatal("served although the state could not be reloaded")
	}
	cancel()
	<-done
}

func TestCampaignKeepsTryingThroughDatabaseErrors(t *testing.T) {
	leases := &fakeLeases{acquireErr: errors.New("no route to host")}
	gate := &leaderGate{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fastCampaign(leases, "pod-a", gate, func() error { return nil }).run(ctx)
	}()

	waitFor(t, "a second attempt", func() bool {
		leases.mu.Lock()
		defer leases.mu.Unlock()
		return leases.acquire > 3
	})
	leases.mu.Lock()
	leases.acquireErr = nil
	leases.mu.Unlock()

	waitFor(t, "the retry to succeed", gate.serving)
	cancel()
	<-done
}
