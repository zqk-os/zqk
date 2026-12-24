package storage

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	locknames "github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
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

func (r *ReverseReferenceIndex) loadCacheFromDisk(projectRoot string, replace bool) (bool, error) {
	cachePath := r.getCacheFilePath(projectRoot)
	r.deferredLoad.Store(false)

	cacheData, modTimeUnixNano, fileSize, ok, err := readAndValidateReverseReferenceCache(cachePath, projectRoot)
	if err != nil || !ok {
		return false, err
	}

	// Cache is valid - apply under write lock (after I/O operations)
	var entryCount int
	var errLock = r.withWriteLock(
		locknames.LockNameReverseReferenceIndexLoad,
		func() error {
			if replace {
				r.index = make(map[string][]string, len(cacheData.Index))
				r.forwardIndex = make(map[string][]string)
			} else {
				r.initMapsLocked()
			}
			for referencedID, deps := range cacheData.Index {
				for _, dep := range deps {
					r.addReferenceLocked(dep, referencedID)
				}
			}
			r.metadata = cacheData.Metadata
			if r.projectRoot == emptyValue && projectRoot != emptyValue {
				r.projectRoot = filepath.Clean(projectRoot)
				r.projectRootAtomic.Store(r.projectRoot)
			}
			r.cacheDir = filepath.Dir(cachePath)
			r.setCacheFingerprint(modTimeUnixNano, fileSize)
			r.isReady.Store(true)
			entryCount = len(r.index)
			return nil
		},
	)
	if errLock != nil {
		return false, errfmt.Errorf("reverse reference index lock timeout during load: %w", errLock)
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
	var entryCount int
	var errCount = r.withReadLock(
		locknames.LockNameReverseReferenceIndexSaveGetCount,
		func() error {
			entryCount = len(r.index)
			return nil
		},
	)
	if errCount != nil {
		return errfmt.Errorf("reverse reference index lock timeout getting count for save: %w", errCount)
	}

	cachePath := r.getCacheFilePath(projectRoot)
	cacheDir := filepath.Dir(cachePath)

	if err := fileutil.EnsureDir(cacheDir); err != nil {
		return errfmt.Newf(ConstMiscFailedToCreateCacheDirectory).Wrap(err)
	}

	// Update metadata and prepare cache data
	var cacheData struct {
		Metadata *ReverseReferenceIndexMetadata `json:"metadata"`
		Index    map[string][]string            `json:"index"`
	}
	var errPrepare = r.withWriteLock(
		locknames.LockNameReverseReferenceIndexSavePrepare,
		func() error {
			r.metadata = &ReverseReferenceIndexMetadata{
				Version:     reverseReferenceIndexVersion,
				BuildTime:   time.Now(),
				ProjectRoot: projectRoot,
				EntryCount:  entryCount,
			}

			cacheData.Index = make(map[string][]string, len(r.index))
			for k, v := range r.index {
				dependents := make([]string, len(v))
				copy(dependents, v)
				cacheData.Index[k] = dependents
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
