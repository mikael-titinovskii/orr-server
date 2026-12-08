-- +goose Up
-- The display colour a person picks for a claimed key. Stored by palette name
-- ("blue", "amber", ...), not CSS: the dashboard maps it to a theme token, so
-- the database never carries presentation. Empty means no choice yet, and the
-- client shows the key's deterministic default colour.
ALTER TABLE keys ADD COLUMN color TEXT NOT NULL DEFAULT '';
