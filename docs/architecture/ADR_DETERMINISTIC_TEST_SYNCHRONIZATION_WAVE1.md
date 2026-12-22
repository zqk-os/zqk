# ADR: Deterministic Test Synchronization — Wave 1 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/goroutinelabels`, `pkg/shockwave`, `pkg/ambient`, `pkg/coordination`, `pkg/concurrency`, `cmd/zqk/callback`, and `pkg/testkit/sleep_budget_wave1_test.go`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` identified 785 `time.Sleep` calls across repository test suites. Many of these calls were used as ad-hoc synchronization barriers (waiting for background goroutine startup, asynchronous callback delivery, event pipeline drains, mutex contention, or graceful shutdown) rather than testing genuine elapsed-time semantics.

Sleep-based test synchronization introduces two coupled failure modes:

1. **Intermittent CI flakes under load:** Fixed sleeps (10ms–100ms) expire prematurely when tests run concurrently under `-race` or heavily loaded CI runners, causing false-negative failures.
2. **Artificial test latency:** Over-provisioned sleeps (100ms–1200ms) stall test suites even when the underlying state transition completes in microseconds.

Because eliminating all 785 sites spans unrelated subsystems (`pkg/scheduler`, `pkg/mcp`, `pkg/storage`, IPC, and CLI packages), remediation is executed in incremental, AST-guarded waves. Wave 1 targets six core concurrency, event-mesh, and callback packages containing 151 `time.Sleep` calls at baseline.

---

## Decision

### 1. Replace Synchronization Sleeps with Deterministic Primitives

Across all six Wave 1 packages, every synchronization `time.Sleep` call is replaced using the strongest deterministic primitive available without weakening any assertion or altering production semantics:

- **Explicit readiness & completion handshakes (`chan struct{}`, buffered result channels, `sync.WaitGroup`):** Goroutine startup, callback/error/panic dispatch, barrier entry, and worker pool drain wait on explicit channel closure or `select` with bounded safety timeouts.
- **Lifecycle/lock-state fences:** Deadlock regression tests (`pkg/goroutinelabels/pool_stop_deadlock_test.go`) verify lock acquisition via `TryLock()` + `runtime.Gosched()` instead of sleeping; condition-variable tests (`pkg/concurrency/wait_cond_context_test.go`) trigger broadcasts on the first predicate evaluation inside `WaitCondContext`; bounded worker stress loops replace wall-clock sleep durations with deterministic iteration counts and `runtime.Gosched()` yields.
- **Bounded polling (`testkit.Eventually`):** Asynchronous eventual-consistency checks (reaper lease expiry, river convergence flush, circuit-breaker cool-off recovery, outbox fill, filesystem/liveness telemetry updates) use `testkit.Eventually` from `pkg/testkit`.
- **Intentional timing sleeps preserved and documented:** The only retained `time.Sleep` calls are cases where real wall-clock elapsed duration is the exact contract under test (e.g., `WithLockTimeout` / `WithRLockTimeout` >10ms wait-log and >100ms extended-hold thresholds, `WaitGroupManager.CleanupStaleGroups` staleness age, token-bucket refill cap, read-only telemetry tick window, and leader lease renewal timestamp advancement). Each retained site carries an explicit `// Intentional timing: ...` comment.

### 2. Per-Package Wave 1 Reduction Summary

Wave 1 reduces `time.Sleep` calls across the six target packages from **151 to 12** (**92.1% reduction**, exceeding the >= 70% / <= 45 ceiling):

| Package | Before (`time.Sleep`) | After (`time.Sleep`) | Reduction | Retained Intentional Timing Calls |
| :--- | ---: | ---: | ---: | :--- |
| `pkg/goroutinelabels` | 17 | 0 | 100.0% | None |
| `pkg/shockwave` | 10 | 0 | 100.0% | None |
| `pkg/ambient` | 39 | 2 | 94.9% | Token refill cap (`backpressure_regulator_test.go:80`); read-only `stateDir` telemetry tick (`daemon_engine_integration_test.go:283`) |
| `pkg/coordination` | 25 | 0 | 100.0% | None |
| `pkg/concurrency` | 21 | 9 | 57.1% | 8 lock/rlock wait & extended-hold threshold durations (`concurrency_timeout_mutex_test.go`); 1 stale-group age check (`waitgroup_manager_test.go:88`) |
| `cmd/zqk/callback` | 39 | 1 | 97.4% | Lease renewal clock advance (`leader_election_test.go:118`) |
| **Total (Wave 1)** | **151** | **12** | **92.1%** | **12 intentional timing-only sites** |

### 3. Fail-Closed AST Sleep-Budget Regression Guard

To prevent regression back to sleep-based synchronization, [`pkg/testkit/sleep_budget_wave1_test.go`](../../pkg/testkit/sleep_budget_wave1_test.go) enforces per-package and total ceilings via `go/parser` and `go/ast`:

- **`TestWave1DeterministicSyncSleepBudget` (Static Floor):** Walks all `*_test.go` files in the six Wave 1 packages, resolves both direct `"time"` imports and aliased `"time"` imports, counts all `Sleep` call expressions, and fails closed if any package exceeds its exact Wave 1 budget (`0, 0, 2, 0, 9, 1`) or if the Wave 1 total exceeds the `45`-call ceiling.
- **`TestWave1DeterministicSyncSleepBudget_RejectsUnbudgetedSleep` (Negative Adversarial Boundary):** Synthesizes a temporary `*_test.go` file containing both direct (`time.Sleep`) and aliased (`clock.Sleep`) calls and asserts that `evaluateWave1SleepBudget` detects both call sites and returns a budget violation.

---

## Verification Evidence (Three-Fold Proof)

1. **Static Floor Invariant:**
   - `go test -race -count=1 -v -run TestWave1DeterministicSyncSleepBudget ./pkg/testkit` — PASS (`151 -> 12` total `time.Sleep` calls across the 6 Wave 1 packages, within per-package budgets and the `<= 45` ceiling).
2. **Operational Dynamic Proof:**
   - `go test -race -short -count=3 ./pkg/goroutinelabels/... ./pkg/shockwave/... ./pkg/ambient/... ./pkg/coordination/... ./pkg/concurrency/... ./cmd/zqk/callback/...` — ALL 6 packages PASS across 3 consecutive `-race` iterations with zero flakes and zero data races:
     - `pkg/goroutinelabels`: PASS (`2.446s`)
     - `pkg/shockwave`: PASS (`3.066s`)
     - `pkg/ambient`: PASS (`154.268s`)
     - `pkg/coordination`: PASS (`176.268s`)
     - `pkg/concurrency`: PASS (`92.883s`)
     - `cmd/zqk/callback`: PASS (`46.887s`)
   - `golangci-lint run ./pkg/goroutinelabels/... ./pkg/shockwave/... ./pkg/ambient/... ./pkg/coordination/... ./pkg/concurrency/... ./cmd/zqk/callback/... ./pkg/testkit/...` — `0 issues`.
3. **Negative Adversarial Boundary:**
   - `TestWave1DeterministicSyncSleepBudget_RejectsUnbudgetedSleep` — PASS (rejects unbudgeted direct and aliased `time.Sleep` additions fail-closed).
   - `zqk-vet --suite hygiene,tree_police,docs` and `scripts/open-core/check-public-release-payload.sh` — PASS.

---

## Rollout Scope & Follow-Up Waves

`F-TST-011` remains marked **Intentionally deferred** in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md) because Wave 1 covers 151 of the 785 baseline `time.Sleep` sites. Subsequent waves will apply the same deterministic synchronization patterns and AST budget guards to `pkg/scheduler`, `pkg/mcp`, `pkg/storage`, `pkg/agentfeed`, and CLI integration suites before closing `F-TST-011`.

---

## Consequences

- **Higher test determinism:** Eliminates 139 timing-sensitive synchronization sleeps across core concurrency and event packages while preserving every behavioral assertion and `-race` coverage.
- **Automated regression prevention:** Future test additions in Wave 1 packages cannot reintroduce ad-hoc `time.Sleep` synchronization without tripping `TestWave1DeterministicSyncSleepBudget`.
- **Incremental CEF burn-down:** Establishes the reusable AST guard pattern and baseline accounting for Waves 2+ of `F-TST-011`.

---

## Related Documents

- [`ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md`](./ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md)
- [`ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md`](./ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md)
- [`VERIFIABLE_DECOMPOSITION_SPINE.md`](./VERIFIABLE_DECOMPOSITION_SPINE.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
