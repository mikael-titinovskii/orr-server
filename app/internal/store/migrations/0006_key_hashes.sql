-- +goose Up
-- The per-install salt that turns an API key into a stable id. The raw key is
-- never stored: key_id = hex(sha256(instance_salt || token)), and only a short
-- non-secret prefix/suffix is kept so a person can tell two keys apart.
CREATE TABLE instance (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    salt TEXT NOT NULL
);

ALTER TABLE keys ADD COLUMN suffix TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE keys DROP COLUMN suffix;
DROP TABLE instance;
