# ADR: Deterministic Test Synchronization — Wave 4 (`F-TST-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/mcp` (`pkg/mcp/*_test.go`, `pkg/mcp/sleep_budget_wave4_test.go`)
- **CEF Finding:** `F-TST-011` (Replace sleep-based test synchronization — Wave 4)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-TST-011` recorded 785 `time.Sleep` calls across the repository's Go test suites. After Waves 1–3 remediated core concurrency, storage/runtime, and scheduler/validation suites, `pkg/mcp` remained the largest concentrated sleep-synchronization hotspot with **78** `time.Sleep(` occurrences (**74** AST call expressions plus 4 comment references) across **28** test files.

Wall-clock sleeps across MCP transport, proxy, queue, event-emitter, and lifecycle tests caused two issues:

1. **Non-Deterministic Races Under Load:** Fixed waits (`10ms`–`500ms`) for TCP listener accept, TLS handshake, queue flushing, async subscriber cleanup, and goroutine entry raced against `-race` scheduling.
2. **Avoidable Suite Latency:** Unconditional waits (`100ms`–`500ms`) padded `go test -race ./pkg/mcp` to `80.230s` even when conditions were met in microseconds.

---

## Decision

Replace sleep-based test synchronization across all 28 `pkg/mcp/*_test.go` files with deterministic primitives without changing production behavior, and lock the remaining genuine timer budget fail-closed via Go AST inspection in `pkg/mcp/sleep_budget_wave4_test.go`.

### 1. Before / After Sleep Inventory (`pkg/mcp`)

| Test File (`pkg/mcp/`) | Baseline (grep / AST) | Post-Wave 4 (AST) | Replacement Pattern |
| --- | ---: | ---: | --- |
| `agent_connection_account_test.go` | 2 / 2 | 0 | Callback signal channel, `testkit.Eventually` |
| `async_handler_test.go` | 2 / 2 | 0 | `started`/`release` channel barrier in `dummyHandler` |
| `cli_bridge_proxy_queries_tls_coverage_test.go` | 1 / 1 | 0 | `testkit.Eventually` on `writeCompleted` + `Queue.Stop()` |
| `client_test.go` | 2 / 2 | 0 | `written`/`closed` transport channels, `writeSignalWriter` |
| `client_trace_interactive_handlers_coverage_test.go` | 1 / 1 | 0 | `runtime.Gosched()` before ticker cancel |
| `event_subscription_test.go` | 3 / 3 | 0 | `testkit.Eventually` map removal, `lastActivity` backdating |
| `issue_2863_waker_replay_test.go` | 6 / 6 | 1 | `testkit.Eventually`, live WAL proof, `recentEvents` backdating; 1 negative window retained |
| `json_interleaving_callback_test.go` | 1 / 1 | 0 | `testkit.Eventually` on `queue.Stats()` before `Stop()` |
| `json_interleaving_offerings_test.go` | 4 / 4 | 0 | `startBarrier` + `runtime.Gosched()`, `testkit.Eventually` |
| `json_interleaving_reproduction_test.go` | 3 / 3 | 0 | `startBarrier` + `runtime.Gosched()`, `testkit.Eventually` |
| `json_interleaving_test.go` | 1 / 1 | 0 | `startBarrier` + `runtime.Gosched()` |
| `locking_helpers_test.go` | 4 / 4 | 0 | `onWriteLockHeld`/`releaseWrite` & `firstReadDone` channels |
| `mcp_deep_server_test.go` | 1 / 1 | 0 | Synchronous `authQueue.Stop()` drain |
| `mcp_server_stdio_integration_test.go` | 1 / 1 | 0 | Direct OS pipe write + blocking frame read |
| `message_processor_multiclient_test.go` | 1 / 1 | 0 | `onWriteComplete` channel + `ephemeralQueue.Stop()` |
| `proxy_forwarder_test.go` | 5 / 5 | 0 | `accepted`, `l1Closed`, `l2Accepted` handshake channels |
| `proxy_test.go` | 2 / 2 | 0 | `testkit.Eventually` on `IsDaemonAlive`, server-side ping read |
| `server_handlers_test.go` | 1 / 1 | 0 | Monotonic `UnixNano()` tick advance via `runtime.Gosched()` |
| `server_init_context_tool_uri_coverage_test.go` | 1 / 1 | 0 | `testkit.Eventually` on `GetCurrentSessionID()` |
| `server_resilience_test.go` | 12 / 12 | 0 | `testkit.Eventually`, channel-gated `slowWriter`, `time.NewTicker` |
| `server_tcp_test.go` | 1 / 1 | 0 | `testkit.Eventually` loopback TCP dial |
| `server_tcp_tls_lifecycle_proxy_coverage_test.go` | 2 / 2 | 0 | `testkit.Eventually` TLS dial & `daemonAlive.Load` |
| `session_lease_test.go` | 1 / 1 | 0 | `time.Now().After(first)` loop with `runtime.Gosched()` |
| `shutdown_deadlock_test.go` | 5 / 3 | 2 | `welcomeStarted` channel; 2 `DefaultLogNotificationTimeout` repros retained |
| `spec_validation_adapter_logging_coverage_test.go` | 1 / 1 | 0 | Pre-cancelled `s.shutdownCancel()` before `s.Serve()` |
| `startup_deadlock_test.go` | 9 / 7 | 3 | `welcomeStarted`/`startBarrier`/`firstLogDone`; 3 repro timers retained |
| `tools_verification_test.go` | 3 / 3 | 0 | `testkit.Eventually` on `GetProcessGroupStats` & `SubprocessCount` |
| `waker_stream_test.go` | 2 / 2 | 0 | `testkit.Eventually` on `streamer.Stats()` & `GetSubscriberCount()` |
| **Total (`pkg/mcp`)** | **78 / 74** | **6** | **-92.3% grep / -91.9% AST (strictly `<= 12` ceiling)** |

### 2. Deterministic Synchronization Primitives Adopted

- **Bounded Polling (`testkit.Eventually`):** Replaced ad-hoc retry/drain loops and blind flush sleeps across queue stats (`Sent`, `Errors`, `Dropped`, `QueueDepth`), subscriber cleanup, TCP/TLS readiness dials, process-group tracking, and waker replay verification.
- **Explicit Channel Barriers & Completion Callbacks:** Used `chan struct{}` entry/release gates (`dummyHandler`, `slowWriter`, `MockServer`, `ProxyForwarder` reconnect acceptors), `onWriteComplete` callbacks, and `writeSignalWriter` to synchronize concurrent goroutines deterministically.
- **Timestamp Backdating & Tickers:** Replaced idle-timeout and dedup-window expiry sleeps with mutex-protected timestamp backdating (`lastActivity`, `recentEvents`), replaced stress-loop sleeps with cancellable `time.NewTicker` selects, and replaced stagger delays with `startBarrier` + `runtime.Gosched()`.

### 3. Retained Genuine Timer & Repro Sites (6 AST Calls)

Only **6** annotated `time.Sleep` calls remain across `pkg/mcp/*_test.go`:

1. `pkg/mcp/issue_2863_waker_replay_test.go:152` — Intentional `80ms` negative-assertion suppression window across multiple `10ms` WAL poll ticks before `notifications/initialized`.
2. `pkg/mcp/shutdown_deadlock_test.go:81` — Intentional `DefaultLogNotificationTimeout` welcome-goroutine deadlock-repro timer (`TestShutdownDeadlockExactReproduction`).
3. `pkg/mcp/shutdown_deadlock_test.go:181` — Intentional `DefaultLogNotificationTimeout` welcome-goroutine deadlock-repro timer (`TestShutdownDeadlock`).
4. `pkg/mcp/startup_deadlock_test.go:76` — Intentional `DefaultLogNotificationTimeout` welcome-goroutine deadlock-repro timer (`TestStartupDeadlockExactSequence`).
5. `pkg/mcp/startup_deadlock_test.go:185` — Intentional `DefaultLogNotificationTimeout` welcome-goroutine deadlock-repro timer (`TestStartupDeadlockWithParseError`).
6. `pkg/mcp/startup_deadlock_test.go:262` — Intentional `DefaultLogNotificationTimeout` welcome-goroutine deadlock-repro timer (`TestStartupDeadlockConcurrentLogs`).

### 4. Fail-Closed AST Budget Guard (`pkg/mcp/sleep_budget_wave4_test.go`)

`TestMCPSleepBudget_Wave4` enforces the Wave 4 floor via `go/parser` and `go/ast`:

- **Static Floor (`static_floor_pkg_mcp_sleep_budget`):** Walks all `pkg/mcp/*_test.go` files, tracks direct (`time.Sleep`), aliased (`clk.Sleep`), and dot-imported (`Sleep`) invocations, and enforces the exact tight cap of `6` (strictly `<= 12` requirement ceiling).
- **Negative Adversarial Boundaries:** Proves on hermetic `t.TempDir()` fixtures that adding a synthetic direct, aliased, or dot-imported `time.Sleep` above budget fails closed with exact `file:line` diagnostics, while ignoring string literals and non-`time` `Sleep()` symbols.

---

## Verification

- `go test -race -count=1 ./pkg/mcp`: PASS (`52.936s` vs `80.230s` baseline, **-34.0%** runtime reduction; 0 races, 0 failures).
- `go test -race -count=3 ./pkg/mcp -run TestMCPSleepBudget_Wave4`: PASS (`6 <= 6`, ceiling `12`; all negative boundary subtests pass).
- `go test -race -short -count=3 ./pkg/mcp -run "<refactored suites>"`: PASS (`10.489s`, 0 flakes, 0 races).
- `golangci-lint run ./pkg/mcp/...`: `0 issues`.
- `go run ./cmd/zqk-vet -suite docs,tree,hygiene`: PASS (`0 errors, 0 warnings, 0 findings`).

---

## Consequences

- **Positive:** Removes 68 AST synchronization `time.Sleep` calls (72 grep hits) across `pkg/mcp`, cuts `-race` suite runtime by 34%, and eliminates timing-sensitive races under CI contention.
- **Trade-off:** Any new `time.Sleep` call in `pkg/mcp/*_test.go` immediately trips `TestMCPSleepBudget_Wave4` with exact `file:line` diagnostics unless replaced by deterministic synchronization or explicitly justified.

---

## Related Documents

- [`CEF Follow-Up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
- [`ADR: Deterministic Test Synchronization — Wave 1`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)
- [`ADR: Deterministic Test Synchronization — Wave 2`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)
- [`ADR: Deterministic Test Synchronization — Wave 3`](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)
