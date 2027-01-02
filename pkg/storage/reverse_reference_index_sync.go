package storage

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Reverse-ref disk sync: CUD used to update memory only, so the next CLI process
// loaded a stale .zqk/cache/reverse-reference-index.json (membership / dependents miss).
// incremental invalidate + near-real-time persist.

const reverseReferencePersistDebounce = 250 * time.Millisecond

var (
	revRefBoundRoot    atomic.Value // string
	revRefPendingRoot  atomic.Value // string
	revRefPersistTimer atomic.Pointer[time.Timer]
	revRefPersistWg    sync.WaitGroup
	revRefMutationSeq  atomic.Uint64
	revRefPersistedSeq atomic.Uint64
	revRefFlushMu      sync.Mutex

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
	if revRefPersistTimer.Load() == nil && !isProjectRootEquivalent(prevBound, projectRoot) {
		revRefPersistedSeq.Store(revRefMutationSeq.Load())
		revRefPendingRoot.Store(emptyValue)
	}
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

func reloadReverseReferenceIndexIfDiskChanged(index *ReverseReferenceIndex, projectRoot string) {
	if index == nil || projectRoot == emptyValue {
		return
	}
	if !index.IsReady() {
		ensureReverseReferenceIndexLoadedForIndex(index, projectRoot)
		return
	}
	if !index.cacheFingerprintValid.Load() {
		return
	}
	cachePath := index.getCacheFilePath(projectRoot)
	if cachePath == emptyValue {
		return
	}
	info, err := fileutil.Stat(cachePath)
	if err != nil {
		// Fail closed: missing or unreadable cache on disk must not wipe in-memory state.
		return
	}
	if index.matchesCacheFingerprint(info.ModTime().UnixNano(), info.Size()) {
		return
	}

	index.reloadMu.Lock()
	defer index.reloadMu.Unlock()

	info, err = fileutil.Stat(cachePath)
	if err != nil || !index.cacheFingerprintValid.Load() {
		return
	}
	if index.matchesCacheFingerprint(info.ModTime().UnixNano(), info.Size()) {
		return
	}

	if _, reloadErr := index.reloadCacheFromDisk(projectRoot); reloadErr != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageReverseRefIndexLoadedDebug).
			WithError(reloadErr).
			String("op", "reload_cache_on_disk_change").
			Log()
	}
}

func resolveReverseReferenceProjectRoot(projectRoot string) string {
	if projectRoot == emptyValue {
		return reverseReferenceBoundProjectRoot()
	}
	return projectRoot
}

func logReverseReferenceSaveErr(err error) {
	if err == nil {
		return
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Debug(LogEventStorageReverseRefIndexSavedDebug).
		WithError(err).
		String("op", "save_cache").
		Log()
}

func resolveReverseReferenceIndexForSave(root string) *ReverseReferenceIndex {
	bound := reverseReferenceBoundProjectRoot()
	if bound != emptyValue && isProjectRootEquivalent(bound, root) {
		return GetGlobalReverseReferenceIndex()
	}
	return GetReverseReferenceIndexForProject(root)
}

func resolveFlushTargetRoot(projectRoot string) string {
	if projectRoot != emptyValue {
		return projectRoot
	}
	if pending, ok := revRefPendingRoot.Load().(string); ok && pending != emptyValue {
		return pending
	}
	return reverseReferenceBoundProjectRoot()
}

func persistReverseReferenceIndexSnapshot(root string, force bool) error {
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return nil
	}
	revRefFlushMu.Lock()
	defer revRefFlushMu.Unlock()
	targetSeq := revRefMutationSeq.Load()
	if !force && revRefPersistedSeq.Load() >= targetSeq {
		return nil
	}
	idx := resolveReverseReferenceIndexForSave(root)
	if idx == nil || !idx.IsReady() {
		if revRefPersistedSeq.Load() < targetSeq {
			revRefPersistedSeq.Store(targetSeq)
		}
		return nil
	}
	if err := idx.SaveCache(root); err != nil {
		logReverseReferenceSaveErr(err)
		return err
	}
	if revRefPersistedSeq.Load() < targetSeq {
		revRefPersistedSeq.Store(targetSeq)
	}
	return nil
}

// scheduleReverseReferenceIndexPersist debounces SaveCache so burst CUD does not rewrite
// the JSON file on every single object write.
func scheduleReverseReferenceIndexPersist(projectRoot string) {
	root := resolveReverseReferenceProjectRoot(projectRoot)
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	revRefPendingRoot.Store(root)
	revRefMutationSeq.Add(1)
	revRefPersistWg.Add(1)
	timerReady := make(chan *time.Timer, 1)
	t := time.AfterFunc(reverseReferencePersistDebounce, func() {
		defer revRefPersistWg.Done()

		readyT := <-timerReady
		timerReady <- readyT // put it back for any other readers, though there should be none
		// Only clear if we are still the scheduled timer; a newer AfterFunc must stay.
		revRefPersistTimer.CompareAndSwap(readyT, nil)
		bound := reverseReferenceBoundProjectRoot()
		if bound == emptyValue || !isProjectRootEquivalent(bound, root) {
			return
		}
		if isTestProjectRootUnbound(root) {
			return
		}
		if err := persistReverseReferenceIndexSnapshot(root, false); err != nil {
			logReverseReferenceSaveErr(err)
		}
	})
	timerReady <- t
	if old := revRefPersistTimer.Swap(t); old != nil {
		if old.Stop() {
			revRefPersistWg.Done()
		}
	}
}

// FlushReverseReferenceIndexPersist runs any pending SaveCache immediately (tests).
func FlushReverseReferenceIndexPersist() {
	root := reverseReferenceBoundProjectRoot()
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	if old := revRefPersistTimer.Swap(nil); old != nil {
		if old.Stop() {
			revRefPersistWg.Done()
		}
	}
	revRefPersistWg.Wait()
	if err := persistReverseReferenceIndexSnapshot(root, true); err != nil {
		logReverseReferenceSaveErr(err)
	}
}

// FlushPendingReverseReferenceIndexPersistForProject flushes only when a reverse-reference
// mutation is pending persistence for projectRoot (or the bound root when empty), keeping
// read-only paths side-effect free while eliminating timer-firing races.
func FlushPendingReverseReferenceIndexPersistForProject(projectRoot string) error {
	if old := revRefPersistTimer.Swap(nil); old != nil {
		if old.Stop() {
			revRefPersistWg.Done()
		}
	}
	revRefPersistWg.Wait()
	if revRefPersistedSeq.Load() >= revRefMutationSeq.Load() {
		return nil
	}
	root := resolveFlushTargetRoot(projectRoot)
	if root == emptyValue || isTestProjectRootUnbound(root) {
		revRefPersistedSeq.Store(revRefMutationSeq.Load())
		return nil
	}
	return persistReverseReferenceIndexSnapshot(root, false)
}

// FlushPendingReverseReferenceIndexPersist flushes only when a debounced save is pending
// (or waits if a timer callback is already in flight), so read-only paths stay side-effect free.
func FlushPendingReverseReferenceIndexPersist() {
	if err := FlushPendingReverseReferenceIndexPersistForProject(emptyValue); err != nil {
		logReverseReferenceSaveErr(err)
	}
}

func afterReverseReferenceIndexMutationForProject(projectRoot string) {
	root := resolveReverseReferenceProjectRoot(projectRoot)
	if root == emptyValue || isTestProjectRootUnbound(root) {
		return
	}
	// A missing or incomplete cache leaves the index not ready. Persisting that
	// in-memory state would write an authoritative partial cache, which a later
	// load would treat as ready. Leave the cache absent so lookups stay fail-closed
	// until a full rebuild.
	idx := resolveReverseReferenceIndexForSave(root)
	if idx == nil || !idx.IsReady() {
		if pending := revRefPersistTimer.Swap(nil); pending != nil {
			if pending.Stop() {
				revRefPersistWg.Done()
			} else {
				revRefPersistWg.Wait()
			}
		}
		return
	}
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
		if old.Stop() {
			revRefPersistWg.Done()
		}
	}
	revRefPersistWg.Wait()
	revRefPersistedSeq.Store(revRefMutationSeq.Load())
	revRefPendingRoot.Store(emptyValue)
}
