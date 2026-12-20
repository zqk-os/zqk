package validation

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

// sharedValidationCacheFlushDebounce coalesces dirty signals before JSON-marshal
// + rename of the full cache. 50ms flushed ~8k entries on a check-completion timer.
const sharedValidationCacheFlushDebounce = 2 * time.Second

// sharedValidationCache wraps a ValidationStateCache with minimal
// background persistence. It is intended to be used as a per-project
// singleton so hot-path invalidations only mutate in-memory state and
// persistence happens asynchronously.
type sharedValidationCache struct {
	cache       *ValidationStateCache
	projectRoot string
	dirtyCh     chan struct{} // buffered; signals that cache should be saved
	cancel      context.CancelFunc
	done        chan struct{} // closed when runFlusher returns
}

var (
	sharedCachesMu sync.Mutex
	sharedCaches   = make(map[string]*sharedValidationCache)
)

// SharedValidationStateCache returns the per-project shared ValidationStateCache
// singleton used by Ensure*/Invalidate*/Update* and AsyncValidator. Empty
// projectRoot returns nil. Callers that need Get/Set/Save/Load on the same
// in-memory map (studio facades, system check) must use this accessor rather
// than NewValidationStateCache, which would fork a second cache.
// Pattern matches GetGlobalFeatureFlags: one process-lifetime singleton keyed
// by project root.
func SharedValidationStateCache(projectRoot string) *ValidationStateCache {
	sc := getSharedValidationCache(projectRoot)
	if sc == nil {
		return nil
	}
	return sc.cache
}

// ApplySharedValidationCacheMaxAge sets maxAge on the shared singleton and
// returns it. Cross-module facades cannot assign the unexported maxAge field;
// use this (or SharedValidationStateCache when age is irrelevant) so
// Ensure*/Invalidate* and AsyncValidator stay on one pointer.
func ApplySharedValidationCacheMaxAge(projectRoot string, maxAge time.Duration) *ValidationStateCache {
	cache := SharedValidationStateCache(projectRoot)
	if cache == nil {
		return nil
	}
	cache.maxAge = maxAge
	return cache
}

// EnsureValidationCacheReady ensures the validation state cache file exists on disk.
// It gets or creates the per-project shared cache (loading from disk if present),
// then saves so that .zqk/cache/validation_cache.json is created if it did not exist.
// Used by cache pre-warm so the file exists in the background like other caches.
func EnsureValidationCacheReady(projectRoot string) error {
	if projectRoot == emptyValue {
		return nil
	}
	cache := SharedValidationStateCache(projectRoot)
	if cache == nil {
		return nil
	}
	total, _, _ := cache.Count()
	if total == 0 {
		return nil
	}
	return cache.Save()
}

// getSharedValidationCache returns a per-project shared cache instance.
// It loads from disk once on first use, then reuses the in-memory map
// for subsequent invalidations. A background goroutine persists changes
// when markDirty is called.
func getSharedValidationCache(projectRoot string) *sharedValidationCache {
	if projectRoot == emptyValue {
		return nil
	}

	sharedCachesMu.Lock()
	defer sharedCachesMu.Unlock()

	if c, ok := sharedCaches[projectRoot]; ok && c != nil {
		return c
	}

	cache := NewValidationStateCache(projectRoot, 0)
	if err := cache.Load(); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn(
			"Failed to load validation cache for shared instance (create/update/delete sync)").
			ProjectRoot(projectRoot).
			WithError(err).
			Log()
		// Proceed with empty in-memory cache; save path will create a fresh file.
	}

	flushCtx, flushCancel := context.WithCancel(context.Background()) //nolint:gosec // G118: cancellation function is stored on the owner and called during shutdown
	sc := &sharedValidationCache{
		cache:       cache,
		projectRoot: projectRoot,
		dirtyCh:     make(chan struct{}, 1),
		cancel:      flushCancel,
		done:        make(chan struct{}),
	}
	sharedCaches[projectRoot] = sc

	// Use managed goroutine for flusher
	builder := goroutinelabels.NewGoroutine("shared_validation_cache_flusher", "background flusher for shared validation state cache")
	builder.StartSimple(func() {
		defer close(sc.done)
		sc.runFlusher(flushCtx)
	})

	return sc
}

// StopSharedValidationCacheForTest cancels the per-project shared cache flusher,
// waits for it to exit, and drops the singleton. Tests that use t.TempDir must
// call this (or project teardown that does) before cleanup so Save() cannot
// recreate files under .zqk/cache (ENOTEMPTY on unlinkat).
func StopSharedValidationCacheForTest(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	sharedCachesMu.Lock()
	sc := sharedCaches[projectRoot]
	delete(sharedCaches, projectRoot)
	sharedCachesMu.Unlock()
	if sc == nil {
		return
	}
	if sc.cancel != nil {
		sc.cancel()
	}
	if sc.done == nil {
		return
	}
	stopTimer := time.NewTimer(5 * time.Second)
	defer stopTimer.Stop()
	select {
	case <-sc.done:
	case <-stopTimer.C:
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn(
			"Timed out waiting for shared validation cache flusher to stop").
			ProjectRoot(projectRoot).
			Log()
	}
}

// markDirty signals that the cache has changed and should be persisted.
// Non-blocking: if a flush is already queued, additional signals are coalesced.
func (c *sharedValidationCache) markDirty() {
	select {
	case c.dirtyCh <- struct{}{}:
	default:
		// A flush is already queued; no need to send another signal.
	}
}

// runFlusher listens for dirty signals and writes the current cache state
// to disk.
func (c *sharedValidationCache) runFlusher(ctx context.Context) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.dirtyCh:
			timer := time.NewTimer(sharedValidationCacheFlushDebounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			select {
			case <-c.dirtyCh:
			default:
			}
			if err := c.cache.Save(); err != nil {
				logging.Fluent(logger).Warn(
					"Failed to save validation cache from shared flusher (create/update/delete sync)").
					ProjectRoot(c.projectRoot).
					WithError(err).
					Log()
			}
		}
	}
}

// InvalidateObjectsInGlobalValidationCache invalidates the given object IDs
// in the per-project shared validation cache and schedules an asynchronous
// persistence. This avoids repeated Load/Save cycles on every invalidate.
func InvalidateObjectsInGlobalValidationCache(projectRoot string, objectIDs []string) {
	InvalidateObjectsInGlobalValidationCacheWithContext(context.Background(), projectRoot, objectIDs)
}

// InvalidateObjectsInGlobalValidationCacheWithContext is the context-aware
// version used by tests and advanced callers. CacheMode on ctx controls
// whether persistence is asynchronous (default) or synchronous (test_sync).
func InvalidateObjectsInGlobalValidationCacheWithContext(ctx context.Context, projectRoot string, objectIDs []string) {
	if projectRoot == emptyValue || len(objectIDs) == 0 {
		return
	}

	sc := getSharedValidationCache(projectRoot)
	if sc == nil {
		return
	}

	anyRemoved := false
	for _, id := range objectIDs {
		if id != emptyValue {
			if sc.cache.Invalidate(id) {
				anyRemoved = true
			}
		}
	}

	if !anyRemoved {
		return
	}

	mode := pkgctx.GetCacheMode(ctx)
	if mode == pkgctx.CacheModeTestSync {
		// Deterministic behavior for tests: persist immediately on return.
		if err := sc.cache.Save(); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn("Failed to save validation cache in test_sync mode").
				ProjectRoot(projectRoot).
				WithError(err).
				Log()
		}
		return
	}

	sc.markDirty()
}

// GetValidationStateForTest returns the current in-memory validation state for
// a given object ID, but only when CacheModeTestSync is set on ctx. This is a
// test helper to avoid disk races.
func GetValidationStateForTest(ctx context.Context, projectRoot, objectID string) (*ValidationState, bool) {
	if pkgctx.GetCacheMode(ctx) != pkgctx.CacheModeTestSync {
		return nil, false
	}

	sc := getSharedValidationCache(projectRoot)
	if sc == nil {
		return nil, false
	}

	return sc.cache.Get(objectID)
}

// UpdateObjectInGlobalValidationCacheWithContext upserts a ValidationState for
// a single object into the shared cache and persists according to CacheMode.
// This is used by incremental single-object validation to repopulate the cache.
func UpdateObjectInGlobalValidationCacheWithContext(ctx context.Context, projectRoot string, state *ValidationState) {
	if projectRoot == emptyValue || state == nil || state.ObjectID == emptyValue {
		return
	}
	if len(state.ObjectID) > MaxObjectIDLength {
		return
	}
	if !ShouldCacheValidationState(state.ObjectKind) {
		return
	}

	sc := getSharedValidationCache(projectRoot)
	if sc == nil {
		return
	}

	sc.cache.Set(state)

	mode := pkgctx.GetCacheMode(ctx)
	if mode == pkgctx.CacheModeTestSync {
		if err := sc.cache.Save(); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn("Failed to save validation cache in test_sync mode (update)").
				ProjectRoot(projectRoot).
				WithError(err).
				Log()
		}
		return
	}

	sc.markDirty()
}
