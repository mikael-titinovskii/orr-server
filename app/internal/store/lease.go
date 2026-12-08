package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AcquireLease takes the named single-writer lease for holder, or reports false
// while another holder keeps it. An expired lease is always available, so a
// holder that was killed cannot keep the next process waiting for longer than
// ttl. Re-acquiring a lease this holder already owns succeeds.
func (s *Store) AcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error) {
	var got string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO leader_lease (name, holder, expires_at)
VALUES ($1, $2, now() + make_interval(secs => $3))
ON CONFLICT (name) DO UPDATE
SET holder = EXCLUDED.holder, expires_at = EXCLUDED.expires_at
WHERE leader_lease.holder = EXCLUDED.holder OR leader_lease.expires_at < now()
RETURNING holder`, name, holder, ttl.Seconds()).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("acquire lease %q: %w", name, err)
	}
	return true, nil
}

// RenewLease extends holder's lease and reports false once another process has
// taken it over, which is how a leader learns it is no longer the only writer.
func (s *Store) RenewLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
UPDATE leader_lease
SET expires_at = now() + make_interval(secs => $3)
WHERE name = $1 AND holder = $2`, name, holder, ttl.Seconds())
	if err != nil {
		return false, fmt.Errorf("renew lease %q: %w", name, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("renew lease %q: %w", name, err)
	}
	return rows == 1, nil
}

// ReleaseLease drops holder's lease so a standby takes over at once instead of
// waiting for it to expire. A lease another holder already took is left alone.
func (s *Store) ReleaseLease(ctx context.Context, name, holder string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM leader_lease WHERE name = $1 AND holder = $2`, name, holder); err != nil {
		return fmt.Errorf("release lease %q: %w", name, err)
	}
	return nil
}
