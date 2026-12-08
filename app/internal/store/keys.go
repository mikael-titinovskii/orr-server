package store

import (
	"fmt"
	"time"
)

// ClaimedKey is an API key bound to the user who claimed it in Settings. A key
// never enters the table from traffic: the proxy refuses an unclaimed key and
// writes nothing, so every row has an owner.
type ClaimedKey struct {
	KeyID        string
	OwnerEmail   string
	Label        string
	Color        string
	FirstSeen    time.Time
	LastSeen     time.Time
	RequestCount int64
}

// KeysFor lists the keys a user owns, most recently seen first.
func (s *Store) KeysFor(email string) ([]ClaimedKey, error) {
	return s.queryKeys(`WHERE owner_email = $1 ORDER BY last_seen DESC, key_id`, email)
}

// Key reads one claimed key. The bool reports whether it exists.
func (s *Store) Key(keyID string) (ClaimedKey, bool, error) {
	keys, err := s.queryKeys(`WHERE key_id = $1`, keyID)
	if err != nil || len(keys) == 0 {
		return ClaimedKey{}, false, err
	}
	return keys[0], true, nil
}

// ClaimKey binds an unowned key to a user. A key that already exists and is
// owned is refused — claiming is a one-time act, not a rename — and a key never
// seen before is registered with the claim. The caller reduces the full key to
// its prefix; the raw secret is never stored.
func (s *Store) ClaimKey(keyID, email, label string, at time.Time) error {
	if keyID == "" || email == "" {
		return fmt.Errorf("claim key: key and user are required")
	}
	result, err := s.db.Exec(
		`INSERT INTO keys (key_id, owner_email, label, first_seen, last_seen, request_count)
		 VALUES ($1, $2, $3, $4, $5, 0)
		 ON CONFLICT(key_id) DO UPDATE SET
		     owner_email = excluded.owner_email,
		     label = CASE WHEN excluded.label = '' THEN keys.label ELSE excluded.label END
		 WHERE keys.owner_email = ''`,
		keyID, email, label, encodeTime(at), encodeTime(at),
	)
	if err != nil {
		return fmt.Errorf("claim key: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("claim key: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("claim key: %s is already claimed", keyID)
	}
	return nil
}

// RenameKey changes the label and colour of a key the user already owns. An
// empty colour keeps the stored one, so a rename cannot silently drop it.
func (s *Store) RenameKey(keyID, email, label, color string) error {
	if keyID == "" || email == "" {
		return fmt.Errorf("rename key: key and user are required")
	}
	result, err := s.db.Exec(
		`UPDATE keys SET label = $1, color = CASE WHEN $2 = '' THEN color ELSE $2 END
		 WHERE key_id = $3 AND owner_email = $4`,
		label, color, keyID, email,
	)
	if err != nil {
		return fmt.Errorf("rename key: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("rename key: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("rename key: %s is not yours", keyID)
	}
	return nil
}

// DeleteKey removes a key the user owns, releasing it from the allow-set. Its
// historical request records stay — only the claim and its label go.
func (s *Store) DeleteKey(keyID, email string) error {
	if keyID == "" || email == "" {
		return fmt.Errorf("revoke key: key and user are required")
	}
	result, err := s.db.Exec(`DELETE FROM keys WHERE key_id = $1 AND owner_email = $2`, keyID, email)
	if err != nil {
		return fmt.Errorf("revoke key: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke key: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("revoke key: %s is not yours", keyID)
	}
	return nil
}

// ClaimedKeys lists the key ids that have an owner, for the proxy's in-memory
// allow-set. It is read once at startup and updated on each claim.
func (s *Store) ClaimedKeys() ([]string, error) {
	rows, err := s.db.Query(`SELECT key_id FROM keys WHERE owner_email <> ''`)
	if err != nil {
		return nil, fmt.Errorf("read claimed keys: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan claimed key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read claimed keys: %w", err)
	}
	return keys, nil
}

func (s *Store) queryKeys(where string, args ...any) ([]ClaimedKey, error) {
	rows, err := s.db.Query(
		`SELECT key_id, owner_email, label, color, first_seen, last_seen, request_count FROM keys `+where,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("read keys: %w", err)
	}
	defer rows.Close()
	var keys []ClaimedKey
	for rows.Next() {
		var (
			key                 ClaimedKey
			firstSeen, lastSeen string
		)
		if err := rows.Scan(&key.KeyID, &key.OwnerEmail, &key.Label, &key.Color, &firstSeen, &lastSeen, &key.RequestCount); err != nil {
			return nil, fmt.Errorf("scan key: %w", err)
		}
		key.FirstSeen = decodeTime(firstSeen)
		key.LastSeen = decodeTime(lastSeen)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read keys: %w", err)
	}
	return keys, nil
}
