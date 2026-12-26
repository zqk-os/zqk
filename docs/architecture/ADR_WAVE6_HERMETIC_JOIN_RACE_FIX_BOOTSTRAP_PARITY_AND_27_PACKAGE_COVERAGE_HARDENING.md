# ADR: Wave 6 Hermetic Join Teardown, Cross-OS Parser Seams, Bootstrap Spec Parity & 27-Package Coverage Hardening

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3460` (`3387cc726`), `#3461` (`a826d129d`), `#3462` (`774a79fbd`), `#3463` (`fb50ff321`), `#3465` (`0ee665cef`), `#3466` (`9119ad2e8`), `#3467` (`0ac1f6810`), `#3468` (`8bbf83532`), `#3469` (`67736537f`), `#3375` (`1d8e800d3`)

---

## Context

Following Wave 5 (`ADR_WAVE5_CAS_ORPHAN_QUEUE_DRAIN_AND_CLI_SAFETY_HARDENING.md`), the sixth wave of `v0.15.5` hardening elevated **27 additional `cmd/zqk/`, `cmd/zqk-vet`, and Tier-1 `pkg/` packages** to `94.2%–100.0%` `-race` statement coverage while eliminating four recurring production, cross-OS testability, and release-parity hazards:

1. **Linux CI `TempDir RemoveAll: directory not empty` Race in `cmd/zqk/app` Join Tests (`cmd/zqk/app/join_test.go`, PR `#3461`, `TDE-1798242057912128000-6e5ab6d4`):** Join command tests ran without hermetic storage attached to `cmd.Context()`, allowing the global `ioQueueManager` to issue asynchronous writes into `t.TempDir()` concurrently with Go's `TempDir` cleanup on Linux CI (`Unit Tests (cli-commands)`).
2. **Nil Embedded Context Panic Hazard in `cmd/zqk/utility` (PR `#3463`):** Utility subcommands assumed a non-nil embedded `cli.Context` on command execution paths, risking nil-pointer dereference under minimal or programmatic test/embedded invocations.
3. **Bootstrap CLI Spec Archive Parity Drift (`pkg/bootstrap/archive/bootstrap.tar.gz`, PR `#3375`, `TDE-1798250937744482000-cf4d77f1`):** Modifying `.zqk/cli/specs/agent/hook/continuation_command.yaml` without regenerating `bootstrap.tar.gz` via `make bootstrap-archive` broke `TestBootstrapCLISpecParity_StaticFloor_ArchiveMatchesDisk` (`Unit Tests (core-kernel)`).
4. **OS-Coupled Unreachable Branches in Core Metrics, Hostload & Vet Entrypoints (`cmd/zqk-vet/main.go`, `pkg/metricsrecording/policy.go`, `pkg/hostload/*.go`, PRs `#3460`, `#3466`, `#3469`):** Live OS syscalls (`unix.SysctlRaw`, `/proc` reads, `cpu.Times`) and hard-coded `zqkenv.IsInTest()` guards prevented deterministic, `t.Parallel()`-safe verification of production parsing and async dispatch branches across macOS, Linux, and Windows.

---

## Decision

1. **Codify Wave 6 Hermeticity, Parity & Zero-Global-State Seam Invariants:**
   - **Hermetic Storage Context for CLI Join & App Tests:** CLI command tests that create project state inside `t.TempDir()` MUST attach hermetic `SkipGlobalWiring: true` storage via `cmd.Context()` (and drain/close storage before teardown) so global `ioQueueManager` workers never race `TempDir` cleanup on Linux CI.
   - **Fail-Closed Nil Embedded Context Guards:** CLI command handlers in `cmd/zqk/*` MUST guard against nil embedded `cli.Context` before dereferencing project root, logger, or storage state.
   - **Mandatory Bootstrap Archive Regeneration on CLI Spec Edits:** Any PR mutating `.zqk/cli/specs/**/*.yaml` MUST run `make bootstrap-archive` and pass `TestBootstrapCLISpecParity_StaticFloor_ArchiveMatchesDisk` and `scripts/open-core/check-public-release-payload.sh` (`SEED IMPERMEABILITY: PASS`) before push.
   - **Zero-Global-State Pure Parser & Unexported Seam Discipline:** When testing OS-gated or test-mode-guarded production branches (`pkg/hostload`, `pkg/metricsrecording`, `cmd/zqk-vet`), extract pure parsing helpers (`parseLoadAvgRaw`, `cpuTicksFromTimes`, `parseLinuxLoadAvg`, `parseLinuxCPUTicks`) or isolated struct fields (`osSampler.allowInTest`) rather than mutating process-global state, preserving `t.Parallel()` safety and cross-OS (`GOOS=linux`, `CGO_ENABLED=0`, `GOOS=windows`) compilation parity.
   - **Strict `fileutil`-Only Test Filesystem Abstraction:** All newly authored boundary tests MUST use `github.com/zqk-os/zqk/pkg/utils/fileutil` (zero direct `os.*` filesystem calls), zero `time.Sleep`, zero `t.Skip`/`t.Skipf`, zero naked `go func(...)`, and zero `os.Chmod(0o000)` permissions.

2. **Maintain Wave 6 `-race` Coverage Floors Across All 27 Hardened Packages:**

| PR | Packages Hardened | Elevated `-race` Coverage | Production Fix / Seam |
|---|---|---:|---|
| `#3460` (`3387cc726`) | `cmd/zqk-vet`, `cmd/zqk/query`, `pkg/search/interceptor` | `97.8%–100.0%` | Minimal entrypoint test seams in `cmd/zqk-vet/main.go` |
| `#3461` (`a826d129d`) | `cmd/zqk/capability`, `cmd/zqk/ci`, `cmd/zqk/contextcmd` (+ `cmd/zqk/app`) | `97.3%–100.0%` | Hermetic `SkipGlobalWiring` join test fix (`TDE-6e5ab6d4`) + `capability.go` cleanup |
| `#3462` (`774a79fbd`) | `pkg/metrics/tsdb`, `pkg/execwrap`, `pkg/io` | `96.2%–99.2%` | None (pure boundary tests) |
| `#3463` (`fb50ff321`) | `cmd/zqk/utility`, `cmd/zqk/new`, `cmd/zqk/test` | `94.2%–95.2%` | Nil embedded context guard in `cmd/zqk/utility` |
| `#3465` (`0ee665cef`) | `pkg/system`, `pkg/hive/media`, `pkg/operational` | `95.0%–97.0%` | None (pure boundary tests) |
| `#3466` (`9119ad2e8`) | `pkg/metricsrecording`, `pkg/goroutinelabels`, `pkg/healthcheck/monitors` | `97.9%–100.0%` | Minimal `isInTest = zqkenv.IsInTest` seam in `pkg/metricsrecording/policy.go` |
| `#3467` (`0ac1f6810`) | `pkg/zqkcli`, `pkg/testkit/managedcmd`, `pkg/hive/inbox` | `96.2%–97.5%` | None (pure boundary tests) |
| `#3468` (`8bbf83532`) | `pkg/verification/matrix/scanners`, `pkg/studio`, `pkg/systemcheck/snapshot` | `95.9%–99.2%` | None (pure boundary tests) |
| `#3469` (`67736537f`) | `pkg/telemetry/llmtranscript`, `pkg/hostload`, `pkg/cliapp/context` | `97.4%–99.4%` | Pure cross-OS parser seams & isolated `allowInTest` field in `pkg/hostload` |

---

## Consequences

- **Zero Linux CI Join Teardown Flakes:** Attaching hermetic `SkipGlobalWiring: true` storage to `cmd.Context()` eliminates post-teardown `ioQueueManager` writes in `cmd/zqk/app`, stabilizing all `Unit Tests (cli-commands)` shards.
- **Cross-OS Verification Parity:** Pure parser seams in `pkg/hostload` and `fileutil`-only boundary suites guarantee deterministic `95%–100%` coverage across macOS ARM64, Linux CI, `CGO_ENABLED=0`, and Windows builds without root-container permission flakiness.
- **Release-Ready Bootstrap Impermeability:** Enforcing `make bootstrap-archive` parity alongside `TestBootstrapCLISpecParity_StaticFloor_ArchiveMatchesDisk` prevents CLI spec drift from shipping in `pkg/bootstrap/archive/bootstrap.tar.gz`.
