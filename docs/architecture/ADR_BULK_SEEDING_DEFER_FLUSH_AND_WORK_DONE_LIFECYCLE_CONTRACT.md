# ADR: Bulk-Seeding CAS Defer-Flush and `work_done` Terminal Lifecycle Progression Contract

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `cmd/zqk/system/init_*.go`, `pkg/storage/`, `pkg/storage/crud/`, `pkg/storage/filecas/`, `pkg/storage/migration/`, `pkg/docman/`, `pkg/objects/lifecycle_progress.go`, `scripts/open-core/`
- **Related ADRs:** [ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md](./ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md), [ADR_REVERSE_REFERENCE_LOCK_CONTENTION_OFFLOCK_MERGE.md](./ADR_REVERSE_REFERENCE_LOCK_CONTENTION_OFFLOCK_MERGE.md)

---

## Context

Post-`v0.15.4` release certification and stranger onboarding audits surfaced two high-impact friction points affecting Day-1 developer onboarding velocity (Time-To-First-Aha) and release lifecycle ergonomics:

1. **Cold Greenfield `zqk init` Latency (`46.5s`–`63s`):**
   - Profiling cold greenfield `zqk init` revealed `39.6s` in bundled object-spec migration (`[2/7]`), `13.7s` in default policy/seating/prompt pack seeding (`[4/7]`), and `7.3s` in post-seeding checks (`[6/7]`).
   - Root causes: synchronous per-object CAS listing-index flushes on every seeded object, redundant `StorageFactory` teardown/rebuild churn between consecutive step-4 packs, duplicate `vds.EnsureDefaultProfilePack` / `SeedDefaultAgentSeatingPack` work, and unbatched stream/journal writes.
   - Because `zqk init` exceeded 45 seconds on cold machines, parallel `police-community-tree.sh` and `check-community-session-paging.sh` runs risked hitting their bounded init timeouts. Additionally, two open-core scripts (`check-community-session-paging.sh` and `community-seed-default-seating-smoke.sh`) did not canonicalize relative `ZQK_BIN=./bin/zqk` paths prior to `cd "$PROJ"`.
2. **Lifecycle Forward Promotion Rejected `work_done: true` Terminal Statuses (`release -> released`):**
   - `pkg/objects/lifecycle_progress.go` recognized `complete` / `resolved` / `done` terminal statuses in forward progression, but did not honor lifecycle specs declaring `work_done: true` on non-archive, non-system terminal statuses such as `release` -> `released`.
   - As a result, `zqk object promote` failed closed when advancing a `v0.15.4` `release` object from `in_progress` to `released`.

---

## Decision

Codify two permanent runtime and lifecycle invariants for `v0.15.5+`:

1. **Context-Scoped Bulk-Seeding CAS Defer-Flush With Mandatory End-of-Phase Flush:**
   - Introduce `crud.WithBulkCreateDeferFlushAll(ctx)` (re-exported via `storage.WithBulkCreateDeferFlushAll`) to defer synchronous per-object listing-index writes across all CAS kinds **only** within explicit bulk-seeding scopes (`EnsureBundledObjectSpecsMigrated`, `docman.RegisterShippedDocs`, and `zqk init` seeding phases).
   - Default contexts (`context.Background()` and `nil`) MUST remain synchronous per-object so ordinary single-object mutations retain immediate crash durability.
   - Pair defer-flush scopes with ref-counted, idempotent `storage.AcquireSkipIndexUpdateWait()` guards and an **unconditional end-of-phase flush** (`FlushKindContext` / `FlushAllListingIndexesForProjectRootWithTimeout`) before any post-seeding verification or command exit. Any flush or unwritable CAS error MUST fail closed.
   - Coalesce `zqk init` seeding phases to eliminate redundant `StorageFactory` teardowns and duplicate VDS/seating passes, and canonicalize `ZQK_BIN` to an absolute path via `resolve_bin` across open-core verification scripts.
2. **Honor `work_done: true` Terminal Statuses in Forward Lifecycle Progression:**
   - Update `IsSuccessLifecycleTerminalStatus` and CLI lifecycle probes (`promote`, `promote --dry-run`, `requirements`) so any terminal status marked `work_done: true` in its lifecycle YAML (such as `release -> released`) is accepted as a valid forward success destination.
   - Non-progress / system / archive / error / deferred terminal statuses MUST remain excluded from automatic forward promotion.

```mermaid
flowchart TD
    Init["zqk init (Greenfield)"] --> Scope["WithBulkCreateDeferFlushAll + AcquireSkipIndexUpdateWait"]
    Scope --> Seed["Coalesced Seeding: Specs, Docs, Policies, Seating, Prompts"]
    Seed --> Flush["Mandatory End-of-Phase CAS Index Flush (Fail-Closed)"]
    Flush --> Verify["Post-Seeding Verification & Release Ready (< 6s)"]
    Normal["Single-Object CLI/MCP Mutation"] --> Sync["Default Synchronous CAS Flush (Immediate Durability)"]
    Promote["zqk object promote"] --> WorkDone{"Terminal Status work_done: true?"}
    WorkDone -- "Yes (non-archive/non-system)" --> Accept["Allow Forward Progression (e.g. release -> released)"]
    WorkDone -- "No (archive/error/deferred)" --> Exclude["Skip Automatic Forward Promotion"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Single-Object Durability Unchanged:** `crud.DeferListingIndexFlushForBulkCreate(ctx, kind)` MUST return `false` for default and `nil` contexts across all object kinds.
2. **Ref-Counted Guard Safety:** `storage.AcquireSkipIndexUpdateWait()` MUST be reference-counted and double-release idempotent so nested callers cannot prematurely drop an outer guard.
3. **Fail-Closed Seeding & Flush Errors:** Unwritable CAS roots or cancelled contexts during bundled-spec migration or end-of-phase index flushes MUST return explicit non-nil errors rather than silently succeeding with partial indexes.
4. **Strict Non-Progress Exclusion:** `IsSuccessLifecycleTerminalStatus` MUST reject `archived`, `error`, `cancelled`, `deferred`, and system-only statuses even during forward promotion probes.
5. **Absolute `ZQK_BIN` Canonicalization:** Open-core verification scripts that `cd` into isolated temp workspaces MUST resolve `ZQK_BIN` to an absolute path before changing directories.

---

## Consequences

- **Positive:** Cold greenfield `zqk init` latency drops from **`46.5s`–`63s` down to `~5.9s`** (**8x–10x speedup**), eliminating parallel community tree police timeout pressure and dramatically improving first-run UX.
- **Positive:** `zqk object promote <REL-ID> --to released` works natively across all `work_done: true` terminal lifecycle states without bespoke kind-specific workarounds.
- **Positive:** Relative `ZQK_BIN=./bin/zqk` invocations now pass deterministically across `check-public-release-payload.sh` and `check-community-session-paging.sh`.
- **Trade-off:** Any new bulk-seeding caller adopting `WithBulkCreateDeferFlushAll` MUST explicitly flush listing indexes and check the flush error before returning or reading back seeded objects.

---

## Verification

- Cold greenfield `zqk init` benchmark: **`5.93s` (`EXIT=0`)**, down from `46.5s`–`63s`.
- `env -u ZQK_PROJECT_ROOT go test -race -count=1 -v ./cmd/zqk/system -run '^TestInitPerformanceContract'`: **PASS** (Static Floor, Operational Speed/Completeness, Negative Unwritable/Cancelled Fail-Closed Boundary).
- `go test -race -count=1 ./pkg/objects ./cmd/zqk/object`: **PASS** (Three-Fold Proof for `work_done: true` terminal status progression and non-progress exclusions).
- `ZQK_BIN=./bin/zqk sh scripts/open-core/check-community-session-paging.sh .`: **COMMUNITY SESSION PAGING: PASS**.
- `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
