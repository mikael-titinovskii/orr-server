package store

import (
	"fmt"
	"time"
)

// GuardrailAllow is one operator allow window. An empty KeyID covers every key
// and an empty Fingerprint every infraction, so the scope narrows from the
// whole instance down to one infraction on one key.
type GuardrailAllow struct {
	KeyID       string
	Fingerprint string
	Until       time.Time
}

// LoadGuardrailAllows reads the windows still open at now. Rows that have
// already expired are removed first, so a restart cannot revive a gate that has
// closed — the table only ever comes back as windows that are still live.
func (s *Store) LoadGuardrailAllows(now time.Time) ([]GuardrailAllow, error) {
	if err := s.PruneGuardrailAllows(now); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT key_id, fingerprint, until FROM guardrail_allows ORDER BY until`)
	if err != nil {
		return nil, fmt.Errorf("read guardrail_allows: %w", err)
	}
	defer rows.Close()

	var allows []GuardrailAllow
	for rows.Next() {
		var allow GuardrailAllow
		if err := rows.Scan(&allow.KeyID, &allow.Fingerprint, &allow.Until); err != nil {
			return nil, fmt.Errorf("scan guardrail_allows: %w", err)
		}
		allows = append(allows, allow)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read guardrail_allows: %w", err)
	}
	return allows, nil
}

// SaveGuardrailAllow writes one window, replacing a row with the same scope so
// reopening always moves the expiry to the span the operator just asked for. It
// also drops rows that had already expired, which keeps the table bounded by
// the windows still in play instead of every scope ever opened.
func (s *Store) SaveGuardrailAllow(allow GuardrailAllow, now time.Time) error {
	if err := s.PruneGuardrailAllows(now); err != nil {
		return err
	}
	if _, err := s.db.Exec(
		`INSERT INTO guardrail_allows (key_id, fingerprint, until) VALUES ($1, $2, $3)
		 ON CONFLICT (key_id, fingerprint) DO UPDATE SET until = excluded.until`,
		allow.KeyID, allow.Fingerprint, allow.Until,
	); err != nil {
		return fmt.Errorf("write guardrail_allow: %w", err)
	}
	return nil
}

// DeleteGuardrailAllow removes one scope's window and reports whether a row was
// there to remove. The bool covers the case where the window was opened on
// another replica or before this process started: the memory list has nothing
// to close but the gate is still open until the row goes.
func (s *Store) DeleteGuardrailAllow(keyID, fingerprint string) (bool, error) {
	result, err := s.db.Exec(
		`DELETE FROM guardrail_allows WHERE key_id = $1 AND fingerprint = $2`, keyID, fingerprint)
	if err != nil {
		return false, fmt.Errorf("delete guardrail_allow: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete guardrail_allow: %w", err)
	}
	return removed > 0, nil
}

// PruneGuardrailAllows drops the windows that have expired by now.
func (s *Store) PruneGuardrailAllows(now time.Time) error {
	if _, err := s.db.Exec(`DELETE FROM guardrail_allows WHERE until <= $1`, now); err != nil {
		return fmt.Errorf("prune guardrail_allows: %w", err)
	}
	return nil
}
