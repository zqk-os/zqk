# ADR: Deterministic Test Synchronization — Wave 6 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/storage`, `pkg/objects`, `pkg/concurrency`, `pkg/testkit`, `pkg/testing`, `pkg/metrics`, `pkg/dispatch`, `pkg/batchaf`, `pkg/diagnostics`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 6)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` tracked 785 `time.Sleep` occurrences across repository Go test suites. After Waves 1–4 remediated core concurrency, storage/runtime, scheduler/validation, and MCP test suites, **66** AST `time.Sleep` calls remained across nine core runtime, storage, cache, metrics, dispatch, batching, diagnostics, and testing-harness packages (`pkg/storage`, `pkg/objects`, `pkg/concurrency`, `pkg/testkit`, `pkg/testing`, `pkg/metrics`, `pkg/dispatch`, `pkg/batchaf`, and `pkg/diagnostics`).

These residual sleeps introduced three problems:

1. **Silent Assertion Bypasses & Timing Flakes:** `pkg/storage/object_storage_overwrite_test.go` slept `10ms` hoping RFC3339 (1-second resolution) `updated_at` timestamps would advance, silently skipping optimistic-locking conflict assertions on ~99% of runs. Fixed `15ms`–`500ms` waits across cache buffers, signal handlers, and worker pools raced under `-race` instrumentation.
2. **Avoidable Wall-Clock Delays:** Lock-threshold tests in `pkg/concurrency`, timer tests in `pkg/storage`, cache-loader tests in `pkg/objects`, and heartbeat/async tests in `pkg/dispatch`, `pkg/metrics`, and `pkg/diagnostics` unconditionally stalled for `10ms`–`500ms` per case.
3. **Unprotected Core Packages:** Seven of the nine Wave 6 packages had no AST sleep-budget regression guard, while `pkg/storage` (cap 13) and `pkg/concurrency` (cap 9) still carried Wave 1/2 residual budgets that could be tightened significantly via clock injection and deterministic wait counters.

---

## Decision

Replace sleep-based synchronization across all nine Wave 6 core runtime packages with deterministic channels, injectable clocks, observable waiter/timer counters, explicit `fileutil.Chtimes` mtime advances, backdated timestamps, and bounded condition polling (`require.Eventually` / `testkit.Eventually`), enforced fail-closed by `pkg/quality/sleep_budget_wave6_test.go` (`TestCoreRuntimeSleepBudget_Wave6`).

### 1. Before / After Sleep Inventory

| Package | Baseline `time.Sleep` (AST) | Post-Wave 6 (AST) | AST Cap | Reduction | Notes |
| --- | ---: | ---: | ---: | ---: | --- |
| `pkg/storage` | 13 | 2 | 2 | -84.6% | Eliminated 11 of 13 Wave 2 residuals (waiter counter, empty-batch timer counter, backdated `updated_at`, direct debounce timer cancellation assertions, synchronous shutdown drains) |
| `pkg/objects` | 11 | 0 | 0 | -100.0% | `fileutil.Chtimes` mtime advancement + `require.Eventually` / synchronous `buffer.Stop()` |
| `pkg/concurrency` | 9 | 0 | 0 | -100.0% | Unexported clock-injected helpers (`withLockTimeoutClock`, `withRLockTimeoutClock`, `runInLockWithLoggerClock`, `runInRLockWithLoggerClock`) + `LastAccess` backdating |
| `pkg/testkit` | 6 | 0 | 0 | -100.0% | Poll-entry `sync.Once` handshakes, `Eventually` process reap checks, `started`/`release`/`done` leak-detector barrier |
| `pkg/testing` | 7 | 0 | 0 | -100.0% | Waiter-registration check, `started` + `runtime.Gosched()`, and first-poll `polledOnce` channel handshake |
| `pkg/metrics` | 5 | 0 | 0 | -100.0% | Race-safe `mockMetricStorage.createCh` completion signal + `require.Eventually` stream scan |
| `pkg/dispatch` | 5 | 0 | 0 | -100.0% | Deterministic `runProgressHeartbeatWithTicks` manual tick channel + `emitted`/`done` completion channels |
| `pkg/batchaf` | 5 | 0 | 0 | -100.0% | `dispatched` channel gate, `FlushCallback` / `DeadLetterCallback` signal channels |
| `pkg/diagnostics` | 5 | 0 | 0 | -100.0% | Unexported `setupSignalHandlerWithHooks` (`onCaptureDone`/`onExit`) + `require.Eventually` for pprof HTTP readiness and SIGUSR1 capture output |
| **Total (Wave 6)** | **66** | **2** | **2** | **-97.0%** | **64 AST `time.Sleep` calls removed across 26 test files** |

> Note: Raw text search initially matched two additional string literals inside Wave 1 (`pkg/testkit/sleep_budget_wave1_test.go`) and Wave 2 (`pkg/storage/sleep_budget_wave2_test.go`) negative-boundary test fixtures; Go AST inspection excludes string literals and counts exact call expressions (`66 -> 2`).

### 2. Deterministic Synchronization Primitives Adopted

- **Injectable Clocks (Zero Global Mutable State):**
  - `pkg/concurrency/timeout_mutex.go` and `pkg/concurrency/run_in_lock.go` route `WithLockTimeout`, `WithRLockTimeout`, `RunInLockWithLogger`, and `RunInRLockWithLogger` through unexported `*Clock` helpers taking `nowFn func() time.Time`. Package tests supply a local mutex-guarded `testStepClock` to verify >10ms wait-log, >10ms lock-timeout, and >100ms extended-hold branches deterministically without global state or `475ms+` of wall-clock sleeps.
- **Observable Runtime Waiter & Timer Counters:**
  - `ResourceCache.waiters` (`pkg/storage/resource_cache.go`) lets `TestResourceCache_ConcurrentRetryOnTransientFailure` wait deterministically until all 4 callers block on `cached.ready` (0.00s).
  - `HashRegistry.emptyBatchTimerFires` (`pkg/storage/hash_registry.go`, `hash_registry_save.go`) lets `TestHashRegistry_SaveWorker_TimerDrainDeadlock` wake the worker with a `5ms` batch timeout and observe the exact empty-batch timer fire before calling `Save()` (`0.02s` vs `>0.30s` sleep).
  - `TestRunProjectTestTeardown_DrainsAsyncAndDebounceTimers` directly asserts `revRefPersistTimer == nil`, `hvePersistTimer == nil`, and `isTestProjectRootUnbound(tmp)` instead of sleeping `300ms`.
- **Deterministic Hooks & Tick Drivers:**
  - `runProgressHeartbeatWithTicks` (`pkg/dispatch/run_with_progress.go`) drives all four stage/message formatting branches via explicit tick and emission channels (`0.01s`).
  - `setupSignalHandlerWithHooks` (`pkg/diagnostics/signal_handler.go`, `signal_handler_windows.go`) signals capture completion and handler goroutine exit deterministically.
- **Explicit Timestamps & Backdating:**
  - `fileutil.Chtimes` advances file modification times in `pkg/objects/lifecycle_loader_cache_test.go` and `spec_loader_cache_test.go`.
  - `TestUpdateRequiresExplicitConfirmation` and `TestConcurrentUpdatesPreventOverwrite` (`pkg/storage/object_storage_overwrite_test.go`) backdate `updated_at` by 2 seconds at creation, guaranteeing deterministic `ErrVersionConflict` optimistic-locking verification (1 succeeded, 9 failed) without sleeping.
  - `TestStreamRegistrySnapshot_RefreshCoalescesWithinInterval` backdates `lastRefresh` within the debounce window (`0.00s`), and `TestWaitGroupManager/CleanupStaleGroups` backdates `LastAccess` past the staleness threshold.
- **Bounded Polling & Callback Channels:**
  - `require.Eventually`, `testkit.Eventually`, `mockMetricStorage.createCh`, and `FlushCallback`/`DeadLetterCallback` signal channels replace all remaining polling and completion sleeps across `pkg/metrics`, `pkg/batchaf`, `pkg/objects`, `pkg/diagnostics`, `pkg/testing`, and `pkg/testkit`.

### 3. Residual Allowlist Justification (2 AST Calls)

Only **2** intentional `time.Sleep` calls remain across all nine Wave 6 packages, both in `pkg/storage`:

1. **`pkg/storage/adversarial_concurrency_test.go:129` (`time.Sleep(totalDuration)`):** `//go:build integration` stress test whose contract is to execute concurrent writers and aggregators across a bounded 2-second soak window (`totalDuration = 2 * time.Second`).
2. **`pkg/storage/object_storage_file_cas_impl_test.go:82` (`time.Sleep(50 * time.Millisecond)`):** Annotated negative-assertion window confirming that no stray second asynchronous `ListingIndexStateChangeEventCallback` goroutine is emitted after initial `project_root_set` registration (`SetProjectRoot`/`SetStorage` emit callbacks asynchronously).

### 4. Fail-Closed AST Budget & Documentation Guard

`pkg/quality/sleep_budget_wave6_test.go` (`TestCoreRuntimeSleepBudget_Wave6`) enforces the Three-Fold Proof on every CI run:

1. **Static Floor (`static_floor_wave6_packages`):** Walks all `*_test.go` files across all nine Wave 6 package trees via `go/parser` + `go/ast`, resolving direct (`time.Sleep`), aliased (`tm.Sleep`), and dot-imported (`Sleep`) invocations, and enforces exact per-package caps (`pkg/storage <= 2`, all other 8 packages `== 0`) and combined cap (`<= 2`).
2. **Negative Adversarial Boundaries:** Proves on hermetic `t.TempDir()` fixtures that injecting direct, aliased, or dot-imported `time.Sleep` calls above budget fails closed with exact `file:line` diagnostics, while ignoring string literals and non-`time` `Sleep()` symbols.
3. **Documentation Contract (`adr_documentation_contract`):** Verifies this ADR exists and is registered in `docs/architecture/INDEX.md`, `docs/architecture/README.md`, and `docs/quality/cef-follow-up-v0.15.md`, failing closed on synthetic roots missing documentation.

---

## Verification

- **AST Budget & Negative Boundaries:** `go test -race -count=2 -v ./pkg/quality -run TestCoreRuntimeSleepBudget_Wave6` — PASS (`pkg/storage=2`, remaining 8 packages `=0`; combined `2 <= 2`; all synthetic negative boundary subtests PASS).
- **8 Non-Storage Wave 6 Packages (`-race -count=2`):**
  - `go test -race -count=2 ./pkg/objects ./pkg/concurrency ./pkg/testkit ./pkg/testing ./pkg/metrics ./pkg/dispatch ./pkg/batchaf ./pkg/diagnostics` — PASS (0 flakes, 0 races across all 8 packages; `pkg/dispatch` `1.68s` for 2 runs, `pkg/batchaf` `2.07s` for 2 runs, `pkg/diagnostics` `20.89s` for 2 runs).
  - Baseline vs. post-Wave-6 `-race -short -count=1` on the 8 non-storage packages verified zero regressions (note wall-clock figures varied with concurrent multi-worktree CI load on the host, while targeted refactored tests dropped deterministically: `TestRunProgressHeartbeat` `0.01s`, `TestResourceCache_ConcurrentRetryOnTransientFailure` `0.00s`, `TestStreamRegistrySnapshot_RefreshCoalescesWithinInterval` `0.00s`, `TestHashRegistry_SaveWorker_TimerDrainDeadlock` `0.02s`, `TestHashRegistry_TimerVsContext` `0.03s`, eliminating `~2.7s` of unconditional sleeps per run).
- **`pkg/storage` Modified & Budget Suites (`-race -count=2`):**
  - All refactored `pkg/storage` suites (`TestUpdateRequiresExplicitConfirmation`, `TestConcurrentUpdatesPreventOverwrite`, `TestResourceCache_ConcurrentRetryOnTransientFailure`, `TestStreamRegistrySnapshot_*`, `TestHashRegistry_SaveWorker_TimerDrainDeadlock`, `TestHashRegistry_TimerVsContext`, `TestRunProjectTestTeardown_DrainsAsyncAndDebounceTimers`, `TestAuditEventBuffer_CoordinatorIntegration_*`, `TestWave2DeterministicSyncSleepBudget`) plus gated `ZQK_ENABLE_HASH_REGISTRY_COORDINATOR_TESTS=1` coordinator tests — PASS across 2 consecutive `-race` iterations (0 flakes, 0 races; `TestWave2DeterministicSyncSleepBudget` confirms `pkg/storage = 2 <= 13`).
- **Static & Docs Gates:**
  - `go vet ./pkg/quality ./pkg/storage ./pkg/objects ./pkg/concurrency ./pkg/testkit ./pkg/testing ./pkg/metrics ./pkg/dispatch ./pkg/batchaf ./pkg/diagnostics` — PASS (0 issues).
  - `go run ./cmd/zqk-vet -suite docs` — PASS (0 findings).
  - Pre-commit `zqk-vet --suite hygiene,tree_police` and secret scan — PASS (0 findings).

---

## Consequences

- **Positive:** Eliminates 64 sleep-based synchronization points across nine core runtime packages (`66 -> 2`, `-97.0%`), closes a silent optimistic-locking test bypass in `pkg/storage`, and locks eight packages to a strict `0`-sleep floor and `pkg/storage` to `<= 2`.
- **Trade-off:** Any new `time.Sleep` added to `*_test.go` across the nine Wave 6 packages fails `TestCoreRuntimeSleepBudget_Wave6` deterministically with exact `file:line` diagnostics, requiring deterministic synchronization primitives.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Synchronization — Wave 1`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)
- [`ADR: Deterministic Test Synchronization — Wave 2`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)
- [`ADR: Deterministic Test Synchronization — Wave 3`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)
- [`ADR: Deterministic Test Synchronization — Wave 4`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md)
