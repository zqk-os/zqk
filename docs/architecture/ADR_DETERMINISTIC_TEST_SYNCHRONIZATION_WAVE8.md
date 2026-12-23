# ADR: Deterministic Test Synchronization — Wave 8 Final (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Policy:** `POL-DOC-001`
- **Scope:** 56 remaining long-tail `cmd/zqk/*` and `pkg/*` packages outside Waves 1–7, plus `pkg/quality/sleep_budget_wave8_test.go`
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 8 Final)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` tracked 785 `time.Sleep` calls across Go test suites. Waves 1–7 addressed core concurrency, storage/runtime, scheduler/validation, MCP server, CLI scheduler/system, medium runtime packages, and daemon/CLI subsystems. Across the remaining **56** long-tail packages (`11` `cmd/zqk/*` packages and `45` `pkg/*` packages), **109** `time.Sleep` synchronization calls across **77** test files still relied on wall-clock delays for subprocess readiness, CLI visibility polling, filesystem `mtime` ordering, ticker observation, and concurrency overlap.

Those remaining sleeps created recurring failure modes:

1. **Scheduler-Dependent Races Under `-race`:** Fixed waits (`1ms`–`250ms`) raced against CI scheduling jitter, subprocess trap installation, fsnotify debounce, and goroutine waiter registration.
2. **Avoidable Latency Padding:** Unconditional `1s`–`1.1s` sleeps for filesystem `mtime` ordering, TTL expiration, and RFC3339 second boundaries slowed test execution even when deterministic timestamp manipulation or boundary timers could finish immediately.

---

## Decision

Replace all **109** remaining `time.Sleep` calls across the **56** Wave 8 packages (`77` test files) with deterministic synchronization primitives (`109 -> 0`, **-100%**), add minimal unexported atomic readiness/tick counters where needed (plus fix a real TOCTOU race in `pkg/loader/runner.go` exposed by removing a blind sleep), and enforce a zero-sleep static floor fail-closed via Go AST inspection in `pkg/quality/sleep_budget_wave8_test.go`.

### 1. Before / After Sleep Inventory (56 Wave 8 Packages)

| Package Group | Packages | Baseline AST | Post-Wave 8 | Primary Replacement Patterns |
| --- | ---: | ---: | ---: | --- |
| `cmd/zqk/ambient`, `cmd/zqk/app`, `cmd/zqk/broker`, `cmd/zqk/daemon`, `cmd/zqk/feed`, `cmd/zqk/mcp` | 6 | 11 | 0 | `StdoutPipe` `READY` handshake, `testkit.Eventually`, TCP `CloseWrite` drain, completion channels |
| `cmd/zqk/object`, `cmd/zqk/query`, `cmd/zqk/state`, `cmd/zqk/test`, `cmd/zqk/ui` | 5 | 14 | 0 | `testkit.EventuallyWithContext`, `syncStateBuffer`, `cancelOnOutputWriter`, bounded buffer fill check |
| `pkg/accumulator`, `pkg/agentclaim`, `pkg/agentfeed`, `pkg/audit`, `pkg/circuitbreaker`, `pkg/eval`, `pkg/events`, `pkg/federation`, `pkg/federation/meshbroker` | 9 | 13 | 0 | Envelope watermark backdating, internal waiter checks (`require.Eventually`), 2-worker overlap barrier, `startBarrier`, monotonic clock tick |
| `pkg/hivemind/indexer`, `pkg/hivemind/sync`, `pkg/infrastructure`, `pkg/kernel/verification`, `pkg/llm`, `pkg/llm/semanticcache`, `pkg/loader`, `pkg/localci`, `pkg/logging` | 9 | 14 | 0 | Embed/upsert/heartbeat signaling hooks, expired TTL pool sharing `graphPool`, `Runner.waiters` + double-checked `loaded` fix, `os.Chtimes`, `runtime.Gosched()` |
| `pkg/mcp/ideadapter`, `pkg/mesh`, `pkg/migration`, `pkg/pipeline`, `pkg/primaryorch`, `pkg/relay`, `pkg/scheduler/clusterstatus`, `pkg/semantic`, `pkg/service` | 9 | 22 | 0 | `heartbeatTicks` & `AsyncDispatchQueue.waiters` atomics, cancellable `time.NewTimer`, `engagedCh`, `os.Chtimes`, `require.Eventually`, deterministic backoff recording |
| `pkg/sessionpaging`, `pkg/skills/breeding`, `pkg/specbuilder/cli_builders`, `pkg/specialization`, `pkg/stampmemo`, `pkg/supervision`, `pkg/swarm`, `pkg/systemcheck/snapshot` | 8 | 16 | 0 | `os.Chtimes` sequential mtimes, `time.NewTicker` loops, `bufferedSpine.Close()` drain, active-enqueue barrier, `require.Eventually` |
| `pkg/tde`, `pkg/telemetry`, `pkg/testenvroot`, `pkg/testpackageconcurrency`, `pkg/testutil`, `pkg/traversal`, `pkg/verification`, `pkg/zqkcli`, `pkg/zqkdev`, `pkg/zqksession` | 10 | 19 | 0 | `Daemon.started`/`ticks`/`gcTicks` atomics, `os.Chtimes`, `StdoutPipe` `READY`, `<-timeoutCtx.Done()`, `require.Eventually`, exact RFC3339 boundary `time.NewTimer` |
| **Total (Wave 8 Final)** | **56** | **109** | **0** | **-100% (`0` remaining AST `time.Sleep` calls across all 56 packages)** |

### 2. Deterministic Synchronization Primitives Adopted

- **Bounded Condition Polling:** Replaced ad-hoc deadline sleep loops with `testkit.Eventually`, `testkit.EventuallyWithContext`, `require.Eventually`, and stdlib `time.NewTicker` loops (avoiding `pkg/testkit` import cycles in low-level packages such as `pkg/circuitbreaker`, `pkg/federation`, `pkg/infrastructure`, and `pkg/loader`).
- **Explicit Subprocess & Output Handshakes:** Replaced blind subprocess startup sleeps in `cmd/zqk/ambient` and `pkg/testutil` with `StdoutPipe` `"READY\n"` handshakes after signal trap installation, and replaced blind cancel delays in `cmd/zqk/ui` with `cancelOnOutputWriter`.
- **Filesystem & Watermark Manipulation:** Replaced wall-clock waits for `mtime` ordering and TTL/staleness expiry with `os.Chtimes`, envelope `MaterializedAt` backdating (`pkg/accumulator`), and negative-TTL shared-store fixtures (`pkg/llm/semanticcache`).
- **Minimal Atomic Readiness Counters & Race Fix:** Added unexported atomic readiness/tick counters (`Runner.waiters`, `daemonSession.heartbeatTicks`, `AsyncDispatchQueue.waiters`, `tde.Daemon.started`/`ticks`, `telemetry.Daemon.gcTicks`). Removing the blind sleep in `TestRunner_CASContention` exposed and fixed a real TOCTOU double-load race in `pkg/loader/runner.go` via post-CAS `if r.loaded.Load()` double-checking.

### 3. Fail-Closed AST Budget Guard (`pkg/quality/sleep_budget_wave8_test.go`)

`TestWave8DeterministicSyncSleepBudget` enforces the Wave 8 zero-sleep floor via `go/parser` and `go/ast`:

- **Static Floor (`static_floor_wave8_packages`):** Scans every `*_test.go` across all 56 Wave 8 packages, detects direct (`time.Sleep`), aliased (`clk.Sleep`), and dot-imported (`Sleep`) invocations, and fails closed if any package exceeds `0`.
- **Negative Adversarial Boundaries:** Proves on hermetic `t.TempDir()` fixtures that introducing direct, aliased, or dot-imported `time.Sleep` fails closed with exact `file:line` diagnostics, while ignoring string literals and non-`time` `Sleep()` symbols.
- **ADR Documentation Contract:** Verifies this ADR exists and is registered in `docs/architecture/INDEX.md`, `docs/architecture/README.md`, and `docs/quality/cef-follow-up-v0.15.md`.

---

## Verification

- `go test -race -short -count=1` across all 56 Wave 8 packages (including targeted `-race` verification of modified suites in `cmd/zqk/feed`, `cmd/zqk/mcp`, `cmd/zqk/object`, `pkg/zqkcli`, `pkg/zqksession`, and `pkg/zqkdev`): PASS (0 races, 0 failures).
- `go test -race -count=1 ./pkg/quality/...`: PASS (`TestWave8DeterministicSyncSleepBudget` reports `0 <= 0` across all 56 packages; all negative boundary and ADR contract subtests pass).
- `go build ./...`: PASS.
- `go run ./cmd/zqk-vet -suite docs`: PASS (`0 findings`).

---

## Consequences

- **Positive:** Eliminates all 109 remaining long-tail `time.Sleep` calls across 56 packages, closes a real double-load TOCTOU race in `pkg/loader`, and locks all 56 packages at zero regressions via AST enforcement.
- **Trade-off:** Any future `time.Sleep` added to `*_test.go` in the 56 guarded packages immediately fails `TestWave8DeterministicSyncSleepBudget` with exact `file:line` diagnostics.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Synchronization — Wave 1`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)
- [`ADR: Deterministic Test Synchronization — Wave 2`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)
- [`ADR: Deterministic Test Synchronization — Wave 3`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)
- [`ADR: Deterministic Test Synchronization — Wave 4`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md)
