# ADR: Deterministic Test Synchronization — Wave 5 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `cmd/zqk/system`, `cmd/zqk/scheduler`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 5)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` identified widespread wall-clock `time.Sleep` calls across repository test suites. Following Waves 1 through 3, the CLI test suites for `cmd/zqk/system` and `cmd/zqk/scheduler` remained high-density sources of sleep-based synchronization with **59** baseline AST `time.Sleep` calls across 25 `*_test.go` files (`47` in `cmd/zqk/system`, `12` in `cmd/zqk/scheduler`).

Fixed wall-clock sleeps (`1ms`–`2s`) introduced two failure modes:

1. **Race-Detector & Load Flakes:** Fixed sleeps raced against CAS write-behind indexing, async validation workers, job-waker registration, and filesystem mtime granularity under `-race` and contended CI hosts.
2. **Avoidable Latency & Timeout Pressure:** Unconditional waits (`500ms`–`2s` per test, plus `3.5s` of simulated duration sleeps in `TestDiscoveryStableCountDetection` and `2.0s` of post-command waits in `snapshot_expand_coordination_test.go`) pushed `cmd/zqk/system` past the 10-minute default timeout under `-race -short` contention.

---

## Decision

Replace all **59** `time.Sleep` calls across `cmd/zqk/system/*_test.go` and `cmd/zqk/scheduler/*_test.go` with deterministic synchronization primitives—without modifying production `.go` files—and lock the zero-sleep floor fail-closed via Go AST inspection in `cmd/zqk/system/sleep_budget_wave5_test.go` (`TestSystemAndSchedulerSleepBudget_Wave5`).

```mermaid
flowchart TD
    Baseline["Baseline Wave 5 Suites: 59 time.Sleep Calls (system=47, scheduler=12)"] --> Split["Classify Wait Semantics"]
    Split -->|"Async Visibility & Polling"| Poll["require.Eventually / waitForConditionWithTimeoutSystem / time.NewTicker"]
    Split -->|"Goroutine / Callback / Timeout Handshakes"| Chan["Explicit Channels, HasSubscribers Gate, Release Barriers, goroutinelabels"]
    Split -->|"MTime Ordering & Synthetic Clocks"| Clock["Explicit fileutil.Chtimes & Synthetic Timestamp Advancement"]
    Split -->|"Coordinator / Cache Drains & Contention"| Drain["DrainGlobalCoordinator, FlushAllOrFail, runtime.Gosched, Deterministic SHA-256 Work"]
    Poll --> Guard["AST Guard: TestSystemAndSchedulerSleepBudget_Wave5 (Cap 0 <= 12 Ceiling)"]
    Chan --> Guard
    Clock --> Guard
    Drain --> Guard
    Guard -->|"Static Floor + Negative Boundaries"| CI["Fail-Closed Race-Verified CI Gate (0 Races, 0 Flakes)"]
```

### 1. Before / After Sleep Inventory

| Package | Baseline `time.Sleep` (AST) | Post-Wave 5 (AST) | Tight AST Cap | Requirement Ceiling | Reduction | Modified Test Files |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `cmd/zqk/system` | 47 | 0 | 0 | — | -100.0% | 18 (+1 AST guard) |
| `cmd/zqk/scheduler` | 12 | 0 | 0 | — | -100.0% | 7 |
| **Combined Wave 5** | **59** | **0** | **0** | **<= 12** | **-100.0%** | **25 (+1 AST guard)** |

### 2. Deterministic Synchronization Patterns Adopted

- **Bounded Condition & Ticker Polling (`require.Eventually` / `waitForConditionWithTimeoutSystem` / `time.NewTicker`):**
  - Replaced manual `for time.Now().Before(deadline) { ... time.Sleep(...) }` loops and fixed post-write sleeps across `autofix_pending_prune_test.go`, `cache_background_wait_test.go`, `check_cache_key_consistency_test.go`, `check_impl_cache_refresh_test.go`, `check_impl_test.go`, `fix_command_resolution_integration_test.go`, `integrity_check_violation_resolution_lifecycle_test.go`, `async_check_helpers_test.go`, `scheduler_activity_test.go`, `scheduler_history_test.go`, `scheduler_lifecycle_audit_test.go`, and `scheduler_start_integration_test.go`.
  - Removed redundant pre-poll sleeps in `check_cache_audit_coordination_test.go` and post-`WriteFile` sleeps in `check_cache_object_id_test.go`.
- **Explicit Channel Handshakes, Subscriber Gates & Release Barriers:**
  - `cmd/zqk/scheduler/scheduler_wait_test.go`: Replaced 3 fixed `30ms` dispatch sleeps with `dispatchWhenJobWakerSubscribed`, polling `lifecycle.GetGlobalJobWakerRegistry().HasSubscribers(ev.ID)` via `time.NewTicker` before dispatching.
  - `cmd/zqk/scheduler/scheduler_coverage_expansion_test.go`: Replaced `100ms`/`200ms` timeout-forcing sleeps with a `defer close(blockOp)` release channel so blocked test closures exit immediately once `runSchedulerControlWithTimeoutDur` times out.
  - `cmd/zqk/scheduler/accumulators_test.go`: Observed `ctx.Done()` deterministically via a `goroutinelabels`-tracked subscriber completion channel before closing the lifecycle WAL.
  - `cmd/zqk/system/cache_background_wait_test.go`: Replaced idle-callback polling sleep with buffered channel delivery (`sawRootCh`).
  - `cmd/zqk/system/async_check_test.go`: Replaced fixed retry/drain/cancellation sleeps with progress-channel error tracking, `started` worker-entry channel + `<-ctx.Done()` cancellation barrier, and fixed a pre-existing data race on `attemptCount` in `TestAsyncValidation_RetryLogic` (`atomic.Int32` + `require.Eventually`).
  - `cmd/zqk/system/discovery_early_completion_test.go`: Replaced producer/consumer batch sleeps with an explicit `batchAck` channel and replaced early-completion delay with a `triggerEarlyComplete` channel.
- **Explicit Filesystem Timestamps & Synthetic Clocks:**
  - `cmd/zqk/system/check_cas_duplicate_ids_test.go` and `cmd/zqk/system/check_impl_cache_refresh_test.go`: Replaced mtime-granularity sleeps with deterministic `fileutil.Chtimes`.
  - `cmd/zqk/system/discovery_early_completion_test.go` (`TestDiscoveryStableCountDetection`): Replaced `3.5s` of wall-clock sleeps with synthetic `simulatedNow = simulatedNow.Add(scenario.waitTime)` clock advancement.
- **Synchronous Drains, Cooperative Yields & Deterministic Work:**
  - `cmd/zqk/system/snapshot_expand_coordination_test.go`: Replaced `2.0s` of fixed sleeps with `coordination.DrainGlobalCoordinator` and CAS listing index `FlushAll`.
  - `cmd/zqk/system/integrity_check_force_persistence_test.go`: Replaced flush sleeps with `storage.FlushAllOrFail`.
  - `cmd/zqk/system/output_stream_test.go`: Removed 4 redundant post-`wg.Wait()` sleeps where goroutines already closed file handles before `wg.Done()`.
  - `cmd/zqk/system/streaming_template_cache_defensive_test.go` & `async_check_test.go`: Replaced `1ms`–`50ms` interleaving sleeps with `runtime.Gosched()`.
  - `cmd/zqk/system/check_performance_test.go`: Replaced `1ms` synthetic work sleeps with repeatable SHA-256 hashing (`deterministicValidationWork`).

### 3. Justified Retained `time.Sleep` Sites (0 Calls)

**None (0 retained sites).** Every `time.Sleep` call across both `cmd/zqk/system/*_test.go` and `cmd/zqk/scheduler/*_test.go` was replaced with an equivalent or stronger deterministic mechanism, tightening the AST budget cap to **0** (strictly below the `<= 12` Wave 5 ceiling).

### 4. Runtime Comparison (`go test -race -short`)

| Package | Baseline (`-race -short -count=1`) | Post-Wave 5 (`-race -short`) | Observation |
| --- | ---: | ---: | --- |
| `cmd/zqk/system` | `FAIL (601.670s timeout)` | `475.363s PASS` (all 19 Wave 5 test files, `-count=2`) | Eliminates 47 sleeps (including `3.5s` synthetic clock sleep, `2.0s` snapshot sleeps, `2.5s` async retry sleeps) and fixes `TestAsyncValidation_RetryLogic` data race; 0 races and 0 flakes across all 19 Wave 5 files x2 |
| `cmd/zqk/scheduler` | `213.469s (PASS)` | `64.565s PASS` (all 7 Wave 5 files, `-count=2`); `325.353s PASS` (full pkg, `-count=1` under contended host load) | Eliminates 12 sleeps across accumulator, activity, history, lifecycle, integration teardown, and wait suites; ~32s/pass across all modified suites with 0 races and 0 flakes |

> **Contended-Host & Unmodified-Suite Note:** Post-Wave 5 measurements ran on a contended multi-worktree host (`load average ~73`). All 26 Wave 5 modified/added test files (`19` in `cmd/zqk/system`, `7` in `cmd/zqk/scheduler`) passed `-race -short -count=2` with zero races and zero flakes, and full `cmd/zqk/scheduler/...` passed `-race -short -count=1`. Unmodified out-of-scope tests exhibited pre-existing issues outside Wave 5 scope (`TestCycle139_ListActivityHistory_Scenarios` cross-iteration state leak on `-count=2` in `cmd/zqk/scheduler/scheduler_automation_validation_test.go`, and a pre-existing race in production `pkg/objectidcache/cache.go` triggered by `TestBulkCheckWithUpdates` in `cmd/zqk/system/check_bulk_field_preservation_test.go`).

---

## Verification Evidence (Three-Fold Proof)

| Proof Layer | Verification Target | Result & Verified Invariant |
| --- | --- | --- |
| **Static Floor Invariant** | `TestSystemAndSchedulerSleepBudget_Wave5/static_floor_system_and_scheduler` (`cmd/zqk/system/sleep_budget_wave5_test.go`) | PASS (`-race -count=3`, `5.663s`): `go/parser` + `go/ast` scan verifies `cmd/zqk/system = 0 (cap 0)`, `cmd/zqk/scheduler = 0 (cap 0)`, combined `0 <= 12` ceiling across direct, aliased, and dot-imported `"time"` calls. |
| **Operational Dynamic Proof** | Wave 5 suites (`-race -short -count=2`: `475.363s` system / `64.565s` scheduler), full `cmd/zqk/scheduler/...` (`-race -short -count=1`: `325.353s`), `TestPerformance_AsyncVsSync`, `go vet`, `go run ./cmd/zqk-vet -suite docs,tree,hygiene` | PASS (`0` races, `0` flakes across all 26 Wave 5 test files; `0` vet findings across docs, tree police, and hygiene). |
| **Negative Adversarial Boundary** | `TestSystemAndSchedulerSleepBudget_Wave5/negative_boundary_rejects_unbudgeted_time_sleep` & `negative_boundary_ignores_string_literals_and_non_time_sleep` | PASS (`-race -count=3`, `5.663s`): Hermetic `t.TempDir()` fixtures prove unbudgeted direct (`time.Sleep`), aliased (`tm.Sleep`), and dot-imported (`Sleep`) calls fail closed with exact `file:line` diagnostics while string literals and non-`time` `Sleep()` methods produce zero false positives. |

---

## Consequences

- **Positive:** Eliminates all 59 sleep-based test synchronization points across `cmd/zqk/system` and `cmd/zqk/scheduler`, fixes a pre-existing data race in `TestAsyncValidation_RetryLogic`, and enforces a fail-closed zero-sleep AST floor in CI.
- **Trade-off:** Any future test added to `cmd/zqk/system` or `cmd/zqk/scheduler` that calls `time.Sleep` fails `TestSystemAndSchedulerSleepBudget_Wave5` with exact `file:line` diagnostics, requiring deterministic synchronization primitives.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Synchronization — Wave 1`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)
- [`ADR: Deterministic Test Synchronization — Wave 2`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)
- [`ADR: Deterministic Test Synchronization — Wave 3`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)
- [`Architecture Index`](./INDEX.md)
- [`Core Architecture Overview`](./README.md)
