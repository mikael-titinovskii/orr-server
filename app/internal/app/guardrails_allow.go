package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// An allow window, opened from the dashboard's Guardrails page, lets a request a
// rail would refuse through until it expires. The live window lives in the
// proxy's memory, written through to `guardrail_allows` (migration 0014) and
// reloaded at startup, so a deploy no longer drops a gate someone opened to
// unblock their work. Expired rows are filtered and removed when the table is
// read, so a restart cannot revive a window that has already closed; a request
// never consults the database, it only reads the in-memory list.
//
// It waives verdicts, not failures. A check that cannot run is still a 503 in
// block mode: "let this flagged text through" is a different decision from
// "run without a guardrail".
//
// A window is scoped to a single key, or to a single infraction on a key. That
// is what lets one false positive be allowed without opening the gate for
// everybody.
const (
	guardrailAllowDefault = 5 * time.Minute
	guardrailAllowMin     = time.Minute
	guardrailAllowMax     = time.Hour
	// guardrailInfractionAllow is how long allowing one infraction lasts: long
	// enough for a client to retry the request it lost, short enough that a
	// one-off false positive does not stay open.
	guardrailInfractionAllow = 10 * time.Minute
)

// guardrailAllow is one live window. An empty KeyID covers every key and an
// empty Fingerprint covers every infraction, so the scopes narrow from
// everything down to one infraction.
type guardrailAllow struct {
	Until       time.Time `json:"until"`
	KeyID       string    `json:"key,omitempty"`
	Fingerprint string    `json:"id,omitempty"`
}

// parseGuardrailAllowDuration reads the window a caller asked for. An empty
// value is the default, so an empty allow body means five minutes.
func parseGuardrailAllowDuration(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return guardrailAllowDefault, nil
	}
	span, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse duration: %v", err)
	}
	if span < guardrailAllowMin || span > guardrailAllowMax {
		return 0, fmt.Errorf("duration must be between %s and %s", shortDuration(guardrailAllowMin), shortDuration(guardrailAllowMax))
	}
	return span, nil
}

// allowGuardrails opens the global window and returns its end. A second call
// replaces it rather than extending it, so the expiry is always something an
// operator asked for.
func (p *proxy) allowGuardrails(span time.Duration) time.Time {
	return p.allowGuardrailsScope(span, "", "")
}

// allowGuardrailsScope opens a window scoped to a key and, optionally, one
// infraction. Both empty is the global window; a key alone waives every verdict
// on that key for the span, and a fingerprint narrows it to one infraction. A
// second call with the same scope replaces the window rather than extending it.
func (p *proxy) allowGuardrailsScope(span time.Duration, keyID, fingerprint string) time.Time {
	until := p.guardrailNow().Add(span)
	p.guardrailAllowMu.Lock()
	kept := p.guardrailAllows[:0]
	for _, allow := range p.guardrailAllows {
		if allow.KeyID == keyID && allow.Fingerprint == fingerprint {
			continue
		}
		kept = append(kept, allow)
	}
	kept = append(kept, guardrailAllow{Until: until, KeyID: keyID, Fingerprint: fingerprint})
	p.guardrailAllows = kept
	p.guardrailAllowMu.Unlock()
	// The window is live whether or not the row lands: a failed write costs the
	// durability across a restart, not the escape hatch someone needs right now,
	// so it is logged rather than turned into an error the caller would have to
	// retry on top of an already-open window.
	if p.cfg.db != nil {
		if err := p.cfg.db.SaveGuardrailAllow(store.GuardrailAllow{
			KeyID:       keyID,
			Fingerprint: fingerprint,
			Until:       until,
		}, p.guardrailNow()); err != nil {
			log.Printf("guardrails: persist allow window: %v", err)
		}
	}
	return until
}

// loadGuardrailAllows restores the windows still open from the database at
// startup. Expired rows never reach memory, so a restart cannot re-open a gate
// that has already closed; a window opened before the restart keeps the
// remainder of its span.
func (p *proxy) loadGuardrailAllows() {
	if p.cfg.db == nil {
		return
	}
	saved, err := p.cfg.db.LoadGuardrailAllows(p.guardrailNow())
	if err != nil {
		log.Printf("guardrails: load allow windows: %v", err)
		return
	}
	allows := make([]guardrailAllow, 0, len(saved))
	for _, allow := range saved {
		allows = append(allows, guardrailAllow{
			Until:       allow.Until,
			KeyID:       allow.KeyID,
			Fingerprint: allow.Fingerprint,
		})
	}
	p.guardrailAllowMu.Lock()
	p.guardrailAllows = allows
	p.guardrailAllowMu.Unlock()
}

// guardrailsAllowedFor reports whether a window covers this key and infraction.
// An empty key or fingerprint is a request for the coarse answer that only a
// window open over every key or every infraction can satisfy — so a key-scoped
// window never waives a request whose key is unknown.
func (p *proxy) guardrailsAllowedFor(keyID, fingerprint string) bool {
	p.guardrailAllowMu.Lock()
	defer p.guardrailAllowMu.Unlock()
	now := p.guardrailNow()
	for _, allow := range p.guardrailAllows {
		if !now.Before(allow.Until) {
			continue
		}
		if allow.KeyID != "" && allow.KeyID != keyID {
			continue
		}
		if allow.Fingerprint != "" && allow.Fingerprint != fingerprint {
			continue
		}
		return true
	}
	return false
}

// guardrailsAllows lists the live windows for the dashboard, dropping the
// expired ones as it goes so the list never shows a window that has ended.
func (p *proxy) guardrailsAllows() []guardrailAllow {
	p.guardrailAllowMu.Lock()
	defer p.guardrailAllowMu.Unlock()
	now := p.guardrailNow()
	live := make([]guardrailAllow, 0, len(p.guardrailAllows))
	kept := p.guardrailAllows[:0]
	for _, allow := range p.guardrailAllows {
		if !now.Before(allow.Until) {
			continue
		}
		kept = append(kept, allow)
		live = append(live, allow)
	}
	p.guardrailAllows = kept
	return live
}

// revokeGuardrailAllow closes the window with the given scope and reports
// whether one was open. Empty both is the global window. The row is removed
// even when this process has no memory of the window — it was opened on another
// replica or before a restart — so the gate does not stay open until it
// expires.
func (p *proxy) revokeGuardrailAllow(keyID, fingerprint string) bool {
	p.guardrailAllowMu.Lock()
	kept := p.guardrailAllows[:0]
	closed := false
	for _, allow := range p.guardrailAllows {
		if allow.KeyID == keyID && allow.Fingerprint == fingerprint {
			closed = true
			continue
		}
		kept = append(kept, allow)
	}
	p.guardrailAllows = kept
	p.guardrailAllowMu.Unlock()
	if p.cfg.db != nil {
		removed, err := p.cfg.db.DeleteGuardrailAllow(keyID, fingerprint)
		if err != nil {
			log.Printf("guardrails: delete allow window: %v", err)
		} else {
			closed = closed || removed
		}
	}
	return closed
}

// guardrailNow reads the proxy's clock, tolerating the zero value a unit test
// builds when it only needs a check path.
func (p *proxy) guardrailNow() time.Time {
	if p.now == nil {
		return time.Now()
	}
	return p.now()
}

// guardrailsEnforce reports whether a blocked verdict should refuse the
// request. It folds the configured action and the windows that cover this key
// and infraction together so every surface — input, tool result, and output —
// answers the same way.
func (p *proxy) guardrailsEnforce(action, keyID, fingerprint string) bool {
	return action == guardrailsActionBlock && !p.guardrailsAllowedFor(keyID, fingerprint)
}

// guardrailFingerprint identifies one infraction: the surface it fired on, the
// rail, and the text the rail judged. Two identical blocks share it, which is
// what lets the retry of the same request be allowed individually while a
// different prompt — or a different rail — stays blocked. It is a hash, never
// the text.
func guardrailFingerprint(phase, rail, text string) string {
	sum := sha256.Sum256([]byte(phase + "\x00" + rail + "\x00" + text))
	return hex.EncodeToString(sum[:])[:16]
}
