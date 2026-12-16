package app

import "time"

// benchmarkRunLimit is the instance-wide cap on whole-model benchmark jobs in
// flight — the dashboard's "Test all". A single-provider test is neither counted
// nor limited: it measures one endpoint, not every provider of a model.
const benchmarkRunLimit = 5

// benchmarkModelCooldown is how long a model must wait after a whole-model
// benchmark settled before another "Test all" may start for it, whoever owns the
// run. It is measured from the finish, not the start: a run can take minutes, and
// a cooldown that elapsed while it was still running would never apply.
const benchmarkModelCooldown = 10 * time.Second

// benchmarkGateLocked reports the refusal for a "Test all" submission, if any; a
// zero status means it may start. The limits are instance-wide because the
// measurement is taken with the instance key and its result is shared. A
// single-provider test never reaches this gate, so it is not capped. Callers
// hold a.mu.
func (a *managementAPI) benchmarkGateLocked(model string, now time.Time) (status int, message string, retryAfter time.Duration) {
	for _, job := range a.jobs {
		if job.Status == "running" && job.Kind == "benchmarks" && job.Provider == "" &&
			a.jobRealModel(job) == model {
			return 409, "another benchmark is already measuring this model", 0
		}
	}
	if wait := a.benchmarkCooldownRemainingLocked(model, now); wait > 0 {
		return 429, "this model was benchmarked moments ago; try again shortly", wait
	}
	if a.benchmarkAllRunsLocked() >= benchmarkRunLimit {
		return 429, "too many benchmark runs are in progress", 0
	}
	return 0, "", 0
}

// benchmarkAllRunsLocked counts the whole-model benchmark jobs in flight,
// whoever owns them. Single-provider tests are not counted, so they cannot fill
// the slots a "Test all" needs. Callers hold a.mu.
func (a *managementAPI) benchmarkAllRunsLocked() int {
	running := 0
	for _, job := range a.jobs {
		if job.Status == "running" && job.Kind == "benchmarks" && job.Provider == "" {
			running++
		}
	}
	return running
}

// benchmarkCooldownRemainingLocked reports how long the model must still wait
// before another whole-model benchmark may start, dropping the entry once it has
// elapsed. Callers hold a.mu.
func (a *managementAPI) benchmarkCooldownRemainingLocked(model string, now time.Time) time.Duration {
	until, ok := a.benchmarkCooldownUntil[model]
	if !ok {
		return 0
	}
	if now.Before(until) {
		return until.Sub(now)
	}
	delete(a.benchmarkCooldownUntil, model)
	return 0
}

// recordBenchmarkCooldownLocked starts the model's cooldown from the moment the
// run settled. Callers hold a.mu.
func (a *managementAPI) recordBenchmarkCooldownLocked(model string, now time.Time) {
	if a.benchmarkCooldownUntil == nil {
		a.benchmarkCooldownUntil = make(map[string]time.Time)
	}
	a.benchmarkCooldownUntil[model] = now.Add(benchmarkModelCooldown)
}
