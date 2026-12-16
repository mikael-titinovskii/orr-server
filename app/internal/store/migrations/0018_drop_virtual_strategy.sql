-- +goose Up
-- Virtual models are plain aliases controlled through the Routing page; a
-- strategy column from an earlier draft is no longer used.
ALTER TABLE key_virtual_models DROP COLUMN IF EXISTS strategy;

-- +goose Down
ALTER TABLE key_virtual_models ADD COLUMN IF NOT EXISTS strategy TEXT NOT NULL DEFAULT '';
