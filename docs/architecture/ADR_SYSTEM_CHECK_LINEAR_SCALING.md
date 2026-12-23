# ADR: Linear-Scaling System Check and Fail-Closed Context Cancellation

## Context

Full-workspace `zqk system check` (both default and `--fast`) on repositories exceeding 10,000 CAS objects discovered all objects in roughly 2 seconds and then stalled at 80–100% CPU past the 5-minute timeout. Scheduled auto-fix and operator verification runs timed out consistently, whereas single-kind checks (`zqk system check goal --fast`) finished in roughly 1 second.

The post-discovery and validation pipelines lacked linear complexity guarantees and did not propagate `context.Context` cancellation fail-closed across orphan scanning, agent-identity validation, reverse-reference orphan reconciliation, and compliance summary formatting.

## Root Cause

CPU profiling (`go tool pprof`) against an 11,700+ object CAS workspace identified five compounding super-linear bottlenecks:

1. **Uncached per-object spec parsing in `objects.IsInternalKind`**: `pkg/objects/spec_loader.go` instantiated a fresh `NewSpecLoader("")` on every call instead of reusing `GetGlobalSpecLoader()`. Formatting compliance summaries (`separateByVisibility` and `PrepareCompactCheckOutputData`) invoked `IsInternalKind` once per object (~11,700 times), burning >29.7s of single-threaded CPU inside `LoadSpecWithInheritance` until timeout.
2. **Unconditional O(N²) storage scans in `storage.DependentsForID`**: Even when the project-scoped `ReverseReferenceIndex` was ready (`revIndex.IsReady()`), `pkg/storage/dependents_lookup.go` unconditionally fell through to `sp.List` across all candidate referencing kinds per criteria/requirement/plan (~60s CPU).
3. **Repeated `os.Stat` and `os.Getwd` syscalls on hot validation paths**:
   - `paths.FindDomainFile` called `stampmemo.OfAll` over all 20 candidate paths (flat + 19 domain buckets) on every call, and `LifecycleLoader.findLifecyclePath` repeated misses for kinds falling back to `base_object_lifecycle.yaml` (~28s CPU).
   - `storage.StreamStorageEnabledForKind` called `os.Getwd()` and cloned two maps on every object load inside `listCASPathGeneral` (~32s CPU).
   - `checkInstanceValidationWithValidatorAndData` called `storage.CasBackedObjectID` per object, reloading and unmarshaling `.kind.index` from disk instead of reusing the cached CAS handle on `FileObjectStorage` (~13s CPU).
4. **Double `filepath.Walk` and missing `ctx.Err()` in orphan and identity scans**:
   - `detectOrphanedFiles` walked every kind directory twice using `filepath.Walk` (two `os.Lstat` calls per file) with no `ctx.Err()` checks.
   - `checkAgentHostWriteStarAccounts` reloaded `agent_seats.json` and re-read accounts/roles per active session without memoization or context checks.
   - `inventoryReverseRefOrphans` scanned raw CAS blobs across every `.zqk/process/*` subdirectory (including legacy nested `.zqk/process/process/` trees with 9,400+ files) without checking `.kind.index` first or respecting context cancellation.
   - `InventoryObjectDraftPlane` reopened `.kind.index` from disk per draft object.

## Decision

We enforce linear $O(N)$ scaling and fail-closed `context.Context` cancellation across the full `zqk system check` hot path:

1. **Shared Spec & Lifecycle Memoization**:
   - Route `objects.IsInternalKind` through `GetGlobalSpecLoader()`.
   - Memoize `isInternalKind` by `ObjectKind` in `separateByVisibility` and `PrepareCompactCheckOutputData`, and memoize `(ObjectKind, Status)` lifecycle checks in `writeLayeredSummary`, `filterResultsByLayer`, and `evaluateSystemCheckPristine`.
   - Reduce `paths.FindDomainFile` and `paths.DomainTreeStamp` to existing subdirectories (memoized by parent directory mtime) with a fast-hit verification path, and consult `LifecycleLoader.indexedYAML` before multi-bucket probes on fallback kinds.
2. **O(1) Indexed Storage Lookups & Per-Call Hoisting**:
   - Short-circuit `storage.DependentsForID` to the ready project-scoped `ReverseReferenceIndex` (augmenting with draft-plane scans only when `.zqk/object_drafts/` exists), preserving the `sp.List` fallback when unready or backed by non-file storage.
   - Add read-only `StreamStorageEnabledForKindInProject` without per-call `maps.Clone` or `os.Getwd()`, and hoist runtime-delta eligibility once per `listCASPathGeneral` invocation.
   - Reuse `FileObjectStorage.GetContentAddressableStorage` in `checkInstanceValidationWithValidatorAndData` (`IsCASBacked`) and open the kind CAS index once per kind in `InventoryObjectDraftPlane`.
3. **Single-Pass `WalkDir` & Fail-Closed Cancellation**:
   - Replace the double `filepath.Walk` in `cmd/zqk/system/check_orphaned_files.go` with a single-pass `filepath.WalkDir` (`detectOrphanedFilesWithContext`) checking `ctx.Err()` before each kind and during directory traversal and evaluation.
   - Memoize `agent_seats.json`, `accountHasWriteStar`, and provisioned seat bindings per invocation in `checkAgentHostWriteStarAccountsWithContext` with `ctx.Err()` checks.
   - Resolve reverse-reference orphan candidates via CAS `.kind.index` mappings and inferred kind directories first in `inventoryReverseRefOrphansWithContext`, skipping legacy nested `process/` directories and failing closed on `ctx.Err()`.
   - Propagate `cmd.Context()` through `outputResults` and `outputTable` so cancelled/timed-out checks fail closed immediately.

## Consequences

- **Performance**: Post-validation output and orphan scanning drop from >5 minutes (timeout) to sub-second execution (~0.35s CPU on 11,735 objects), and full-workspace `zqk system check --fast` completes without timing out.
- **Correctness & Safety**: All existing backwards-compatible helper signatures are preserved; cache invalidation remains mtime-exact with zero TTL staleness windows; cancelled contexts always return `ctx.Err()` fail-closed rather than silently reporting zero orphans.
- **Maintainability**: `check_orphaned_files.go`, `check_agent_identity.go`, and `check_reverse_ref_orphans.go` are decomposed into focused helpers under 100 lines each with explicit error handling.

## Verification

- **Three-Fold Proof Test Suite**: `TestSystemCheck_OrphanScanScalingAndCancellation` in `cmd/zqk/system/check_orphan_scaling_test.go` verifies:
  1. *Static Floor*: Single-pass linear scaling on 3,000+ indexed CAS objects plus nested legacy directories (<2s), O(kinds) `separateByVisibility` on 10,000 results (<500ms), and O(distinct accounts) reads across 150 active sessions.
  2. *Operational Dynamic Proof*: Exact detection of genuine CAS orphans, traditional YAML orphans, Tier-4 index drift (with non-destructive `--auto-fix` reindexing), and reverse-reference orphan accuracy in the presence of legacy nested directories.
  3. *Negative Adversarial Boundary*: Fail-closed `context.Canceled` and `context.DeadlineExceeded` propagation across orphan scanning, agent-identity checks, reverse-reference inventory, and `outputResults`.
- **Race & Vet Gates**: Verified with `go test -race -count=1` on `./cmd/zqk/system/...`, `./pkg/paths/...`, `./pkg/objects/...`, and `./pkg/storage/...`, `go vet`, and `zqk-vet -suite docs`.
- **Live Large-Workspace Benchmark**: Read-only `zqk system check --fast --timeout 30s` against the 11,735-object workspace completes cleanly in **12.58s** end-to-end with exit code `0` (validation 27s -> 8s at 1.4k/s; post-validation `outputResults` reduced from >38s/timeout to 0.35s).
