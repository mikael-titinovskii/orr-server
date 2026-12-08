package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// orr keeps its routing state, its stats rings and its benchmark coordinators in
// process memory, and a scope's save rewrites that scope's rows from the
// snapshot this process holds. Two serving processes would overwrite each
// other's history, so exactly one serves at a time. They agree through a lease
// row in the shared database: the holder serves, the others stand by with a warm
// connection and take over within a poll when the holder stops renewing.
const (
	// leaseName is the leader_lease row that decides the single writer.
	leaseName = "orr"
	// leaseTTL outlives the last renewal by enough to ride out one slow database
	// round trip, and bounds how long a standby waits after a leader dies without
	// warning.
	leaseTTL = 15 * time.Second
	// leaseRenewInterval is the leader's renewal cadence, a third of the TTL.
	leaseRenewInterval = 5 * time.Second
	// leasePollInterval is how often a standby tries to take an expired lease.
	leasePollInterval = time.Second
	// handoverWait bounds how long a request waits for a lease handover instead
	// of failing: long enough to cover a rolling update, short enough that a
	// client is never left hanging on a permanent standby.
	handoverWait = 3 * time.Second
)

// heldByAnother is the standby's standing reason, logged once per episode.
const heldByAnother = "another process holds the lease"

// leaseStore is the part of *store.Store that leadership needs, so the campaign
// can be driven by a fake and the unit suite never opens a database.
type leaseStore interface {
	AcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error)
	RenewLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error)
	ReleaseLease(ctx context.Context, name, holder string) error
}

// leaderGate is what the request path and /ready read. A nil gate means nothing
// to wait for: the unit suite drives the proxy directly, and a single process
// would be the only writer anyway.
type leaderGate struct {
	leader atomic.Bool
	mu     sync.Mutex
	// wake is closed when the gate opens, so a request that arrives mid-handover
	// waits for the new leader rather than failing.
	wake chan struct{}
}

func (g *leaderGate) serving() bool {
	return g == nil || g.leader.Load()
}

// set flips the gate and wakes whoever is waiting for it.
func (g *leaderGate) set(leader bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	was := g.leader.Load()
	if leader == was {
		return
	}
	g.leader.Store(leader)
	if leader {
		if g.wake != nil {
			close(g.wake)
			g.wake = nil
		}
		return
	}
	g.wake = make(chan struct{})
}

// await waits up to d for the gate to open. A request that reaches a process
// standing by while the lease changes hands is answered by the new leader
// instead of failing, which keeps a rollout from producing errors.
func (g *leaderGate) await(ctx context.Context, d time.Duration) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	if g.leader.Load() {
		g.mu.Unlock()
		return true
	}
	if g.wake == nil {
		g.wake = make(chan struct{})
	}
	wake := g.wake
	g.mu.Unlock()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-wake:
		return g.serving()
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// campaign holds the lease for as long as ctx lives, calling promote once the
// lease is this process's and before it starts serving. promote reloads whatever
// the previous leader changed while this process stood by.
type campaign struct {
	store   leaseStore
	holder  string
	gate    *leaderGate
	promote func() error

	ttl   time.Duration
	renew time.Duration
	poll  time.Duration
}

func newCampaign(store leaseStore, holder string, gate *leaderGate, promote func() error) *campaign {
	return &campaign{
		store:   store,
		holder:  holder,
		gate:    gate,
		promote: promote,
		ttl:     leaseTTL,
		renew:   leaseRenewInterval,
		poll:    leasePollInterval,
	}
}

func (c *campaign) run(ctx context.Context) {
	held := false
	// reason is the last thing logged while standing by, so one attempt a second
	// does not flood the log with the same line.
	reason := ""
	defer func() {
		// Stop answering before the lease is handed over, so no request is served
		// by a process that is no longer the writer.
		c.gate.set(false)
		if held {
			c.release()
		}
	}()
	for ctx.Err() == nil {
		if !held {
			ok, err := c.store.AcquireLease(ctx, leaseName, c.holder, c.ttl)
			switch {
			case err != nil:
				if err.Error() != reason {
					reason = err.Error()
					log.Printf("leadership: %v", err)
				}
			case ok:
				if promoteErr := c.promote(); promoteErr != nil {
					reason = promoteErr.Error()
					log.Printf("leadership: reloading state: %v; standing by", promoteErr)
					c.release()
				} else {
					held = true
					reason = ""
					c.gate.set(true)
					log.Printf("leadership: holding the lease, serving")
					continue
				}
			case reason != heldByAnother:
				reason = heldByAnother
				log.Printf("leadership: %s; standing by", heldByAnother)
			}
			if !waitContext(ctx, c.poll) {
				return
			}
			continue
		}
		ok, err := c.store.RenewLease(ctx, leaseName, c.holder, c.ttl)
		if err == nil && ok {
			if !waitContext(ctx, c.renew) {
				return
			}
			continue
		}
		held = false
		c.gate.set(false)
		if err != nil {
			reason = err.Error()
			log.Printf("leadership: lost the lease: %v; standing by", err)
		} else {
			reason = heldByAnother
			log.Printf("leadership: %s; standing by", heldByAnother)
		}
		c.release()
	}
}

// release drops the lease so a standby takes over at once. The lease's context
// is gone by the time a graceful shutdown reaches here, so this uses its own.
func (c *campaign) release() {
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	if err := c.store.ReleaseLease(ctx, leaseName, c.holder); err != nil {
		log.Printf("leadership: %v", err)
	}
}

// releaseTimeout bounds the handover at shutdown; a lease that cannot be dropped
// in that time expires on its own.
const releaseTimeout = 5 * time.Second

// leaseHolder names this process in the lease: the pod name inside Kubernetes,
// the host name otherwise, plus a suffix so two processes on one machine cannot
// mistake each other's lease for their own.
func leaseHolder() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = "orr"
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return name
	}
	return name + "/" + hex.EncodeToString(suffix[:])
}

// waitContext sleeps for d and reports false when ctx is done first.
func waitContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// writeStandby answers a request that reached a process not holding the lease.
// Nothing is wrong with the request, so the reply asks the caller to come back
// once the Service has moved the endpoint.
func writeStandby(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusServiceUnavailable, "this orr process is standing by")
}

// promote reloads what the previous leader may have changed while this process
// stood by, so it serves the database's state rather than the snapshot it read
// at startup. Records come back from request_records, so the log, the spend
// windows and the dashboard continue across the handover.
func (p *proxy) promote() error {
	if err := p.scopes.load(p.cfg.db); err != nil {
		return fmt.Errorf("reload stats: %w", err)
	}
	p.loadClaimedKeys()
	p.loadGuardrailAllows()
	p.applyPersistedControls()
	return nil
}

// applyPersistedControls pushes the restored per-scope pins and controls into
// the routing state, which is per process. The persisted speed/price exponent
// governs the very first benchmark, so a value dialed in with the dashboard
// slider outlives the process.
func (p *proxy) applyPersistedControls() {
	for _, keyID := range p.scopes.ids() {
		scopeStats := p.scopes.get(keyID)
		pins := scopeStats.providerPinsSnapshot()
		p.routing.restoreScopeSettings(keyID, scopeStats.currentTimeWeight(), scopeStats.degradationValue(), pins)
		p.routing.restorePinsFor(keyID, pins)
	}
	p.routing.setTimeWeight(p.stats.currentTimeWeight())
	p.routing.setDegradation(p.stats.degradationEnabled())
}
