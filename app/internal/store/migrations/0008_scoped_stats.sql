-- +goose Up
-- Every aggregate and every routing setting becomes per key. The default scope
-- is '' — the instance's own configured key and the terminal dashboard — and a
-- captured user key is scoped by its salted hash.
--
-- key_daily and key_pins were created with 0005 but never written; the settings
-- table needs the scalar columns the old single `state` row held, and the
-- benchmark tables need the scope too, so the aggregate state that used to be
-- one row per install is now one row per key.

ALTER TABLE key_settings ADD COLUMN request_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE key_settings ADD COLUMN session_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE key_settings ADD COLUMN credit_spend double precision NOT NULL DEFAULT 0;
ALTER TABLE key_settings ADD COLUMN credit_month TEXT NOT NULL DEFAULT '';
ALTER TABLE key_settings ADD COLUMN budget double precision NOT NULL DEFAULT 0;
ALTER TABLE key_settings ADD COLUMN budget_reset TEXT NOT NULL DEFAULT '';

-- Move the single install-wide row into the default scope.
INSERT INTO key_settings
    (key_id, time_weight, degradation, prediction_tokens, request_count,
     credit_spend, credit_month, budget, budget_reset)
SELECT '', time_weight, degradation, prediction_tokens, request_count,
       credit_spend, credit_month, budget, budget_reset
FROM state WHERE id = 1
ON CONFLICT (key_id) DO NOTHING;

INSERT INTO key_daily (key_id, day, cost, tokens)
SELECT '', day, cost, 0 FROM daily_costs
ON CONFLICT (key_id, day) DO NOTHING;
UPDATE key_daily
SET tokens = COALESCE((SELECT tokens FROM daily_tokens WHERE daily_tokens.day = key_daily.day), 0)
WHERE key_id = '';

INSERT INTO key_pins (key_id, model, provider, pinned_at, manual)
SELECT '', model, provider, pinned_at, 0 FROM provider_pins
ON CONFLICT (key_id, model) DO NOTHING;
-- A manual pin outranks an automatic one for the same model.
INSERT INTO key_pins (key_id, model, provider, pinned_at, manual)
SELECT '', model, manual_pin, updated_at, 1 FROM models WHERE manual_pin <> ''
ON CONFLICT (key_id, model) DO UPDATE SET
    provider  = EXCLUDED.provider,
    pinned_at = EXCLUDED.pinned_at,
    manual    = EXCLUDED.manual;

CREATE TABLE benchmark_runs_scoped (
    key_id TEXT NOT NULL DEFAULT '',
    model  TEXT NOT NULL,
    ran_at TEXT NOT NULL,
    PRIMARY KEY (key_id, model)
);
INSERT INTO benchmark_runs_scoped (key_id, model, ran_at) SELECT '', model, ran_at FROM benchmark_runs;
DROP TABLE benchmark_runs;
ALTER TABLE benchmark_runs_scoped RENAME TO benchmark_runs;

CREATE TABLE recovery_runs_scoped (
    key_id TEXT NOT NULL DEFAULT '',
    model  TEXT NOT NULL,
    ran_at TEXT NOT NULL,
    PRIMARY KEY (key_id, model)
);
INSERT INTO recovery_runs_scoped (key_id, model, ran_at) SELECT '', model, ran_at FROM recovery_runs;
DROP TABLE recovery_runs;
ALTER TABLE recovery_runs_scoped RENAME TO recovery_runs;

ALTER TABLE benchmark_samples ADD COLUMN key_id TEXT NOT NULL DEFAULT '';
DROP INDEX benchmark_samples_pool;
CREATE INDEX benchmark_samples_pool ON benchmark_samples (key_id, model, provider, measured_at);

-- +goose Down
DROP INDEX benchmark_samples_pool;
CREATE INDEX benchmark_samples_pool ON benchmark_samples (model, provider, measured_at);
ALTER TABLE benchmark_samples DROP COLUMN key_id;

DROP TABLE recovery_runs;
CREATE TABLE recovery_runs (
    model  TEXT PRIMARY KEY,
    ran_at TEXT NOT NULL
);
DROP TABLE benchmark_runs;
CREATE TABLE benchmark_runs (
    model  TEXT PRIMARY KEY,
    ran_at TEXT NOT NULL
);
