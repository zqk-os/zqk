# ADR: Deterministic Test Synchronization Wave 2 (`F-TST-011`)

**Status**: Accepted  
**Date**: 2026-12-22  
**Scope**: `pkg/storage`, `pkg/graph`, `pkg/runtime`, `pkg/orchestration`, `pkg/liveness`, CEF `F-TST-011`

---

## Context

Under CEF finding `F-TST-011`, test suites across the repository relied on `time.Sleep` for goroutine startup, callback delivery, lock contention, filesystem timestamp ordering, and background worker draining. Across the five Wave 2 core storage and runtime package trees (`pkg/storage/...`, `pkg/graph/...`, `pkg/runtime/...`, `pkg/orchestration/...`, and `pkg/liveness/...`), baseline test files contained **122** `time.Sleep` calls across 73 `*_test.go` files.

Sleep-based synchronization causes two failure modes:

1. **Non-deterministic flakiness under `-race` and CI CPU contention**: Fixed sleeps frequently expire before background goroutines, WAL replay loops, or IPC listeners finish scheduling.
2. **Unnecessary test-suite latency**: Tests sleep unconditionally for worst-case windows (50ms–2s) even when the condition is satisfied in under 1ms.

---

## Decision

All synchronization `time.Sleep` calls across the five Wave 2 package trees are replaced with deterministic primitives, and a fail-closed Go AST static-floor test guards against regression.

### 1. Deterministic Synchronization Replacements

- **Channel Barriers & Event Signals**: Replaced fixed waits on background callbacks, RPC handlers, cache builders, and worker shutdowns with explicit `chan struct{}` barriers, `sync.Once` release gates, and `select` with bounded `time.After` deadlines (e.g. `pkg/liveness/pulse_test.go`, `pkg/runtime/leak_detection_test.go`, `pkg/orchestration/service/extra_coverage_test.go`, `pkg/storage/high_volume_event_cache_test.go`, `pkg/storage/ipc_writer_test.go`).
- **Observable Pool/Queue State & Ticker Polling**: Replaced manual `time.Sleep` polling loops and blind lock-waiter sleeps with `testkit.Eventually`, `concurrency.PollTimeout`, `time.NewTicker` + `time.NewTimer` select loops, and observable pool waiter counters (`Stats().WaitCount` in `pkg/graph/memgraph` and `pkg/graph/provider`).
- **Explicit Filesystem Timestamps (`fileutil.Chtimes`)**: Replaced mtime-ordering and stale-lock sleeps in `pkg/storage/cas` and `pkg/storage/file` with deterministic `fileutil.Chtimes` adjustments.
- **Cooperative Scheduling (`runtime.Gosched`)**: Replaced artificial 1ms–10ms contention/yield sleeps in concurrent stress loops with `runtime.Gosched()` or explicit start/release barriers. Removing the 1ms sleep in `pkg/graph/memgraph/pool_stress_test.go` surfaced a real stats-update race in `MemGraphConnectionPool.ReturnConnection` (`pkg/graph/memgraph/pool.go`), which was hardened to enqueue and update `idle`/`active` counters atomically under `p.mu`.

### 2. Before / After Sleep Census

| Package Tree | Before (`time.Sleep`) | After (`time.Sleep`) | AST Cap | Reduction |
| --- | ---: | ---: | ---: | ---: |
| `pkg/storage/...` | 82 | 13 | 13 | -84.1% |
| `pkg/graph/...` | 15 | 0 | 0 | -100.0% |
| `pkg/runtime/...` | 9 | 0 | 0 | -100.0% |
| `pkg/orchestration/...` | 9 | 0 | 0 | -100.0% |
| `pkg/liveness/...` | 7 | 0 | 0 | -100.0% |
| **Total (Wave 2)** | **122** | **13** | **<= 20** | **-89.3%** |

### 3. Retained Intentional Timing Sleeps (13 Calls)

Only genuinely intentional timing, debounce-expiry, stress-window, timestamp-granularity, and negative-assertion (absence-of-callback) waits remain, each annotated with a 1-line justification:

| File | Line | Call | Justification |
| --- | ---: | --- | --- |
| `pkg/storage/adversarial_concurrency_test.go` | 129 | `time.Sleep(totalDuration)` | Bounded stress-run duration window for concurrent audit writers and aggregators |
| `pkg/storage/audit_buffer_coordinator_edge_cases_test.go` | 55 | `time.Sleep(50 * time.Millisecond)` | Negative-assertion window confirming no async callback fires for empty buffer flush |
| `pkg/storage/audit_buffer_coordinator_edge_cases_test.go` | 177 | `time.Sleep(50 * time.Millisecond)` | Negative-assertion window confirming no async callback fires without storage |
| `pkg/storage/hash_registry_coordinator_edge_cases_test.go` | 166 | `time.Sleep(50 * time.Millisecond)` | Negative-assertion window confirming no async callback fires without storage |
| `pkg/storage/hash_registry_coordinator_test.go` | 190 | `time.Sleep(50 * time.Millisecond)` | Negative-assertion window confirming no async callback fires without project root |
| `pkg/storage/hash_registry_deadlock_test.go` | 215 | `time.Sleep(300 * time.Millisecond)` | Timer-expiry wait letting `batchTimer` fire at least once with an empty batch (`<= 100ms`) |
| `pkg/storage/hash_registry_timer_test.go` | 23 | `time.Sleep(150 * time.Millisecond)` | Batch-timeout wait letting worker enter the idle timer branch before shutdown cancel |
| `pkg/storage/object_storage_file_cas_impl_test.go` | 82 | `time.Sleep(50 * time.Millisecond)` | Negative-assertion window confirming no stray second async state-change callback arrives |
| `pkg/storage/object_storage_overwrite_test.go` | 159 | `time.Sleep(10 * time.Millisecond)` | Timestamp-granularity wait so `updated_at` advances before first update |
| `pkg/storage/object_storage_overwrite_test.go` | 377 | `time.Sleep(10 * time.Millisecond)` | Timestamp-granularity wait so concurrent updates diverge from `initialUpdatedAt` |
| `pkg/storage/project_test_teardown_test.go` | 171 | `time.Sleep(300 * time.Millisecond)` | Debounce-window wait (`> 250ms`) confirming teardown cancelled pending persist timers |
| `pkg/storage/resource_cache_stats_test.go` | 211 | `time.Sleep(20 * time.Millisecond)` | Brief settle window so concurrent callers enter `GetOrCreate` and block on `ready` before eviction |
| `pkg/storage/stream_registry_refresh_test.go` | 52 | `time.Sleep(time.Millisecond)` | Sub-interval wait proving `refresh()` coalesces within the debounce interval |

### 4. Fail-Closed AST Budget Guard (`pkg/storage/sleep_budget_wave2_test.go`)

- **`TestWave2DeterministicSyncSleepBudget`**: Parses every `*_test.go` file across all five Wave 2 package trees using `go/parser` and `go/ast`, tracks direct `"time"` imports, aliased `"time"` imports (e.g. `import clk "time"`), and dot-imported `"time"` calls, and enforces exact per-package caps plus the overall Wave 2 budget (`<= 20`).
- **`TestWave2DeterministicSyncSleepBudget_RejectsUnbudgetedSleep`**: Negative adversarial boundary suite over hermetic `t.TempDir()` fixtures proving unbudgeted direct `time.Sleep`, aliased `clk.Sleep`, and dot-imported `Sleep` calls fail closed while non-`time` `Sleep` methods are ignored.

---

## Verification

- `go test -race -short -count=3 ./pkg/graph/... ./pkg/runtime/... ./pkg/orchestration/... ./pkg/liveness/...`: PASS (0 flakes, 0 races).
- `go test -race -short -count=1 ./pkg/storage/...`: PASS (0 flakes, 0 races).
- `go test -race -count=1 -v -run TestWave2DeterministicSyncSleepBudget ./pkg/storage`: PASS (`13 <= 20`, negative boundary subtests PASS).
- `golangci-lint run --allow-parallel-runners --config=.golangci.yml ./pkg/storage/... ./pkg/graph/... ./pkg/runtime/... ./pkg/orchestration/... ./pkg/liveness/...`: 0 issues.
- `zqk-vet --suite hygiene,tree_police,docs`: 0 errors.
- `scripts/open-core/check-public-release-payload.sh`: PASS.

---

## Consequences

- **Positive**: Eliminates 109 sleep-based test synchronization points across core storage, graph, runtime, orchestration, and liveness suites, preventing `-race` flakes and locking the regression floor via AST enforcement.
- **Trade-off**: Any future test in the five Wave 2 packages that introduces a new `time.Sleep` (direct or aliased) fails CI immediately unless the sleep is replaced with a deterministic primitive or explicitly justified and budgeted.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [ADR: Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening](./ADR_FAIL_CLOSED_TEST_STUBS.md)
- [ADR: Test Resource Governance & Fork-Bomb Prevention](./ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md)
