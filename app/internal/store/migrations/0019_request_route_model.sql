-- +goose Up
-- RouteModel records the real model a virtual alias was sent to, so a log row
-- still names the base model after the alias is edited or repointed.
ALTER TABLE request_records ADD COLUMN route_model TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE request_records DROP COLUMN route_model;
