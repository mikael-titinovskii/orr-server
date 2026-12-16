package app

import (
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// wholeModelRuns builds one running whole-model benchmark per model, all owned
// by the same key, for exercising the instance-wide cap.
func wholeModelRuns(models ...string) []apiJob {
	jobs := make([]apiJob, 0, len(models))
	for i, model := range models {
		jobs = append(jobs, apiJob{ID: strconv.Itoa(i), Kind: "benchmarks", Model: model, KeyID: "k-one", Status: "running"})
	}
	return jobs
}

// TestBenchmarkGateCapsWholeModelRuns pins the instance-wide concurrency limit:
// a "Test all" may start while fewer than benchmarkRunLimit whole-model runs are
// in flight and is refused with 429 once the cap is reached. Single-provider
// tests consume no slot, and finished jobs and refreshes do not count.
func TestBenchmarkGateCapsWholeModelRuns(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	full := &managementAPI{jobs: wholeModelRuns("m/1", "m/2", "m/3", "m/4", "m/5")}
	if status, _, _ := full.benchmarkGateLocked("a/b", now); status != 429 {
		t.Fatalf("status = %d with %d whole-model runs in flight, want 429", status, benchmarkRunLimit)
	}

	full.jobs[0].Status = "succeeded"
	if status, _, _ := full.benchmarkGateLocked("a/b", now); status != 0 {
		t.Fatalf("status = %d with a finished job, want it not to count", status)
	}

	providerTests := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", Provider: "p1", Status: "running"},
		{ID: "2", Kind: "benchmarks", Model: "a/b", Provider: "p2", Status: "running"},
		{ID: "3", Kind: "refresh", Model: "a/b", Status: "running"},
	}}
	if status, _, _ := providerTests.benchmarkGateLocked("a/b", now); status != 0 {
		t.Fatalf("status = %d with provider tests and a refresh running, want them not to count", status)
	}
}

// TestBenchmarkGateOneWholeModelRunPerModel pins the cross-tenant collision: a
// whole-model run blocks another one for the same model whoever owns it, while a
// single-provider test for that model is not a collision.
func TestBenchmarkGateOneWholeModelRunPerModel(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", KeyID: "one", Status: "running"},
	}}

	if status, _, _ := api.benchmarkGateLocked("a/b", now); status != 409 {
		t.Fatalf("status = %d while another key's run is in flight, want 409", status)
	}
	if status, _, _ := api.benchmarkGateLocked("c/d", now); status != 0 {
		t.Fatalf("status = %d for another model, want 0", status)
	}

	providerTest := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", Provider: "p1", KeyID: "one", Status: "running"},
	}}
	if status, _, _ := providerTest.benchmarkGateLocked("a/b", now); status != 0 {
		t.Fatalf("status = %d with only a provider test in flight, want 0", status)
	}
}

// TestBenchmarkGateCooldown pins the per-model wait: it runs from the settle
// time and refuses the next "Test all" with 429 and a Retry-After. The entry is
// dropped once it has elapsed.
func TestBenchmarkGateCooldown(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	api := &managementAPI{}
	api.recordBenchmarkCooldownLocked("a/b", now)

	if wait := api.benchmarkCooldownRemainingLocked("a/b", now.Add(4*time.Second)); wait != 6*time.Second {
		t.Fatalf("remaining = %v, want 6s", wait)
	}
	status, _, retryAfter := api.benchmarkGateLocked("a/b", now.Add(4*time.Second))
	if status != 429 {
		t.Fatalf("status = %d while cooling down, want 429", status)
	}
	if retryAfter != 6*time.Second {
		t.Fatalf("retryAfter = %v, want 6s", retryAfter)
	}
	if status, _, _ := api.benchmarkGateLocked("a/b", now.Add(benchmarkModelCooldown)); status != 0 {
		t.Fatalf("status = %d at the end of the cooldown, want 0", status)
	}
	if _, ok := api.benchmarkCooldownUntil["a/b"]; ok {
		t.Fatal("the elapsed cooldown was not dropped")
	}
}

// TestSubmitAppliesBenchmarkLimits pins the wiring: a refused "Test all" answers
// the gate's status and creates no job. Only refusal paths are exercised, since
// an accepted submit starts the real runner.
func TestSubmitAppliesBenchmarkLimits(t *testing.T) {
	busy := &managementAPI{jobs: wholeModelRuns("m/1", "m/2", "m/3", "m/4", "m/5")}
	w := httptest.NewRecorder()
	busy.submit(w, "k-two", "a/b", "benchmarks", "")
	if w.Code != 429 {
		t.Fatalf("status = %d with every run slot taken, want 429", w.Code)
	}
	if len(busy.jobs) != benchmarkRunLimit {
		t.Fatalf("jobs = %d after a refused submit, want %d", len(busy.jobs), benchmarkRunLimit)
	}

	other := &managementAPI{jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: "a/b", KeyID: "k-one", Status: "running"},
	}}
	w = httptest.NewRecorder()
	other.submit(w, "k-two", "a/b", "benchmarks", "")
	if w.Code != 409 {
		t.Fatalf("status = %d for another key's whole-model run, want 409", w.Code)
	}
	if len(other.jobs) != 1 {
		t.Fatalf("jobs = %d after a refused submit, want 1", len(other.jobs))
	}

	cooling := &managementAPI{}
	cooling.recordBenchmarkCooldownLocked("a/b", time.Now())
	w = httptest.NewRecorder()
	cooling.submit(w, "k-two", "a/b", "benchmarks", "")
	if w.Code != 429 {
		t.Fatalf("status = %d while the model is cooling down, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("a cooldown refusal carries no Retry-After")
	}

	// A repeat of the key's own running job is answered with that job even while
	// the model is cooling down, so a retried submit is not mistaken for abuse.
	dup := &managementAPI{jobs: []apiJob{
		{ID: "9", Kind: "benchmarks", Model: "a/b", KeyID: "k-two", Status: "running"},
	}}
	dup.recordBenchmarkCooldownLocked("a/b", time.Now())
	w = httptest.NewRecorder()
	dup.submit(w, "k-two", "a/b", "benchmarks", "")
	if w.Code != 202 || w.Header().Get("Location") != "/api/v2/jobs/9" {
		t.Fatalf("duplicate submit = %d %q, want 202 /api/v2/jobs/9", w.Code, w.Header().Get("Location"))
	}
}

// TestBenchmarkGateKeysAliasToBaseModel pins that a benchmark started through a
// virtual alias shares the base model's slot and cooldown instead of pinging the
// same providers twice.
func TestBenchmarkGateKeysAliasToBaseModel(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cfg := testConfig("https://upstream.test/api/v1")
	const (
		key   = "k-one"
		base  = "deepseek/deepseek-chat"
		alias = "orr/ds-alias"
	)
	cfg.Models[base] = providerConfig{Order: []string{"p1"}}
	p := newTestProxy(t, cfg)
	p.claimed[key] = true
	p.keyStats(key).setVirtualModel(virtualModel{Model: alias, Base: base})
	api := &managementAPI{p: p, jobs: []apiJob{
		{ID: "1", Kind: "benchmarks", Model: alias, RealModel: base, KeyID: key, Status: "running"},
	}}

	if status, _, _ := api.benchmarkGateLocked(base, now); status != 409 {
		t.Fatalf("benchmarkGateLocked(base) = %d while alias run active, want 409", status)
	}

	w := httptest.NewRecorder()
	api.submit(w, key, base, "benchmarks", "")
	if w.Code != 409 {
		t.Fatalf("submit(base) = %d while alias run active, want 409", w.Code)
	}

	// A job's captured base identity survives an alias deleted mid-run.
	p.keyStats(key).deleteVirtualModel(alias)
	if status, _, _ := api.benchmarkGateLocked(base, now); status != 409 {
		t.Fatalf("benchmarkGateLocked(base) = %d after alias deletion, want 409", status)
	}
	if all, _ := api.benchmarkRunning(base); !all {
		t.Fatal("whole-model job stopped reporting after alias deletion")
	}
	cooling := &managementAPI{p: p}
	cooling.recordBenchmarkCooldownLocked(api.jobRealModel(api.jobs[0]), now)
	if status, _, _ := cooling.benchmarkGateLocked(base, now.Add(4*time.Second)); status != 429 {
		t.Fatalf("benchmarkGateLocked(base) = %d during alias cooldown, want 429", status)
	}
}
