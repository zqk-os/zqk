# ADR: Fail-Closed Reverse-Reference Cache Persistence Guard

**Status:** Accepted  
**Date:** 2026-12-24  
**Scope:** `pkg/storage` (`reverse_reference_index_sync.go`, `reverse_reference_index_extract.go`, `reverse_reference_index_missing_cache_deletion_test.go`), `cmd/zqk/object`  

---

## Context

`pkg/storage.ReverseReferenceIndex` maintains one-level reverse dependency edges (`targetID -> []dependentID`) cached on disk at `<projectRoot>/.zqk/cache/reverse-reference-index.json`. When `LoadCache` loads a valid on-disk snapshot, it sets `isReady = true`, enabling `storage.DependentsForID` to take its $O(1)$ fast path without scanning `.zqk/process/` YAML files.

Previously, only `updateReverseReferenceIndexOnDeleteForProject` guarded against persisting an unready (`!IsReady()`) index when `reverse-reference-index.json` was missing on disk. The other three CUD mutation hooks—`updateReverseReferenceIndexOnCreateForProject`, `updateReverseReferenceIndexOnUpdateForProject`, and `updateReverseReferenceIndexOnIDChangeForProject`—invoked `afterReverseReferenceIndexMutationForProject` unconditionally.

### Live Failure Mode

Whenever `.zqk/cache/reverse-reference-index.json` was absent (cold workspace start or after `object_id_cache_pending_burst` cache invalidation):

1. A single CLI mutation (`Create`, `Update`, or `IDChange`) loaded no disk cache, leaving `IsReady() == false`.
2. The hook recorded only that single object's edges in memory and scheduled `persistReverseReferenceIndexSnapshot` -> `SaveCache`.
3. `SaveCache` persisted a tiny partial `reverse-reference-index.json` (for example, 7 edges instead of thousands).
4. Subsequent CLI processes called `LoadCache`, accepted the valid JSON header, and marked `isReady = true`.
5. `DependentsForID` then treated that partial file as the authoritative full graph, reporting zero dependents for all other kernel objects—blocking `zqk object promote` plan-completion preconditions and weakening referential-integrity delete checks.

---

## Decision

Centralize a fail-closed `IsReady()` persistence guard at the single persistence choke-point in `pkg/storage/reverse_reference_index_sync.go`:

1. **`afterReverseReferenceIndexMutationForProject(projectRoot)`**: Resolves the target index via `resolveReverseReferenceIndexForSave(root)`. If `idx == nil || !idx.IsReady()`, cancels any pending debounce timer (waiting on `revRefPersistWg` if already running) and returns without scheduling disk persistence.
2. **`persistReverseReferenceIndexSnapshot(root, force)`**: Enforces the same `idx == nil || !idx.IsReady()` check as defense-in-depth before calling `SaveCache(root)`, preventing partial writes even if `Clear()` races with a timer callback or an explicit `FlushPendingReverseReferenceIndexPersist` / `FlushReverseReferenceIndexPersist` call.
3. **Single Source of Truth**: Removes the duplicated delete-only guard from `updateReverseReferenceIndexOnDeleteForProject` so all four CUD paths (`Create`, `Update`, `Delete`, `IDChange`) obey the exact same fail-closed contract.
4. **Explicit Authoritative Rebuilds Preserved**: Direct callers that construct a complete index (`BuildFromScan` + `SaveCache`) continue writing authoritative snapshots and marking `isReady = true`.

```mermaid
flowchart TD
    CUD["CUD Mutation (Create / Update / Delete / IDChange)"] --> Load["loadReverseReferenceIndicesBeforeMutation"]
    Load --> Apply["Apply in-memory edge delta"]
    Apply --> Choke["afterReverseReferenceIndexMutationForProject"]
    Choke --> Ready{"idx != nil && idx.IsReady()?"}
    Ready -- "No (cache missing or cleared)" --> Cancel["Cancel pending debounce timer & skip disk write"]
    Cancel --> Fallback["Future processes see absent cache -> live CAS DependentsForID fallback"]
    Ready -- "Yes (loaded or built via BuildFromScan)" --> Debounce["Schedule debounced SaveCache"]
    Debounce --> Persist["persistReverseReferenceIndexSnapshot (re-checks IsReady)"]
    Persist --> Disk["Write authoritative reverse-reference-index.json"]
```

---

## Consequences

- **Positive:** Cache invalidation or cold-start CLI mutations can never poison `reverse-reference-index.json` with a partial delta. `DependentsForID` remains 100% accurate via live CAS fallback until a full rebuild (`zqk system check --refresh-cache` or scheduler prewarm) writes an authoritative snapshot.
- **Positive:** Eliminates drift between `Delete` and `Create`/`Update`/`IDChange` persistence semantics.
- **Trade-off:** Tests asserting cross-process reverse-reference persistence must explicitly seed a ready baseline cache (and re-bind the project root after `Shutdown` when `ZQK_IN_TEST=1`) rather than relying on unready partial flushes.

---

## Verification (Three-Fold Proof)

| Proof Layer | Verification Artifact | Assertion |
| :--- | :--- | :--- |
| **Static Floor Invariant** | `pkg/storage/reverse_reference_index_sync.go`, `pkg/storage/reverse_reference_index_extract.go` | Single fail-closed `IsReady()` guard governs all 4 CUD paths; `zqk-vet -suite qa_ast` reports `0` findings. |
| **Operational Dynamic Proof** | `TestReverseReferenceIndex_ReadyCachePersistsAllCUDMutationsAcrossReload`, `TestRefAdd_SubprocessPersistsReverseReferenceIndexForRelatedAndPromote` | Ready caches (`IsReady() == true`) persist `Create`, `Update`, `IDChange`, `Delete`, and CLI `object ref add/remove` cleanly across reloads under `-race`. |
| **Negative Adversarial Boundary** | `TestReverseReferenceIndex_CUDWithMissingCacheDoesNotPersistIncompleteCache`, `TestReverseReferenceIndex_MissingCacheCreateUpdateDoesNotHideExistingDependents` | Missing-cache `Create`, `Update`, `Delete`, and `IDChange` never create `reverse-reference-index.json`, never set `IsReady() == true`, and preserve fresh-process `DependentsForID` visibility of pre-existing CAS links. |
