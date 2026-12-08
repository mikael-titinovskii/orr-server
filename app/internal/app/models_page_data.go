package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// providerHistorySource is the community archive of OpenRouter endpoint
	// snapshots, one CSV per UTC day. It polls every public endpoint list every
	// 15 minutes, which is what makes a provider-count trend possible at all:
	// OpenRouter's own API publishes only the current list.
	providerHistorySource = "https://raw.githubusercontent.com/dthinkr/openrouter-uptime/main/derived"
	// providerHistoryDays is the trend window the Models page shows.
	providerHistoryDays = 30
	providerHistoryTTL  = time.Hour
	// providerHistoryRetry is the floor after a failed day, so an archive that is
	// down is not retried by every page poll.
	providerHistoryRetry = 10 * time.Minute

	// tokenUsageDays is the window asked of OpenRouter's rankings dataset; one
	// completed day is what the page reports. It reaches one day further back
	// than rankChangeDays so the 30-day comparison has both endpoints.
	tokenUsageDays = 31
	// rankChangeDays is how far back the rank movement compares.
	rankChangeDays  = 30
	tokenUsageTTL   = time.Hour
	tokenUsageRetry = 10 * time.Minute
)

// providerCountPoint is one day of a model's provider count.
type providerCountPoint struct {
	Day       string `json:"day"`
	Providers int    `json:"providers"`
}

// tokenUsage is one day of OpenRouter's public rankings dataset: tokens per
// model (the top 50 only; every other model is folded into "other" upstream),
// the day's total, and each model's leaderboard position.
type tokenUsage struct {
	tokens map[string]int64
	ranks  map[string]int
	total  int64
}

// modelsPageData holds the two histories the Models page needs. Both are filled
// lazily in the background and kept in memory: they are read-only snapshots of
// external sources, not orr state, and a restart only means refetching.
type modelsPageData struct {
	mu      sync.Mutex
	now     func() time.Time
	baseURL string

	history        map[string]map[string]int
	historyLoaded  map[string]bool
	historyLoading bool
	historyNextAt  time.Time

	usage        map[string]*tokenUsage
	usageDay     string
	usageLoading bool
	usageNextAt  time.Time
}

func newModelsPageData(now func() time.Time) *modelsPageData {
	if now == nil {
		now = time.Now
	}
	return &modelsPageData{
		now:           now,
		baseURL:       providerHistorySource,
		history:       make(map[string]map[string]int),
		historyLoaded: make(map[string]bool),
	}
}

// historyDays lists the UTC days the trend covers, newest first.
func historyDays(now time.Time) []string {
	day := now.UTC().Truncate(24 * time.Hour)
	days := make([]string, 0, providerHistoryDays)
	for i := 0; i < providerHistoryDays; i++ {
		days = append(days, day.AddDate(0, 0, -i).Format(time.DateOnly))
	}
	return days
}

// --- provider history -------------------------------------------------------

// fetchProviderCounts reads one day's archive and answers how many providers
// each model listed at that day's last poll. Provider names are counted, not
// endpoints: one provider can expose several regional endpoints, and a region
// consolidation must not read as lost providers.
func fetchProviderCounts(ctx context.Context, client *http.Client, baseURL, day string) (map[string]int, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/" + day + ".csv"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		// A day the collector missed is a gap in the trend, not a retry loop.
		return map[string]int{}, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("archive returned %s", response.Status)
	}

	reader := csv.NewReader(response.Body)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read archive header: %w", err)
	}
	tsIndex, modelIndex, providerIndex, err := archiveColumns(header)
	if err != nil {
		return nil, err
	}
	return readProviderPolls(reader, tsIndex, modelIndex, providerIndex)
}

// archiveColumns resolves the three columns the trend needs, refusing a file
// whose header does not name them.
func archiveColumns(header []string) (ts, model, provider int, err error) {
	columns := make(map[string]int, len(header))
	for index, name := range header {
		columns[name] = index
	}
	for _, required := range []string{"ts", "model", "provider"} {
		if _, ok := columns[required]; !ok {
			return 0, 0, 0, fmt.Errorf("archive is missing the %q column", required)
		}
	}
	return columns["ts"], columns["model"], columns["provider"], nil
}

// readProviderPolls counts distinct provider names at each model's last poll of
// the day.
func readProviderPolls(reader *csv.Reader, tsIndex, modelIndex, providerIndex int) (map[string]int, error) {
	type poll struct {
		ts        string
		providers map[string]struct{}
	}
	latest := make(map[string]*poll)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive row: %w", err)
		}
		if len(record) <= tsIndex || len(record) <= modelIndex || len(record) <= providerIndex {
			continue
		}
		ts, model, provider := record[tsIndex], record[modelIndex], record[providerIndex]
		if model == "" || provider == "" {
			continue
		}
		current := latest[model]
		switch {
		case current == nil || ts > current.ts:
			latest[model] = &poll{ts: ts, providers: map[string]struct{}{provider: {}}}
		case ts == current.ts:
			current.providers[provider] = struct{}{}
		}
	}
	counts := make(map[string]int, len(latest))
	for model, dayPoll := range latest {
		counts[model] = len(dayPoll.providers)
	}
	return counts, nil
}

// startHistoryRefresh fills any missing day in the background. Older days are
// immutable; today's file is the one that grows, so a later sweep refreshes it.
func (d *modelsPageData) startHistoryRefresh(client *http.Client) {
	d.mu.Lock()
	if d.historyLoading || d.now().Before(d.historyNextAt) {
		d.mu.Unlock()
		return
	}
	d.historyLoading = true
	d.mu.Unlock()

	go func() {
		d.refreshHistory(client)
		d.mu.Lock()
		d.historyLoading = false
		d.mu.Unlock()
	}()
}

func (d *modelsPageData) refreshHistory(client *http.Client) {
	days := historyDays(d.now())
	today := days[0]
	retry := false
	for _, day := range days {
		d.mu.Lock()
		loaded := d.historyLoaded[day]
		d.mu.Unlock()
		if loaded && day != today {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		counts, err := fetchProviderCounts(ctx, client, d.baseURL, day)
		cancel()
		if err != nil {
			log.Printf("provider history %s: %v", day, err)
			retry = true
			break
		}
		d.mu.Lock()
		d.history[day] = counts
		d.historyLoaded[day] = true
		d.mu.Unlock()
	}

	d.mu.Lock()
	if retry {
		d.historyNextAt = d.now().Add(providerHistoryRetry)
	} else {
		d.historyNextAt = d.now().Add(providerHistoryTTL)
	}
	d.mu.Unlock()
}

// historyFor returns the model's points in chronological order. A day the model
// was absent from simply has no point.
func (d *modelsPageData) historyFor(model string) []providerCountPoint {
	days := historyDays(d.now())
	d.mu.Lock()
	defer d.mu.Unlock()
	points := make([]providerCountPoint, 0, len(days))
	for index := len(days) - 1; index >= 0; index-- {
		day := days[index]
		if !d.historyLoaded[day] {
			continue
		}
		if count, ok := d.history[day][model]; ok {
			points = append(points, providerCountPoint{Day: day, Providers: count})
		}
	}
	return points
}

// latestProviders is the newest archived count for a model, used when the live
// endpoint cache has not fetched that model yet.
func (d *modelsPageData) latestProviders(model string) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, day := range historyDays(d.now()) {
		if !d.historyLoaded[day] {
			continue
		}
		if count, ok := d.history[day][model]; ok {
			return count, true
		}
	}
	return 0, false
}

// historyPending reports whether part of the trend window has not been fetched.
func (d *modelsPageData) historyPending() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, day := range historyDays(d.now()) {
		if !d.historyLoaded[day] {
			return true
		}
	}
	return false
}

// --- token usage ------------------------------------------------------------

// fetchTokenUsage reads OpenRouter's rankings dataset for the window. The
// documented limit is a top-50 row per day plus an aggregated "other" row, so a
// model outside the top 50 has no row and its share is unknown rather than zero.
func fetchTokenUsage(ctx context.Context, client *http.Client, upstream, apiKey, start, end string) (map[string]*tokenUsage, error) {
	query := url.Values{}
	query.Set("start_date", start)
	query.Set("end_date", end)
	endpoint := strings.TrimRight(upstream, "/") + "/datasets/rankings-daily?" + query.Encode()

	var payload struct {
		Data []struct {
			Date  string          `json:"date"`
			Model string          `json:"model_permaslug"`
			Alt   string          `json:"model"`
			Total json.RawMessage `json:"total_tokens"`
		} `json:"data"`
	}
	if err := fetchQualityJSON(ctx, client, endpoint, apiKey, &payload); err != nil {
		return nil, err
	}
	days := make(map[string]*tokenUsage)
	for _, row := range payload.Data {
		model := row.Model
		if model == "" {
			model = row.Alt
		}
		if row.Date == "" || model == "" {
			continue
		}
		// The API documents total_tokens as a string so 64-bit values survive
		// float-based parsers; accept a bare number too in case that changes.
		tokens, err := strconv.ParseInt(strings.Trim(string(row.Total), `"`), 10, 64)
		if err != nil || tokens < 0 {
			continue
		}
		day := days[row.Date]
		if day == nil {
			day = &tokenUsage{tokens: make(map[string]int64)}
			days[row.Date] = day
		}
		day.tokens[model] += tokens
		day.total += tokens
	}
	if len(days) == 0 {
		return nil, errors.New("token usage dataset has no usable rows")
	}
	for _, day := range days {
		day.ranks = usageRanks(day.tokens)
	}
	return days, nil
}

// usageRanks orders a day's models by tokens, best first, with the id as the
// tie-break so two equal totals keep a stable position. The aggregated "other"
// row is not a model and gets no rank.
func usageRanks(tokens map[string]int64) map[string]int {
	models := make([]string, 0, len(tokens))
	for model := range tokens {
		if model != "other" {
			models = append(models, model)
		}
	}
	sort.Slice(models, func(i, j int) bool {
		if tokens[models[i]] != tokens[models[j]] {
			return tokens[models[i]] > tokens[models[j]]
		}
		return models[i] < models[j]
	})
	ranks := make(map[string]int, len(models))
	for index, model := range models {
		ranks[model] = index + 1
	}
	return ranks
}

func (d *modelsPageData) startUsageRefresh(client *http.Client, upstream, apiKey string) {
	d.mu.Lock()
	if d.usageLoading || d.now().Before(d.usageNextAt) {
		d.mu.Unlock()
		return
	}
	d.usageLoading = true
	d.mu.Unlock()

	go func() {
		d.refreshUsage(client, upstream, apiKey)
		d.mu.Lock()
		d.usageLoading = false
		d.mu.Unlock()
	}()
}

func (d *modelsPageData) refreshUsage(client *http.Client, upstream, apiKey string) {
	now := d.now().UTC()
	start := now.AddDate(0, 0, -tokenUsageDays).Format(time.DateOnly)
	// Yesterday is the most recent completed day; today's totals are in progress.
	end := now.AddDate(0, 0, -1).Format(time.DateOnly)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	days, err := fetchTokenUsage(ctx, client, upstream, apiKey, start, end)

	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.usageNextAt = d.now().Add(tokenUsageRetry)
		log.Printf("token usage: %v", err)
		return
	}
	d.usage = days
	d.usageDay = latestUsageDay(days)
	d.usageNextAt = d.now().Add(tokenUsageTTL)
}

func latestUsageDay(days map[string]*tokenUsage) string {
	latest := ""
	for day := range days {
		if day > latest {
			latest = day
		}
	}
	return latest
}

// usageKeys lists the ranked model keys for the day, sorted. They are canonical
// permaslugs, not the friendly catalog ids.
func (d *modelsPageData) usageKeys() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	usage := d.usage[d.usageDay]
	if usage == nil {
		return nil
	}
	keys := make([]string, 0, len(usage.tokens))
	for key := range usage.tokens {
		if key != "other" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// usageInfo reports the day the token share describes and whether the dataset is
// still missing.
func (d *modelsPageData) usageInfo() (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.usageDay, d.usage == nil
}

// usageFor reports one model's tokens and share of the day's public traffic.
// A model outside the top 50 has no row: nil tokens means unknown, not zero.
func (d *modelsPageData) usageFor(model string) (*int64, *float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	usage, ok := d.usage[d.usageDay]
	if !ok || usage.total <= 0 {
		return nil, nil
	}
	tokens, ok := usage.tokens[model]
	if !ok {
		return nil, nil
	}
	share := float64(tokens) / float64(usage.total)
	return &tokens, &share
}

// rankFor reports the model's position on the newest completed day and how it
// moved over the past 7 and 30 days. A positive change means it climbed. A
// window's change is nil when either endpoint has no rank.
func (d *modelsPageData) rankFor(model string) (*int, *int, *int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	usage, ok := d.usage[d.usageDay]
	if !ok {
		return nil, nil, nil
	}
	rank, ok := usage.ranks[model]
	if !ok {
		return nil, nil, nil
	}
	current := rank
	day, err := time.Parse(time.DateOnly, d.usageDay)
	if err != nil {
		return &current, nil, nil
	}
	return &current, d.rankMoveLocked(day, model, current, 7), d.rankMoveLocked(day, model, current, rankChangeDays)
}

// rankMoveLocked is the rank gain over one window; the caller holds d.mu.
func (d *modelsPageData) rankMoveLocked(day time.Time, model string, current, days int) *int {
	previous := d.usage[day.AddDate(0, 0, -days).Format(time.DateOnly)]
	if previous == nil {
		return nil
	}
	previousRank, ok := previous.ranks[model]
	if !ok {
		return nil
	}
	change := previousRank - current
	return &change
}
