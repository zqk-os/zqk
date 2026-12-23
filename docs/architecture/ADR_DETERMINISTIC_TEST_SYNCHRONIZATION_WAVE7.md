# ADR: Deterministic Test Synchronization — Wave 7 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/cli` (excluding `pkg/cli/bldr_cli_cmd_v1`), `cmd/zqk/automation`, `cmd/zqk/agent`, `pkg/observer`, `pkg/daemon`, `pkg/workflow`, `pkg/tpm`, `pkg/lifecycle`, `pkg/interactive`, `pkg/cleanup`, `pkg/ambience`, `pkg/adapters`, and `pkg/quality/sleep_budget_wave7_test.go`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 7)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` cataloged 785 `time.Sleep` calls across the repository's Go test suites. After Waves 1–4 remediated core concurrency, storage/runtime, scheduler/validation, and MCP packages, **62** `time.Sleep` call sites remained distributed across **26** test files spanning **12** CLI and runtime support packages (`pkg/cli`, `cmd/zqk/automation`, `cmd/zqk/agent`, `pkg/observer`, `pkg/daemon`, `pkg/workflow`, `pkg/tpm`, `pkg/lifecycle`, `pkg/interactive`, `pkg/cleanup`, `pkg/ambience`, and `pkg/adapters`).

Wall-clock sleeps across these 12 packages introduced two recurring reliability hazards:

1. **Non-Deterministic Races Under `-race` Load:** Fixed waits (`2ms`–`300ms`) for async audit coordinator emissions, WAL polling ticks, observer callbacks, waker registration, timeout-hook grace transitions, and file-mtime ordering raced against Go `-race` instrumentation and contended CI runners.
2. **Avoidable Latency & Unbounded Waits:** Subprocess helper sleeps (`30s`), repeated teardown sleeps (`150ms` x 7 in `cmd/zqk/automation`), and repeated expiration sleeps (`70ms` x 4 in `pkg/interactive`) padded test runtimes even when the target state transition occurred in microseconds.

---

## Decision

Replace all **62** sleep-based test synchronization calls across the 12 Wave 7 packages with deterministic channels, completion barriers, `sync.WaitGroup` drains, `require.Eventually` bounded polling, explicit `fileutil.Chtimes` / struct timestamp backdating, and minimal unexported testability hooks, achieving **0** remaining AST `time.Sleep` calls (**-100.0%** reduction) enforced fail-closed by `pkg/quality/sleep_budget_wave7_test.go`.

### Synchronization Replacement Architecture

```mermaid
flowchart TD
    Legacy["Ad-hoc time.Sleep (62 sites across 12 packages)"]
    Legacy --> Barrier["Channel Barriers & Testability Hooks (pkg/cli, pkg/workflow, pkg/cleanup)"]
    Legacy --> Drain["WaitGroup & Synchronous Teardown (cmd/zqk/automation, cmd/zqk/agent)"]
    Legacy --> Eventual["Bounded Polling via require.Eventually (cmd/zqk/agent, pkg/daemon, pkg/tpm, pkg/cleanup, pkg/ambience)"]
    Legacy --> Clock["Timestamp Backdating & fileutil.Chtimes (pkg/cli, pkg/cli/ux, pkg/interactive, pkg/cleanup, pkg/adapters)"]
    Legacy --> Signal["Direct Callback Channels & HasSubscribers Fences (pkg/observer, pkg/lifecycle)"]
    Barrier --> Guard["Fail-Closed Go AST Budget Guard (TestRuntimeAndCLISleepBudget_Wave7: cap 0)"]
    Drain --> Guard
    Eventual --> Guard
    Clock --> Guard
    Signal --> Guard
```

### 1. Before / After Sleep Inventory (12 Wave 7 Packages)

| Package Tree | Baseline `time.Sleep` (AST) | Post-Wave 7 (AST) | Per-Package Cap | Reduction | Primary Deterministic Primitives |
| --- | ---: | ---: | ---: | ---: | --- |
| `pkg/cli` (excl. `bldr_cli_cmd_v1`) | 11 | 0 | 0 | -100.0% | `StartTime` backdating, monotonic `runtime.Gosched()` clock advance, `onCommitGraceWait` / `onDisconnectedTimeoutWait` hooks, channel start/release gates |
| `cmd/zqk/automation` | 7 | 0 | 0 | -100.0% | `lintBypassEmitWg` + `waitForLintBypassEmissions()` WaitGroup drain replacing seven `150ms` sleeps |
| `cmd/zqk/agent` | 4 | 0 | 0 | -100.0% | `writeQueue.Shutdown()` + `storage.RunProjectTestTeardown`, `require.Eventually` on `GlobalJobWakerRegistry.HasSubscribers` |
| `pkg/observer` | 6 | 0 | 0 | -100.0% | Buffered event/timestamp/completion channels (`chan ObserverEvent`, `chan int`), `atomic.Bool` fixing cancelled-context race |
| `pkg/daemon` | 6 | 0 | 0 | -100.0% | `runtime.Gosched()` contention yields, `require.Eventually` on foreign-lock settlement & circuit-breaker cooldown, `<-time.After(30s)` helper block |
| `pkg/workflow` | 4 | 0 | 0 | -100.0% | `mockStorageProvider.armScanGate()` barrier replacing `scanDelay` sleep, `require.Eventually` in `waitForReconcile`, `runtime.Gosched()` on pre-cancelled WAL subscriber |
| `pkg/tpm` | 4 | 0 | 0 | -100.0% | `require.Eventually` on `RecentEvents`, deterministic `<-updateCh` notification select, explicit `CloseLifecycleWAL` cleanup |
| `pkg/lifecycle` | 4 | 0 | 0 | -100.0% | `HasSubscribers(jobID)` fences in `waker_test.go`, `runtime.Gosched()` before synchronous `stop()`, `-count=2` event-stamp cleanup in `extended_coverage_test.go` and `shockwave_gating_gh3007_test.go` |
| `pkg/interactive` | 4 | 0 | 0 | -100.0% | Mutex-guarded `LastUpdatedAt` backdating helper (`expireSession`) replacing four `70ms` expiry sleeps |
| `pkg/cleanup` | 4 | 0 | 0 | -100.0% | `fileutil.Chtimes` mtime advance, `require.Eventually` for PGID drain & live FD detection, `afterQuiescenceSnapshot1Fn` channel barrier |
| `pkg/ambience` | 4 | 0 | 0 | -100.0% | `require.Eventually` on subscriber cleanup, atomic `emptyTicks` & `processedEvents` counters |
| `pkg/adapters` | 4 | 0 | 0 | -100.0% | Explicit `fileutil.Chtimes` ordering timestamps across `antigravity` transcript resolution tests |
| **Combined Wave 7** | **62** | **0** | **0** | **-100.0%** | **Zero residual `time.Sleep` calls across all 12 package trees** |

### 2. Allowlist Justifications

Zero (`0`) residual `time.Sleep` calls are retained across all 12 Wave 7 package trees. Every previously sleep-gated test path — including timeout-hook commit-grace windows, WAL byte-delta mutation timing, session expiration, and filesystem mtime ordering — is verified with deterministic barriers, atomic observability counters, `require.Eventually`, or explicit timestamp manipulation, allowing the AST guard to lock a strict `0`-call budget per package and `0` combined.

### 3. Minimal Unexported Testability Hooks

Six targeted, zero-overhead unexported hooks were added strictly inside the Wave 7 packages to eliminate timing races without changing public APIs or production behavior:

- `pkg/cli/timeout_hook_types.go` & `timeout_hook_execution.go`: `onCommitGraceWait` and `onDisconnectedTimeoutWait` nil-guarded callbacks invoked upon entering the respective timeout branches.
- `cmd/zqk/automation/lint_bypass_coordination.go`: package-private `lintBypassEmitWg` and `waitForLintBypassEmissions()` synchronizing async coordinator emission goroutines.
- `pkg/cleanup/quiescence.go`: nil-guarded `afterQuiescenceSnapshot1Fn` invoked between Gate 3's first tree snapshot and byte-delta stability wait.
- `pkg/ambience/aggregator.go`: `emptyTicks atomic.Int32` incremented on empty ticker ticks.
- `pkg/ambience/fsevents_engine.go`: `processedEvents atomic.Int64` incremented after `PredictIntent` processes an event.

Additionally, running `pkg/lifecycle` under `go test -race -count=2` surfaced two pre-existing multi-run state leaks (`extended_coverage_test.go` retaining `"ev-1"` and `shockwave_gating_gh3007_test.go` reusing static `EventID`/`Version` values in the package-global `dependencyEventStamps` map); both were hardened with `t.Cleanup` and unique per-run versions.

---

## Three-Fold Proof & Verification Evidence

| Proof Pillar | Verification Artifact / Command | Result |
| --- | --- | --- |
| **Static Floor Invariant** | `go test -race -count=2 -v ./pkg/quality -run TestRuntimeAndCLISleepBudget_Wave7/static_floor_wave7_packages` | PASS: all 12 Wave 7 packages report `0` AST `time.Sleep` calls (`0 <= 0` per package and combined; `pkg/cli/bldr_cli_cmd_v1` excluded) |
| **Operational Dynamic Proof** | `go test -race -count=2` across all 12 Wave 7 package trees (`pkg/cli`, `pkg/cli/flagutil`, `pkg/cli/printer`, `pkg/cli/rootruntime`, `pkg/cli/ux`, `cmd/zqk/automation`, `cmd/zqk/agent` sync-loop suites, `pkg/observer`, `pkg/daemon/...`, `pkg/workflow/...`, `pkg/tpm`, `pkg/lifecycle`, `pkg/interactive`, `pkg/cleanup`, `pkg/ambience`, `pkg/adapters/...`) | PASS: 100% pass across 2 consecutive `-race` iterations with 0 data races and 0 flakes |
| **Negative Adversarial Boundary** | `TestRuntimeAndCLISleepBudget_Wave7/negative_boundary_rejects_direct_aliased_and_dot_imported_sleep`, `negative_boundary_ignores_non_time_sleep_and_excluded_subtrees`, and `adr_documentation_contract` | PASS: synthetic direct `time.Sleep`, aliased `tm.Sleep`, and dot-imported `Sleep` injections fail closed with exact `file:line` diagnostics; non-`time` symbols, string literals, and `bldr_cli_cmd_v1` are cleanly ignored; missing ADR fails closed |

### `-race` Runtime Summary & Eliminated Sleep Delta

- **Eliminated Fixed Sleep Overhead:** Removed **62** `time.Sleep` calls totaling `~5.2s` of unconditional inline test sleeps per single run (`~10.4s` per `-count=2` run) plus two `30s` subprocess helper sleeps (`60s` max bound).
- **Post-Wave 7 `-race -count=2` Suite Results (under shared multi-worktree host load):**
  - `pkg/cli`: `51.762s` (`flagutil`: `1.939s`, `printer`: `1.374s`, `rootruntime`: `8.331s`, `ux`: `1.559s`)
  - `cmd/zqk/automation`: `68.625s`
  - `cmd/zqk/agent` (`TestSyncLoop` suites): `198.728s` (4 modified sync-loop tests: `62.521s`)
  - `pkg/observer`: `14.403s`
  - `pkg/daemon/overseer`: `58.910s`, `pkg/daemon/singleton`: `12.877s`
  - `pkg/workflow`: `2.145s`, `batchdag`: `2.071s`, `whatsnext`: `23.292s`
  - `pkg/tpm`: `3.701s`
  - `pkg/lifecycle`: `142.245s`
  - `pkg/interactive`: `20.502s`
  - `pkg/cleanup`: `13.624s`
  - `pkg/ambience`: `2.182s`
  - `pkg/adapters/...`: all 12 packages PASS (`1.419s`–`36.305s`, `antigravity`: `8.992s`)
- **Static & Doc Validation:** `go vet` across all 12 Wave 7 packages + `pkg/quality`: `0` issues; `go run ./cmd/zqk-vet -suite docs`: `0` findings.

---

## Consequences

- **Positive:** Eliminates all 62 sleep-based synchronization points across 12 CLI and runtime support packages, removes a data race in `pkg/observer/events_test.go`, fixes `-count=2` global dedup leaks in `pkg/lifecycle`, and locks a zero-sleep AST floor in `pkg/quality/sleep_budget_wave7_test.go`.
- **Trade-off:** Any future test introducing `time.Sleep` (direct, aliased, or dot-imported) inside these 12 package trees will fail `TestRuntimeAndCLISleepBudget_Wave7` immediately with exact `file:line` diagnostics, requiring deterministic synchronization instead.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Synchronization — Wave 1`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)
- [`ADR: Deterministic Test Synchronization — Wave 2`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)
- [`ADR: Deterministic Test Synchronization — Wave 3`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)
- [`ADR: Deterministic Test Synchronization — Wave 4`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md)
