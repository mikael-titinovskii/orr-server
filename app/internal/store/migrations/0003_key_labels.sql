-- +goose Up
-- Display names an operator gives the API keys orr sees. A key is identified by
-- its own prefix, so the prefix is the primary key and the row is only ever a
-- label: nothing here changes which key authenticates a request.
CREATE TABLE key_labels (
    key  TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE key_labels;
