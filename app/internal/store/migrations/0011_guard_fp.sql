-- +goose Up
-- The infraction fingerprint: a short hash of the surface, the rail, and the
-- text the rail judged. Keeping it on the retained record means a restored
-- verdict still names its infraction and the Guardrails page can still offer
-- "Allow this one" after a restart. It is a hash, never the judged text, which
-- stays out of the database.
ALTER TABLE request_records ADD COLUMN guard_fp TEXT NOT NULL DEFAULT '';
