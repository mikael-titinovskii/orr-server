package app

import (
	"context"
	"time"
)

// refreshGateWait bounds how long a refresh waits for the shared slot before it
// is refused. It is a var rather than a const so tests can shrink it.
var refreshGateWait = 2 * time.Second

// refreshGate is the instance-wide single slot the catalog refresh and the
// provider-order refresh share. It is a wait queue, not a hard limit: one
// upstream refresh runs at a time, and a caller that cannot take the slot within
// refreshGateWait is refused instead of piling up — so a burst of clicks or
// several tenants refreshing at once cannot fan out into a burst of OpenRouter
// requests.
type refreshGate struct {
	slot chan struct{}
}

func newRefreshGate() *refreshGate {
	g := &refreshGate{slot: make(chan struct{}, 1)}
	g.slot <- struct{}{}
	return g
}

// acquire takes the slot, waiting at most wait. It reports false when the slot
// was still busy at the deadline or ctx was cancelled, in which case the caller
// holds nothing and must not release.
func (g *refreshGate) acquire(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-g.slot:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// release returns the slot. It is only ever called after a successful acquire.
func (g *refreshGate) release() {
	g.slot <- struct{}{}
}
