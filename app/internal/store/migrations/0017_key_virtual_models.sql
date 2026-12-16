-- +goose Up
-- Per-key virtual models: client-facing aliases that resolve to a base model.
-- Ordered by position, like key_client_models and key_favorites, so the
-- dashboard renders them in the order they were created.
CREATE TABLE key_virtual_models (
    key_id   TEXT NOT NULL,
    model    TEXT NOT NULL,
    base     TEXT NOT NULL,
    position INTEGER NOT NULL,
    PRIMARY KEY (key_id, model)
);

-- +goose Down
DROP TABLE key_virtual_models;
