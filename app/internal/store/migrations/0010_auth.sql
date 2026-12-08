-- +goose Up
-- Password and Dex logins. users gains a password hash (password mode) and the
-- OIDC subject the person was first seen as (Dex mode); a row may carry either,
-- both, or neither, and whichever door is open matches on email regardless. A
-- session is an opaque token the browser holds; only its hash is stored, so a
-- database read cannot be replayed as a login.
ALTER TABLE users ADD COLUMN password_hash TEXT;
ALTER TABLE users ADD COLUMN external_id TEXT;
-- external_id is the Dex `sub`: unique when set, and unset for password-only
-- users (the partial index keeps NULLs out of the uniqueness check).
CREATE UNIQUE INDEX users_external_id ON users (external_id) WHERE external_id IS NOT NULL;

CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    email      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

CREATE INDEX sessions_email ON sessions (email);
CREATE INDEX sessions_expires ON sessions (expires_at);

-- +goose Down
DROP INDEX sessions_expires;
DROP INDEX sessions_email;
DROP TABLE sessions;
DROP INDEX users_external_id;
ALTER TABLE users DROP COLUMN external_id;
ALTER TABLE users DROP COLUMN password_hash;
