# ADR: Root Runtime & System Service Decomposition (`F-ARCH-003`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `cmd/zqk/app/root.go`, `cmd/zqk/system/{doctor,cleanup,snapshot,stale_cas_cleanup,cas_cache_helpers}*`, `pkg/cli/rootruntime/`, `pkg/systemservice/{doctor,cleanup,snapshot}/`
- **CEF Finding:** `F-ARCH-003` (Split `cmd/zqk/system` and `cmd/zqk/app/root.go` into service packages)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-ARCH-003` identified heavy concentration of non-CLI domain and runtime logic inside command-layer packages:

1. `cmd/zqk/app/root.go` (872 lines) mixed Cobra command wiring with error/exit-code classification, parent-death and exit watchdogs, goroutine/CPU profile capture, shutdown storage drains, MCP init tracing, file-logging configuration, fallback format/profile application, command tracker initialization, session bootstrap orchestration, and reference shockwave emission.
2. `cmd/zqk/system/` embedded full operational domains inside Cobra handler files:
   - **Doctor diagnostics** (`doctor.go` 951 lines, `doctor_docs.go` 129 lines, `doctor_extended.go` 116 lines), including a direct command-to-command import `cmd/zqk/system/doctor_extended.go -> cmd/zqk/broker`.
   - **Duplicate/quarantine/stale-CAS cleanup** (`cleanup_duplicates.go` 106 lines, `cleanup_duplicates_helpers.go` 829 lines, `cleanup_quarantine.go` 62 lines, `cleanup_quarantine_helpers.go` 93 lines, `stale_cas_cleanup.go` 169 lines).
   - **Telemetry & compressed snapshot capture/expand/verify** (`snapshot.go` 70 lines, `snapshot_expand.go` 475 lines, `snapshot_verify.go` 127 lines, `snapshot_verify_helpers.go` 291 lines).

Co-locating reusable runtime and operational logic inside `cmd/zqk/*` prevented isolated unit testing, blurred command-adapter versus domain-service boundaries, and allowed `cmd/zqk/system` to reach sideways into `cmd/zqk/broker`.

---

## Decision

Extract cohesive, unit-testable service packages under `pkg/` while preserving 100% CLI flag, output-format, exit-code, and test parity through thin Cobra adapters in `cmd/zqk/app` and `cmd/zqk/system`.

```mermaid
flowchart TD
    subgraph CLI["Thin CLI Adapters (cmd/zqk/)"]
        AppRoot["cmd/zqk/app/root.go (321 lines)"]
        SysDoc["cmd/zqk/system/doctor*.go"]
        SysClean["cmd/zqk/system/cleanup*.go, stale_cas_cleanup.go"]
        SysSnap["cmd/zqk/system/snapshot*.go"]
        BrokerCmd["cmd/zqk/broker"]
    end

    subgraph Svc["Extracted Service Packages (zero cmd/zqk/* imports)"]
        RootRT["pkg/cli/rootruntime"]
        DocSvc["pkg/systemservice/doctor"]
        CleanSvc["pkg/systemservice/cleanup"]
        SnapSvc["pkg/systemservice/snapshot"]
    end

    AppRoot --> RootRT
    SysDoc --> DocSvc
    SysDoc -.->|"injects ProbeBroker callback"| BrokerCmd
    SysClean --> CleanSvc
    SysSnap --> SnapSvc
```

### 1. Package Responsibilities

| Package | Files | Responsibilities |
| :--- | :--- | :--- |
| `pkg/cli/rootruntime` | `doc.go`, `errors.go`, `runtime.go`, `logging_bootstrap.go` | Exit-code and error classification, structured error reporting, goroutine/CPU profiling flags, cancellable parent-death and exit watchdogs, shutdown drains, MCP init tracing, argument classifiers, file-logging bootstrap, fallback profile/format preservation, storage warmup, brand application, tracker initialization, callback-injected session establishment (`SessionOps`), and reference shockwaves. |
| `pkg/systemservice/doctor` | `doc.go`, `types.go`, `service.go`, `checks.go`, `checks_docs.go`, `remediations.go` | Canonical check parsing, report evaluation, strict/failure exit-error synthesis, table formatting, daemon/MCP/skills/alignment/hygiene/disk/feed/docs checks, project-local remediations, and callback-inverted broker probing (`BrokerProbeFunc` / `BrokerProbeResult`). |
| `pkg/systemservice/cleanup` | `doc.go`, `types.go`, `duplicates.go`, `duplicates_git.go`, `quarantine.go`, `stale_cas.go` | CAS-index primary discovery, head-first YAML ID extraction, parallel duplicate cleanup, git-state-aware keeper selection, CAS index reconciliation, quarantine age-based pruning, stale-CAS issue healing, and optional `OnCacheInvalidate` callback. |
| `pkg/systemservice/snapshot` | `doc.go`, `capture.go`, `expand.go`, `verify.go` | Validated telemetry snapshot capture (`ExecRunner` injection), compressed snapshot verification/expansion with bounded worker pools, safe checksum previews, callback-injected expansion event emission (`EventEmitter`), and semantic object verification/comparison. |

### 2. Before / After Adapter Line Counts

| File | Before | After | Delta |
| :--- | ---: | ---: | ---: |
| `cmd/zqk/app/root.go` | 872 | 321 | -551 (-63.2%) |
| `cmd/zqk/system/doctor.go` | 951 | 217 | -734 (-77.2%) |
| `cmd/zqk/system/doctor_docs.go` | 129 | 17 | -112 (-86.8%) |
| `cmd/zqk/system/doctor_extended.go` | 116 | 33 | -83 (-71.6%) |
| `cmd/zqk/system/cleanup_duplicates.go` | 106 | 67 | -39 (-36.8%) |
| `cmd/zqk/system/cleanup_duplicates_helpers.go` | 829 | 155 | -674 (-81.3%) |
| `cmd/zqk/system/cleanup_quarantine.go` | 62 | 62 | 0 (0.0%) |
| `cmd/zqk/system/cleanup_quarantine_helpers.go` | 93 | 57 | -36 (-38.7%) |
| `cmd/zqk/system/cas_cache_helpers.go` | 33 | 14 | -19 (-57.6%) |
| `cmd/zqk/system/stale_cas_cleanup.go` | 169 | 19 | -150 (-88.8%) |
| `cmd/zqk/system/snapshot.go` | 70 | 50 | -20 (-28.6%) |
| `cmd/zqk/system/snapshot_expand.go` | 475 | 103 | -372 (-78.3%) |
| `cmd/zqk/system/snapshot_verify.go` | 127 | 70 | -57 (-44.9%) |
| `cmd/zqk/system/snapshot_verify_helpers.go` | 291 | 34 | -257 (-88.3%) |

### 3. Dependency Inversion & Fail-Closed Boundaries

- **Broker dependency inversion:** `pkg/systemservice/doctor` defines `BrokerProbeResult` and `BrokerProbeFunc` and fails safely to `StatusUnknown` when `ProbeBroker` is nil. The thin adapter `cmd/zqk/system/doctor_extended.go` supplies `probeBrokerForDoctor` calling `cmd/zqk/broker.RunDoctor`, keeping `pkg/systemservice/*` completely free of `cmd/zqk/*` imports.
- **App session inversion:** `pkg/cli/rootruntime.EstablishOrReuseSession` accepts `SessionOps` callbacks injected from `cmd/zqk/app/root.go` and fails closed when storage or callbacks are absent.
- **Cache invalidation & event emission callbacks:** `pkg/systemservice/cleanup` accepts `OnCacheInvalidate` instead of importing `cmd/zqk/system`'s memoized duplicate inventory cache; `pkg/systemservice/snapshot` accepts `EventEmitter` and `ExecRunner` callbacks.
- **Bootstrap invariant preservation:** `cmd/zqk/app/root.go` retains its single minimal `func init()` containing `debug.SetMemoryLimit(300 * 1024 * 1024)` and `cobra.EnableTraverseRunHooks = true`, preserving `TestStartupBootstrap_StaticFloorInvariant`.
- **Negative adversarial hardening:** Empty/nil roots, nil contexts/reports/writers/storage providers, unwritable log/profile paths, negative `OlderThan` durations, short snapshot checksums, and nil injected callbacks fail closed cleanly without panicking or mutating unintended paths.

---

## Static Layering Guard & Verification (Three-Fold Proof)

1. **Static Floor Invariant (`pkg/cli/rootruntime/layering_guard_test.go`):**
   - `TestRootRuntimeAndSystemServiceLayering_StaticFloor` enforces:
     - `cmd/zqk/app/root.go` stays `<= 500` lines (currently 321).
     - Zero `github.com/zqk-os/zqk/cmd/zqk` imports anywhere in `pkg/cli/rootruntime` or `pkg/systemservice/{doctor,cleanup,snapshot}` (production and test files).
     - AST import checks confirming all thin CLI adapters in `cmd/zqk/app` and `cmd/zqk/system` import and delegate to their corresponding extracted service packages.
   - `TestLayeringGuardHelpers_NegativeAdversarialBoundary` proves the guard helpers reject over-budget files, forbidden `cmd/zqk/` imports, and missing paths in isolated `t.TempDir()` fixtures.
2. **Operational Dynamic Proof:**
   - Dedicated unit and parity test suites in `pkg/cli/rootruntime/rootruntime_test.go`, `pkg/systemservice/doctor/doctor_test.go`, `pkg/systemservice/cleanup/cleanup_test.go`, and `pkg/systemservice/snapshot/snapshot_test.go` plus `cmd/zqk/app/...` pass under `go test -race -count=1`, and all `cmd/zqk/system` doctor, cleanup, quarantine, stale-CAS, snapshot, align, and self-test parity tests pass under `go test -race -count=1` (`21.578s`). Full `cmd/zqk/system` package runs showed zero failures and zero data races before reaching the timeout inside unrelated integration tests (`TestSeedCommunityCapAndTpmProcessContract` / `TestCommunitySourceOverlay_IntegrityAndProcessPreservation`).
3. **Negative Adversarial Boundary:**
   - Unit tests verify empty project roots, nil dependencies/callbacks, unwritable log/profile targets, missing/corrupt snapshots, non-directory/negative-duration quarantine targets, and `StatusUnknown` daemon checks fail closed without panics or unintended mutations.

---

## Consequences

- `cmd/zqk/app/root.go` drops below 500 lines and delegates runtime mechanics to a reusable, race-tested package.
- `pkg/systemservice/{doctor,cleanup,snapshot}` provide clean, import-cycle-free service APIs with zero upward `cmd/zqk/*` dependencies.
- `cmd/zqk/system` retains thin Cobra adapters with full flag, JSON/YAML/table output, and AST-auditor parity.
- `F-ARCH-003` transitions from `Intentionally deferred` to `Applied` in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md).

---

## Related Documents

- [`ADR_LAZY_CLI_STARTUP_AND_GATED_PREWARM.md`](./ADR_LAZY_CLI_STARTUP_AND_GATED_PREWARM.md)
- [`ADR_OVERSIZED_CMD_FILE_DECOMPOSITION.md`](./ADR_OVERSIZED_CMD_FILE_DECOMPOSITION.md)
- [`ADR_TUI_MODULARIZATION.md`](./ADR_TUI_MODULARIZATION.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
