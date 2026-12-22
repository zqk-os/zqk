package storage

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

// Reverse-ref disk sync: CUD used to update memory only, so the next CLI process
// loaded a stale .zqk/cache/reverse-reference-index.json (membership / dependents miss).
// incremental invalidate + near-real-time persist.

const reverseReferencePersistDebounce = 250 * time.Millisecond

var (
	revRefBoundRoot    atomic.Value // string
	revRefPersistTimer atomic.Pointer[time.Timer]
	revRefPersistWg    sync.WaitGroup

	unboundTestRootsMu sync.RWMutex
	unboundTestRoots   = make(map[string]struct{})

	// reverseReferenceSaveMu lets shutdown wait for an in-flight cache write and
	// prevents a write that starts after the project root is unbound.
	reverseReferenceSaveMu sync.RWMutex
	// highVolumeEventSaveMu provides the same ordering for high-volume event cache writes.
	highVolumeEventSaveMu sync.RWMutex
)

func forEachTestProjectRootKey(projectRoot string, fn func(key string)) {
	if projectRoot == emptyValue {
		return
	}
	clean := filepath.Clean(projectRoot)
	fn(clean)
	var abs string
	if a, err := filepath.Abs(clean); err == nil && a != clean {
		abs = a
		fn(abs)
	}
	if eval, err := filepath.EvalSymlinks(clean); err == nil && eval != clean && eval != abs {
		fn(eval)
	}
}

func markTestProjectRootUnbound(projectRoot string) {
	unboundTestRootsMu.Lock()
	defer unboundTestRootsMu.Unlock()
	forEachTestProjectRootKey(projectRoot, func(key string) {
		unboundTestRoots[key] = struct{}{}
	})
}

func isTestProjectRootUnbound(projectRoot string) bool {
	if projectRoot == emptyValue {
		return false
	}
	clean := filepath.Clean(projectRoot)
	unboundTestRootsMu.RLock()
	defer unboundTestRootsMu.RUnlock()
	if _, ok := unboundTestRoots[clean]; ok {
		return true
	}
	if abs, err := filepath.Abs(clean); err == nil && abs != clean {
		if _, ok := unboundTestRoots[abs]; ok {
			return true
		}
	}
	if eval, err := filepath.EvalSymlinks(clean); err == nil && eval != clean {
		if _, ok := unboundTestRoots[eval]; ok {
			return true
		}
	}
	return false
}

func unmarkTestProjectRootUnbound(projectRoot string) {
	unboundTestRootsMu.Lock()
	defer unboundTestRootsMu.Unlock()
	forEachTestProjectRootKey(projectRoot, func(key string) {
		delete(unboundTestRoots, key)
	})
}

// BindReverseReferenceIndexProjectRoot ties the global reverse-ref index to a project
// and loads the on-disk cache if not already ready. Call from storage construction.
func BindReverseReferenceIndexProjectRoot(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	unmarkTestProjectRootUnbound(projectRoot)
	prevBound := reverseReferenceBoundProjectRoot()
	revRefBoundRoot.Store(projectRoot)
	globalIndex := GetGlobalReverseReferenceIndex()
	if prevGlobal := globalIndex.ProjectRoot(); prevGlobal != emptyValue && !isProjectRootEquivalent(prevGlobal, projectRoot) {
		globalIndex.Clear()
	} else if prevBound != emptyValue && !isProjectRootEquivalent(prevBound, projectRoot) {
		globalIndex.Clear()
	}
	globalIndex.setProjectRoot(projectRoot)
	// Defer reading reverse-reference-index.json until a command uses the index.
	// Storage construction happens for every CLI command, including commands that
	// never consult reverse references.
	deferReverseReferenceIndexLoad(globalIndex, projectRoot)
	deferReverseReferenceIndexLoad(GetReverseReferenceIndexForProject(projectRoot), projectRoot)
}

func deferReverseReferenceIndexLoad(index *ReverseReferenceIndex, projectRoot string) {
	if index == nil || projectRoot == emptyValue || index.isReady.Load() {
		return
	}
	index.deferredRoot.Store(projectRoot)
	index.deferredLoad.Store(true)
}

// loadDeferredReverseReferenceIndex loads a cache whose read was deferred by
// BindReverseReferenceIndexProjectRoot. It runs at most once per deferral.
func (r *ReverseReferenceIndex) loadDeferredReverseReferenceIndex() {
	if r == nil || !r.deferredLoad.Load() {
		return
	}
	r.deferredLoadMu.Lock()
	defer r.deferredLoadMu.Unlock()
	if !r.deferredLoad.Load() {
		return
	}
	root, _ := r.deferredRoot.Load().(string)
	r.deferredLoad.Store(false)
	if root == emptyValue {
		return
	}
	ensureReverseReferenceIndexLoadedForIndex(r, root)
}

func getUnreadyReverseReferenceIndex(projectRoot string) *ReverseReferenceIndex {
	if projectRoot == emptyValue {
		return nil
	}
	index := GetGlobalReverseReferenceIndex()
	if index.IsReady() {
		return nil
	}
	return index
}

// WarmReverseReferenceIndex asynchronously warms the reverse reference index in the background if not ready.
func WarmReverseReferenceIndex(projectRoot string) {
	if getUnreadyReverseReferenceIndex(projectRoot) == nil {
		return
	}
	goroutinelabels.NewGoroutine("storage.reverse_ref_index_warm", "warming reverse reference index in background").
		StartSimple(func() {
			ensureReverseReferenceIndexLoaded(projectRoot)
		})
}

func reverseReferenceBoundProjectRoot() string {
	v := revRefBoundRoot.Load()
	if v == nil {
		return emptyValue
	}
	s, _ := v.(string)
	return s
}

func ensureReverseReferenceIndexLoaded(projectRoot string) {
	ensureReverseReferenceIndexLoadedForIndex(getUnreadyReverseReferenceIndex(projectRoot), projectRoot)
}

func ensureReverseReferenceIndexLoadedForIndex(index *ReverseReferenceIndex, projectRoot string) {
	if index == nil || projectRoot == emptyValue || index.IsReady() {
		return
	}
	ok, err := index.LoadCache(projectRoot)
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageReverseRefIndexLoadedDebug).
			WithError(err).
			String("op", "load_cache").
			Log()
		// I/O error must not mark ready-empty
		// (delete would treat "no dependents" as authoritative).
		return
	}
	if !ok {
		// Missing or incomplete cache: do not mark ready-empty (fail-closed).
		// Reverse-reference lookups must not treat absent index as "0 dependents".
		// Full rebuild is BuildFromScan (system check --refresh-cache) or CUD indexing.
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageReverseRefIndexLoadedDebug).
			String("op", "load_cache_missing").
			Log()
		return
	}
}

func resolveReverseReferenceProjectRoot(projectRoot string) string {
	if projectRoot == emptyValue {
		return reverseReferenceBoundProjectRoot()
	}
	return projectRoot
}

// scheduleReverseReferenceIndexPersist debounces SaveCache so burst CUD does not rewrite
// the JSON file on every single object write.
func scheduleReverseReferenceIndexPersist(projectRoot string) {
	root := resolveReverseReferenceProjectRoot(projectRoot)
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	timerReady := make(chan *time.Timer, 1)
	t := time.AfterFunc(reverseReferencePersistDebounce, func() {
		revRefPersistWg.Add(1)
		defer revRefPersistWg.Done()

		readyT := <-timerReady
		timerReady <- readyT // put it back for any other readers, though there should be none
		// Only clear if we are still the scheduled timer; a newer AfterFunc must stay.
		revRefPersistTimer.CompareAndSwap(readyT, nil)
		if reverseReferenceBoundProjectRoot() == emptyValue || !isProjectRootEquivalent(reverseReferenceBoundProjectRoot(), root) {
			return
		}
		if isTestProjectRootUnbound(root) {
			return
		}
		index := GetGlobalReverseReferenceIndex()
		if err := index.SaveCache(root); err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Debug(LogEventStorageReverseRefIndexSavedDebug).
				WithError(err).
				String("op", "save_cache").
				Log()
		}
	})
	timerReady <- t
	if old := revRefPersistTimer.Swap(t); old != nil {
		_ = old.Stop()
	}
}

// FlushReverseReferenceIndexPersist runs any pending SaveCache immediately (tests).
func FlushReverseReferenceIndexPersist() {
	root := reverseReferenceBoundProjectRoot()
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	index := GetGlobalReverseReferenceIndex()
	old := revRefPersistTimer.Swap(nil)
	if old != nil {
		if old.Stop() {
			_ = index.SaveCache(root)
		} else {
			revRefPersistWg.Wait()
		}
		return
	}
	_ = index.SaveCache(root)
}

// FlushPendingReverseReferenceIndexPersist flushes only when a debounced save is pending
// (or waits if a timer callback is already in flight), so read-only paths stay side-effect free.
func FlushPendingReverseReferenceIndexPersist() {
	old := revRefPersistTimer.Swap(nil)
	if old == nil {
		revRefPersistWg.Wait()
		return
	}
	if old.Stop() {
		root := reverseReferenceBoundProjectRoot()
		if root != emptyValue && !isTestProjectRootUnbound(root) {
			_ = GetGlobalReverseReferenceIndex().SaveCache(root)
		}
		return
	}
	revRefPersistWg.Wait()
}

func afterReverseReferenceIndexMutation() {
	root := reverseReferenceBoundProjectRoot()
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	ensureReverseReferenceIndexLoaded(root)
	scheduleReverseReferenceIndexPersist(root)
}

// stopDebouncedCachePersistenceForTestShutdown stops debounced reverse-reference and
// high-volume event cache writes for projectRoot and waits for writes already in progress.
// The pending global debounce timers are left alone because they may belong to another
// project root; a callback for this root skips its write once the root is unbound.
func stopDebouncedCachePersistenceForTestShutdown(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	reverseReferenceSaveMu.Lock()
	markTestProjectRootUnbound(projectRoot)
	reverseReferenceSaveMu.Unlock()

	highVolumeEventSaveMu.Lock()
	markTestProjectRootUnbound(projectRoot)
	highVolumeEventSaveMu.Unlock()
}

// StopReverseReferenceIndexPersistForTest cancels pending debounce timer and unbinds root for tests.
func StopReverseReferenceIndexPersistForTest(projectRoot string) {
	// Hold the write lock only while unbinding, so an in-flight SaveCache finishes
	// first. Waiting for the debounce callback while holding this lock would
	// deadlock if that callback is blocked entering SaveCache.
	reverseReferenceSaveMu.Lock()
	if projectRoot != emptyValue {
		markTestProjectRootUnbound(projectRoot)
	} else if bound := reverseReferenceBoundProjectRoot(); bound != emptyValue {
		markTestProjectRootUnbound(bound)
	}
	if projectRoot != emptyValue {
		if reverseReferenceBoundProjectRoot() == projectRoot || isProjectRootEquivalent(reverseReferenceBoundProjectRoot(), projectRoot) {
			revRefBoundRoot.Store(emptyValue)
		}
	} else if reverseReferenceBoundProjectRoot() != emptyValue {
		revRefBoundRoot.Store(emptyValue)
	}
	reverseReferenceSaveMu.Unlock()
	if old := revRefPersistTimer.Swap(nil); old != nil {
		_ = old.Stop()
	}
	revRefPersistWg.Wait()
}
