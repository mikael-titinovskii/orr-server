-- +goose Up
-- Starred models, per key: the Routing page's favorites row. A separate table
-- rather than a column on key_settings, because the list is ordered and grows
-- one row per star. `position` is the order the models were starred in, so the
-- row renders the way the user built it and an unstar/re-star moves a model to
-- the end.
CREATE TABLE key_favorites (
    key_id   TEXT NOT NULL,
    model    TEXT NOT NULL,
    position INTEGER NOT NULL,
    PRIMARY KEY (key_id, model)
);

-- +goose Down
DROP TABLE key_favorites;
