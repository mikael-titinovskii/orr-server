package store

import (
	"database/sql"
	"fmt"
	"time"
)

// User is a person who signs in to the dashboard. A row may authenticate by a
// password (PasswordHash), by Dex/OIDC (ExternalID, the issuer's `sub`), or by
// either; Email is the identity every other table joins on, so the two doors
// reach the same account and the same claimed keys.
type User struct {
	Email        string
	Name         string
	Role         string
	PasswordHash string
	ExternalID   string
	CreatedAt    time.Time
	LastLoginAt  time.Time
}

// rowScanner is the Scan method both sql.Row and sql.Rows carry, so one helper
// reads a user from either.
type rowScanner interface {
	Scan(dest ...any) error
}

const userColumns = `email, name, role, password_hash, external_id, created_at, last_login_at`

func scanUser(row rowScanner) (User, error) {
	var (
		user      User
		hash      sql.NullString
		external  sql.NullString
		created   string
		lastLogin sql.NullString
	)
	if err := row.Scan(&user.Email, &user.Name, &user.Role, &hash, &external, &created, &lastLogin); err != nil {
		return User{}, err
	}
	if hash.Valid {
		user.PasswordHash = hash.String
	}
	if external.Valid {
		user.ExternalID = external.String
	}
	user.CreatedAt = decodeTime(created)
	if lastLogin.Valid {
		user.LastLoginAt = decodeTime(lastLogin.String)
	}
	return user, nil
}

// UpsertUser records a sign-in: the row is created on first sight and its name
// and last-login stamp are refreshed afterwards. It never touches the password
// hash or the OIDC subject, so re-signing in cannot silently unbind a credential.
func (s *Store) UpsertUser(email, name string, at time.Time) (User, error) {
	return s.upsertUser(email, name, "", at)
}

// UpsertExternalUser is UpsertUser for a Dex sign-in: the row is matched on its
// OIDC subject when it has one and created otherwise, and the subject is
// recorded so a later sign-in is stable even if the issuer's email changes.
func (s *Store) UpsertExternalUser(email, name, externalID string, at time.Time) (User, error) {
	return s.upsertUser(email, name, externalID, at)
}

func (s *Store) upsertUser(email, name, externalID string, at time.Time) (User, error) {
	if email == "" {
		return User{}, fmt.Errorf("user: email is empty")
	}
	if name == "" {
		name = email
	}
	_, err := s.db.Exec(
		`INSERT INTO users (email, name, role, external_id, created_at, last_login_at)
		 VALUES ($1, $2, 'member', NULLIF($3, ''), $4, $5)
		 ON CONFLICT(email) DO UPDATE SET
		     name = excluded.name,
		     last_login_at = excluded.last_login_at,
		     external_id = COALESCE(users.external_id, excluded.external_id)`,
		email, name, externalID, encodeTime(at), encodeTime(at),
	)
	if err != nil {
		return User{}, fmt.Errorf("write user: %w", err)
	}
	user, ok, err := s.User(email)
	if err != nil {
		return User{}, err
	}
	if !ok {
		return User{}, fmt.Errorf("user %s disappeared after write", email)
	}
	return user, nil
}

// User reads one account by email. The bool reports whether it exists.
func (s *Store) User(email string) (User, bool, error) {
	row := s.db.QueryRow(`SELECT `+userColumns+` FROM users WHERE email = $1`, email)
	user, err := scanUser(row)
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("read user: %w", err)
	}
	return user, true, nil
}

// UserByExternalID reads one account by its OIDC subject (Dex's `sub`). It is
// the first match a Dex callback tries, before falling back to email.
func (s *Store) UserByExternalID(externalID string) (User, bool, error) {
	if externalID == "" {
		return User{}, false, nil
	}
	row := s.db.QueryRow(`SELECT `+userColumns+` FROM users WHERE external_id = $1`, externalID)
	user, err := scanUser(row)
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("read user by external id: %w", err)
	}
	return user, true, nil
}

// Users lists every account, most recently signed in first.
func (s *Store) Users() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userColumns + ` FROM users ORDER BY last_login_at DESC, email`)
	if err != nil {
		return nil, fmt.Errorf("read users: %w", err)
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read users: %w", err)
	}
	return users, nil
}

// SetPassword writes a password hash onto an existing account. It refuses an
// unknown email so a typo cannot quietly create a passwordless-but-unusable row;
// the CLI adds the account first. Setting a hash on a Dex-created row is the
// supported way to give that person a password as well.
func (s *Store) SetPassword(email, hash string) (User, error) {
	if email == "" {
		return User{}, fmt.Errorf("user: email is empty")
	}
	if hash == "" {
		return User{}, fmt.Errorf("user: password hash is empty")
	}
	result, err := s.db.Exec(`UPDATE users SET password_hash = $1 WHERE email = $2`, hash, email)
	if err != nil {
		return User{}, fmt.Errorf("write password: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return User{}, fmt.Errorf("no account for %s", email)
	}
	user, ok, err := s.User(email)
	if err != nil {
		return User{}, err
	}
	if !ok {
		return User{}, fmt.Errorf("user %s disappeared after write", email)
	}
	return user, nil
}

// DeleteUser removes an account and every session it holds. Claimed keys and
// request history are left in place: they record what happened, and a fresh
// account with the same email can claim the keys again.
func (s *Store) DeleteUser(email string) error {
	if email == "" {
		return fmt.Errorf("user: email is empty")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sessions WHERE email = $1`, email); err != nil {
		return fmt.Errorf("delete user sessions: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE email = $1`, email); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}

// CreateSession stores a session by the hash of its token. The raw token never
// reaches the database, so a leaked dump cannot be replayed as a login.
func (s *Store) CreateSession(tokenHash, email string, created, expires time.Time) error {
	if tokenHash == "" || email == "" {
		return fmt.Errorf("session: token hash and email are required")
	}
	_, err := s.db.Exec(
		`INSERT INTO sessions (token_hash, email, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		tokenHash, email, encodeTime(created), encodeTime(expires),
	)
	if err != nil {
		return fmt.Errorf("write session: %w", err)
	}
	return nil
}

// SessionUser resolves a live, unexpired session to its account. The bool is
// false for an unknown token or one past its expiry, which the caller treats as
// "not signed in" rather than an error.
func (s *Store) SessionUser(tokenHash string, now time.Time) (User, bool, error) {
	if tokenHash == "" {
		return User{}, false, nil
	}
	row := s.db.QueryRow(
		`SELECT `+userColumns+` FROM users
		 WHERE email = (SELECT sessions.email FROM sessions
		                WHERE sessions.token_hash = $1 AND sessions.expires_at > $2)`,
		tokenHash, encodeTime(now),
	)
	user, err := scanUser(row)
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("read session: %w", err)
	}
	return user, true, nil
}

// DeleteSession revokes one session by the hash of its token.
func (s *Store) DeleteSession(tokenHash string) error {
	if tokenHash == "" {
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = $1`, tokenHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteExpiredSessions drops every session past its expiry. It runs at startup
// so a long-lived instance does not accumulate dead rows.
func (s *Store) DeleteExpiredSessions(now time.Time) error {
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= $1`, encodeTime(now)); err != nil {
		return fmt.Errorf("prune sessions: %w", err)
	}
	return nil
}
