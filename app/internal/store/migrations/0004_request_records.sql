-- +goose Up
-- The retained request log: the tail of the records orr has served, kept so a
-- restart brings back the dashboard's log, its measured metrics, and its spend
-- windows rather than only the daily totals. One row per request, written in
-- order, so the row id is the chronological order the log is read back in.
CREATE TABLE request_records (
    id                 BIGSERIAL PRIMARY KEY,
    at                 TEXT NOT NULL,
    method             TEXT NOT NULL,
    path               TEXT NOT NULL,
    model              TEXT NOT NULL,
    provider           TEXT NOT NULL,
    status             INTEGER NOT NULL,
    duration_us        BIGINT NOT NULL,
    ttft_us            BIGINT NOT NULL,
    prompt_tokens      INTEGER NOT NULL,
    completion_tokens  INTEGER NOT NULL,
    reasoning_tokens   INTEGER NOT NULL,
    reasoning_effort   TEXT NOT NULL,
    cached_tokens      INTEGER NOT NULL,
    cache_write_tokens INTEGER NOT NULL,
    cost               double precision NOT NULL,
    err                INTEGER NOT NULL,
    tool_calls         INTEGER NOT NULL,
    benchmark          INTEGER NOT NULL,
    blocked            INTEGER NOT NULL,
    blocked_reason     TEXT NOT NULL,
    loop               INTEGER NOT NULL,
    loop_aborted       INTEGER NOT NULL,
    loop_recovered     INTEGER NOT NULL,
    loop_period        INTEGER NOT NULL,
    loop_repeat        INTEGER NOT NULL,
    guard_phase        TEXT NOT NULL,
    guard_rail         TEXT NOT NULL,
    guard_blocked      INTEGER NOT NULL,
    guard_observed     INTEGER NOT NULL,
    guard_unavailable  INTEGER NOT NULL,
    guard_skipped      INTEGER NOT NULL,
    guard_model_us     BIGINT NOT NULL,
    guard_non_model_us BIGINT NOT NULL
);

-- +goose Down
DROP TABLE request_records;
