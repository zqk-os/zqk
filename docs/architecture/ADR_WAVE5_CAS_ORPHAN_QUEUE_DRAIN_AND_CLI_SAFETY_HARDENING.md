# ADR: Wave 5 CAS Orphan Queue Drain, CLI Safety Fixes & 30-Package Coverage Hardening

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3443` (`12f19a0f6`), `#3445` (`847c245f3`), `#3446` (`4734d5a9d`), `#3447` (`b32b1f2b5`), `#3448` (`9f5aa8f67`), `#3449` (`2401e3762`), `#3450` (`551f013e7`), `#3451` (`977c75f37`), `#3454` (`3a0304c2c`), `#3455` (`1a62eca7b`)

---

## Context

During the fifth wave of `v0.15.5` `-race` statement coverage hardening (30 additional Tier-0 storage, Tier-1 maintenance, and `cmd/zqk` CLI command packages), boundary testing exposed **four genuine production concurrency, process-safety, and resource-leak defects** that directly impacted CI stability and operator safety:

1. **CAS Orphan Cleanup Queue Shutdown & Drain Races (`pkg/storage/cas/cas_orphan_cleanup_queue.go`, `cas_orphan_cleanup_queue_worker.go`, PR `#3447`):** Under concurrent shutdown and enqueue activity, `EnqueueCleanup` and `startWorker` could race with `wgManager.Wait(...)`, cancelled-before-start workers launched via `StartWithContext` could leave `workerRunning == 1` with queued items stranded, `<-ctx.Done()` exited without flushing buffered batches, and `scheduleOrphanRetry` blocked on non-cancellable `time.Sleep(backoffDelay)`. This caused intermittent `storage_queue_shutdown_some_queues_not_fully_drained` warnings and `TempDir RemoveAll: directory not empty` teardown flakes on Linux CI.
2. **Recursive Go Test-Binary Fork Bomb in Matrix Remediation (`cmd/zqk/matrix/remediation.go`, PR `#3450`):** `ZQKRemediationHook.OnPolicyFailure` fell back to `fileutil.Executable()` when `<repoRoot>/bin/zqk` did not exist. Under `go test`, `fileutil.Executable()` resolves to `.../matrix.test`, causing tests without a built `bin/zqk` binary to recursively re-execute `matrix.test` until timeout and leave orphaned grandchild processes.
3. **Studio HTTP Server & TCP Listener Leak on Early Output Error (`cmd/zqk/ui/ui.go`, PR `#3451`):** `zqk ui` started a `studio.Server` listener and only shut it down on the normal exit path; early `cli.WriteOutput` error returns skipped shutdown, leaking the bound TCP listener and serving goroutines.
4. **Unrooted Project Directory Lock Creation in Steward CLI (`cmd/zqk/kernel/steward.go`, PR `#3454`):** Because `cli.NewProcessor` resolves `ProjectRoot()` to `"."` when executed outside an initialized ZQK workspace, `resolveStewardDaemon`'s `projectRoot == ""` check was bypassed, allowing `zqk kernel steward daemon` and `sweep` to silently create `.zqk/` lock directories in arbitrary non-project directories instead of failing closed.

---

## Decision

1. **Codify Wave 5 Production Safety & Lifecycle Invariants:**
   - **Serialized Fail-Closed Queue Shutdown & Full Drain:** `CASOrphanCleanupQueue` MUST serialize `EnqueueCleanup` and `startWorker` against shutdown via `closed atomic.Bool`, `lifecycleMu sync.RWMutex`, and `beginShutdown()`, start workers via `StartSimple` with explicit closed/canceled checks, drain all queued requests and batches on `<-ctx.Done()` (`drainRemainingOrphanRequests` / `flushRemainingOrphanBatches`), and wait on `q.ctx.Done()`-cancellable `time.NewTimer` retries.
   - **Never Re-Execute `*.test` Binaries as `zqk`:** Subprocess launchers resolving the `zqk` executable MUST guard `fileutil.Executable()` with `zqkenv.IsTestBinaryPath(exe)` so Go test binaries never recursively spawn themselves.
   - **Idempotent Deferred Server Teardown:** CLI commands that bind listeners (including `cmd/zqk/ui`) MUST register a bounded `defer` shutdown immediately after constructing/starting the server so early write or formatting errors never leak sockets or goroutines.
   - **Fail-Closed Project Root Validation:** Commands that mutate or lock `.zqk/` state (including `cmd/zqk/kernel/steward.go`) MUST reject both empty (`""`) and uninitialized `"."` fallback roots before touching disk.

2. **Maintain Wave 5 `-race` Coverage Floors Across All 30 Hardened Packages:**

| PR | Packages Hardened | Elevated `-race` Coverage | Production Fix / Hardening |
|---|---|---:|---|
| `#3443` (`12f19a0f6`) | `cmd/zqk/plan`, `cmd/zqk/observer`, `cmd/zqk/mesh` | `95.0%–97.2%` | None (pure boundary tests) |
| `#3445` (`847c245f3`) | `cmd/zqk/reports`, `cmd/zqk/mcp`, `cmd/zqk/swarm` | `94.0%–98.2%` | None (pure boundary tests) |
| `#3446` (`4734d5a9d`) | `cmd/zqk/app`, `cmd/zqk/sync`, `cmd/zqk/workflow` | `93.5%–95.9%` | None (pure boundary tests) |
| `#3447` (`b32b1f2b5`) | `pkg/maintenance`, `pkg/storage/cas`, `pkg/storage/crud` | `94.4%–97.8%` | `cas_orphan_cleanup_queue` shutdown, drain, and retry-timer fixes |
| `#3448` (`9f5aa8f67`) | `cmd/zqk/callback`, `cmd/zqk/broker`, `cmd/zqk/domain` | `97.1%–98.2%` | None (pure boundary tests) |
| `#3449` (`2401e3762`) | `cmd/zqk/gate`, `cmd/zqk/grant`, `cmd/zqk/feed` | `96.2%–98.4%` | None (pure boundary tests) |
| `#3450` (`551f013e7`) | `cmd/zqk/matrix`, `cmd/zqk/prime`, `cmd/zqk/validate` | `96.7%–100.0%` | `cmd/zqk/matrix/remediation.go` `IsTestBinaryPath` fork-bomb fix |
| `#3451` (`977c75f37`) | `cmd/zqk/refactor`, `cmd/zqk/ui`, `cmd/zqk/graph` | `97.1%–99.3%` | `cmd/zqk/ui/ui.go` deferred studio server shutdown on output error |
| `#3454` (`3a0304c2c`) | `cmd/zqk/kernel`, `cmd/zqk/state`, `cmd/zqk/grep` | `98.2%–99.7%` | `cmd/zqk/kernel/steward.go` unrooted `"."` project-root guard |
| `#3455` (`1a62eca7b`) | `cmd/zqk/eval`, `cmd/zqk/spec`, `cmd/zqk/steer` | `96.7%–99.7%` | None (pure boundary tests) |

---

## Consequences

- **Deterministic Linux CI Teardown:** Fixing `cas_orphan_cleanup_queue` shutdown and drain eliminates background `.zqk` file writes after test teardown, preventing `TempDir RemoveAll: directory not empty` flakes across `Unit Tests (cli-commands)` shards.
- **Process & Socket Safety Under Faults:** Neither missing `bin/zqk` binaries nor early CLI output write failures can leak recursive test subprocesses or bound studio TCP listeners.
- **Zero Accidental Non-Project State Pollution:** Invoking `zqk kernel steward` outside a ZQK workspace now fails closed instead of mutating the caller's working directory.
