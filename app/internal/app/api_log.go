package app

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- request log -----------------------------------------------------------

// allKeysParam is the key parameter the combined log asks with: every key the
// signed-in user has claimed, merged newest first. A key id is a hex hash, so
// the word cannot collide with a real key.
const allKeysParam = "all"

// The log is paged by the API rather than downloaded whole. One page is all the
// table draws, and the charts read the bucketed series that rides the same
// reply; returning the retained ring on every poll made one open tab re-read a
// few megabytes every few seconds.
const (
	logDefaultLimit = 100
	logMaxLimit     = maxRequestRecords
)

type apiLogRecord struct {
	Date       string  `json:"date"` // the local calendar day Time falls on
	Time       string  `json:"time"`
	TS         string  `json:"ts"`
	Key        string  `json:"key"`
	Model      string  `json:"model"`
	RouteModel string  `json:"route_model,omitempty"`
	Provider   string  `json:"provider"`
	Reason     string  `json:"reason,omitempty"`
	Guard      string  `json:"guard,omitempty"`
	FP         string  `json:"fp,omitempty"` // the infraction id, blank when no rail judged
	Status     int     `json:"status"`
	DurationMs int64   `json:"duration_ms,omitempty"`
	ChkMs      int64   `json:"chk_ms,omitempty"`
	ModMs      int64   `json:"mod_ms,omitempty"`
	InTok      int     `json:"in_tok,omitempty"`
	OutTok     int     `json:"out_tok,omitempty"`
	Think      int     `json:"think,omitempty"`
	Tp         float64 `json:"tp,omitempty"`
	LatMs      int64   `json:"lat_ms,omitempty"`
	Cost       float64 `json:"cost,omitempty"`
	CR         int     `json:"cr,omitempty"`
	CW         int     `json:"cw,omitempty"`
}

// apiLogPage is one read of the log: the requested page, how many rows the
// filters match across every page (total), how many the scope retains before
// filtering (retained, the "X of Y" line), the providers the picker offers, and
// the charts' series. The series is built over every matched record, not the
// page, so a chart describes the window rather than the 25 rows on screen.
type apiLogPage struct {
	Records   []apiLogRecord `json:"records"`
	Total     int            `json:"total"`
	Retained  int            `json:"retained"`
	Providers []string       `json:"providers"`
	Series    *apiLogSeries  `json:"series"`
}

// logFilter is one read of the log: the page to return and the narrowing the
// caller asked for. The page is paged because the retained ring grows to
// thousands of rows per key, and every poll re-read it.
type logFilter struct {
	query     string
	queryKeys map[string]bool
	outcome   string
	provider  string
	offset    int
	limit     int
	days      int
	tzMinutes int
}

// logFilterFrom reads the log's page and filter parameters. Empty and "all"
// mean no filter, an unknown outcome is refused rather than silently matching
// nothing, and a limit above the retained-ring cap is capped.
func logFilterFrom(r *http.Request) (logFilter, error) {
	params := r.URL.Query()
	filter := logFilter{limit: logDefaultLimit}
	if raw := strings.TrimSpace(params.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return filter, errors.New("limit must be a non-negative integer")
		}
		if parsed > 0 {
			filter.limit = parsed
		}
	}
	if filter.limit > logMaxLimit {
		filter.limit = logMaxLimit
	}
	if raw := strings.TrimSpace(params.Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return filter, errors.New("offset must be a non-negative integer")
		}
		filter.offset = parsed
	}
	if raw := strings.TrimSpace(params.Get("days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return filter, errors.New("days must be a non-negative integer")
		}
		filter.days = parsed
	}
	outcome := strings.TrimSpace(params.Get("outcome"))
	switch outcome {
	case "", allKeysParam:
	case "error", "flagged", "clean":
		filter.outcome = outcome
	default:
		return filter, errors.New("outcome must be one of error, flagged, clean")
	}
	filter.provider = strings.TrimSpace(params.Get("provider"))
	if filter.provider == allKeysParam {
		filter.provider = ""
	}
	filter.query = params.Get("q")
	if raw := strings.TrimSpace(params.Get("qkeys")); raw != "" {
		filter.queryKeys = make(map[string]bool)
		for _, key := range strings.Split(raw, ",") {
			if key = strings.TrimSpace(key); key != "" {
				filter.queryKeys[key] = true
			}
		}
	}
	// The browser's UTC offset, in minutes east of UTC, so the chart's buckets
	// align on the local clock the labels are drawn against. A window that
	// straddles a DST change keeps the offset it was asked with; the series is
	// a reading aid, not a billing record.
	if raw := strings.TrimSpace(params.Get("tz")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return filter, errors.New("tz must be an integer number of minutes")
		}
		if parsed < -14*60 {
			parsed = -14 * 60
		}
		if parsed > 14*60 {
			parsed = 14 * 60
		}
		filter.tzMinutes = parsed
	}
	return filter, nil
}

// logScopes resolves the scopes one log read covers. The empty key means "none
// selected" and covers nothing; "all" covers every key the signed-in user has
// claimed; any other value is accepted only when they own it. It never widens
// past the user's own keys.
func (a *managementAPI) logScopes(r *http.Request) ([]string, bool) {
	if strings.TrimSpace(r.URL.Query().Get("key")) != allKeysParam {
		key, ok := a.requestedKey(r)
		if !ok {
			return nil, false
		}
		if key == "" {
			return nil, true
		}
		return []string{key}, true
	}
	user, signedIn := a.currentUser(r)
	db := a.p.cfg.db
	if !signedIn || db == nil {
		return nil, false
	}
	owned, err := db.KeysFor(user.Email)
	if err != nil {
		return nil, false
	}
	scopes := make([]string, 0, len(owned))
	for _, key := range owned {
		scopes = append(scopes, key.KeyID)
	}
	return scopes, true
}

// logRecordsInScope returns the retained records a read covers and whether the
// slice is already newest first. One key's ring is chronological; the combined
// view is merged and sorted here.
func (a *managementAPI) logRecordsInScope(scopes []string) ([]requestRecord, bool) {
	switch len(scopes) {
	case 0:
		return nil, true
	case 1:
		return a.p.keyStats(scopes[0]).snapshot().Records, false
	}
	return a.mergedLog(scopes), true
}

// mergedLog concatenates the named scopes' retained records, newest first. The
// per-scope slices are chronological; the sort reads the full timestamp, which
// is what orders two different days — the HH:MM:SS cell cannot. Equal times tie
// on the key id so the merge is deterministic.
func (a *managementAPI) mergedLog(scopes []string) []requestRecord {
	var merged []requestRecord
	for _, key := range scopes {
		if st, ok := a.p.scopes.lookup(key); ok {
			merged = append(merged, st.snapshot().Records...)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if !merged[i].Time.Equal(merged[j].Time) {
			return merged[i].Time.After(merged[j].Time)
		}
		return merged[i].KeyID < merged[j].KeyID
	})
	return merged
}

// logPage filters the retained records, slices out the requested page, and
// builds the series over every match. The walk is newest first whichever scope
// it covers, so the page is the newest matches of what remains.
func (a *managementAPI) logPage(scopes []string, filter logFilter) apiLogPage {
	if filter.limit <= 0 || filter.limit > logMaxLimit {
		filter.limit = logMaxLimit
	}
	page := apiLogPage{Records: []apiLogRecord{}, Providers: []string{}}
	records, newestFirst := a.logRecordsInScope(scopes)
	if len(records) == 0 {
		return page
	}

	cutoff := time.Time{}
	if filter.days > 0 {
		cutoff = a.p.now().Add(-time.Duration(filter.days) * 24 * time.Hour)
	}
	needle := strings.ToLower(strings.TrimSpace(filter.query))
	providerSet := make(map[string]bool, 8)
	matched := make([]requestRecord, 0, len(records))
	var first, last time.Time

	for i := 0; i < len(records); i++ {
		record := records[i]
		if !newestFirst {
			record = records[len(records)-1-i]
		}
		if !cutoff.IsZero() && record.Time.Before(cutoff) {
			continue
		}
		page.Retained++
		if record.Provider != "" {
			providerSet[record.Provider] = true
		}
		if first.IsZero() || record.Time.Before(first) {
			first = record.Time
		}
		if last.IsZero() || record.Time.After(last) {
			last = record.Time
		}
		if logMatches(record, filter, needle) {
			matched = append(matched, record)
		}
	}

	page.Total = len(matched)
	page.Providers = make([]string, 0, len(providerSet))
	for provider := range providerSet {
		page.Providers = append(page.Providers, provider)
	}
	sort.Strings(page.Providers)
	page.Series = buildLogSeries(first, last, matched, filter.tzMinutes)

	start := filter.offset
	if start > len(matched) {
		start = len(matched)
	}
	end := start + filter.limit
	if end > len(matched) {
		end = len(matched)
	}
	for _, record := range matched[start:end] {
		page.Records = append(page.Records, logRecordOf(record))
	}
	return page
}

// logMatches applies the outcome, provider and search filters to one record.
// The search reads the same fields the table shows; a key's display name lives
// only in the browser, so the client resolves a name hit to ids and sends them
// as queryKeys.
func logMatches(record requestRecord, filter logFilter, needle string) bool {
	if filter.provider != "" && record.Provider != filter.provider {
		return false
	}
	switch filter.outcome {
	case "error":
		if logTone(record) != "error" {
			return false
		}
	case "flagged":
		if logTone(record) != "warn" {
			return false
		}
	case "clean":
		if logTone(record) != "" {
			return false
		}
	}
	if needle == "" {
		return true
	}
	if filter.queryKeys[record.KeyID] {
		return true
	}
	return strings.Contains(logHaystack(record), needle)
}

// logTone is the table's own row tone: an error is a failed request or a block,
// a warning is any other judged request, and a clean row is one no rail touched.
func logTone(record requestRecord) string {
	if record.GuardBlocked || record.Status >= 400 {
		return "error"
	}
	if logGuardCell(record) != "" {
		return "warn"
	}
	return ""
}

// logHaystack is every field the log's search reads, lowercased once per
// record. It matches the client's own haystack.
func logHaystack(record requestRecord) string {
	return strings.ToLower(strings.Join([]string{
		logDate(record.Time),
		record.Time.Local().Format("15:04:05"),
		record.KeyID,
		record.Model,
		record.RouteModel,
		record.Provider,
		record.ReasoningEffort,
		logGuardCell(record),
		record.GuardFP,
		strconv.Itoa(record.Status),
	}, " "))
}

// logRecordOf is one retained request as the log renders it.
func logRecordOf(record requestRecord) apiLogRecord {
	return apiLogRecord{
		Date:       logDate(record.Time),
		Time:       record.Time.Local().Format("15:04:05"),
		TS:         record.Time.UTC().Format(time.RFC3339),
		Key:        record.KeyID,
		Model:      record.Model,
		RouteModel: record.RouteModel,
		Provider:   record.Provider,
		Reason:     record.ReasoningEffort,
		Guard:      logGuardCell(record),
		FP:         record.GuardFP,
		Status:     record.Status,
		DurationMs: record.Duration.Milliseconds(),
		ChkMs:      record.GuardNonModel.Milliseconds(),
		ModMs:      record.GuardModel.Milliseconds(),
		InTok:      record.PromptTokens,
		OutTok:     record.CompletionTokens,
		Think:      reasoningShare(record),
		Tp:         record.tokensPerSecond(),
		LatMs:      record.TTFT.Milliseconds(),
		Cost:       record.Cost,
		CR:         record.CachedTokens,
		CW:         record.CacheWriteTokens,
	}
}

// logDate is the Date cell: the local calendar day followed by its ISO week
// number, read off the same clock as Time. ISO weeks are wanted because they
// follow the working week and can straddle a year boundary (1 January may fall
// in week 52 or 53 of the previous year), which the day alone does not show.
func logDate(t time.Time) string {
	local := t.Local()
	_, week := local.ISOWeek()
	return fmt.Sprintf("%s W%02d", local.Format("2006-01-02"), week)
}

// reasoningShare is the percentage of the answer spent on reasoning. A request
// that generated nothing has no share to report.
func reasoningShare(record requestRecord) int {
	if record.CompletionTokens <= 0 || record.ReasoningTokens <= 0 {
		return 0
	}
	share := float64(record.ReasoningTokens) / float64(record.CompletionTokens) * 100
	if share > 100 {
		return 100
	}
	return int(share + 0.5)
}

func (a *managementAPI) serveLog(w http.ResponseWriter, r *http.Request) {
	scopes, ok := a.logScopes(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	filter, err := logFilterFrom(r)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	apiJSON(w, 200, a.logPage(scopes, filter))
}

// --- log series ------------------------------------------------------------

// The chart's series: the same window and buckets the table's records fall on,
// aggregated server-side. Sending each matched record so the browser could
// bucket it is what made the payload grow with the ring; a week of buckets is
// a few kilobytes at any traffic level.

type apiLogSeries struct {
	Start       int64                 `json:"start"` // first bucket start, epoch ms
	End         int64                 `json:"end"`   // last bucket start, epoch ms
	BucketMs    int64                 `json:"bucket_ms"`
	Traffic     []apiLogTrafficBucket `json:"traffic"`
	Performance []apiLogPerfBucket    `json:"performance"`
}

type apiLogTrafficBucket struct {
	Start   int64 `json:"start"`
	Clean   int   `json:"clean"`
	Flagged int   `json:"flagged"`
	Error   int   `json:"error"`
	Total   int   `json:"total"`
}

type apiLogPerfBucket struct {
	Start    int64              `json:"start"`
	Duration *apiLogPercentiles `json:"duration"`
	TTFT     *apiLogPercentiles `json:"ttft"`
	MTP      *apiLogPercentiles `json:"mtp"`
}

type apiLogPercentiles struct {
	Samples int     `json:"samples"`
	P50     float64 `json:"p50"`
	P95     float64 `json:"p95"`
}

// logBucketSteps are the widths tried in order; the first that keeps the span
// under logMaxBars buckets wins. It mirrors the browser's own step table so a
// record lands in the bucket its label names.
var logBucketSteps = []int64{
	int64(time.Minute / time.Millisecond),
	int64(2 * time.Minute / time.Millisecond),
	int64(5 * time.Minute / time.Millisecond),
	int64(10 * time.Minute / time.Millisecond),
	int64(15 * time.Minute / time.Millisecond),
	int64(30 * time.Minute / time.Millisecond),
	int64(time.Hour / time.Millisecond),
	int64(2 * time.Hour / time.Millisecond),
	int64(3 * time.Hour / time.Millisecond),
	int64(6 * time.Hour / time.Millisecond),
	int64(12 * time.Hour / time.Millisecond),
	int64(24 * time.Hour / time.Millisecond),
}

const logMaxBars = 48

func logChooseBucketMs(spanMs int64) int64 {
	for _, step := range logBucketSteps {
		if spanMs/step <= logMaxBars {
			return step
		}
	}
	return int64(24 * time.Hour / time.Millisecond)
}

// logBucketStart aligns a timestamp to the start of its bucket on the caller's
// local clock, using the offset the request carried. A fixed offset cannot
// follow a DST change inside the window; the labels stay truthful, one boundary
// can sit an hour off.
func logBucketStart(ms, width int64, tzMinutes int) int64 {
	offset := int64(tzMinutes) * int64(time.Minute/time.Millisecond)
	return floorDiv(ms+offset, width)*width - offset
}

func floorDiv(a, b int64) int64 {
	quotient := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		quotient--
	}
	return quotient
}

// buildLogSeries aggregates the matched records into the chart's buckets. The
// span comes from every retained record (first/last), so a filter narrows the
// bars without moving the axis. Null when the scope holds nothing.
func buildLogSeries(first, last time.Time, records []requestRecord, tzMinutes int) *apiLogSeries {
	if first.IsZero() || last.IsZero() {
		return nil
	}
	width := logChooseBucketMs(last.Sub(first).Milliseconds())
	start := logBucketStart(first.UnixMilli(), width, tzMinutes)
	end := logBucketStart(last.UnixMilli(), width, tzMinutes)
	if end < start {
		end = start
	}

	starts := make([]int64, 0, logMaxBars+1)
	index := make(map[int64]int, logMaxBars+1)
	for cursor := start; cursor <= end; cursor += width {
		index[cursor] = len(starts)
		starts = append(starts, cursor)
	}

	series := &apiLogSeries{
		Start:       start,
		End:         end,
		BucketMs:    width,
		Traffic:     make([]apiLogTrafficBucket, len(starts)),
		Performance: make([]apiLogPerfBucket, len(starts)),
	}
	durations := make([][]float64, len(starts))
	ttfts := make([][]float64, len(starts))
	throughputs := make([][]float64, len(starts))
	for i, bucketStart := range starts {
		series.Traffic[i].Start = bucketStart
		series.Performance[i].Start = bucketStart
	}

	for _, record := range records {
		at, ok := index[logBucketStart(record.Time.UnixMilli(), width, tzMinutes)]
		if !ok {
			continue
		}
		bucket := &series.Traffic[at]
		bucket.Total++
		tone := logTone(record)
		switch tone {
		case "error":
			bucket.Error++
		case "warn":
			bucket.Flagged++
		default:
			bucket.Clean++
		}
		// A failed request returns in milliseconds and would drag the
		// percentiles down without saying anything about model speed.
		if tone == "error" {
			continue
		}
		if value := record.Duration.Milliseconds(); value > 0 {
			durations[at] = append(durations[at], float64(value))
		}
		if value := record.TTFT.Milliseconds(); value > 0 {
			ttfts[at] = append(ttfts[at], float64(value))
		}
		if value := record.tokensPerSecond(); value > 0 {
			throughputs[at] = append(throughputs[at], value)
		}
	}

	for i := range starts {
		series.Performance[i].Duration = logPercentiles(durations[i])
		series.Performance[i].TTFT = logPercentiles(ttfts[i])
		series.Performance[i].MTP = logPercentiles(throughputs[i])
	}
	return series
}

// logPercentiles is the nearest-rank pair the chart draws: P50 of [100, 300] is
// 100, not an interpolated 200. No samples leaves the bucket without a value so
// the chart breaks its line there.
func logPercentiles(values []float64) *apiLogPercentiles {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	return &apiLogPercentiles{
		Samples: len(values),
		P50:     logPercentile(values, 50),
		P95:     logPercentile(values, 95),
	}
}

func logPercentile(sorted []float64, p float64) float64 {
	rank := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

// --- log summary -----------------------------------------------------------

// apiLogSummary is the Stopwatch page's read: the models a session can time and
// the traffic since the session started. The page used to fold the whole log
// every two seconds; the aggregate is a few hundred bytes at any ring size.
type apiLogSummary struct {
	Models []string     `json:"models"`
	Totals apiLogTotals `json:"totals"`
}

type apiLogTotals struct {
	Requests   int     `json:"requests"`
	Cost       float64 `json:"cost"`
	Tokens     int64   `json:"tokens"`
	Completion int64   `json:"completion"`
	Think      int64   `json:"think"`
}

func (a *managementAPI) serveLogSummary(w http.ResponseWriter, r *http.Request) {
	scopes, ok := a.logScopes(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	since := time.Time{}
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, 400, "since must be an RFC3339 timestamp")
			return
		}
		since = parsed
	}

	apiJSON(w, 200, a.logSummary(scopes, model, since))
}

// logSummary folds a scope's retained records into the Stopwatch's read: the
// models it can time and the traffic since the session started, counting only
// `model`'s when one is named.
func (a *managementAPI) logSummary(scopes []string, model string, since time.Time) apiLogSummary {
	records, _ := a.logRecordsInScope(scopes)
	summary := apiLogSummary{Models: []string{}}
	seen := make(map[string]bool, 8)
	for _, record := range records {
		if record.Model != "" && !seen[record.Model] {
			seen[record.Model] = true
			summary.Models = append(summary.Models, record.Model)
		}
		if model != "" && record.Model != model {
			continue
		}
		if !since.IsZero() && record.Time.Before(since) {
			continue
		}
		out := record.CompletionTokens
		summary.Totals.Requests++
		summary.Totals.Cost += record.Cost
		summary.Totals.Tokens += int64(record.PromptTokens + record.CompletionTokens)
		summary.Totals.Completion += int64(out)
		summary.Totals.Think += int64(math.Round(float64(out) * float64(reasoningShare(record)) / 100))
	}
	sort.Strings(summary.Models)
	return summary
}
