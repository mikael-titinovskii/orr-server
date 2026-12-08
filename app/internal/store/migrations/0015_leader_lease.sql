-- +goose Up
-- A single-writer lease, so several orr processes can share one database while
-- only one of them serves. The leader renews the row every few seconds; a row
-- whose holder stopped renewing is expired and may be taken over. A row rather
-- than a PostgreSQL advisory lock, because an advisory lock held by a client
-- that was killed without closing its socket lingers until the server notices,
-- while a lease lapses on its own.
CREATE TABLE leader_lease (
	name       TEXT PRIMARY KEY,
	holder     TEXT NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL
);
