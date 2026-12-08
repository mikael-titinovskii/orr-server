package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newLogAPI builds the smallest API the log reads touch: an empty stats set and
// the keys the test pretends the instance has claimed.
func newLogAPI(keys ...string) *managementAPI {
	claimed := make(map[string]bool, len(keys))
	for _, key := range keys {
		claimed[key] = true
	}
	p := &proxy{cfg: config{}, now: time.Now, stats: newStats(), claimed: claimed}
	p.scopes = newStatsSet(p.stats)
	return &managementAPI{p: p}
}

// TestLogRecordCarriesTheInfractionID proves a log row can be matched to the
// verdict on the Guardrails page by its fingerprint, which is the id an allow
// window names.
func TestLogRecordCarriesTheInfractionID(t *testing.T) {
	api := newScopeAPI()
	api.p.stats.record(requestRecord{
		Time:         time.Now(),
		Status:       http.StatusForbidden,
		GuardPhase:   "tool_result",
		GuardRail:    "rules:input.unicode_tags",
		GuardFP:      "e9208f07607b690c",
		GuardBlocked: true,
	})
	rows := api.logPage([]string{"k"}, logFilter{}).Records
	if len(rows) != 1 || rows[0].FP != "e9208f07607b690c" {
		t.Fatalf("rows = %+v, want the fingerprint", rows)
	}
}

// TestLogRecordDateIsTheLocalDayOfTime proves the Date and Time cells are read
// off one clock: the day is the local calendar day the time falls on, so the
// two columns cannot disagree across midnight.
func TestLogRecordDateIsTheLocalDayOfTime(t *testing.T) {
	at := time.Date(2026, 12, 3, 23, 55, 0, 0, time.Local)
	api := newScopeAPI()
	api.p.stats.record(requestRecord{Time: at, Status: http.StatusOK})

	rows := api.logPage([]string{"k"}, logFilter{}).Records
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	if want := "2026-12-03 W49"; rows[0].Date != want {
		t.Fatalf("date = %q, want %q", rows[0].Date, want)
	}
	if want := at.Local().Format("15:04:05"); rows[0].Time != want {
		t.Fatalf("time = %q, want %q", rows[0].Time, want)
	}
}

// TestLogDateCarriesTheISOWeekNumber pins the Date cell to ISO weeks, which
// follow the working week and can belong to the previous year at a boundary.
func TestLogDateCarriesTheISOWeekNumber(t *testing.T) {
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local), "2026-12-04 W49"},
		{time.Date(2027, 1, 1, 12, 0, 0, 0, time.Local), "2027-01-01 W53"},
	} {
		if got := logDate(tc.at); got != tc.want {
			t.Fatalf("logDate(%s) = %q, want %q", tc.at.Format("2006-01-02"), got, tc.want)
		}
	}
}

// TestMergedLogOrdersEveryKeysRecordsNewestFirst proves the combined view is one
// timeline: each key's retained slice is chronological, and the merge orders
// them by the full timestamp rather than by key.
func TestMergedLogOrdersEveryKeysRecordsNewestFirst(t *testing.T) {
	now := time.Now()
	api := newLogAPI("a", "b")
	api.p.keyStats("a").record(requestRecord{KeyID: "a", Time: now.Add(-2 * time.Minute), Model: "old", Status: http.StatusOK})
	api.p.keyStats("b").record(requestRecord{KeyID: "b", Time: now.Add(-time.Minute), Model: "middle", Status: http.StatusOK})
	api.p.keyStats("a").record(requestRecord{KeyID: "a", Time: now, Model: "new", Status: http.StatusOK})

	rows := api.logPage([]string{"a", "b"}, logFilter{}).Records
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row.Model)
	}
	if strings.Join(got, ",") != "new,middle,old" {
		t.Fatalf("order = %v, want new,middle,old", got)
	}
	if rows[0].Key != "a" || rows[1].Key != "b" || rows[2].Key != "a" {
		t.Fatalf("keys = %q,%q,%q, want each row to carry its own key", rows[0].Key, rows[1].Key, rows[2].Key)
	}

	limited := api.logPage([]string{"a", "b"}, logFilter{limit: 2}).Records
	if len(limited) != 2 || limited[0].Model != "new" || limited[1].Model != "middle" {
		t.Fatalf("limited = %+v, want the two newest", limited)
	}
}

// TestLogScopesTenancy pins what a log read may cover: no key covers nothing, a
// key the caller does not own is refused, and the combined "all" needs a
// signed-in user with a database, neither of which a hermetic test has.
func TestLogScopesTenancy(t *testing.T) {
	api := newLogAPI("a")

	scopes, ok := api.logScopes(httptest.NewRequest(http.MethodGet, "/api/v2/log", nil))
	if !ok || len(scopes) != 0 {
		t.Fatalf("empty key = %v,%v, want no scope and no error", scopes, ok)
	}
	if _, ok := api.logScopes(httptest.NewRequest(http.MethodGet, "/api/v2/log?key="+allKeysParam, nil)); ok {
		t.Fatal("the combined log was accepted without a session")
	}
	if _, ok := api.logScopes(httptest.NewRequest(http.MethodGet, "/api/v2/log?key=unknown", nil)); ok {
		t.Fatal("an unowned key was accepted")
	}
}
