package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestLogPageSlicesAndCounts pins the paged read: offset/limit take the
// requested page of the newest-first log, total is every match rather than the
// page size, and retained is the scope before filtering.
func TestLogPageSlicesAndCounts(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := newLogAPI("k")
	// Appended oldest first, as the ring receives them; m0 is the oldest.
	for i := 0; i < 5; i++ {
		api.p.keyStats("k").record(requestRecord{
			Time:     now.Add(-time.Duration(5-i) * time.Minute),
			Model:    fmt.Sprintf("m%d", i),
			Provider: "p",
			Status:   http.StatusOK,
		})
	}

	page := api.logPage([]string{"k"}, logFilter{limit: 2, offset: 2})
	if page.Total != 5 || page.Retained != 5 {
		t.Fatalf("total/retained = %d/%d, want 5/5", page.Total, page.Retained)
	}
	if len(page.Records) != 2 {
		t.Fatalf("records = %d, want the two-row page", len(page.Records))
	}
	if page.Records[0].Model != "m2" || page.Records[1].Model != "m1" {
		t.Fatalf("page = %q,%q, want the third and fourth newest, m2,m1", page.Records[0].Model, page.Records[1].Model)
	}

	// A page past the end is empty, not an error, and still reports the total.
	past := api.logPage([]string{"k"}, logFilter{limit: 2, offset: 9})
	if len(past.Records) != 0 || past.Total != 5 {
		t.Fatalf("past-end page = %+v, want no rows and total 5", past)
	}

	// The page never widens past what the filter matches.
	page = api.logPage([]string{"k"}, logFilter{limit: 10, offset: 0, provider: "nope"})
	if page.Total != 0 || len(page.Records) != 0 || page.Retained != 5 {
		t.Fatalf("provider miss = %+v, want 0 matched of 5 retained", page)
	}
}

// TestLogPageFilters pins the server-side narrowing: the outcome filter uses
// the table's own row tone, the provider filter matches exactly, search reads
// the fields the table shows, and a key display-name hit arrives as query keys
// because the name lives only in the browser.
func TestLogPageFilters(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := newLogAPI("k")
	api.p.keyStats("k").record(requestRecord{
		Time:     base,
		KeyID:    "k1",
		Model:    "a/one",
		Provider: "p1",
		Status:   http.StatusInternalServerError,
	})
	api.p.keyStats("k").record(requestRecord{
		Time:          base.Add(-time.Minute),
		KeyID:         "k1",
		Model:         "a/two",
		Provider:      "p2",
		Status:        http.StatusOK,
		GuardObserved: true,
		GuardPhase:    "output",
		GuardRail:     "hf classifier check output",
	})
	api.p.keyStats("k").record(requestRecord{
		Time:     base.Add(-2 * time.Minute),
		KeyID:    "k2",
		Model:    "b/three",
		Provider: "p1",
		Status:   http.StatusOK,
	})

	for _, tc := range []struct {
		name   string
		filter logFilter
		want   int
	}{
		{name: "errors", filter: logFilter{outcome: "error"}, want: 1},
		{name: "flagged", filter: logFilter{outcome: "flagged"}, want: 1},
		{name: "clean", filter: logFilter{outcome: "clean"}, want: 1},
		{name: "provider", filter: logFilter{provider: "p1"}, want: 2},
		{name: "model search", filter: logFilter{query: "A/T"}, want: 1},
		{name: "status search", filter: logFilter{query: "500"}, want: 1},
		{name: "query keys", filter: logFilter{query: "no-such-text", queryKeys: map[string]bool{"k2": true}}, want: 1},
		{name: "filters combine", filter: logFilter{provider: "p1", outcome: "clean"}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := api.logPage([]string{"k"}, tc.filter)
			if page.Total != tc.want || len(page.Records) != tc.want {
				t.Fatalf("total/records = %d/%d, want %d", page.Total, len(page.Records), tc.want)
			}
		})
	}
}

// TestLogFilterFrom pins the query parsing: a limit of 0 falls back to the
// page default, a negative offset is refused, an unknown outcome is refused
// rather than silently matching nothing, and query keys split.
func TestLogFilterFrom(t *testing.T) {
	parse := func(query string) (logFilter, error) {
		return logFilterFrom(httptest.NewRequest(http.MethodGet, "/api/v2/log?"+query, nil))
	}

	filter, err := parse("")
	if err != nil || filter.limit != logDefaultLimit {
		t.Fatalf("defaults = %+v,%v, want limit %d", filter, err, logDefaultLimit)
	}
	filter, err = parse("limit=0&offset=5&days=2&outcome=flagged&provider=p&q=abc&qkeys=k1,k2&tz=120")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if filter.limit != logDefaultLimit || filter.offset != 5 || filter.days != 2 ||
		filter.outcome != "flagged" || filter.provider != "p" || filter.query != "abc" ||
		filter.tzMinutes != 120 || len(filter.queryKeys) != 2 {
		t.Fatalf("filter = %+v, want every parameter read", filter)
	}
	if _, err := parse("offset=-1"); err == nil {
		t.Fatal("a negative offset was accepted")
	}
	if _, err := parse("outcome=maybe"); err == nil {
		t.Fatal("an unknown outcome was accepted")
	}
	if _, err := parse("tz=soon"); err == nil {
		t.Fatal("a non-numeric tz was accepted")
	}
	if filter, _ := parse("limit=999999"); filter.limit != logMaxLimit {
		t.Fatalf("limit = %d, want the cap %d", filter.limit, logMaxLimit)
	}
	if filter, _ := parse("outcome=all&provider=all"); filter.outcome != "" || filter.provider != "" {
		t.Fatalf("all = %+v, want no filters", filter)
	}
}

// TestLogBucketStartAlignsOnTheCallersClock proves the chart's buckets land on
// the local clock the labels are drawn against: a 6h bucket in a +2h zone
// starts at local midnight, which is 22:00 UTC the day before.
func TestLogBucketStartAlignsOnTheCallersClock(t *testing.T) {
	width := int64(6 * time.Hour / time.Millisecond)
	ts := time.Date(2026, 12, 4, 1, 30, 0, 0, time.UTC).UnixMilli()
	want := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC).UnixMilli()
	if got := logBucketStart(ts, width, 120); got != want {
		t.Fatalf("bucket start = %s, want %s", time.UnixMilli(got).UTC(), time.UnixMilli(want).UTC())
	}
}

// TestBuildLogSeries pins the chart's read: the axis spans the window with
// empty buckets kept, traffic splits by the table's row tone, percentiles are
// nearest-rank, and a failed request contributes no latency sample.
func TestBuildLogSeries(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	series := buildLogSeries(base, base.Add(2*time.Minute), []requestRecord{
		{Time: base.Add(10 * time.Second), Status: http.StatusOK, Duration: 100 * time.Millisecond, TTFT: 40 * time.Millisecond},
		{Time: base.Add(20 * time.Second), Status: http.StatusOK, Duration: 300 * time.Millisecond, TTFT: 80 * time.Millisecond},
		{Time: base.Add(30 * time.Second), Status: http.StatusInternalServerError},
	}, 0)

	if series == nil {
		t.Fatal("series is nil")
	}
	if series.Start != base.UnixMilli() || series.End != base.Add(2*time.Minute).UnixMilli() || series.BucketMs != 60_000 {
		t.Fatalf("span = %d..%d/%d, want 12:00..12:02 at a minute", series.Start, series.End, series.BucketMs)
	}
	if len(series.Traffic) != 3 {
		t.Fatalf("buckets = %d, want 3 (the quiet minute kept)", len(series.Traffic))
	}
	if got := series.Traffic[0]; got.Total != 3 || got.Clean != 2 || got.Error != 1 {
		t.Fatalf("first bucket = %+v, want 3 requests split 2 clean / 1 error", got)
	}
	if got := series.Traffic[1]; got.Total != 0 {
		t.Fatalf("quiet bucket = %+v, want empty", got)
	}
	if got := series.Performance[0].Duration; got == nil || got.Samples != 2 || got.P50 != 100 || got.P95 != 300 {
		t.Fatalf("duration = %+v, want 2 samples P50 100 P95 300", got)
	}
	if got := series.Performance[0].TTFT; got == nil || got.P50 != 40 || got.P95 != 80 {
		t.Fatalf("ttft = %+v, want P50 40 P95 80", got)
	}
	if got := series.Performance[1].Duration; got != nil {
		t.Fatalf("empty bucket duration = %+v, want none", got)
	}
}

// TestLogSummaryFoldsOneModel pins the Stopwatch's read: the model list is
// every model the scope retains, and the totals count only the named model's
// records from `since` on.
func TestLogSummaryFoldsOneModel(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := newLogAPI("k")
	api.p.keyStats("k").record(requestRecord{
		Time:             base,
		Model:            "a/one",
		Status:           http.StatusOK,
		PromptTokens:     100,
		CompletionTokens: 20,
		ReasoningTokens:  10,
		Cost:             0.01,
	})
	api.p.keyStats("k").record(requestRecord{
		Time:             base.Add(5 * time.Minute),
		Model:            "b/two",
		Status:           http.StatusOK,
		PromptTokens:     900,
		CompletionTokens: 90,
		Cost:             0.5,
	})
	api.p.keyStats("k").record(requestRecord{
		Time:             base.Add(-time.Minute),
		Model:            "a/one",
		Status:           http.StatusOK,
		PromptTokens:     500,
		CompletionTokens: 500,
	})

	summary := api.logSummary([]string{"k"}, "a/one", base)
	if len(summary.Models) != 2 || summary.Models[0] != "a/one" || summary.Models[1] != "b/two" {
		t.Fatalf("models = %v, want both models sorted", summary.Models)
	}
	if summary.Totals.Requests != 1 {
		t.Fatalf("requests = %d, want the one record since the start", summary.Totals.Requests)
	}
	want := apiLogTotals{Requests: 1, Cost: 0.01, Tokens: 120, Completion: 20, Think: 10}
	if summary.Totals != want {
		t.Fatalf("totals = %+v, want %+v", summary.Totals, want)
	}
}
