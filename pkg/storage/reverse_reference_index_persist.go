package storage

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	locknames "github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	reverseRefMaxOffLockMergeAttempts = 16
	reverseRefLinearContainsThreshold = 16
)

func readOptionalCacheData(cachePath string) ([]byte, bool, error) {
	data, err := fileutil.ReadFile(cachePath)
	if fileutil.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errfmt.Newf(ConstMiscFailedToReadCacheFile).Wrap(err)
	}
	return data, true, nil
}

type reverseReferenceCacheData struct {
	Metadata *ReverseReferenceIndexMetadata `json:"metadata"`
	Index    map[string][]string            `json:"index"`
}

func readAndValidateReverseReferenceCache(cachePath, projectRoot string) (*reverseReferenceCacheData, int64, int64, bool, error) {
	if cachePath == emptyValue {
		return nil, 0, 0, false, nil
	}
	info, err := fileutil.Stat(cachePath)
	if fileutil.IsNotExist(err) {
		return nil, 0, 0, false, nil
	}
	if err != nil {
		return nil, 0, 0, false, errfmt.Newf(ConstMiscFailedToReadCacheFile).Wrap(err)
	}

	data, ok, err := readOptionalCacheData(cachePath)
	if err != nil || !ok {
		return nil, 0, 0, false, err
	}

	var cacheData reverseReferenceCacheData
	if err := json.Unmarshal(data, &cacheData); err != nil {
		// Cache file is corrupted - fail closed so callers preserve existing state or rebuild.
		logging.LogSwallowedError(err)
		return nil, 0, 0, false, nil
	}
	if cacheData.Metadata == nil {
		return nil, 0, 0, false, nil
	}
	if !isProjectRootEquivalent(cacheData.Metadata.ProjectRoot, projectRoot) {
		return nil, 0, 0, false, nil
	}
	if cacheData.Metadata.Version != reverseReferenceIndexVersion {
		return nil, 0, 0, false, nil
	}
	return &cacheData, info.ModTime().UnixNano(), info.Size(), true, nil
}

// buildReverseReferenceMapsFromCache constructs deduplicated reverse (referencedID -> dependents)
// and forward (objectID -> referencedIDs) maps off-lock with the same edge semantics as
// addReferenceLocked. Because each referencedID key in rawIndex is unique, per-referencedID
// dependent deduplication guarantees both maps are duplicate-free in O(E) time.
func buildReverseReferenceMapsFromCache(rawIndex map[string][]string) (map[string][]string, map[string][]string) {
	index := make(map[string][]string, len(rawIndex))
	forwardIndex := make(map[string][]string)

	for referencedID, deps := range rawIndex {
		if len(deps) == 0 {
			continue
		}
		depSeen := make(map[string]struct{}, len(deps))
		dedupDeps := make([]string, 0, len(deps))
		for _, dep := range deps {
			if _, exists := depSeen[dep]; exists {
				continue
			}
			depSeen[dep] = struct{}{}
			dedupDeps = append(dedupDeps, dep)
			forwardIndex[dep] = append(forwardIndex[dep], referencedID)
		}
		if len(dedupDeps) > 0 {
			index[referencedID] = slices.Clip(dedupDeps)
		}
	}

	return index, forwardIndex
}

type reverseRefMergeSnapshot struct {
	existingIndex map[string][]string
	epoch         uint64
	deltaStart    int
}

func (r *ReverseReferenceIndex) beginOffLockMergeSnapshot() (*reverseRefMergeSnapshot, error) {
	var snap *reverseRefMergeSnapshot
	err := r.withWriteLock(locknames.LockNameReverseReferenceIndexLoad, func() error {
		if len(r.index) == 0 {
			return nil
		}
		snap = &reverseRefMergeSnapshot{
			existingIndex: maps.Clone(r.index),
			epoch:         r.replaceEpoch,
			deltaStart:    len(r.mergeDeltas),
		}
		r.activeMerges++
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func (r *ReverseReferenceIndex) releaseActiveMergeAfterLockError() {
	r.mu.Lock()
	r.releaseActiveMergeLocked()
	r.mu.Unlock()
}

func mergeMissingDepsIntoMaps(
	mergedIndex map[string][]string,
	mergedForward map[string][]string,
	referencedID string,
	existingDeps []string,
) {
	baseDeps, exists := mergedIndex[referencedID]
	if exists && slices.Equal(baseDeps, existingDeps) {
		return
	}
	var depSet map[string]struct{}
	if len(baseDeps) > reverseRefLinearContainsThreshold {
		depSet = make(map[string]struct{}, len(baseDeps))
		for _, dep := range baseDeps {
			depSet[dep] = struct{}{}
		}
	}
	for _, dep := range existingDeps {
		var alreadyDep bool
		if depSet != nil {
			_, alreadyDep = depSet[dep]
		} else {
			alreadyDep = slices.Contains(baseDeps, dep)
		}
		if alreadyDep {
			continue
		}
		baseDeps = append(slices.Clip(baseDeps), dep)
		mergedIndex[referencedID] = baseDeps
		if depSet != nil {
			depSet[dep] = struct{}{}
		}
		refs := mergedForward[dep]
		if !slices.Contains(refs, referencedID) {
			mergedForward[dep] = append(slices.Clip(refs), referencedID)
		}
	}
}

// mergeReverseReferenceMapsOffLock merges an immutable shallow snapshot of existing in-memory
// edges into freshly cloned base maps off-lock, preserving bidirectional integrity and skipping
// unchanged entries via slices.Equal without mutating baseIndex or baseForward.
func mergeReverseReferenceMapsOffLock(
	baseIndex map[string][]string,
	baseForward map[string][]string,
	existingIndex map[string][]string,
) (map[string][]string, map[string][]string) {
	mergedIndex := maps.Clone(baseIndex)
	if mergedIndex == nil {
		mergedIndex = make(map[string][]string, len(existingIndex))
	}
	mergedForward := maps.Clone(baseForward)
	if mergedForward == nil {
		mergedForward = make(map[string][]string)
	}
	for referencedID, existingDeps := range existingIndex {
		if len(existingDeps) == 0 {
			continue
		}
		mergeMissingDepsIntoMaps(mergedIndex, mergedForward, referencedID, existingDeps)
	}
	return mergedIndex, mergedForward
}

func (r *ReverseReferenceIndex) commitLoadedMapsLocked(
	replace bool,
	builtIndex map[string][]string,
	builtForwardIndex map[string][]string,
	mergeSnap *reverseRefMergeSnapshot,
	mergedIdx map[string][]string,
	mergedFwd map[string][]string,
) bool {
	if replace || len(r.index) == 0 {
		r.index = builtIndex
		r.forwardIndex = builtForwardIndex
		r.markFullReplacementLocked()
		return true
	}
	if mergeSnap != nil && r.replaceEpoch == mergeSnap.epoch {
		var pendingDeltas []reverseRefDelta
		if mergeSnap.deltaStart < len(r.mergeDeltas) {
			pendingDeltas = r.mergeDeltas[mergeSnap.deltaStart:]
		}
		r.index = mergedIdx
		r.forwardIndex = mergedFwd
		r.applyMergeDeltasLocked(pendingDeltas)
		r.markFullReplacementLocked()
		return true
	}
	return false
}

func (r *ReverseReferenceIndex) applyLoadedCacheMetadataLocked(
	cacheData *reverseReferenceCacheData,
	projectRoot string,
	cachePath string,
	modTimeUnixNano int64,
	fileSize int64,
) int {
	r.metadata = cacheData.Metadata
	if r.projectRoot == emptyValue && projectRoot != emptyValue {
		r.projectRoot = filepath.Clean(projectRoot)
		r.projectRootAtomic.Store(r.projectRoot)
	}
	r.cacheDir = filepath.Dir(cachePath)
	r.setCacheFingerprint(modTimeUnixNano, fileSize)
	r.isReady.Store(true)
	return len(r.index)
}

func (r *ReverseReferenceIndex) loadCacheFromDisk(projectRoot string, replace bool) (bool, error) {
	cachePath := r.getCacheFilePath(projectRoot)
	r.deferredLoad.Store(false)

	cacheData, modTimeUnixNano, fileSize, ok, err := readAndValidateReverseReferenceCache(cachePath, projectRoot)
	if err != nil || !ok {
		return false, err
	}

	// Build deduplicated reverse/forward maps off-lock so the write lock only performs
	// an O(1) pointer swap on cold load, full reload, or off-lock merged load.
	builtIndex, builtForwardIndex := buildReverseReferenceMapsFromCache(cacheData.Index)

	// Serialize off-lock merge/commit across concurrent LoadCache/reloadCacheFromDisk calls
	// via loadMu (distinct from reloadMu, which reloadReverseReferenceIndexIfDiskChanged holds)
	// so concurrent reloads cannot repeatedly invalidate replaceEpoch, and never merge under r.mu.
	r.loadMu.Lock()
	defer r.loadMu.Unlock()

	// Cache is valid - apply under write lock (after I/O and off-lock map build/merge operations)
	var (
		entryCount int
		committed  bool
	)
	for range reverseRefMaxOffLockMergeAttempts {
		var (
			mergeSnap         *reverseRefMergeSnapshot
			mergedIdx         map[string][]string
			mergedFwd         map[string][]string
			mergeSnapReleased bool
		)
		if !replace {
			var snapErr error
			mergeSnap, snapErr = r.beginOffLockMergeSnapshot()
			if snapErr != nil {
				return false, errfmt.Errorf("reverse reference index lock timeout during load: %w", snapErr)
			}
			if mergeSnap != nil {
				mergedIdx, mergedFwd = mergeReverseReferenceMapsOffLock(builtIndex, builtForwardIndex, mergeSnap.existingIndex)
			}
		}

		errLock := r.withWriteLock(
			locknames.LockNameReverseReferenceIndexLoad,
			func() error {
				committed = r.commitLoadedMapsLocked(
					replace,
					builtIndex,
					builtForwardIndex,
					mergeSnap,
					mergedIdx,
					mergedFwd,
				)
				if mergeSnap != nil {
					r.releaseActiveMergeLocked()
					mergeSnapReleased = true
				}
				if committed {
					entryCount = r.applyLoadedCacheMetadataLocked(cacheData, projectRoot, cachePath, modTimeUnixNano, fileSize)
				}
				return nil
			},
		)
		if errLock != nil {
			if mergeSnap != nil && !mergeSnapReleased {
				r.releaseActiveMergeAfterLockError()
			}
			return false, errfmt.Errorf("reverse reference index lock timeout during load: %w", errLock)
		}
		if committed {
			break
		}
	}
	if !committed {
		return false, errfmt.Errorf("reverse reference index load superseded after %d concurrent replacements", reverseRefMaxOffLockMergeAttempts)
	}

	StorageLog(newReverseRefIndexLockLogger()).Debug(LogEventStorageReverseRefIndexLoadedDebug).
		EntryCount(entryCount).
		BuildTime(zqktime.FormatRFC3339UTC(cacheData.Metadata.BuildTime)).
		Log()

	return true, nil
}

func (r *ReverseReferenceIndex) LoadCache(projectRoot string) (bool, error) {
	return r.loadCacheFromDisk(projectRoot, false)
}

func (r *ReverseReferenceIndex) reloadCacheFromDisk(projectRoot string) (bool, error) {
	return r.loadCacheFromDisk(projectRoot, true)
}

// SaveCache saves the cache to disk
func (r *ReverseReferenceIndex) SaveCache(projectRoot string) error {
	reverseReferenceSaveMu.RLock()
	defer reverseReferenceSaveMu.RUnlock()
	if projectRoot == emptyValue || isTestProjectRootUnbound(projectRoot) {
		return nil
	}
	// Merge the deferred disk snapshot before writing so a save cannot replace
	// previously persisted references with only the entries held in memory.
	r.loadDeferredReverseReferenceIndex()
	saveStart := time.Now()

	cachePath := r.getCacheFilePath(projectRoot)
	cacheDir := filepath.Dir(cachePath)

	if err := fileutil.EnsureDir(cacheDir); err != nil {
		return errfmt.Newf(ConstMiscFailedToCreateCacheDirectory).Wrap(err)
	}

	// Update metadata and prepare cache data atomically under a single write lock.
	var (
		entryCount int
		cacheData  reverseReferenceCacheData
	)
	var errPrepare = r.withWriteLock(
		locknames.LockNameReverseReferenceIndexSavePrepare,
		func() error {
			entryCount = len(r.index)
			r.metadata = &ReverseReferenceIndexMetadata{
				Version:     reverseReferenceIndexVersion,
				BuildTime:   time.Now(),
				ProjectRoot: projectRoot,
				EntryCount:  entryCount,
			}

			if r.index == nil {
				cacheData.Index = make(map[string][]string)
			} else {
				// Slices in r.index are immutable (copy-on-write via slices.Clip in addReferenceLocked
				// and fresh allocations in removeDependentLocked), so maps.Clone yields a race-free
				// snapshot without per-key slice allocations under the write lock.
				cacheData.Index = maps.Clone(r.index)
			}
			cacheData.Metadata = r.metadata
			return nil
		},
	)
	if errPrepare != nil {
		return errfmt.Errorf("reverse reference index lock timeout preparing save cache: %w", errPrepare)
	}

	// Marshal to JSON
	data, err := json.MarshalIndent(cacheData, "", "  ")
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToMarshalCache).Wrap(err)
	}

	// Add trailing newline
	data = append(data, '\n')

	if err := fileutil.WriteDurableStandardFile(cachePath, data); err != nil {
		return errfmt.Newf(ConstMiscFailedToWriteCacheFile).Wrap(err)
	}
	if info, statErr := fileutil.Stat(cachePath); statErr == nil {
		r.setCacheFingerprint(info.ModTime().UnixNano(), info.Size())
	}

	StorageLog(newReverseRefIndexLockLogger()).Debug(LogEventStorageReverseRefIndexSavedDebug).
		EntryCount(entryCount).
		ElapsedString(time.Since(saveStart).Round(time.Millisecond).String()).
		Log()

	return nil
}

// ReferencedIDCount returns the number of referenced IDs in the index (for reporting).

func isProjectRootEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil && absA == absB {
		return true
	}
	evalA, errEvalA := filepath.EvalSymlinks(a)
	evalB, errEvalB := filepath.EvalSymlinks(b)
	if errEvalA == nil && errEvalB == nil && evalA == evalB {
		return true
	}
	return false
}
