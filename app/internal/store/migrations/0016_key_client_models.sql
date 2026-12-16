-- +goose Up
-- Per-key client shortlist. When a key's list is non-empty, orr filters the
-- upstream GET /v1/models answer to these models; an empty list keeps the
-- passthrough. Ordered by position, like key_favorites, so the dashboard
-- renders the list in the order it was built.
CREATE TABLE key_client_models (
    key_id   TEXT NOT NULL,
    model    TEXT NOT NULL,
    position INTEGER NOT NULL,
    PRIMARY KEY (key_id, model)
);

-- +goose Down
DROP TABLE key_client_models;
