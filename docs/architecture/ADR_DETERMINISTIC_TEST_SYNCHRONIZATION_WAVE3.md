# ADR: Deterministic Test Synchronization — Wave 3 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/scheduler`, `pkg/scheduler/transceiver`, `pkg/validation`, `cmd/zqk/utility`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 3)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` recorded 785 `time.Sleep` calls across the repository's Go test suites. Wall-clock sleeps used for asynchronous coordination, file modification time advancement, worker startup, and teardown draining introduce two failure modes:

1. **Non-Deterministic Flakes Under Load:** Fixed sleeps (`10ms`–`500ms`) race against background goroutines, storage flushes, and `-race` instrumentation, failing spuriously on contended CI runners.
2. **Avoidable Wall-Clock Latency:** Oversized sleeps (`1s`–`4s`) pad test runtimes even when the target condition is satisfied in milliseconds.

Wave 3 targets four high-density concurrency and lifecycle packages (`pkg/scheduler`, `pkg/scheduler/transceiver`, `pkg/validation` root tests, and `cmd/zqk/utility`), which accounted for **153** baseline `time.Sleep` occurrences.

---

## Decision

Replace sleep-based synchronization across all four Wave 3 packages with deterministic channels, completion barriers, injectable clocks, explicit filesystem timestamp mutations, and bounded polling (`require.Eventually`), backed by an AST-enforced regression guard (`pkg/validation/sleep_budget_wave3_test.go`).

### 1. Before / After Sleep Inventory

| Package | Baseline `time.Sleep` | Post-Wave 3 (AST) | Per-Package Cap | Reduction | Notes |
| --- | ---: | ---: | ---: | ---: | --- |
| `pkg/scheduler` | 79 | 1 | 4 | -98.7% | 1 intentional negative-assertion sleep retained; `daemon_exec_test.go` child daemon source is a string literal, not a test AST call |
| `pkg/scheduler/transceiver` | 14 | 0 | 1 | -100.0% | Fully deterministic channels, barriers, and timestamp backdating |
| `pkg/validation` (root) | 49 | 0 | 2 | -100.0% | Fully deterministic channels, gates, backdating, and `require.Eventually` |
| `cmd/zqk/utility` | 11 | 0 | 1 | -100.0% | Notifying subscriber wrapper, blocker channels, and explicit `os.Chtimes` |
| **Combined Wave 3** | **153** | **1** | **8** | **-99.3%** | Strictly within the `<= 25` Wave 3 requirement ceiling |

### 2. Deterministic Synchronization Primitives Adopted

- **Bounded Condition Polling (`require.Eventually`):** Replaced manual `for time.Now().Before(deadline) { ... time.Sleep(...) }` loops and arbitrary startup/drain waits across scheduler trigger queues, keep-alive heartbeats, convergence engine evaluations, notification history, async router workers, and async validator caches.
- **Explicit Ready & Completion Channels:**
  - `CoordinationChannel.onWatchReady` (`pkg/scheduler/coordination_channel.go`): Signals deterministically after `WatchEvents` opens the event log, seeks to EOF, and arms `fsnotify`, eliminating race windows in `coordination_channel_test.go` and `drift_handler_test.go`.
  - `startProcessGroupKiller` (`pkg/scheduler/handlers_run_wrapper_retry.go`): Waits for goroutine entry (`<-started` or `<-cmdCtx.Done()`) before returning `disarm`, ensuring `onCleanup` executes deterministically on cancellation without early-exit races.
  - `blockAdapter.entered` (`pkg/scheduler/transceiver/transceiver_router_async_test.go`), `slowWriterHandler.release` (`pkg/validation/output_queue_test.go`), and `notifyingOperationalSubscriber` (`cmd/zqk/utility/scenario_builder_event_subscriber_test.go`): Gate worker execution and observe async callback completion deterministically.
  - `httptest.Server` cancellation release channel (`pkg/scheduler/slack_escalation_test.go`): Unblocks the mock handler before `server.Close()`, avoiding `Close()` stalls and removing the `200ms` server sleep.
- **Injectable Clocks & Explicit Timestamps:**
  - `InboxEscalationProvider.nowFn` (`pkg/scheduler/escalation_provider.go`): Unexported clock hook allowing `TestInboxEscalationProvider_Escalate` to generate distinct timestamped escalation filenames without `2.2s` of wall-clock sleeps.
  - Direct timestamp backdating (`LastPingAt`, `LastValidated`, `lastCASReconcileAt`, `StartTime`, `phaseStart`, `VerificationRequest.Timestamp`) and `fileutil.Chtimes` / `os.Chtimes` replace mtime and TTL expiration sleeps.
- **Contention Yields & Synchronous Teardown:** Replaced busy-contention sleeps (`1ms`–`10ms`) with `runtime.Gosched()` and replaced trailing cleanup sleeps with `testkit.RegisterTempProjectTeardown` and `storage.EnsureCLIObjectMutationVisibleForProvider`.

### 3. Rationale for Remaining Intentional Sleep

Only **1** AST `time.Sleep` call remains across all four Wave 3 packages:

- **`pkg/scheduler/scheduler_test.go` (`TestScheduler_TriggerJobByLifecycle_MilestoneAutoComplete`):** Retains a single annotated `25ms` negative-assertion window (`// Intentional negative-assertion window`) after completing the first of two sibling backlog items to confirm the asynchronous milestone auto-complete goroutine does not prematurely complete the milestone while the second backlog item remains open.

### 4. Fail-Closed AST Budget & Documentation Guard

`pkg/validation/sleep_budget_wave3_test.go` (`TestWave3DeterministicSyncSleepBudget`) enforces three-fold proof invariants on every test run:

1. **Static Floor:** Parses every `*_test.go` file across the four Wave 3 packages via `go/parser` + `go/ast`, detecting direct (`time.Sleep`), aliased (`tm.Sleep`), and dot-imported (`Sleep`) invocations, and enforces both per-package caps (`4 / 1 / 2 / 1`) and the combined cap (`<= 8`, strictly below the `<= 25` ceiling).
2. **Adversarial Negative Boundaries:** Runs on synthetic `t.TempDir()` fixtures to prove fail-closed rejection with exact `file:line` diagnostics when direct, aliased, or dot-imported `time.Sleep` calls exceed budget, while ignoring string literals and unrelated local/method `Sleep()` definitions.
3. **Documentation Contract (`POL-DOC-001`):** Verifies presence and cross-registration of this ADR in `docs/architecture/INDEX.md`, `docs/architecture/README.md`, and `docs/quality/cef-follow-up-v0.15.md`, failing closed on synthetic roots missing required documentation.

---

## Verification

- `go test -race -count=1 -v -run TestWave3DeterministicSyncSleepBudget ./pkg/validation`: PASS (`pkg/scheduler=1`, `pkg/scheduler/transceiver=0`, `pkg/validation=0`, `cmd/zqk/utility=0`; combined `1 <= 8`).
- `go test -race -short -count=3 ./pkg/scheduler/transceiver ./pkg/validation ./cmd/zqk/utility`: PASS (zero races, zero flakes).
- `go test -race -short -count=1 -timeout=15m ./pkg/scheduler` plus `-race -short -count=3` across all modified scheduler test suites: PASS.
- `golangci-lint run --allow-parallel-runners --config=.golangci.yml ./pkg/scheduler ./pkg/scheduler/transceiver ./pkg/validation ./cmd/zqk/utility`: 0 issues.
- `zqk-vet --suite hygiene,tree_police,docs` and `scripts/open-core/check-public-release-payload.sh`: PASS.

---

## Consequences

- **Positive:** Eliminates 152 sleep-based synchronization points across scheduler, transceiver, validation, and utility suites, cutting multi-second wall-clock waits and preventing race-induced flakes under `-race` and contended CI hosts.
- **Trade-off:** Introducing a new `time.Sleep` call in any Wave 3 package test suite above its tight per-package cap fails CI deterministically via `TestWave3DeterministicSyncSleepBudget` with exact `file:line` diagnostics, requiring deterministic synchronization or explicit budget justification.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Isolation, Host-Global Config Guards & LIFO TempDir Teardown`](./ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md)
- [`ADR: Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening`](./ADR_FAIL_CLOSED_TEST_STUBS.md)
