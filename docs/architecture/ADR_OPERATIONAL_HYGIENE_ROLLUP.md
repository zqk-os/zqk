# ADR: Operational Hygiene Rollup — Calibrated Verification Budgets & Allowlisted Root Artifact Cleanup

**Status**: Accepted  
**Date**: 2026-12-22  

---

## Context

Deterministic maintenance sweeps, VDS verification runs, and short-mode unit test loops surfaced four recurring operational friction and disk-hygiene failure modes:

1. **Premature Child Timeout Clamping on `plan prune`**: When sweeping 10+ merged agent worktrees under a non-`zqk` parent process (for example an IDE or CI harness), the CLI `TimeoutHook` clamped explicit `--timeout` flags down to the 2-minute `childMaxTimeout` cap because `plan prune` lacked a dedicated rule with `child_max_timeout_exempt_if_explicit: true`.
2. **Unbounded VDS Chunk Fan-Out (`launch-go-module-canonical`)**: The `launch-go-module-canonical` chunk in `docs/quality/vds_chunks.yaml` executed `go test ./cmd/zqk/... -timeout 60s`, fanning out across every `cmd/zqk` subpackage under a tight 60-second ceiling and causing spurious VDS verification timeouts unrelated to module canonicality.
3. **Redundant Full Greenfield Init in `-short` Starter Lifecycle Tests**: `cmd/zqk/system` starter-lifecycle tests executed full `zqk system init --force` (including ~50–80s of docman/policy/prompt/agent-onboard work) even under `go test -short`, slowing fast feedback loops and risking short-mode package timeouts.
4. **Ephemeral Root Test/Coverage Artifact Accumulation**: Routine `go test -coverprofile=...`, compiled test binaries (`*.test`), `make_test.log`, and documentation release bundles (`dist-docs.tar.gz`) accumulate in the repository root. Cleanup must reclaim these ephemeral files automatically without ever risking tracked source files, active binaries (`bin/`), live `.zqk/` CAS state, unrelated `*.tar.gz` archives, symlinks, or in-flight test outputs.

---

## Decision

We standardize a four-part operational hygiene policy across CLI timeout governance, VDS chunk verification, test fixture calibration, and `pkg/resourcehygiene` / `pkg/scheduler` maintenance sweeps:

### 1. Explicit Timeout Exemption for `plan prune`
- Added a dedicated `plan prune` rule (`timeout: 5m`, `idle_shutdown_duration: 5m`, `child_max_timeout_exempt_if_explicit: true`) across all three timeout configuration surfaces so shipped configs, consumer fallbacks, and init scaffolding stay strictly aligned:
  - [`config/command_timeouts.yaml`](../../config/command_timeouts.yaml)
  - [`pkg/cli/timeout_hook_timeout_calculation.go`](../../pkg/cli/timeout_hook_timeout_calculation.go) (`builtinCommandTimeoutRules`)
  - [`cmd/zqk/system/init_gut_check.go`](../../cmd/zqk/system/init_gut_check.go)
- Without an explicit `--timeout`, `plan prune` remains subject to the default child timeout ceiling; when an operator or automation passes an explicit `--timeout`, `TimeoutHook` honors it for large worktree sweeps.
- Verified by `TestCommandTimeouts_planPruneHonorsExplicitTimeoutExemption` in [`pkg/cli/command_timeouts_config_test.go`](../../pkg/cli/command_timeouts_config_test.go).

### 2. VDS `launch-go-module-canonical` Chunk Budget Calibration
- Scoped the runnable verification command for `launch-go-module-canonical` in [`docs/quality/vds_chunks.yaml`](../../docs/quality/vds_chunks.yaml) to a targeted, bounded smoke test (`ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -short ./cmd/zqk -run TestMainInit_PinsNetdnsGoAndBuildsRootCommand -timeout 120s`) rather than an unbounded `./cmd/zqk/...` fan-out under a 60s timeout.
- Guarded against regression via `TestLoadRepoVDSChunks_LaunchGoModuleCanonicalCalibrated` in [`pkg/vds/evaluate_test.go`](../../pkg/vds/evaluate_test.go).

### 3. `-short` Starter Lifecycle Fixture Optimization
- Introduced `prepareStarterLifecycleWorkspace` in [`cmd/zqk/system/starter_lifecycle_test.go`](../../cmd/zqk/system/starter_lifecycle_test.go) and wired it into [`cmd/zqk/system/init_isolation_test.go`](../../cmd/zqk/system/init_isolation_test.go) when `testing.Short()` is active.
- Under `-short`, tests seed the exact bootstrap schema plane, config files, operator persona, and production starter/clean kernel graph directly (preserving every command execution path and assertion), while full `NewInitCmd()` greenfield execution continues to run in non-short mode.

### 4. Allowlisted Root Test/Coverage Artifact Cleanup
- Added `CleanRootBuildArtifacts`, `IsAllowlistedRootArtifact`, and `DefaultRootBuildArtifactOptions` in [`pkg/resourcehygiene/root_artifacts.go`](../../pkg/resourcehygiene/root_artifacts.go).
- **Strict Explicit Allowlist** (direct children of `projectRoot` only):
  - `*.out` (non-empty stem, e.g. `coverage.out`, `cov.out`)
  - `*.test` (non-empty stem, e.g. `pkg.test`, `zqk.test`)
  - `make_test.log`
  - `dist-docs.tar.gz`
- **Operational Controls**:
  - `DryRun` mode reports matched files (`WouldRemove`) and reclaimable bytes (`BytesReclaimed`) without mutating disk state.
  - Configurable `MinAge` (default `DefaultRootArtifactMinAge = 30m`) protects active in-flight test runs from mid-run deletion while honoring explicit `MinAge: 0` for immediate cleanup and tests.
- **Fail-Closed Negative Boundaries**:
  - Rejects empty, whitespace, relative, non-existent, or non-directory `projectRoot` inputs and negative `MinAge` values.
  - Strictly non-recursive (`fileutil.ReadDir` on `projectRoot` only) — never descends into `pkg/`, `cmd/`, `bin/`, or `.zqk/` CAS/state directories.
  - Uses `fileutil.Lstat` and refuses symlinks (including symlinks named `*.out` pointing outside `projectRoot`), directories (e.g. `dir.out`), and non-regular nodes.
  - Preserves all non-allowlisted root files (`README.md`, `go.mod`, `Makefile`, `*.go`, `bootstrap.tar.gz`, and any other `*.tar.gz` archive).
  - When `.git` metadata is present at `projectRoot`, queries `git ls-files` and preserves all git-tracked files, failing closed without deleting anything if the git index query errors.
- **Maintenance Wiring**:
  - Wired into `ExecuteHygiene` (`HygieneOptions.SweepRootArtifacts`, `HygieneOptions.RootArtifactMinAge`) in [`pkg/resourcehygiene/reaper.go`](../../pkg/resourcehygiene/reaper.go) and [`pkg/resourcehygiene/types.go`](../../pkg/resourcehygiene/types.go), reporting both `RootArtifactsReaped` and `BytesReclaimed`.
  - Exposed as the `sweep_root_artifacts` step in [`pkg/scheduler/handlers_cleanup_config.go`](../../pkg/scheduler/handlers_cleanup_config.go) (supporting `min_age`/`older_than` and `dry_run`) and executed with default safe age gating during scheduled idle cleanup in [`pkg/scheduler/handlers_idle_cleanup.go`](../../pkg/scheduler/handlers_idle_cleanup.go).

---

## Consequences

- **Positive**:
  - Large `plan prune` worktree sweeps honor explicit operator timeouts without relaxing default child safety bounds.
  - VDS `launch-go-module-canonical` verification and `cmd/zqk/system` `-short` test suites execute deterministically within calibrated budgets.
  - Ephemeral root coverage profiles, compiled `*.test` binaries, `make_test.log`, and `dist-docs.tar.gz` are reclaimed automatically with exact byte telemetry and fail-closed safety boundaries.
- **Trade-off**:
  - Newly created allowlisted root artifacts remain on disk for `DefaultRootArtifactMinAge` (30 minutes) during automated sweeps unless cleaned explicitly with `MinAge: 0`, intentionally prioritizing in-flight test safety over immediate reclamation.
