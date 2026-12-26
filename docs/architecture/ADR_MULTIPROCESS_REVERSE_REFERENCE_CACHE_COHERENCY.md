# ADR: Multi-Process Reverse-Reference Cache Coherency via Stat-Fingerprint Reload

**Status:** Accepted  
**Date:** 2026-12-24  
**Scope:** `pkg/storage` (`reverse_reference_index.go`, `reverse_reference_index_extract.go`, `reverse_reference_index_persist.go`, `reverse_reference_index_sync.go`, `reverse_reference_index_multiprocess_coherency_test.go`)  
**Companion ADR:** [ADR_FAIL_CLOSED_REVERSE_REFERENCE_CACHE_PERSISTENCE.md](./ADR_FAIL_CLOSED_REVERSE_REFERENCE_CACHE_PERSISTENCE.md)

---

## Context

`pkg/storage.ReverseReferenceIndex` maintains one-level reverse dependency edges (`targetID -> []dependentID`) cached on disk at `<projectRoot>/.zqk/cache/reverse-reference-index.json`. In a running ZQK workspace, short-lived CLI processes (`zqk new`, `zqk object ref add`, `zqk object promote`, `zqk object delete`) operate concurrently alongside long-lived daemon processes (`scheduler`, `mcp`, `broker`, `steward`, `observer`, `overseer`).

Previously, once a long-lived daemon loaded `reverse-reference-index.json` (`isReady = true`), `ensureReverseReferenceIndexLoadedForIndex` returned immediately on every subsequent lookup and CUD mutation without checking whether another process had updated the on-disk snapshot.

### Live P0 Failure Mode

1. A long-lived daemon loaded `reverse-reference-index.json` at startup (`isReady = true`).
2. A CLI process mutated kernel objects (for example, minting new requirements, criteria, and test cases, linking `TST -> CRIT` and `REQ -> CRIT`, or deleting orphaned objects) and persisted the fresher snapshot to `.zqk/cache/reverse-reference-index.json`.
3. On the daemon's next CUD write (such as recording a heartbeat, task state, or scheduler audit event), the daemon applied its single edge delta to its **stale in-memory map** and called `SaveCache`.
4. `SaveCache` overwrote `.zqk/cache/reverse-reference-index.json` with the stale pre-CLI graph—silently erasing newly linked `TST -> CRIT` / `REQ -> CRIT` edges (triggering false `tdd_test_red_phase` promotion failures) and resurrecting previously deleted edges until an operator ran `zqk system check --refresh-cache`.

---

## Decision

Track on-disk stat fingerprints on `ReverseReferenceIndex` and perform double-checked, fail-closed replace-mode reloads whenever an external process updates `reverse-reference-index.json`:

1. **Atomic Stat Fingerprint Tracking (`pkg/storage/reverse_reference_index.go`, `reverse_reference_index_persist.go`):**
   - `ReverseReferenceIndex` records atomic `cacheModTimeUnixNano`, `cacheFileSize`, and `cacheFingerprintValid`.
   - `LoadCache` (`loadCacheFromDisk(..., replace: false)`) and `reloadCacheFromDisk` (`loadCacheFromDisk(..., replace: true)`) validate JSON structure, `Metadata.ProjectRoot`, and `Metadata.Version` before mutating memory, then store the stat fingerprint under write lock.
   - `SaveCache` refreshes the stat fingerprint from the freshly written file immediately after atomic persistence so a writer never self-reloads its own writes or drops uncommitted in-memory state.
   - `Clear` resets both `isReady` and the stat fingerprint.
2. **Double-Checked Coherency Reload (`reloadReverseReferenceIndexIfDiskChanged` in `pkg/storage/reverse_reference_index_sync.go`):**
   - Invoked before CUD mutations (`loadReverseReferenceIndicesBeforeMutation`) and before reverse-reference reads (`GetDependentsWithContext`, `ReferencedIDCount`).
   - Fast path performs a single `fileutil.Stat` check; when `(ModTimeUnixNano, Size)` matches the stored fingerprint, zero JSON reads or write locks occur.
   - When the on-disk stat differs, acquires `reloadMu`, re-stats (double-checked locking), and invokes `reloadCacheFromDisk` (`replace: true`) so both external additions **and** external deletions are atomically reflected in `index` and `forwardIndex`.
3. **Fail-Closed Preservation of Prior Invariants:**
   - If the cache file is missing, unreadable, or truncated/corrupt JSON, `reloadReverseReferenceIndexIfDiskChanged` and `readAndValidateReverseReferenceCache` fail closed—never panicking, never wiping valid in-memory state, and preserving the companion fail-closed `IsReady()` partial-cache persistence guard.

```mermaid
flowchart TD
    Op["Daemon Lookup or CUD Mutation"] --> Ready{"index.IsReady()?"}
    Ready -- "No" --> Init["ensureReverseReferenceIndexLoadedForIndex (fail-closed)"]
    Ready -- "Yes" --> Stat1["fileutil.Stat(reverse-reference-index.json)"]
    Stat1 --> StatErr{"Stat error or missing?"}
    StatErr -- "Yes" --> KeepMem["Fail closed: retain valid in-memory state"]
    StatErr -- "No" --> Match1{"Matches (ModTimeUnixNano, Size)?"}
    Match1 -- "Yes (fast path)" --> Proceed["Proceed with zero I/O"]
    Match1 -- "No (external writer updated disk)" --> Lock["Acquire reloadMu & re-stat"]
    Lock --> Match2{"Still changed?"}
    Match2 -- "No" --> Proceed
    Match2 -- "Yes" --> Reload["reloadCacheFromDisk (validate JSON/root/version, replace maps)"]
    Reload --> Valid{"Valid snapshot?"}
    Valid -- "No (corrupt/truncated)" --> KeepMem
    Valid -- "Yes" --> Swap["Swap index + forwardIndex & update fingerprint"]
    Swap --> Proceed
```

---

## Consequences

- **Positive:** Long-running daemons (`scheduler`, `mcp`, `broker`, `steward`) immediately observe CLI-persisted reverse-reference additions and deletions and never clobber `.zqk/cache/reverse-reference-index.json` with stale snapshots.
- **Positive:** Fast path adds only a single `stat(2)` syscall with zero file reads or map allocations when no external writer modified the cache.
- **Positive:** Preserves fail-closed behavior under corrupt/truncated JSON or deleted cache files, and preserves the unready partial-cache persistence guard.
- **Operational Requirement:** Existing daemon processes must be recycled (`zqk daemon recycle`) after upgrading to a binary containing this fix so all supervised workers run the stat-fingerprint reload path.

---

## Verification (Three-Fold Proof)

| Proof Layer | Verification Artifact | Assertion |
| :--- | :--- | :--- |
| **Static Floor Invariant** | `TestReverseReferenceIndex_MultiprocessCoherency_StaticFingerprintInvariant` | `LoadCache` populates `(ModTimeUnixNano, Size)` fingerprint; `SaveCache` refreshes fingerprint preventing spurious self-reload of uncommitted edges; `Clear` resets fingerprint and `IsReady()`. |
| **Operational Dynamic Proof** | `TestReverseReferenceIndex_MultiprocessCoherency_InterleavedRead`, `TestReverseReferenceIndex_MultiprocessCoherency_InterleavedWriteNoLostUpdate` | A ready daemon immediately observes external CLI edge additions on read, and reloads external additions and deletions before applying its own CUD write and flushing—eliminating lost updates and deleted-edge resurrection under `-race`. |
| **Negative Adversarial Boundary** | `TestReverseReferenceIndex_MultiprocessCoherency_NegativeAdversarialBoundaries` | Truncated/corrupt disk JSON and deleted cache files fail closed without panicking or wiping valid in-memory state; cold CUD mutations with missing cache never create partial `reverse-reference-index.json` snapshots. |
