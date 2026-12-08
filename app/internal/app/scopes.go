package app

import (
	"log"
	"sort"
	"sync"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// statsSet owns one stats instance per API key. Everything a key has served and
// everything it pins or configures lives in its own scope, so two keys never
// read or change each other's counters. The default scope (keyID "") is the
// instance's own key.
type statsSet struct {
	mu     sync.Mutex
	scopes map[string]*stats
	now    func() time.Time
}

func newStatsSet(defaultStats *stats) *statsSet {
	set := &statsSet{scopes: make(map[string]*stats), now: time.Now}
	set.add(defaultStats)
	return set
}

func (s *statsSet) add(st *stats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.now = s.now
	s.scopes[st.keyID] = st
}

// lookup returns the key's scope without creating one. A key the set does not
// hold has no scope to answer for, so callers that must not silently add a
// tenant read this instead of get.
func (s *statsSet) lookup(keyID string) (*stats, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.scopes[keyID]
	return st, ok
}

// createLocked installs a fresh scope for keyID with the set's clock. The caller
// holds s.mu.
func (s *statsSet) createLocked(keyID string) *stats {
	st := newStats()
	st.keyID = keyID
	st.now = s.now
	s.scopes[keyID] = st
	return st
}

// get returns the key's scope, creating it on first use. Only claimed keys reach
// here: an unclaimed key is refused before its stats are touched, so the map is
// bounded by the number of keys people have claimed.
func (s *statsSet) get(keyID string) *stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.scopes[keyID]; ok {
		return st
	}
	return s.createLocked(keyID)
}

// ids lists the scopes in a stable order.
func (s *statsSet) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.scopes))
	for id := range s.scopes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *statsSet) setClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
	for _, st := range s.scopes {
		st.now = now
	}
}

// load restores every scope the database remembers, creating one per key. It is
// the only place a persisted scope is born; the request path's get only ever
// finds the scopes this restored.
func (s *statsSet) load(db *store.Store) error {
	ids, err := db.ScopeKeys()
	if err != nil {
		return err
	}
	for _, id := range ids {
		s.mu.Lock()
		st, ok := s.scopes[id]
		if !ok {
			st = s.createLocked(id)
		}
		s.mu.Unlock()
		if err := st.load(db); err != nil {
			return err
		}
	}
	return nil
}

// saveConcurrency bounds how many scopes persist at once. The store pool is 10
// connections; 8 keeps one save from starving the dashboard reads that share it.
const saveConcurrency = 8

// save writes every scope, a bounded number at a time so the pool is used
// rather than a sequential loop that leaves nine connections idle. A failure is
// reported but does not stop the other scopes from being written: one bad row
// must not lose every key's history.
func (s *statsSet) save(db *store.Store) error {
	ids := s.ids()
	if len(ids) == 0 {
		return nil
	}
	sem := make(chan struct{}, saveConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for _, id := range ids {
		st, ok := s.lookup(id)
		if !ok {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(st *stats) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := st.save(db); err != nil {
				log.Printf("save stats for key scope %q: %v", st.keyID, err)
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(st)
	}
	wg.Wait()
	return firstErr
}

// telemetry sums each scope's retained request count and spend without copying
// any ring, for the keys list which reports only those two figures.
func (s *statsSet) telemetry() (map[string]uint64, map[string]float64) {
	counts := make(map[string]uint64)
	spends := make(map[string]float64)
	for _, id := range s.ids() {
		if id == "" {
			continue
		}
		st, ok := s.lookup(id)
		if !ok {
			continue
		}
		count, spend := st.telemetry()
		counts[id] = count
		spends[id] = spend
	}
	return counts, spends
}

// guardrailRecords merges every scope's guardrail verdicts without copying any
// scope's whole log: the verdict log reads only these rows.
func (s *statsSet) guardrailRecords() []requestRecord {
	var out []requestRecord
	for _, id := range s.ids() {
		if st, ok := s.lookup(id); ok {
			out = append(out, st.guardrailRecords()...)
		}
	}
	return out
}

// measurementSnapshot merges every scope's measurement records for one model, so
// a provider test or client traffic one key generated is visible to all. The log,
// spend, counters and observed index are deliberately not merged — those stay per
// key — so this answers only "what has this instance measured", which is what the
// dashboard's mTp/mLAT/mApi/mTool columns show.
func (s *statsSet) measurementSnapshot(model string) statsSnapshot {
	merged := statsSnapshot{MetricsRecords: []requestRecord{}, WindowRecords: []requestRecord{}}
	for _, id := range s.ids() {
		st, ok := s.lookup(id)
		if !ok {
			continue
		}
		metrics, window := st.measurementRecords(model)
		merged.MetricsRecords = append(merged.MetricsRecords, metrics...)
		merged.WindowRecords = append(merged.WindowRecords, window...)
	}
	return merged
}
