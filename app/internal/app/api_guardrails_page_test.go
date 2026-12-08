package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func pageTestEvents() []guardrailEvent {
	base := time.Date(2026, 12, 4, 11, 0, 0, 0, time.Local)
	return []guardrailEvent{
		{Time: base, Action: "blocked", Phase: "input", Rail: "rules:input.unicode_tags", Model: "a/one", ID: "aa11"},
		{Time: base.Add(-time.Minute), Action: "observed", Phase: "tool_result", Rail: "secrets:secrets.private-key", Model: "a/two", ID: "bb22"},
		{Time: base.Add(-2 * time.Minute), Action: "blocked", Phase: "tool_result", Rail: "secrets:secrets.private-key", Model: "b/three", ID: "cc33"},
		{Time: base.Add(-3 * time.Minute), Action: "observed", Phase: "output", Rail: "rules:output.markup_injection", Model: "b/four", ID: "dd44"},
	}
}

// TestGuardrailPageNarrowsAndSlices pins the view's read: filters narrow the
// newest-first list, offset/limit take the requested page, and total reports
// every match rather than the page size.
func TestGuardrailPageNarrowsAndSlices(t *testing.T) {
	events := pageTestEvents()
	for _, tc := range []struct {
		name   string
		filter guardrailFilter
		want   []string
		total  int
	}{
		{
			name:   "first page",
			filter: guardrailFilter{limit: 2},
			want:   []string{"aa11", "bb22"},
			total:  4,
		},
		{
			name:   "second page",
			filter: guardrailFilter{limit: 2, offset: 2},
			want:   []string{"cc33", "dd44"},
			total:  4,
		},
		{
			name:   "offset past the end",
			filter: guardrailFilter{limit: 2, offset: 9},
			want:   nil,
			total:  4,
		},
		{
			name:   "blocked only",
			filter: guardrailFilter{limit: 10, action: "blocked"},
			want:   []string{"aa11", "cc33"},
			total:  2,
		},
		{
			name:   "tool results only",
			filter: guardrailFilter{limit: 10, phase: "tool_result"},
			want:   []string{"bb22", "cc33"},
			total:  2,
		},
		{
			name:   "search by rule",
			filter: guardrailFilter{limit: 10, query: "secrets"},
			want:   []string{"bb22", "cc33"},
			total:  2,
		},
		{
			name:   "search is case-insensitive and reads the model",
			filter: guardrailFilter{limit: 10, query: "B/THREE"},
			want:   []string{"cc33"},
			total:  1,
		},
		{
			name:   "search by fingerprint",
			filter: guardrailFilter{limit: 10, query: "dd44"},
			want:   []string{"dd44"},
			total:  1,
		},
		{
			name:   "filters combine",
			filter: guardrailFilter{limit: 10, action: "blocked", phase: "tool_result", query: "secrets"},
			want:   []string{"cc33"},
			total:  1,
		},
		{
			name:   "no match",
			filter: guardrailFilter{limit: 10, query: "nothing"},
			want:   nil,
			total:  0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, total := guardrailPage(events, tc.filter)
			if total != tc.total {
				t.Fatalf("total = %d, want %d", total, tc.total)
			}
			if len(page) != len(tc.want) {
				t.Fatalf("page = %+v, want %v", page, tc.want)
			}
			for i, want := range tc.want {
				if page[i].ID != want {
					t.Fatalf("page[%d].ID = %q, want %q", i, page[i].ID, want)
				}
			}
			if page == nil {
				t.Fatal("page is nil; an empty page must marshal as [] not null")
			}
		})
	}
}

// TestGuardrailFilterFrom pins the query parameters: defaults, "all", the cap,
// and the values refused rather than silently matching nothing.
func TestGuardrailFilterFrom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		query   string
		want    guardrailFilter
		wantErr bool
	}{
		{name: "defaults", want: guardrailFilter{limit: guardrailDefaultLimit}},
		{name: "all means none", query: "action=all&phase=all", want: guardrailFilter{limit: guardrailDefaultLimit}},
		{name: "page and filters", query: "limit=25&offset=50&q=secrets&action=blocked&phase=tool_result", want: guardrailFilter{limit: 25, offset: 50, query: "secrets", action: "blocked", phase: "tool_result"}},
		{name: "limit zero uses the default", query: "limit=0", want: guardrailFilter{limit: guardrailDefaultLimit}},
		{name: "limit is capped", query: "limit=5000", want: guardrailFilter{limit: guardrailMaxLimit}},
		{name: "negative limit", query: "limit=-1", wantErr: true},
		{name: "bad limit", query: "limit=ten", wantErr: true},
		{name: "negative offset", query: "offset=-1", wantErr: true},
		{name: "unknown action", query: "action=maybe", wantErr: true},
		{name: "unknown phase", query: "phase=somewhere", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v2/guardrails?"+tc.query, nil)
			got, err := guardrailFilterFrom(r)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("filter = %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("filter = %+v, want %+v", got, tc.want)
			}
		})
	}
}
