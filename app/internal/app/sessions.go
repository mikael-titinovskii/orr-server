package app

import (
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// sessionStore is where sign-in tokens live. Postgres backs it: the shared
// `sessions` table is what lets every orr instance resolve the same logins, so a
// deployment can run more than one replica, and a restart does not sign anyone
// out. Only the token's hash is kept, so the store cannot be replayed as a login.
type sessionStore interface {
	create(tokenHash, email string, created, expires time.Time) error
	user(tokenHash string, now time.Time) (store.User, bool, error)
	delete(tokenHash string) error
	prune(now time.Time) error
}

// sessionStore resolves the store the proxy uses. Sessions live in the open
// Postgres handle; without one (tests) there is no store.
func (p *proxy) sessionStore() sessionStore {
	if p.cfg.db != nil {
		return pgSessions{p.cfg.db}
	}
	return nil
}

// pgSessions keeps sessions in the Postgres `sessions` table.
type pgSessions struct{ db *store.Store }

func (p pgSessions) create(tokenHash, email string, created, expires time.Time) error {
	return p.db.CreateSession(tokenHash, email, created, expires)
}

func (p pgSessions) user(tokenHash string, now time.Time) (store.User, bool, error) {
	return p.db.SessionUser(tokenHash, now)
}

func (p pgSessions) delete(tokenHash string) error { return p.db.DeleteSession(tokenHash) }

func (p pgSessions) prune(now time.Time) error { return p.db.DeleteExpiredSessions(now) }
