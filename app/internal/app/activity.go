package app

import (
	"sort"
	"time"
)

// Which models are in play. This is what the dashboard's model tabs are built
// from, and the React client shows the same list as a row of model chips, so the
// rule lives here rather than inside either view.

// activeModelWindow is how long a model with no completed requests stays in the
// list.
const activeModelWindow = 10 * time.Minute

// requestFinishedAt is when record's request completed. Time is the start and
// Duration carries the round trip, so a stream that outlived the active window
// still dates its activity by the moment it finished.
func requestFinishedAt(record requestRecord) time.Time {
	return record.Time.Add(record.Duration)
}

// activeModels returns models with a request that finished within the window,
// ordered by most recent activity first. Benchmark pings are orr's own probes,
// not requests the user sent, so a cold start that measures every configured
// model must not fill the list with models nothing asked for.
func activeModels(snap statsSnapshot, now time.Time) []string {
	seen := make(map[string]time.Time)
	cutoff := now.Add(-activeModelWindow)
	for _, record := range snap.Records {
		finished := requestFinishedAt(record)
		if record.Model == "" || record.Benchmark || finished.Before(cutoff) {
			continue
		}
		if last, ok := seen[record.Model]; !ok || finished.After(last) {
			seen[record.Model] = finished
		}
	}
	models := make([]string, 0, len(seen))
	for model := range seen {
		models = append(models, model)
	}
	sort.Slice(models, func(i, j int) bool { return seen[models[i]].After(seen[models[j]]) })
	return models
}

// activeModelActivity is activeModels with what each entry earned over the same
// window: how many requests, and when the last one finished.
type modelActivity struct {
	Model    string
	Requests int
	Last     time.Time
}

func activeModelActivity(snap statsSnapshot, now time.Time) []modelActivity {
	counts := make(map[string]int)
	last := make(map[string]time.Time)
	cutoff := now.Add(-activeModelWindow)
	for _, record := range snap.Records {
		finished := requestFinishedAt(record)
		if record.Model == "" || record.Benchmark || finished.Before(cutoff) {
			continue
		}
		counts[record.Model]++
		if previous, ok := last[record.Model]; !ok || finished.After(previous) {
			last[record.Model] = finished
		}
	}
	entries := make([]modelActivity, 0, len(counts))
	for model, count := range counts {
		entries = append(entries, modelActivity{Model: model, Requests: count, Last: last[model]})
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].Last.Equal(entries[j].Last) {
			return entries[i].Last.After(entries[j].Last)
		}
		return entries[i].Model < entries[j].Model
	})
	return entries
}
