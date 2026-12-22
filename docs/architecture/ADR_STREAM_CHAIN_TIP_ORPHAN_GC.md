# ADR: Stream Chain Tip Orphan Garbage Collection & Eviction Sidecar Unlinking

**Status:** Accepted  
**Date:** 2026-12-22  
**Scope:** `pkg/paths` (`constants.go`, `runtime_layout.go`), `pkg/resourcehygiene` (`stream_chain_tips_gc.go`, `file_budgets.go`, `stream_compaction.go`), `pkg/storage` (`stream_chain.go`, `stream_segment_gc.go`, `stream_registry_compact.go`)

---

## Context

Every append-only stream segment under `.zqk/streams/<kind>/<segment>` writes a matching hash-chain tip sidecar at `.zqk/state/stream_chain_tips/<kind>/<segment>.tip` to detect tail truncation and silent entry removal during chain verification (`VerifyStreamFileChain`).

On long-running ZQK kernels, `.zqk/state/stream_chain_tips/` accumulated tens of thousands of orphaned `.tip` sidecars (exceeding the 16 MiB Layer 0 `.zqk/state` budget and causing `zqk system check` to fail with exit code 2 even under `--auto-remedy`) due to two structural gaps:

1. **Missing sidecar unlink on segment deletion:** When `pkg/resourcehygiene` evicted metric stream segments (`compactMetricStreams` or age retention) or `pkg/storage` removed compacted/unreferenced segments (`GCOrphanedStreamSegmentsForKind`, `MergeDailySegmentsForKind`), the matching `.zqk/state/stream_chain_tips/<kind>/<segment>.tip` sidecar was left behind indefinitely.
2. **No orphan `.tip` sweep and fail-closed boundary in `.zqk/state` budget enforcement:** `enforceDirectoryBudget` had no orphan-sidecar classification for `.zqk/state/stream_chain_tips/`, meaning pre-existing orphaned `.tip` files across `audit_event`, `change_journal_entry`, and metric kinds could not be reclaimed safely, while live `.tip` files older than `MaxAge` (14 days) risked age-retention pruning.

---

## Decision

We establish a single canonical sidecar path contract and a two-layer lifecycle strategy (proactive unlink on segment deletion + fail-closed orphan GC during `.zqk/state` budget sweeps):

1. **Single-Source Sidecar Path Contract (`pkg/paths`):**
   - Define `paths.StreamChainTipsSubdir` (`"stream_chain_tips"`), `paths.StreamChainTipSuffix` (`".tip"`), `paths.IsSafeStreamPathToken`, and `paths.StreamChainTipPathForSegment(segmentPath)` in `pkg/paths`.
   - Both `pkg/storage` (`streamChainTipPath`) and `pkg/resourcehygiene` (`unlinkStreamChainTipSidecar`, `isOrphanedStreamChainTip`) delegate to `pkg/paths`, eliminating path drift and duplicated logic.
2. **Proactive Sidecar Unlink on Segment Eviction & Compaction:**
   - In `pkg/resourcehygiene/stream_compaction.go` and `pkg/resourcehygiene/file_budgets.go`: whenever `!dryRun` and a stream segment is evicted or age-pruned, best-effort unlink its regular `.tip` sidecar via `unlinkStreamChainTipSidecar` (rejecting symlinks via `Lstat`, ignoring `IsNotExist`, logging unexpected errors via `logging.LogSwallowedError`).
   - In `pkg/storage/stream_chain.go`, `pkg/storage/stream_segment_gc.go`, and `pkg/storage/stream_registry_compact.go`: whenever `GCOrphanedStreamSegmentsForKind` or `MergeDailySegmentsForKind` removes a segment file, invoke `removeStreamChainTip` to evict the in-memory `streamChainCache` entry and best-effort remove the persisted `.tip` sidecar.
3. **Fail-Closed Orphan `.tip` GC in `.zqk/state` Budget Enforcement (`pkg/resourcehygiene`):**
   - In `processBudgetWalkEntry` (for `dirKey == paths.StateDir`), evaluate entries under `<zqkDir>/state/stream_chain_tips/` **before** `isProtectedStewardFile` and age retention:
     - **Reap** only when: (a) `d.Type().IsRegular()`, (b) `isOrphanedStreamChainTip(zqkDir, path)` confirms exact `<kind>/<seg>.tip` depth, safe path tokens, non-symlink directories/file via `Lstat`, and backing segment `<zqkDir>/streams/<kind>/<seg>` returns `fileutil.IsNotExist`, AND (c) `!info.ModTime().After(tempCutoff)` (outside the `TempOrphanAge` grace window protecting concurrent segment creation).
     - **Fail closed (preserve)** on every other entry inside `stream_chain_tips/`: live `.tip` sidecars (regardless of age or `.zqk/state` budget pressure), fresh orphans inside `TempOrphanAge`, non-`.tip` files, top-level or deeply nested files, symlinks, path-traversal names, and non-`IsNotExist` stat/permission errors (`EACCES`, `ENOTDIR`, `EIO`).

```mermaid
flowchart TD
    SegDelete["Segment Deleted (Metric Eviction / Age Prune / Stream GC / Daily Merge)"] -->|"!dryRun"| Unlink["Unlink Matching Regular .tip Sidecar (+ Evict Cache)"]
    StateSweep[".zqk/state Budget Sweep Walks stream_chain_tips/"] --> CheckEntry{"Regular File at Exact <kind>/<seg>.tip Depth with Safe Tokens?"}
    CheckEntry -->|"No (symlink, nested, non-.tip, traversal)"| Preserve["Fail Closed: Preserve & Count Bytes"]
    CheckEntry -->|"Yes"| StatSeg["Lstat(.zqk/streams/<kind>/<seg>)"]
    StatSeg -->|"Exists or IO/Perm Error"| Preserve
    StatSeg -->|"os.ErrNotExist"| Grace{"ModTime <= now - TempOrphanAge?"}
    Grace -->|"No (Inside Grace Window)"| Preserve
    Grace -->|"Yes (Confirmed Orphan)"| DryRun{"DryRun?"}
    DryRun -->|"true"| Report["Record FilesReclaimed & BytesReclaimed (No Mutation)"]
    DryRun -->|"false"| Reap["Remove Orphan .tip Sidecar & Record Telemetry"]
```

---

## Verification Evidence (Three-Fold Proof)

All three proof layers are verified with hermetic `t.TempDir()` tests under `-race` and `zqk-vet -suite docs,tree,hygiene`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestStreamChainTipPathForSegment_Contract` (`pkg/paths/runtime_layout_test.go`), `zqk-vet -suite docs,tree,hygiene` | Single canonical `.tip` path mapping in `pkg/paths` with zero DRY duplication warnings, zero swallowed errors, and strict path-token validation. |
| **Operational Dynamic** | `TestSweepFileBudgets_OrphanStreamChainTips/operational_reaps_orphans_and_dry_run_parity`, `TestSweepFileBudgets_OrphanStreamChainTips/operational_metric_eviction_and_age_prune_unlink_sidecars`, `TestGCOrphanedStreamSegments_UnlinksOrphanTipAndPreservesLiveTip` | Orphaned `.tip` sidecars across `audit_event`, `change_journal_entry`, and `base_metric` past `TempOrphanAge` are reaped back under `.zqk/state` budget with exact `DryRun` parity and idempotent re-sweeps; metric eviction, age pruning, and storage segment GC immediately unlink corresponding `.tip` sidecars. |
| **Negative Boundary** | `TestSweepFileBudgets_OrphanStreamChainTips/negative_preserves_live_tips_grace_window_and_untrusted_paths`, `TestSweepFileBudgets_OrphanStreamChainTips/negative_helper_fail_closed_boundaries` | Live `.tip` sidecars survive even when older than `MaxAge` and `.zqk/state` is over budget; fresh orphans inside `TempOrphanAge` survive; non-`.tip` files, top-level/deeply nested files, symlinks, crafted `..` traversal names, symlinked/non-directory `streams/<kind>`, and `EACCES` stat errors all fail closed without deletion or path escape. |

---

## Consequences

- **Positive:**
  - Existing orphaned `.tip` backlogs in `.zqk/state/stream_chain_tips/` self-heal automatically during steward file-budget sweeps (`zqk system check --auto-remedy` / `SweepFileBudgets`), keeping `.zqk/state` well below the 16 MiB Layer 0 budget.
  - Ongoing segment eviction, age retention, daily shard merges, and stream segment GC no longer leak new `.tip` sidecars.
  - Live hash-chain tip sidecars are strictly protected from age-retention deletion and over-budget eviction.
- **Trade-off:**
  - Newly orphaned `.tip` files created by an external deletion wait `TempOrphanAge` (default 30 minutes) before budget-sweep reclamation, intentionally preventing races with concurrent stream segment creation.

---

## Related

- [Operational Hygiene Rollup ADR](./ADR_OPERATIONAL_HYGIENE_ROLLUP.md)
- [Tiered Storage and Archival Lifecycle](./TIERED_STORAGE_AND_ARCHIVAL_LIFECYCLE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
