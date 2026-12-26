# ADR: Sub-Millisecond Reverse-Reference Index Lock Holds via Immutable Slices and Off-Lock Merging

**Status:** Accepted  
**Date:** 2026-12-24  
**Scope:** `pkg/storage` (`reverse_reference_index.go`, `reverse_reference_index_persist.go`, `reverse_reference_index_lock_contention_test.go`)  
**Companion ADRs:** [ADR_FAIL_CLOSED_REVERSE_REFERENCE_CACHE_PERSISTENCE.md](./ADR_FAIL_CLOSED_REVERSE_REFERENCE_CACHE_PERSISTENCE.md), [ADR_MULTIPROCESS_REVERSE_REFERENCE_CACHE_COHERENCY.md](./ADR_MULTIPROCESS_REVERSE_REFERENCE_CACHE_COHERENCY.md)

---

## Context

`pkg/storage.ReverseReferenceIndex` guards its in-memory reverse (`referencedID -> []dependentID`) and forward (`objectID -> []referencedID`) edge maps with a `concurrency.TimeoutRWMutex` configured with a strict 61ms acquisition budget. Under high-concurrency daemon and CLI workloads (for example, rapid object promotions, bulk test runs, and multi-process cache reloads over 13,000+ workspace objects), three O(E) critical sections on `r.mu` caused intermittent 61ms lock-acquisition timeouts (`reverse_reference_index_save_get_count`, `reverse_reference_index_load`, and `reverse_reference_index_save_prepare`):

1. **Redundant Read Lock + O(E) Deep-Copy Under Write Lock in `SaveCache`:**
   - `SaveCache` acquired `LockNameReverseReferenceIndexSaveGetCount` (read lock) solely to read `len(r.index)`, then acquired `LockNameReverseReferenceIndexSavePrepare` (write lock) and allocated thousands of per-key `[]string` copies while holding `r.mu` exclusively.
2. **O(E) Edge Insertion Under Write Lock in `loadCacheFromDisk`:**
   - Both replace-mode reloads (`replace = true`) and merge-mode loads (`replace = false`) populated `r.index` and `r.forwardIndex` by iterating every edge under `r.mu.Lock()`.
3. **In-Lock Merge Fallback Under Concurrent Reload Races:**
   - If a merge-mode load fell back to merging maps inside `r.mu.Lock()` after a concurrent replacement bumped the index epoch, `r.mu` was again held for O(E) work, starving concurrent `SaveCache` and reader operations under `-race` and CPU load.

---

## Decision

Keep every `r.mu` critical section sub-millisecond by enforcing an immutable slice contract, collapsing `SaveCache` to a single shallow `maps.Clone` snapshot, and moving all cache construction and map merging off-lock with epoch-guarded delta replay:

1. **Immutable Slice Contract (`slices.Clip` Copy-on-Write):**
   - `addReferenceLocked` appends via `append(slices.Clip(...), ...)` and `buildReverseReferenceMapsFromCache` produces deduplicated, clipped slices (removal helpers already allocate fresh slices).
   - Because stored `[]string` slices are never mutated in place, readers and snapshotters can safely share slice headers without deep-copying every dependent list under lock.
2. **Single-Lock `maps.Clone` Snapshot in `SaveCache`:**
   - Removes the redundant `LockNameReverseReferenceIndexSaveGetCount` read lock completely.
   - Inside `LockNameReverseReferenceIndexSavePrepare`, computes authoritative `entryCount = len(r.index)`, updates `r.metadata`, and snapshots `r.index` via shallow `maps.Clone(r.index)`. JSON marshaling and atomic durable file write execute completely off-lock.
3. **Off-Lock Map Build, `loadMu` Serialization, and Epoch + Delta Replay in `loadCacheFromDisk`:**
   - `readAndValidateReverseReferenceCache` and `buildReverseReferenceMapsFromCache` validate and build deduplicated reverse/forward maps completely off-lock.
   - `loadMu` (distinct from `reloadMu`, which `reloadReverseReferenceIndexIfDiskChanged` already holds, preventing lock-order deadlocks) serializes the off-lock merge/commit loop across concurrent cache loaders.
   - All mutation paths (`AddReference`, `RemoveReference`, `RemoveObject`, `UpdateReferences`, `Clear`, `BuildFromScan`) append lightweight `reverseRefDelta` records only while `activeMerges > 0` (zero overhead on the steady-state path) and bump `replaceEpoch` on full replacements.
   - `commitLoadedMapsLocked` never performs O(E) map merging under `r.mu`: on cold or replace-mode loads it performs an O(1) pointer swap; on merge-mode loads it validates `r.replaceEpoch == mergeSnap.epoch`, swaps in the off-lock merged maps, and replays only the tiny slice of concurrent `mergeDeltas`. On epoch mismatch, it returns `false` so the outer `loadMu` loop retries off-lock (up to `reverseRefMaxOffLockMergeAttempts = 16`, failing closed if exhausted).

```mermaid
flowchart TD
    Load["loadCacheFromDisk(projectRoot, replace)"] --> Disk["Read, validate JSON/root/version & buildReverseReferenceMapsFromCache (off-lock)"]
    Disk --> LockLoad["Acquire loadMu (serializes loaders, distinct from reloadMu)"]
    LockLoad --> Replace{"replace == true?"}
    Replace -- "Yes" --> Swap["withWriteLock: O(1) swap r.index & r.forwardIndex, bump replaceEpoch"]
    Replace -- "No (merge)" --> Snap["withWriteLock: beginOffLockMergeSnapshot (maps.Clone + epoch + activeMerges++)"]
    Snap --> Merge["mergeReverseReferenceMapsOffLock (off-lock)"]
    Merge --> Commit["withWriteLock: commitLoadedMapsLocked (epoch match -> O(1) swap + replay mergeDeltas)"]
    Commit --> Matched{"Committed?"}
    Matched -- "Yes" --> Done["Update stat fingerprint & release loadMu"]
    Matched -- "No (epoch changed)" --> Retry{"Attempts < 16?"}
    Retry -- "Yes" --> Snap
    Retry -- "No" --> FailClosed["Fail closed (return error, preserve memory)"]
```

---

## Consequences

- **Positive:** Eliminates O(E) write-lock critical sections across both `SaveCache` and `loadCacheFromDisk`, keeping `r.mu` holds sub-millisecond even on 13,000+ object workspaces and preventing 61ms lock-timeout warnings under concurrent daemon and CLI mutations.
- **Positive:** Zero steady-state mutation overhead when no off-lock merge is in flight (`activeMerges == 0`).
- **Positive:** Distinct `loadMu` prevents concurrent merge loaders from livelocking each other without risking deadlock with `reloadMu` in `reloadReverseReferenceIndexIfDiskChanged`.
- **Trade-off:** Copy-on-write via `slices.Clip` allocates a new slice on each `addReferenceLocked` append; because dependent lists are short and mutations are far less frequent than bulk snapshots/reloads, total lock contention drops dramatically.

---

## Verification (Three-Fold Proof)

| Proof Layer | Verification Artifact | Assertion |
| :--- | :--- | :--- |
| **Static Floor Invariant** | `TestReverseReferenceIndexLockContention_StaticFloorInvariant` | AST inspection locks that `SaveCache` never acquires `LockNameReverseReferenceIndexSaveGetCount`, `loadCacheFromDisk` builds maps off-lock via `buildReverseReferenceMapsFromCache`, `commitLoadedMapsLocked` never calls `mergeReverseReferenceMapsOffLock` under lock, and `buildReverseReferenceMapsFromCache` matches `addReferenceLocked` edge semantics identically. |
| **Operational Dynamic Proof** | `TestReverseReferenceIndexLockContention_OperationalDynamicProof` | Concurrent `LoadCache`, `reloadCacheFromDisk`, `SaveCache`, `GetDependents`, and `AddReference` workers (spawned via `goroutinelabels.NewGoroutine`) run 15/15 consecutive `-race` iterations over a 6,000+ edge index with zero lock timeouts and exact bidirectional integrity. |
| **Negative Adversarial Boundary** | `TestReverseReferenceIndexLockContention_NegativeAdversarialBoundary` | Corrupt JSON, missing cache files, nil metadata, wrong schema versions, and mismatched project roots fail closed without hanging or corrupting in-memory maps; `SaveCache` is a safe no-op for empty or unbound project roots. |
