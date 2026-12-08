-- +goose Up
-- Nothing derived from the raw key is stored: no prefix, no suffix, only the
-- salted hash in key_id. A short hash tag is shown in the UI instead.
ALTER TABLE keys DROP COLUMN prefix;
ALTER TABLE keys DROP COLUMN suffix;

-- +goose Down
ALTER TABLE keys ADD COLUMN prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE keys ADD COLUMN suffix TEXT NOT NULL DEFAULT '';
