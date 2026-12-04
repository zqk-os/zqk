# ADR: Test Resource Governance & Fork-Bomb Prevention

**Status**: Accepted  
**Date**: 2026-12-04  
**Backlog Item**: `BLI-1796420726831004000-bc1294d3`  
**Related PRs**: `#1510` (overseer `isGoTestBinary` guard)

---

## Context

Compiled Go test binaries (`*.test`, e.g. `daemon.test`, `scheduler.test`, `storage.test`) can inadvertently dominate or fork-bomb a developer host in two ways:

1. **Recursive Self-Spawning Fork Bombs**: Code under test resolves its own executable via `os.Executable()` / `fileutil.Executable()` and spawns child daemons or helper processes. When a test invokes `zqk daemon run` or a daemon launcher directly, the child binary is `*.test` rather than `zqk`, which can re-enter test execution recursively and exhaust OS process tables (observed at 4,278 concurrent `daemon.test` PIDs, causing host-wide starvation and transient failures in unrelated processes).
2. **Unbounded Default Test Parallelism**: Routine `go test` runs default to full `GOMAXPROCS` and normal OS scheduling priority, starving critical host services (overseer, scheduler, privileged-writer, IDE sessions, interactive tools). While high-throughput performance runs are occasionally desired, they must be an explicit opt-in rather than the default.

---

## Decision

We enforce **three-layer defense-in-depth** across `pkg/execwrap`, `pkg/daemon/overseer`, `pkg/testkit`, and `Makefile`:

### Layer 1: Fail-Closed Test-Binary Fork-Bomb Guards
- **Overseer Daemon Guard (`pkg/daemon/overseer/supervisor.go`, PR `#1510`)**: `Supervisor.launchDaemonLocked` refuses to spawn `*.test` / `*.test.exe` binaries as supervised daemons unless `TEST_OVERSEER_HELPER` or a custom test executor is explicitly injected.
- **Central Process-Tree Depth Guard (`pkg/execwrap/fork_bomb_guard.go`)**: `execwrap.Command`, `execwrap.CommandContext`, and `testkit.ManagedCommand` invoke `execwrap.ApplyTestBinarySpawnGuard(cmd, name)`. Whenever `name` is a Go test binary (`*.test` / `*.test.exe`), `ZQK_TEST_SPAWN_DEPTH` is tracked and incremented across child environments. At `depth >= DefaultMaxTestSpawnDepth` (`2`), `cmd.Err` is set to `ErrTestBinaryForkBombGuard` so `cmd.Start()` / `cmd.Run()` fails closed **without calling `fork()`/`exec()`**. Non-test binaries incur zero overhead.

### Layer 2: Host-Friendly Default CPU & Scheduling Budget
- **In-Process `GOMAXPROCS` Cap (`pkg/testkit/resource_guard.go`)**: Inside compiled Go `*.test` binaries on local developer hosts, `ApplyHostFriendlyTestBudget()` caps `GOMAXPROCS` to `min(4, max(1, NumCPU/2))`, guaranteeing ≥50% CPU headroom for critical host work.
- **Low-Priority `Makefile` Defaults**: `make test-unit`, `make test-unit-all`, `make test-race`, `make test-integration-go`, and `make test-coverage` run with `nice -n 10` and `-p 2 -parallel 2` by default.

### Layer 3: Process-Group Containment & Explicit Opt-In Performance Mode
- **Process-Group Cleanup (`pkg/testkit/managedcmd`)**: `testkit.ManagedCommand` spawns child commands in isolated process groups (`Setpgid: true`) and kills the entire process group on context cancel or `t.Cleanup`.
- **Opt-In High-Resource Performance Runs**:
  - `make test-perf` or `TEST_PERF=1 make test-unit-all` sets `ZQK_TEST_UNBOUNDED_RESOURCES=1`, removes `nice` and `-p 2 -parallel 2`, and restores full `runtime.NumCPU()` parallelism.
  - Dedicated CI runners (`CI=true` / `GITHUB_ACTIONS=true`) and explicit caller `GOMAXPROCS` / `ZQK_TEST_MAX_PROCS` / `ZQK_TEST_MAX_SPAWN_DEPTH` overrides are automatically honored.

---

## Consequences

- **Positive**: Runaway `*.test` fork bombs are structurally impossible across all packages using `execwrap` or `testkit.ManagedCommand`; routine local test runs no longer starve daemons or IDE sessions.
- **Trade-off**: Routine local test suites run slightly slower by design to protect host stability; developers running benchmarks or stress suites simply pass `TEST_PERF=1` or `ZQK_TEST_UNBOUNDED_RESOURCES=1`.
