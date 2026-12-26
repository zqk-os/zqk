# ADR: Wave 3 Concurrency, Lifecycle Panic Prevention & Tier-1 Coverage Hardening

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3422` (`6e38be57d`), `#3423` (`c27844d0b`), `#3424`, `#3426` (`eb51fa53c`), `#3427` (`b7c80f32a`), `#3428` (`6254d6578`), `#3429`, `#3430`, `#3431`, `#3432`, `#3433`

---

## Context

During the third wave of `v0.15.5` Tier-1 `-race` statement coverage hardening (26 additional core packages across scheduler notifications, system services, agent coordination, ambient/telemetry pipelines, transceiver/cleanup, git/TUI/Go adapters, testdrive/rollback/testdiscovery, swarminit/seatworker/datacell, steer/primaryorch/ollama, cursor/huggingface/organizational domain, and MCP-testing/memgraph/federation), boundary testing uncovered **five genuine production concurrency, shutdown, and nil-dereference bugs** hidden behind previously untested error and teardown paths:

1. **Scheduler Notification TTY Data Race (`pkg/scheduler/notifications.go`, PR `#3422`):** Package-level `var stdoutIsTerminal = isTerminal(os.Stdout)` was an unsynchronized `bool`, causing intermittent `CI / Race Shard (scheduler)` failures whenever `TestReleaseCoverageExtraNotificationDisplayFormatting` toggled TTY mode concurrently with `NotificationContext.deliveryLoop`.
2. **Zero-Value Telemetry Aggregator Nil-Clock Panic (`pkg/telemetry/throughput_aggregator.go`, PR `#3426`):** `RecordWorkerSample` guarded `a.clock == nil`, whereas `Snapshot()` and `WorkerDetails()` invoked `a.clock()` directly, panicking on zero-value `&ThroughputAggregator{}`.
3. **Cancelled-Context Worker Drain Bypass (`pkg/scheduler/transceiver/async_router.go`, PR `#3424`):** `AsyncRouter.Stop()` cancelled `ar.ctx` and immediately derived its 2-second drain timeout via `context.WithTimeout(ar.ctx, 2*time.Second)`, causing the drain timeout to expire instantaneously instead of waiting for `ar.wg.Wait()`.
4. **Silent Short-Ref Miss on Namespaced Org Impact Traversal (`pkg/domain/organizational/reference_traversal.go`, PR `#3432`):** `findObjectsReferencingOrgObjects` called a no-op `extractNamespaceID(id)` helper without stripping the namespace prefix, causing namespaced affected org IDs (e.g., `domain:organizational:team:TEAM-1`) to silently miss objects storing short references (`TEAM-1`).
5. **Non-Idempotent Memgraph Connection Pool Closure Panics (`pkg/graph/memgraph/pool.go`, PR `#3433`):** Calling `MemGraphConnectionPool.Close()` more than once risked double-closing `p.connections`, `ReturnConnection` could panic sending on a closed channel after `Close()`, and `GetConnection` could return a zero-value nil connection read from a closed channel.

---

## Decision

1. **Codify Five Production Lifecycle & Concurrency Invariants:**
   - **Atomic Global Mode Flags:** Package-level runtime toggles read by background goroutines (such as `stdoutIsTerminal` in `pkg/scheduler/notifications.go`) MUST use `sync/atomic.Bool` with `.Load()`/`.Store()`/`.Swap()` and explicit nil-receiver/argument guards.
   - **Zero-Value Clock Safety:** Stateful telemetry/metrics aggregators (`pkg/telemetry/throughput_aggregator.go`) MUST route wall-clock reads through a shared `now()` helper that tolerates nil receivers and unset `clock` fields.
   - **Detached Graceful Shutdown Timeouts:** Post-cancellation drain timeouts MUST derive from `context.WithoutCancel(parentCtx)` (`pkg/scheduler/transceiver/async_router.go`) rather than the already-cancelled parent context.
   - **Dual-Form Reference Indexing:** Organizational impact traversal (`pkg/domain/organizational/reference_traversal.go`) MUST index both full namespace IDs and extracted short IDs via `extractIDFromNamespace(extractNamespaceID(id))`.
   - **Idempotent Channel-Backed Pool Closure:** Channel-backed connection pools (`pkg/graph/memgraph/pool.go`) MUST guard `Close()` with `sync.Once` + mutex-protected `closed` state, reject post-close `GetConnection` reads (`conn, ok := <-ch`), and drop/discard post-close `ReturnConnection` calls without sending to closed channels.

2. **Maintain Wave 3 Tier-1 `-race` Coverage Floors Across All 26 Packages:**

| PR | Packages Hardened | Elevated `-race` Coverage | Production Defect Fixed |
|---|---|---:|---|
| `#3422` (`6e38be57d`) | `pkg/scheduler` (`notifications.go`) | Race-free `count=5` | `stdoutIsTerminal` `atomic.Bool` data race + nil guard |
| `#3423` (`c27844d0b`) | `pkg/systemservice/cleanup`, `pkg/systemservice/doctor`, `pkg/testing` | `94.1%–95.7%` | None (pure boundary tests) |
| `#3424` | `pkg/scheduler/transceiver`, `pkg/testkit`, `pkg/cleanup` | `95.1%–97.3%` | `AsyncRouter.Stop` `context.WithoutCancel` drain fix + `linuxProcRoot` seam |
| `#3426` (`eb51fa53c`) | `pkg/ambient`, `pkg/telemetry` (`pkg/daemon/overseer` verified `95.9%`) | `92.2%–97.4%` | `ThroughputAggregator` nil-clock panic fix |
| `#3427` (`b7c80f32a`) | `pkg/git`, `pkg/tui`, `pkg/adapters/golang` | `96.4%–97.6%` | None (pure boundary tests) |
| `#3428` (`6254d6578`) | `pkg/agentclaim`, `pkg/agentonboard`, `pkg/swarm` | `92.5%–94.9%` | None (pure boundary tests) |
| `#3429` | `pkg/steer`, `pkg/primaryorch`, `pkg/adapters/ollama` | `96.8%–97.9%` | None (pure boundary tests) |
| `#3430` | `pkg/swarminit`, `pkg/seatworker`, `pkg/datacell` | `98.0%–99.3%` | None (pure boundary tests) |
| `#3431` | `pkg/testdrive`, `pkg/rollback`, `pkg/testdiscovery` | `95.7%–100.0%` | None (pure boundary tests) |
| `#3432` | `pkg/adapters/cursor`, `pkg/adapters/huggingface`, `pkg/domain/organizational` | `95.6%–100.0%` | `findObjectsReferencingOrgObjects` namespaced short-ref indexing fix |
| `#3433` | `pkg/mcp/testing`, `pkg/graph/memgraph`, `pkg/federation` | `96.1%–97.7%` | `MemGraphConnectionPool` idempotent `Close()` + closed-pool safety fix |

---

## Consequences

- **CI Race Shard Determinism:** Eliminating the `pkg/scheduler` `stdoutIsTerminal` data race removes a recurring intermittent flake from `CI / Race Shard (scheduler)`.
- **Harder Shutdown & Zero-Value Safety:** Telemetry snapshots, async transceiver drains, organizational impact analysis, and memgraph pool teardown are now fail-closed and panic-free under concurrent access and repeated shutdowns.
- **Verification Discipline:** All 11 PRs pass `-race -cover -count=1`, `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police` (`0` findings), `GOOS=linux go vet` & `go test -c`, and `golangci-lint` (`0` issues) with `pkg/utils/fileutil`-only filesystem helpers.
