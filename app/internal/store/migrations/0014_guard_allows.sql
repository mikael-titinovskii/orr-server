-- +goose Up
-- Operator allow windows, so a deploy or restart does not drop a gate someone
-- opened to unblock their work. The scope is the pair: an empty key_id covers
-- every key and an empty fingerprint every infraction on it, narrowing to one
-- infraction. Opening the same scope again replaces the row, matching the
-- in-memory rule. Expired rows are filtered out when the table is read, so a
-- restart can never revive a window that has already closed.
CREATE TABLE guardrail_allows (
	key_id      TEXT NOT NULL,
	fingerprint TEXT NOT NULL DEFAULT '',
	until       TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (key_id, fingerprint)
);
