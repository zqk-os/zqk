# ADR: Deterministic Test Isolation, Host-Global Config Guards, and LIFO TempDir Teardown

**Status:** Accepted  
**Date:** December 2026  
**Scope:** Test infrastructure (`pkg/testutil`, `pkg/testkit`), MCP installers (`pkg/mcp`), migration/storage lifecycle (`pkg/migration`, `pkg/storage/file`), and CI reliability (`Integration Tests (Built Asset)` and partitioned unit shards).

---

## Context

Under strict 19-gate `main` branch protection, every transient test flake or host side effect directly degrades delivery velocity and developer trust. Four distinct incidents surfaced a shared underlying anti-pattern family:

1. **Subprocess Host-Global Leakage (#1652):** Acceptance tests spawning the compiled `zqk` CLI binary without isolating `HOME`, `XDG_CONFIG_HOME`, `USERPROFILE`, `APPDATA`, and `LOCALAPPDATA` caused `agent-onboard` / MCP installation paths to write dangling temp-dir entries into real developer host-global configs (Claude Code, Claude Desktop, Cursor, Aider). Because subprocess binaries run outside the Go test harness, `testing.Testing()` alone was false inside the child process.
2. **Untracked Async Event Emitters Racing `t.TempDir()` Cleanup (#1649):** `pkg/migration` spawned fire-and-forget goroutines emitting coordinator audit/metric files into the test `projectRoot`, causing Linux `unlinkat ... directory not empty` failures when `t.TempDir()` executed `os.RemoveAll`.
3. **POSIX File-Lock Dead-PID Reclamation Race (#1647):** `FileLock.reclaimIfStale()` could observe a just-exited previous holder's PID during high-contention multi-process lock handoff and unlink a newly acquired live lock inode, causing intermittent failures in `TestFileLock_UnlinkOnUnlock_MultiProcessMutualExclusion`.
4. **Wall-Clock Startup Races in Async Waiter Tests (#1630):** Tests synchronizing producer/consumer goroutines with fixed sleeps instead of readiness signals flaked intermittently under loaded CI runners.

---

## Decision

We codify four mandatory invariants across all Go packages and test suites:

### 1. Strict Environment Isolation + Fail-Closed Host-Global Config Guards
- Every unit, integration, or acceptance test that invokes `agent-onboard`, `mcp install`, `mcp ensure`, `AutoInstall`, `InstallToIDE`, `PruneStaleEntries`, or spawns a `zqk` CLI subprocess MUST isolate `HOME`, `XDG_CONFIG_HOME`, `USERPROFILE`, `APPDATA`, and `LOCALAPPDATA` inside `t.TempDir()` (via `testutil.IsolateHome(t)` / `IsolatedHomeEnv`) and pass `ZQK_TESTING=1` to child processes.
- Host-global MCP config writers (`InstallToIDE`, `pruneConfigFile`) MUST enforce a fail-closed guard under test execution (`testing.Testing() || zqkenv.IsInTest()`): refuse any write outside `projectRoot` unless the symlink-resolved target path resides inside `os.TempDir()`.

### 2. Tracked Async Writer Draining via LIFO `t.Cleanup`
- Subsystems that emit asynchronous files into `projectRoot` MUST track in-flight emitters per `projectRoot` and expose a deterministic drain hook (e.g., `DrainMigrationEvents(projectRoot)` registered with `storage.RegisterProjectTestTeardownHook`).
- Tests MUST register drain cleanups **after** `t.TempDir()` and storage teardown registration so Go's LIFO `t.Cleanup` order drains async writers first, shuts down storage second, and removes `t.TempDir()` last.

### 3. Deterministic Synchronization Over Wall-Clock Sleeps
- Producer/consumer and journal-watcher tests MUST synchronize startup and readiness using channels, barriers, or polling helpers with bounded timeouts rather than fixed `time.Sleep` assumptions.

### 4. Inode-Safe POSIX Lock Reclamation
- `FileLock.reclaimIfStale()` MUST enforce a dead-PID grace window and inode verification (`os.SameFile`) so a waiter never unlinks a replacement live lock inode during rapid multi-process handoff.

---

## Consequences

- **Positive:** Developer hosts remain strictly untouched during `go test ./...` (preserving ZQK's zero-side-effect project-scoped guarantee); Linux CI `TempDir` teardown and multi-process file-lock flakes are eliminated at the root cause.
- **Trade-offs:** Any new test calling host-global MCP installers without `testutil.IsolateHome(t)` will now fail fast with an explicit remediation message rather than silently mutating `$HOME`.
