# ADR: Strict RWMutex Synchronization Discipline for `pkg/objectidcache.ObjectIDCache`

**Status:** Accepted  
**Date:** 2026-12-22  
**Scope:** `pkg/objectidcache/cache.go`, `pkg/objectidcache/build.go`, `pkg/objectidcache/cache_queries.go`, `pkg/objectidcache/cache_warm.go`, `pkg/objectidcache/background_wait.go`, `pkg/objectidcache/resolve.go`, `pkg/objectidcache/lock_names.go`, `pkg/objectidcache/cache_race_regression_test.go`

---

## Context

Under Go race detection (`go test -race ./cmd/zqk/system -run TestBulkCheckWithUpdates`), parallel system checks exposed a production data race at `pkg/objectidcache/cache.go:271` inside `(*ObjectIDCache).getProcessDir()`.

During concurrent storage updates and bulk check validation, the invalidation shockwave subscriber (`objectIDCacheSubscriber.HandleMutation`) invoked `Update -> Set`, which called `c.getProcessDir()` **before** acquiring `c.mu.Lock()`. Simultaneously, `SaveCache`, `LoadCache`, or cache clear paths held `c.mu.Lock()` while mutating `c.metadata` and `c.processDir`.

A comprehensive package-wide audit of every `ObjectIDCache` field (`metadata`, `processDir`, `cacheDir`, `byKind`, `idToKind`, `idToIndex`, `countByKind`, `ensureRunner`) and package-level hook global in `pkg/objectidcache` uncovered seven synchronization and fail-closed gaps:

| Site | Location | Unsynchronized / Unsafe Behavior | Remediation |
| :--- | :--- | :--- | :--- |
| **`Set`** | `pkg/objectidcache/cache.go` | Called `c.getProcessDir()` (reading `c.metadata` and `c.processDir`) before `c.withLockTimeout`. | Compute `kindBucketPathToStore(c.getProcessDir(), ...)` strictly inside `c.withLockTimeout(LockNameObjectIDCacheSet, ...)` and reject nil receiver or empty ID. |
| **`Get`** | `pkg/objectidcache/cache.go` | Read `if c.byKind == nil` after `c.mu.RUnlock()`, racing with concurrent `Set`/`LoadCache`/`Clear`. | Capture `byKindNil := c.byKind == nil` under `c.mu.RLock()` before releasing the lock. |
| **`AddEntriesFromBuild`** | `pkg/objectidcache/cache.go`, `pkg/objectidcache/build.go` | Exported method mutated `c.processDir`, `c.byKind`, `c.idToKind`, `c.idToIndex`, and `c.countByKind` without acquiring `c.mu`; assumed callers held the lock and omitted nil-map initialization and duplicate-ID replacement. | Acquire `c.mu` inside `AddEntriesFromBuild` via same-goroutine `concurrency.RunInLockWithLogger`, delegate to `addEntriesFromBuildLocked`, initialize nil maps, deduplicate existing IDs, and remove redundant outer locking in `build.go:processCacheJob` to prevent deadlocks. |
| **`readCacheFilePath`** | `pkg/objectidcache/cache.go` | Fallback on `withRLockTimeout` error called `c.getCacheFilePath(projectRoot)` unlocked, reading `c.cacheDir` concurrently with `LoadCache`. | Extract `defaultCacheFilePath(projectRoot)` and use it on timeout fallback without touching `c.cacheDir`. |
| **`LoadCache` & `SaveCache`** | `pkg/objectidcache/cache.go` | Swallowed `withLockTimeout` errors (`_ = ...`), allowing `LoadCache` to report success without populating maps and `SaveCache` to overwrite disk with an empty zero-value JSON payload. | Return wrapped errors fail-closed whenever `withLockTimeout` fails, and guard nil receivers. |
| **`getEnsureRunner`** | `pkg/objectidcache/cache_warm.go` | Returned `c.ensureRunner` after releasing `c.ensureRunnerMu`. | Capture `runner = c.ensureRunner` inside `RunInLockWithLogger(&c.ensureRunnerMu, ...)` and return the local variable. |
| **Package Hooks & Mutators** | `pkg/objectidcache/background_wait.go`, `pkg/objectidcache/resolve.go`, `pkg/objectidcache/cache_queries.go` | Package-level `sidecarsIdleEmitter` and `resolveProjectRoot` globals lacked mutex protection; callers lacked synchronized `SetMetadata`/`Clear` APIs. | Guard `sidecarsIdleEmitter` and `projectRootResolver` with dedicated `sync.RWMutex` locks (invoking callbacks outside the lock); add defensive-copy `SetMetadata` and synchronized `Clear` methods under `c.mu`. |

---

## Decision

We enforce a strict, deadlock-free `sync.RWMutex` discipline across `pkg/objectidcache`:

1. **Single-Lock Ownership (`c.mu`):** Every read of `byKind`, `idToKind`, `idToIndex`, `metadata`, `countByKind`, `processDir`, and `cacheDir` holds at least `c.mu.RLock()`; every write holds `c.mu.Lock()`. Unexported helpers (`getProcessDir`, `entryFromBucket`, `getCacheFilePath`, `addEntriesFromBuildLocked`) explicitly require the caller to hold the appropriate lock and never re-acquire `c.mu`.
2. **Self-Contained Exported Methods:** Every exported `ObjectIDCache` method (`AddEntriesFromBuild`, `Set`, `Get`, `Update`, `Invalidate`, `InvalidateKind`, `BulkInvalidate`, `ValidateAndCleanStale`, `LoadCache`, `SaveCache`, `SetMetadata`, `GetMetadata`, `Clear`, `ClearInMemoryCache`, `GetFilePathsForKind`, `LocateObject`, `GetEnsureRunner`) is safe to invoke concurrently from arbitrary goroutines with zero external lock preconditions.
3. **Copy-Out & Outside-Lock I/O:** `GetMetadata` and `SetMetadata` copy `ObjectIDCacheMetadata` by value under lock; `SaveCache` deep-copies `byKind` and `countByKind` under lock before JSON marshaling and disk writes; callback hooks (`sidecarsIdleEmitter`, `projectRootResolver`, cache observers) snapshot the function pointer under `RLock` and invoke it after releasing the lock.
4. **Fail-Closed Boundaries:** Nil `*ObjectIDCache` receivers, empty object IDs, empty kinds, nil entries, and lock acquisition failures fail closed without panics, corrupt map entries, or partial disk overwrites.

```mermaid
flowchart TD
    Caller["Concurrent Readers and Writers"] --> Exported["Exported ObjectIDCache Methods"]
    Exported -->|"Get, LocateObject, GetFilePathsForKind, GetMetadata, GetAll"| RLock["Acquire c.mu.RLock"]
    Exported -->|"Set, Update, Invalidate, AddEntriesFromBuild, LoadCache, SaveCache, SetMetadata, Clear"| WLock["Acquire c.mu.Lock (withLockTimeout or RunInLockWithLogger)"]
    Exported -->|"GetEnsureRunner"| RunnerLock["Acquire c.ensureRunnerMu.Lock"]
    RLock --> HelpersR["Locked Read Helpers (getProcessDir, entryFromBucket, getCacheFilePath)"]
    HelpersR --> CopyOut["Copy Values and Booleans to Locals (byKindNil, metaCopy)"]
    CopyOut --> RUnlock["Release c.mu.RUnlock"]
    RUnlock --> PostRead["Observers and Logging (Never Touch c.* Fields)"]
    WLock --> HelpersW["Locked Mutators (addEntriesFromBuildLocked, kindBucketPathToStore)"]
    HelpersW --> WUnlock["Release c.mu.Unlock"]
    WUnlock --> DiskIO["JSON Marshal and File I/O (Fail-Closed on Lock Error)"]
    RunnerLock --> LocalRunner["Capture runner = c.ensureRunner"]
    LocalRunner --> RunnerUnlock["Release c.ensureRunnerMu.Unlock"]
```

---

## Verification Evidence (Three-Fold Proof)

All three verification planes are enforced in `pkg/objectidcache/cache_race_regression_test.go` (`TestObjectIDCache_ThreadSafetyRegression`) and validated under `-race`:

| Proof Layer | Test Coverage | Verified Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestObjectIDCache_ThreadSafetyRegression/static_floor_sync_invariants_and_mutex_guard` | `go/ast` inspection of `pkg/objectidcache/cache.go` verifies `Set` calls `getProcessDir` strictly inside `withLockTimeout`, `Get` performs zero `c.byKind`/`idToKind`/`metadata`/`processDir` reads after `RUnlock`, `AddEntriesFromBuild` acquires `c.mu`, and `readCacheFilePath` calls `getCacheFilePath` only inside `RLock`; runtime checks verify `Set`, `Get`, `Invalidate`, `ValidateAndCleanStale`, `GetFilePathsForKind`, and `LocateObject` invariants. |
| **Operational Dynamic** | `TestObjectIDCache_ThreadSafetyRegression/operational_dynamic_high_contention_race_free`, `go test -race -count=5 ./cmd/zqk/system -run TestBulkCheckWithUpdates`, `go test -race -cover -count=3 ./pkg/objectidcache/...` | High-contention goroutines synchronized via channel barrier hammer `Set`, `Get`, `Update`, `Invalidate`, `BulkInvalidate`, `LoadCache`, `SaveCache`, `AddEntriesFromBuild`, `SetMetadata`, `Clear`, `ValidateAndCleanStale`, and `GetEnsureRunner` concurrently with 0 data races and deterministic post-storm reload state (`86.4%` statement coverage across `pkg/objectidcache`); `TestBulkCheckWithUpdates` passes 5/5 under `-race`. |
| **Negative Boundary** | `TestObjectIDCache_ThreadSafetyRegression/negative_adversarial_nil_cleared_mutated_and_empty_ids` | Concurrent `Get` against zero-value/nil-map and cleared caches, concurrent `Set` during rapid `SetMetadata`/`Clear` mutations, nil `*ObjectIDCache` receivers, empty/invalid IDs, nil entries, empty kinds, and missing-file `Update` calls fail closed with zero panics and zero data races. |

---

## Consequences

- **Positive:**
  - Eliminates the `cache.go:271` (`getProcessDir`) data race and six latent synchronization/timeout-fallback bugs across `pkg/objectidcache`.
  - Prevents regressions via AST static-floor assertions and high-contention `-race` stress tests without `time.Sleep` synchronization.
  - Protects on-disk cache files from zero-value corruption if lock acquisition ever times out.
- **Trade-off:**
  - `Set` evaluates `kindBucketPathToStore` (pure in-memory path normalization, zero I/O) inside `c.mu.Lock()` rather than outside it, adding negligible nanosecond lock hold time in exchange for race-free `metadata`/`processDir` reads.

---

## Related

- [Project-Scoped Reverse Reference Index and Thread-Safe Caches](./PROJECT_SCOPED_REVERSE_REFERENCE_INDEX_AND_THREAD_SAFE_CACHES.md)
- [Fail-Closed Error Propagation](./FAIL_CLOSED_ERROR_PROPAGATION.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
