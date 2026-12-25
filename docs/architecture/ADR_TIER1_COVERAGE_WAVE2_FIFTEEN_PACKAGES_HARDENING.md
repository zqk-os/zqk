# ADR: Tier-1 Coverage Hardening Wave 2 (15 Core Runtime, Mutation, Adapter & Observability Packages)

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3416` (`7d416c441`), `#3417` (`013f84f1a`), `#3418` (`ed68465da`), `#3420` (`3f4e4aa36`), `#3421` (`80a823642`)

---

## Context

Following the initial 12-package Tier-1 coverage hardening wave codified in `ADR_TIER1_COVERAGE_WAVE_AND_CROSS_OS_VERIFICATION_HARDENING.md` (PRs `#3412`–`#3415`), a full sweep of remaining `pkg/` subsystems identified fifteen additional Tier-1 packages sitting between `80.4%` and `91.4%` race-enabled statement coverage across five functional planes:

1. **Skill Breeding, Package Catalogs & Atomic File I/O** (`pkg/skills/breeding`, `pkg/packagereadme`, `pkg/utils/fileutil`)
2. **CLI Bootstrap Runtime, Async Health & Broker Approval** (`pkg/cli/rootruntime`, `pkg/systemcheck/asynccheck`, `pkg/broker/approval`)
3. **CAS Mutations, Test Helpers & POSIX Syscalls** (`pkg/mutation`, `pkg/testutil`, `pkg/utils/syscallutil`)
4. **Git Object Plumbing, Skill Evolution & MCP IDE Adapters** (`pkg/gitplumbing`, `pkg/evolution`, `pkg/mcp/ideadapter`)
5. **Graph Traversal, Stream Observers & Daemon Liveness** (`pkg/traversal`, `pkg/observer`, `pkg/liveness`)

Uncovered blocks in these packages included POSIX lock-file unlink retries (`!SameInode` contention), non-root `EPERM` escalation paths, concurrent approval callback conflicts, ZQL lexer/parser rollback unwind boundaries, JSON-RPC heartbeat concurrency, and stream tee/interpreter shutdown drains.

---

## Decision

Elevate all fifteen Tier-1 packages above `95.2%–100.0%` race-enabled statement coverage via isolated `coverage_elevation_boundary_test.go` suites with **zero production `.go` mutations**, **zero `time.Sleep` calls**, **zero `t.Skip` calls**, **zero direct `os.*` file calls** (`pkg/utils/fileutil` exclusively), **zero `zqk-vet -suite qa_ast` findings**, and **verified Linux + Darwin cross-OS parity** (`GOOS=linux go vet` and `GOOS=linux go test -c` + `scripts/open-core/check-public-release-payload.sh`):

| Wave / PR | Package | Baseline | Elevated (`-race`) | Delta | Primary Hardened Boundaries |
|---|---|---:|---:|---:|---|
| PR `#3416` | `pkg/skills/breeding` | `86.9%` | **`100.0%`** | `+13.1pp` | NaN/Inf threshold rejection, cancelled context loops, nil mutator guards, LLM error boundaries |
| PR `#3416` | `pkg/packagereadme` | `86.1%` | **`99.1%`** | `+13.0pp` | Target discovery, symlink skipping, drift detection, GoDoc filtering, read-only write errors |
| PR `#3416` | `pkg/utils/fileutil` | `90.8%` | **`95.2%`** | `+4.4pp` | Removed-cwd `Getwd` failure, YAML IO clamps, protected-root write guard, `/dev/null` IO boundaries |
| PR `#3417` | `pkg/cli/rootruntime` | `89.5%` | **`97.8%`** | `+8.3pp` | Fallback context hydration, CPU profile contention, parent-death/exit watchdogs, nil-stderr drain |
| PR `#3417` | `pkg/systemcheck/asynccheck` | `89.7%` | **`97.3%`** | `+7.6pp` | Semaphore saturation cancel, double-checked coordinator locking, global drain timeout propagation |
| PR `#3417` | `pkg/broker/approval` | `91.2%` | **`99.3%`** | `+8.1pp` | Audit-failure pending rollback, `ErrActionConflict` replay audit, grant issuance failure release |
| PR `#3418` | `pkg/mutation` | `91.4%` | **`99.2%`** | `+7.8pp` | Duplicate `COMMIT` fail-closed, ZQL parser syntax errors, preflight pattern/range checks, atomic unwind |
| PR `#3418` | `pkg/testutil` | `90.4%` | **`98.6%`** | `+8.2pp` | Subprocess PID discovery/termination, read-only PID dir removal, negative-PID & `EPERM` reporting |
| PR `#3418` | `pkg/utils/syscallutil` | `80.4%` | **`97.8%`** | `+17.4pp` | Closed-handle `EBADF`/`ErrClosed` release, read-only dir unlink, concurrent `!SameInode` retry exhaustion |
| PR `#3420` | `pkg/gitplumbing` | `88.9%` | **`95.3%`** | `+6.4pp` | Non-repo errors, unborn `HEAD` fallback, NUL-byte/dash-ref guards, snapshot blob timestamp fallback |
| PR `#3420` | `pkg/evolution` | `90.3%` | **`98.1%`** | `+7.8pp` | Signed reputation updates, store/spine error propagation, NaN discount clamping, invalid bundle signatures |
| PR `#3420` | `pkg/mcp/ideadapter` | `90.9%` | **`97.8%`** | `+6.9pp` | JSON-RPC ID decoding, disconnected initialize/forward failures, full-buffer drop, heartbeat cancellation |
| PR `#3421` | `pkg/traversal` | `87.5%` | **`97.3%`** | `+9.8pp` | Multi-key hash joins, three-valued `evaluateExprTruth`, persisted query index corruption, streaming errors |
| PR `#3421` | `pkg/observer` | `88.4%` | **`95.6%`** | `+7.2pp` | `StreamTee` shutdown drains, `StreamInterpreter` corrupt/redaction guards, extractor/query cancellations |
| PR `#3421` | `pkg/liveness` | `90.6%` | **`96.3%`** | `+5.7pp` | Invalid packet guards, `DecayTracker` nil clones, stale socket cleanup, `readLoop` & `sweepLoop` ticks |

---

## Consequences

- **Positive:** Combined with Wave 1 (`ADR_TIER1_COVERAGE_WAVE_AND_CROSS_OS_VERIFICATION_HARDENING.md`), 27 Tier-1 packages across the `v0.15.5` hardening campaign now maintain `95.2%–100.0%` race-enabled statement coverage, raising the average floor by `+8.6pp` with zero production regressions.
- **Positive:** Every single PR (`#3416`, `#3417`, `#3418`, `#3420`, `#3421`) passed all 33–34 full-matrix CI checks on the first push because the 7-gate pre-push checklist (`-race`, `qa_ast`, `zqk-vet`, `GOOS=linux go vet` + `go test -c`, `golangci-lint`, `check-public-release-payload.sh`, and `sync-package-readme-index`) caught OS/hygiene/payload issues before remote execution.
- **Trade-off:** ~5,120 lines of isolated boundary tests were added across 15 `coverage_elevation_boundary_test.go` files; all remain strictly scoped to package-local test files and indexed cleanly in `pkg/README.md`.
