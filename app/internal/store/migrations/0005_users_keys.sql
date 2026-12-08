-- +goose Up
-- Per-user, per-key tenancy. Users sign in (mocked for now) and own the API keys
-- captured from their proxied requests; each key keeps its own logs, spend,
-- pins and routing settings. v2 starts from a blank database, so there is no v1
-- single-user state to migrate.
CREATE TABLE users (
    email         TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL DEFAULT 'member',
    created_at    TEXT NOT NULL,
    last_login_at TEXT
);

CREATE TABLE keys (
    key_id        TEXT PRIMARY KEY,
    prefix        TEXT NOT NULL DEFAULT '',
    owner_email   TEXT NOT NULL DEFAULT '',
    label         TEXT NOT NULL DEFAULT '',
    first_seen    TEXT NOT NULL,
    last_seen     TEXT NOT NULL,
    request_count INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX keys_owner ON keys (owner_email);

-- The retained request log gains the key it arrived on.
ALTER TABLE request_records ADD COLUMN key_id TEXT NOT NULL DEFAULT 'local';
CREATE INDEX request_records_key ON request_records (key_id, at);

-- Daily spend and tokens per key.
CREATE TABLE key_daily (
    key_id TEXT NOT NULL,
    day    TEXT NOT NULL,
    cost   double precision NOT NULL DEFAULT 0,
    tokens INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (key_id, day)
);

-- Manual and automatic provider pins per key.
CREATE TABLE key_pins (
    key_id    TEXT NOT NULL,
    model     TEXT NOT NULL,
    provider  TEXT NOT NULL,
    pinned_at TEXT NOT NULL,
    manual    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (key_id, model)
);

-- Routing settings that used to be one global row.
CREATE TABLE key_settings (
    key_id            TEXT PRIMARY KEY,
    time_weight       double precision,
    degradation       INTEGER,
    prediction_tokens INTEGER
);

-- +goose Down
DROP TABLE key_settings;
DROP TABLE key_pins;
DROP TABLE key_daily;
DROP INDEX request_records_key;
ALTER TABLE request_records DROP COLUMN key_id;
DROP TABLE keys;
DROP TABLE users;
