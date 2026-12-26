# ADR: Wave 7 Deterministic Retry Seams, Public-Payload Scrub Enforcement & 30-Package Tier-1 Coverage Hardening

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3470` (`b9eca20be`), `#3471` (`df9a9a2de`), `#3472` (`fd6a2fb30`), `#3473` (`fa03f97d5`), `#3474` (`8d5809bf6`), `#3475` (`845bf1b57`), `#3476` (`e79bd11bd`), `#3477` (`e630d0357`), `#3478` (`6b4a06341`), `#3481` (`4e72c020a`), `#3482` (`66751ce48`), `#3483` (`b1195d1c1`), `#3487` (`bc011ea74`)

---

## Context

Following Wave 6 (`ADR_WAVE6_HERMETIC_JOIN_RACE_FIX_BOOTSTRAP_PARITY_AND_27_PACKAGE_COVERAGE_HARDENING.md`), Wave 7 eliminated every remaining `core-kernel` package below `92.6%` (`30` Tier-1 packages elevated to `95.0%–100.0%` `-race` statement coverage) while resolving four systemic reliability and release-boundary defects:

1. **Linux CI `Race Shard (storage-core)` Retry-Timeout Flake (`pkg/storage/id_generation/coverage_elevation_boundary_test.go`, PR `#3487`):** `TestBatchGeneratorScan_RetryLoop_NonParallel` configured `ReadDirTimeout: 0` and `time.AfterFunc(5*time.Millisecond, cancel)` to exercise retry exhaustion and backoff cancellation. On fast Linux CI tmpfs runners, `ReadDir` intermittently completed before the zero-duration timeout select triggered, causing sporadic `expected retry exhaustion error with zero ReadDirTimeout` failures across unrelated PRs. A secondary `-count=2` state leak in `registry_test.go` (`TestRegisterStrategy_Errors`) also left `"test_strat_unique"` registered across repeated test runs.
2. **Command-Path Token Boundary Matching in Daemon Timeout Hooks (`pkg/cli/timeout_hook_*.go`, PR `#3473`):** Substring matching on `"ui"` misclassified `zqk object requirements` as a long-running daemon command, dropping command metrics collection for matching subcommands.
3. **Public Release Payload Studio-ID Scrub Enforcement in Architecture Docs (PR `#3483`):** Embedding internal nanos-hex kernel object identifiers inside checked-in `docs/architecture/*.md` files tripped `scripts/open-core/check-public-release-payload.sh` (`G15` / `TestPublicPayloadCheck_FunctionalAcceptance` / `TestSupplyChain_PayloadLeakGuard_NegativeBoundary`) across CI shards.
4. **Cross-OS & Filesystem Boundary Reachability (`pkg/crypto/stamp.go`, `pkg/process/*.go`, `pkg/safepath/join.go`, `pkg/idebridge/control.go`, PRs `#3474`, `#3476`, `#3481`, `#3482`):** OS-gated `/proc` and Windows branches, Ed25519 stamp helper checks, symlink containment loops, and low-level file write/close faults could not be deterministically exercised on healthy macOS and Linux CI runners without minimal unexported test seams.

---

## Decision

1. **Codify Wave 7 Determinism, Release-Boundary & Test-Seam Invariants:**
   - **Zero Wall-Clock Retry/Timeout Races in Unit & Race Suites:** Retry exhaustion and backoff cancellation tests MUST use channel-synchronized unexported function seams (`readDirFn`, `waitRetryBackoffFn` in `pkg/storage/id_generation/batch_generator_scan.go`) rather than zero-duration timeouts or `time.AfterFunc` wall-clock races, and MUST pass `-race -count=20` deterministically.
   - **Mandatory `-count=2` Global Registry Hygiene:** Any test registering synthetic entries into package-level registries (such as `id_generation` strategy maps) MUST clean up via `t.Cleanup` under the package lock so `-count=2` runs are strictly idempotent.
   - **Zero Internal Nanos-Hex Kernel IDs in Checked-In Public Docs & Product Code:** Architecture docs (`docs/architecture/*.md`), guides, scripts, and product Go files MUST NEVER embed internal nanos-hex kernel object identifiers; reference merged PR numbers, commit SHAs, and package paths instead, and verify `scripts/open-core/check-public-release-payload.sh` (`RESULT=PASS`) on every docs or code PR.
   - **Token-Boundary Daemon Command Matching:** Daemon timeout/classification hooks in `pkg/cli` MUST match command fragments on command-path token boundaries rather than raw substrings so unrelated CLI subcommands retain accurate command metrics.
   - **Minimal Unexported Cross-OS & Fault-Injection Seams:** Where OS-conditional branches (`pkg/process`), symlink loops (`pkg/safepath`), write/close IO faults (`pkg/idebridge`), or signature verification checks (`pkg/crypto`) sit behind unreachable host syscalls, prefer minimal unexported helper/seam functions preserving exact exported APIs and zero behavioral change.

2. **Maintain Wave 7 `-race` Coverage Floors Across All 30 Hardened Tier-1 Packages:**

| PR | Packages Hardened | Elevated `-race` Coverage | Production Fix / Seam |
|---|---|---:|---|
| `#3470` (`b9eca20be`) | `pkg/community`, `pkg/hivemind/indexer`, `pkg/workflow/whatsnext` | `96.6%–97.9%` | None (pure `fileutil` boundary tests) |
| `#3471` (`df9a9a2de`) | `pkg/hive/capability`, `pkg/ingestion/adapters`, `pkg/prime` | `97.6%–98.6%` | None (pure boundary tests) |
| `#3472` (`fd6a2fb30`) | `pkg/zqkdev`, `pkg/verification/matrix`, `pkg/architecture` | `96.1%–98.5%` | None (pure boundary tests) |
| `#3474` (`8d5809bf6`) | `pkg/crypto`, `pkg/ambient`, `pkg/systemservice/snapshot` | `95.8%–100.0%` | Minimal unexported verify helpers in `pkg/crypto/stamp.go` |
| `#3476` (`e79bd11bd`) | `pkg/paths`, `pkg/authcred`, `pkg/process` | `95.6%–98.4%` | Unexported OS/proc-root seams in `pkg/process/*.go` |
| `#3477` (`e630d0357`) | `pkg/dispatch`, `pkg/refactor`, `pkg/cliapp` | `95.4%–100.0%` | None (pure boundary tests) |
| `#3478` (`6b4a06341`) | `pkg/audit`, `pkg/ci`, `pkg/gitevidence` | `96.2%–98.6%` | None (pure boundary tests) |
| `#3481` (`4e72c020a`) | `pkg/safepath`, `pkg/accumulator`, `pkg/bundle` | `95.0%–98.4%` | Minimal unexported `evalSymlinksFn` seam in `pkg/safepath/join.go` |
| `#3482` (`66751ce48`) | `pkg/graph/provider`, `pkg/idebridge`, `pkg/resourcehygiene` | `95.6%–100.0%` | Minimal unexported write/close seam in `pkg/idebridge/control.go` |
| `#3487` (`bc011ea74`) | `pkg/storage/id_generation`, `pkg/kernel/intake`, `pkg/pipeline` | `95.4%–99.0%` | Deterministic `readDirFn`/`waitRetryBackoffFn` seams + `-count=2` registry cleanup |

---

## Consequences

- **Stable `Race Shard (storage-core)` CI Signal:** Eradicating the `TestBatchGeneratorScan_RetryLoop_NonParallel` wall-clock timeout race eliminates false-negative failures across concurrent PRs.
- **Public-Release Payload Hygiene Guaranteed on `main`:** Enforcing zero internal nanos-hex IDs in `docs/` keeps `check-public-release-payload.sh`, `TestPublicPayloadCheck_FunctionalAcceptance`, and `TestSupplyChain_PayloadLeakGuard_NegativeBoundary` green continuously.
- **`core-kernel` Floor Elevated Above `92.6%` Across the Board:** All `30` packages in Wave 7 now enforce `95.0%–100.0%` `-race` coverage deterministically across macOS ARM64 and Linux CI runners.
