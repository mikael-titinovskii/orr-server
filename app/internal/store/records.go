package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// RequestRecord is one retained request-log entry. It is the persisted form of
// the application's request record, holding exactly the fields a restart must
// restore so the log, the measured metrics, and the spend windows come back
// instead of starting empty. Routing-only evidence that never leaves the
// process (RateLimited, ProviderUnavailable) is deliberately absent: it
// describes one in-flight request, not history. A verdict keeps its judged
// sample, its label and its fingerprint, because that is what the Guardrails
// page shows and what an infraction-scoped allow targets; the sample is the
// same bounded 8 KiB the live row carries, never the whole request body.
type RequestRecord struct {
	KeyID            string
	Time             time.Time
	Method           string
	Path             string
	Model            string
	RouteModel       string
	Provider         string
	Status           int
	Duration         time.Duration
	TTFT             time.Duration
	PromptTokens     int
	CompletionTokens int
	ReasoningTokens  int
	ReasoningEffort  string
	CachedTokens     int
	CacheWriteTokens int
	Cost             float64
	Err              bool
	ToolCalls        int
	Benchmark        bool
	Blocked          bool
	BlockedReason    string
	Loop             bool
	LoopAborted      bool
	LoopRecovered    bool
	LoopPeriod       int
	LoopRepeat       int
	GuardPhase       string
	GuardRail        string
	GuardText        string
	GuardLabel       string
	GuardFP          string
	GuardBlocked     bool
	GuardObserved    bool
	GuardUnavailable bool
	GuardSkipped     bool
	GuardModel       time.Duration
	GuardNonModel    time.Duration
}

// requestRecordColumns is the insert and select column list, kept in one place
// so the two orderings cannot drift apart.
const requestRecordColumns = `at, method, path, model, route_model, provider, status, duration_us, ttft_us,
	prompt_tokens, completion_tokens, reasoning_tokens, reasoning_effort, cached_tokens,
	cache_write_tokens, cost, err, tool_calls, benchmark, blocked, blocked_reason, loop,
	loop_aborted, loop_recovered, loop_period, loop_repeat, guard_phase, guard_rail,
	guard_text, guard_label, guard_fp, guard_blocked, guard_observed, guard_unavailable,
	guard_skipped, guard_model_us, guard_non_model_us, key_id`

// LoadRequestRecordsForKey reads the retained log of one key, oldest first.
func (s *Store) LoadRequestRecordsForKey(keyID string) ([]RequestRecord, error) {
	rows, err := s.db.Query(`SELECT `+requestRecordColumns+` FROM request_records WHERE key_id = $1 ORDER BY id`, keyID)
	if err != nil {
		return nil, fmt.Errorf("read request_records: %w", err)
	}
	defer rows.Close()

	var records []RequestRecord
	for rows.Next() {
		record, err := scanRequestRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read request_records: %w", err)
	}
	return records, nil
}

// scanRequestRecord reads one row in requestRecordColumns order.
func scanRequestRecord(rows *sql.Rows) (RequestRecord, error) {
	var (
		record                                                        RequestRecord
		at                                                            string
		durationUs, ttftUs, guardModelUs, guardNonModelUs             int64
		errFlag, benchmark, blocked, loop, loopAborted, loopRecovered int64
		guardBlocked, guardObserved, guardUnavailable, guardSkipped   int64
	)
	if err := rows.Scan(
		&at, &record.Method, &record.Path, &record.Model, &record.RouteModel, &record.Provider, &record.Status,
		&durationUs, &ttftUs, &record.PromptTokens, &record.CompletionTokens, &record.ReasoningTokens,
		&record.ReasoningEffort, &record.CachedTokens, &record.CacheWriteTokens, &record.Cost,
		&errFlag, &record.ToolCalls, &benchmark, &blocked, &record.BlockedReason, &loop,
		&loopAborted, &loopRecovered, &record.LoopPeriod, &record.LoopRepeat, &record.GuardPhase,
		&record.GuardRail, &record.GuardText, &record.GuardLabel, &record.GuardFP, &guardBlocked,
		&guardObserved, &guardUnavailable, &guardSkipped, &guardModelUs, &guardNonModelUs, &record.KeyID,
	); err != nil {
		return RequestRecord{}, fmt.Errorf("scan request_records: %w", err)
	}
	record.Time = decodeTime(at)
	record.Duration = time.Duration(durationUs) * time.Microsecond
	record.TTFT = time.Duration(ttftUs) * time.Microsecond
	record.GuardModel = time.Duration(guardModelUs) * time.Microsecond
	record.GuardNonModel = time.Duration(guardNonModelUs) * time.Microsecond
	record.Err = errFlag != 0
	record.Benchmark = benchmark != 0
	record.Blocked = blocked != 0
	record.Loop = loop != 0
	record.LoopAborted = loopAborted != 0
	record.LoopRecovered = loopRecovered != 0
	record.GuardBlocked = guardBlocked != 0
	record.GuardObserved = guardObserved != 0
	record.GuardUnavailable = guardUnavailable != 0
	record.GuardSkipped = guardSkipped != 0
	return record, nil
}

// requestRecordInsertChunk is how many rows one INSERT carries. Postgres caps a
// statement at 65535 bind parameters; 38 columns a row puts the ceiling at 1724,
// so 500 leaves ample headroom while cutting a ring's 5000 round trips to ten.
const requestRecordInsertChunk = 500

// saveRequestRecords writes records in order. It runs inside the caller's
// transaction, which has already cleared the table, so the log and the totals it
// belongs to are written together or not at all. Rows go in batched multi-row
// INSERTs — one round trip per requestRecordInsertChunk rows, not one per row.
func saveRequestRecords(tx *sql.Tx, records []RequestRecord) error {
	const cols = 38
	for start := 0; start < len(records); start += requestRecordInsertChunk {
		end := start + requestRecordInsertChunk
		if end > len(records) {
			end = len(records)
		}
		chunk := records[start:end]
		var b strings.Builder
		b.WriteString("INSERT INTO request_records (" + requestRecordColumns + ") VALUES ")
		args := make([]any, 0, len(chunk)*cols)
		n := 0
		for i, record := range chunk {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('(')
			for c := 0; c < cols; c++ {
				if c > 0 {
					b.WriteString(", ")
				}
				n++
				fmt.Fprintf(&b, "$%d", n)
			}
			b.WriteByte(')')
			args = append(args, requestRecordValues(record)...)
		}
		if _, err := tx.Exec(b.String(), args...); err != nil {
			return fmt.Errorf("write request_records: %w", err)
		}
	}
	return nil
}

// requestRecordValues lists one record's columns in requestRecordColumns order.
func requestRecordValues(record RequestRecord) []any {
	return []any{
		encodeTime(record.Time), record.Method, record.Path, record.Model, record.RouteModel, record.Provider, record.Status,
		record.Duration.Microseconds(), record.TTFT.Microseconds(), record.PromptTokens,
		record.CompletionTokens, record.ReasoningTokens, record.ReasoningEffort, record.CachedTokens,
		record.CacheWriteTokens, record.Cost, boolAsInt(record.Err), record.ToolCalls,
		boolAsInt(record.Benchmark), boolAsInt(record.Blocked), record.BlockedReason,
		boolAsInt(record.Loop), boolAsInt(record.LoopAborted), boolAsInt(record.LoopRecovered),
		record.LoopPeriod, record.LoopRepeat, record.GuardPhase, record.GuardRail,
		record.GuardText, record.GuardLabel, record.GuardFP,
		boolAsInt(record.GuardBlocked), boolAsInt(record.GuardObserved), boolAsInt(record.GuardUnavailable),
		boolAsInt(record.GuardSkipped), record.GuardModel.Microseconds(), record.GuardNonModel.Microseconds(),
		record.KeyID,
	}
}
