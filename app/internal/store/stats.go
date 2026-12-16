package store

import (
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// Pin is a provider pin. Automatic pins are sticky routing's choice; a manual
// pin is the user's own and never moves on its own.
type Pin struct {
	Provider string
	PinnedAt time.Time
	Manual   bool
}

// Sample is one benchmark round's measurement of a provider.
type Sample struct {
	Time   time.Time
	TPS    float64
	TTFTMs float64
}

// VirtualModel is one per-key alias: a client-facing model id that resolves to
// a base model.
type VirtualModel struct {
	Model string
	Base  string
}

// Stats is one key's aggregate measurement state: what the key has served, what
// it has pinned, how it routes, and the retained request log its dashboard is
// derived from. KeyID is the salted hash of the API key ("" is the instance's
// own key), so two keys' state never mix.
type Stats struct {
	KeyID            string
	DailyCosts       map[string]float64
	DailyTokens      map[string]int64
	RequestCount     uint64
	SessionCount     uint64
	CreditSpend      float64
	CreditMonth      string
	Budget           float64
	BudgetReset      string
	ProviderPins     map[string]Pin
	BenchmarkRuns    map[string]time.Time
	RecoveryRuns     map[string]time.Time
	TimeWeight       *float64
	Degradation      *bool
	PredictionTokens *int64
	// Favorites is the models this key starred, in the order they were added.
	Favorites []string
	// ClientModels is the shortlist GET /v1/models is filtered to, in the order
	// it was built. Empty means the upstream list is passed through.
	ClientModels []string
	// VirtualModels are the key's client-facing aliases, in the order they were
	// created.
	VirtualModels    []VirtualModel
	BenchmarkSamples map[string]map[string][]Sample
	Requests         []RequestRecord
}

// LoadStats reads the default scope's aggregate state. Empty tables yield empty
// maps, never nil ones, so callers can write into them.
func (s *Store) LoadStats() (Stats, error) {
	return s.LoadStatsForKey("")
}

// LoadStatsForKey reads one key's aggregate state. The maps are always usable.
func (s *Store) LoadStatsForKey(keyID string) (Stats, error) {
	stats := Stats{
		KeyID:            keyID,
		DailyCosts:       make(map[string]float64),
		DailyTokens:      make(map[string]int64),
		ProviderPins:     make(map[string]Pin),
		BenchmarkRuns:    make(map[string]time.Time),
		RecoveryRuns:     make(map[string]time.Time),
		BenchmarkSamples: make(map[string]map[string][]Sample),
	}

	if err := s.loadSettings(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadTotals(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadPins(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadFavorites(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadClientModels(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadVirtualModels(&stats); err != nil {
		return Stats{}, err
	}
	if err := s.loadRuns("benchmark_runs", stats.KeyID, stats.BenchmarkRuns); err != nil {
		return Stats{}, err
	}
	if err := s.loadRuns("recovery_runs", stats.KeyID, stats.RecoveryRuns); err != nil {
		return Stats{}, err
	}
	if err := s.loadSamples(&stats); err != nil {
		return Stats{}, err
	}
	requests, err := s.LoadRequestRecordsForKey(keyID)
	if err != nil {
		return Stats{}, err
	}
	stats.Requests = requests
	return stats, nil
}

// ScopeKeys lists the key scopes the database holds aggregates for, so startup
// can rebuild one stats instance per key instead of only the default one.
func (s *Store) ScopeKeys() ([]string, error) {
	rows, err := s.db.Query(`SELECT key_id FROM key_settings ORDER BY key_id`)
	if err != nil {
		return nil, fmt.Errorf("read key scopes: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan key scope: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read key scopes: %w", err)
	}
	return keys, nil
}

func (s *Store) loadSettings(stats *Stats) error {
	row := s.db.QueryRow(`SELECT request_count, session_count, credit_spend, credit_month,
		budget, budget_reset, time_weight, degradation, prediction_tokens
		FROM key_settings WHERE key_id = $1`, stats.KeyID)
	var (
		timeWeight  sql.NullFloat64
		degradation sql.NullInt64
		prediction  sql.NullInt64
	)
	err := row.Scan(&stats.RequestCount, &stats.SessionCount, &stats.CreditSpend,
		&stats.CreditMonth, &stats.Budget, &stats.BudgetReset,
		&timeWeight, &degradation, &prediction)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read key_settings: %w", err)
	}
	if timeWeight.Valid {
		value := timeWeight.Float64
		stats.TimeWeight = &value
	}
	if degradation.Valid {
		value := degradation.Int64 != 0
		stats.Degradation = &value
	}
	if prediction.Valid {
		value := prediction.Int64
		stats.PredictionTokens = &value
	}
	return nil
}

func (s *Store) loadTotals(stats *Stats) error {
	costs, err := s.db.Query(`SELECT day, cost, tokens FROM key_daily WHERE key_id = $1`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read key_daily: %w", err)
	}
	defer costs.Close()
	for costs.Next() {
		var (
			day    string
			cost   float64
			tokens int64
		)
		if err := costs.Scan(&day, &cost, &tokens); err != nil {
			return fmt.Errorf("scan key_daily: %w", err)
		}
		stats.DailyCosts[day] = cost
		stats.DailyTokens[day] = tokens
	}
	if err := costs.Err(); err != nil {
		return fmt.Errorf("read key_daily: %w", err)
	}
	return nil
}

func (s *Store) loadPins(stats *Stats) error {
	rows, err := s.db.Query(`SELECT model, provider, pinned_at, manual FROM key_pins WHERE key_id = $1`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read key_pins: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			model, provider, pinnedAt string
			manual                    int64
		)
		if err := rows.Scan(&model, &provider, &pinnedAt, &manual); err != nil {
			return fmt.Errorf("scan key_pins: %w", err)
		}
		stats.ProviderPins[model] = Pin{Provider: provider, PinnedAt: decodeTime(pinnedAt), Manual: manual != 0}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read key_pins: %w", err)
	}
	return nil
}

// loadFavorites reads one key's starred models in the order they were added.
func (s *Store) loadFavorites(stats *Stats) error {
	rows, err := s.db.Query(`SELECT model FROM key_favorites WHERE key_id = $1 ORDER BY position`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read key_favorites: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return fmt.Errorf("scan key_favorites: %w", err)
		}
		stats.Favorites = append(stats.Favorites, model)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read key_favorites: %w", err)
	}
	return nil
}

// loadClientModels reads one key's GET /v1/models shortlist in the order it was
// built.
func (s *Store) loadClientModels(stats *Stats) error {
	rows, err := s.db.Query(`SELECT model FROM key_client_models WHERE key_id = $1 ORDER BY position`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read key_client_models: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return fmt.Errorf("scan key_client_models: %w", err)
		}
		stats.ClientModels = append(stats.ClientModels, model)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read key_client_models: %w", err)
	}
	return nil
}

// loadVirtualModels reads one key's virtual model aliases in creation order.
func (s *Store) loadVirtualModels(stats *Stats) error {
	rows, err := s.db.Query(`SELECT model, base FROM key_virtual_models WHERE key_id = $1 ORDER BY position`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read key_virtual_models: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var entry VirtualModel
		if err := rows.Scan(&entry.Model, &entry.Base); err != nil {
			return fmt.Errorf("scan key_virtual_models: %w", err)
		}
		stats.VirtualModels = append(stats.VirtualModels, entry)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read key_virtual_models: %w", err)
	}
	return nil
}

func (s *Store) loadRuns(table, keyID string, target map[string]time.Time) error {
	rows, err := s.db.Query(fmt.Sprintf(`SELECT model, ran_at FROM %s WHERE key_id = $1`, table), keyID)
	if err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var model, timestamp string
		if err := rows.Scan(&model, &timestamp); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}
		target[model] = decodeTime(timestamp)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	return nil
}

func (s *Store) loadSamples(stats *Stats) error {
	rows, err := s.db.Query(`SELECT model, provider, measured_at, tps, ttft_ms
		FROM benchmark_samples WHERE key_id = $1 ORDER BY model, provider, measured_at`, stats.KeyID)
	if err != nil {
		return fmt.Errorf("read benchmark_samples: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var model, provider, measuredAt string
		var tps, ttftMs float64
		if err := rows.Scan(&model, &provider, &measuredAt, &tps, &ttftMs); err != nil {
			return fmt.Errorf("scan benchmark_samples: %w", err)
		}
		if stats.BenchmarkSamples[model] == nil {
			stats.BenchmarkSamples[model] = make(map[string][]Sample)
		}
		stats.BenchmarkSamples[model][provider] = append(stats.BenchmarkSamples[model][provider], Sample{
			Time:   decodeTime(measuredAt),
			TPS:    tps,
			TTFTMs: ttftMs,
		})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read benchmark_samples: %w", err)
	}
	return nil
}

// SaveStats replaces one key's aggregate state in one transaction. Rows
// belonging to other keys are untouched: scopes are saved independently, so a
// failure for one key cannot roll back another.
func (s *Store) SaveStats(stats Stats) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin stats write: %w", err)
	}
	defer tx.Rollback()

	for _, table := range []string{"key_daily", "key_pins", "key_favorites", "key_client_models", "key_virtual_models", "key_settings", "benchmark_runs", "recovery_runs", "benchmark_samples", "request_records"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE key_id = $1", stats.KeyID); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}

	if err := saveSettings(tx, stats); err != nil {
		return err
	}
	for _, day := range sortedKeys(stats.DailyCosts) {
		if _, err := tx.Exec(`INSERT INTO key_daily (key_id, day, cost, tokens) VALUES ($1, $2, $3, $4)`,
			stats.KeyID, day, stats.DailyCosts[day], stats.DailyTokens[day]); err != nil {
			return fmt.Errorf("write key_daily: %w", err)
		}
	}
	for _, model := range sortedKeys(stats.ProviderPins) {
		pin := stats.ProviderPins[model]
		if _, err := tx.Exec(`INSERT INTO key_pins (key_id, model, provider, pinned_at, manual) VALUES ($1, $2, $3, $4, $5)`,
			stats.KeyID, model, pin.Provider, encodeTime(pin.PinnedAt), boolAsInt(pin.Manual)); err != nil {
			return fmt.Errorf("write key_pins: %w", err)
		}
	}
	for position, model := range stats.Favorites {
		if _, err := tx.Exec(`INSERT INTO key_favorites (key_id, model, position) VALUES ($1, $2, $3)`,
			stats.KeyID, model, position); err != nil {
			return fmt.Errorf("write key_favorites: %w", err)
		}
	}
	for position, model := range stats.ClientModels {
		if _, err := tx.Exec(`INSERT INTO key_client_models (key_id, model, position) VALUES ($1, $2, $3)`,
			stats.KeyID, model, position); err != nil {
			return fmt.Errorf("write key_client_models: %w", err)
		}
	}
	for position, entry := range stats.VirtualModels {
		if _, err := tx.Exec(`INSERT INTO key_virtual_models (key_id, model, base, position) VALUES ($1, $2, $3, $4)`,
			stats.KeyID, entry.Model, entry.Base, position); err != nil {
			return fmt.Errorf("write key_virtual_models: %w", err)
		}
	}
	if err := saveRuns(tx, "benchmark_runs", stats.KeyID, stats.BenchmarkRuns); err != nil {
		return err
	}
	if err := saveRuns(tx, "recovery_runs", stats.KeyID, stats.RecoveryRuns); err != nil {
		return err
	}
	if err := saveSamples(tx, stats.KeyID, stats.BenchmarkSamples); err != nil {
		return err
	}
	if err := saveRequestRecords(tx, stats.Requests); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit stats write: %w", err)
	}
	return nil
}

func saveSettings(tx *sql.Tx, stats Stats) error {
	var timeWeight, degradation, predictionTokens any
	if stats.TimeWeight != nil {
		timeWeight = *stats.TimeWeight
	}
	if stats.Degradation != nil {
		degradation = boolAsInt(*stats.Degradation)
	}
	if stats.PredictionTokens != nil {
		predictionTokens = *stats.PredictionTokens
	}
	_, err := tx.Exec(
		`INSERT INTO key_settings (key_id, request_count, session_count, credit_spend, credit_month,
		     budget, budget_reset, time_weight, degradation, prediction_tokens)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 ON CONFLICT (key_id) DO UPDATE SET
		     request_count     = excluded.request_count,
		     session_count     = excluded.session_count,
		     credit_spend      = excluded.credit_spend,
		     credit_month      = excluded.credit_month,
		     budget            = excluded.budget,
		     budget_reset      = excluded.budget_reset,
		     time_weight       = excluded.time_weight,
		     degradation       = excluded.degradation,
		     prediction_tokens = excluded.prediction_tokens`,
		stats.KeyID, stats.RequestCount, stats.SessionCount, stats.CreditSpend,
		stats.CreditMonth, stats.Budget, stats.BudgetReset, timeWeight, degradation, predictionTokens,
	)
	if err != nil {
		return fmt.Errorf("write key_settings: %w", err)
	}
	return nil
}

func saveRuns(tx *sql.Tx, table, keyID string, runs map[string]time.Time) error {
	for _, model := range sortedKeys(runs) {
		if _, err := tx.Exec("INSERT INTO "+table+" (key_id, model, ran_at) VALUES ($1, $2, $3)",
			keyID, model, encodeTime(runs[model])); err != nil {
			return fmt.Errorf("write %s: %w", table, err)
		}
	}
	return nil
}

func saveSamples(tx *sql.Tx, keyID string, samples map[string]map[string][]Sample) error {
	models := make([]string, 0, len(samples))
	for model := range samples {
		models = append(models, model)
	}
	sort.Strings(models)
	for _, model := range models {
		providers := sortedKeys(samples[model])
		for _, provider := range providers {
			for _, sample := range samples[model][provider] {
				if _, err := tx.Exec(
					`INSERT INTO benchmark_samples (key_id, model, provider, measured_at, tps, ttft_ms) VALUES ($1, $2, $3, $4, $5, $6)`,
					keyID, model, provider, encodeTime(sample.Time), sample.TPS, sample.TTFTMs,
				); err != nil {
					return fmt.Errorf("write benchmark_samples: %w", err)
				}
			}
		}
	}
	return nil
}

func boolAsInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
