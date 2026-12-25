package filecas

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

func isStreamKind(kind string) bool {
	return kind == objects.KindAuditEvent || kind == objects.KindChangeJournalEntry || kind == objects.KindZqkSession || kind == objects.KindAgentFeed
}

func (idx *IDIndex) acquireIndexFileLock(metrics StorageMetrics) (FileLockHandle, error) {
	lockStart := time.Now()
	lockPath := idx.FilePath + ".lock"
	lockStrategy := getSafeLockStrategy()
	lockHandle, lockErr := lockStrategy.AcquireLock(lockPath, 30*time.Second)
	if lockErr != nil {
		metrics.RecordIndexFileLock(false, time.Since(lockStart))
		return nil, errfmt.Newf(ConstMiscFailedToAcquireCasIndexLock).Wrap(lockErr)
	}
	metrics.RecordIndexFileLock(true, time.Since(lockStart))
	return lockHandle, nil
}

func (idx *IDIndex) copyPreservedMappingsLocked() map[string]string {
	preserved := make(map[string]string, len(idx.Mappings))
	if idx.Mappings != nil {
		maps.Copy(preserved, idx.Mappings)
	}
	return preserved
}

func (idx *IDIndex) snapshotMapsLocked() (map[string]string, map[string]string, map[string]string) {
	mappingsCopy := make(map[string]string, len(idx.Mappings))
	maps.Copy(mappingsCopy, idx.Mappings)
	var bucketKeysCopy, createdAtsCopy map[string]string
	if len(idx.BucketKeys) > 0 {
		bucketKeysCopy = make(map[string]string, len(idx.BucketKeys))
		maps.Copy(bucketKeysCopy, idx.BucketKeys)
	}
	if len(idx.CreatedAt) > 0 {
		createdAtsCopy = make(map[string]string, len(idx.CreatedAt))
		maps.Copy(createdAtsCopy, idx.CreatedAt)
	}
	return mappingsCopy, bucketKeysCopy, createdAtsCopy
}

func (idx *IDIndex) shouldSkipEmptySave(mappings map[string]string) bool {
	if isStreamKind(idx.Kind) && len(mappings) == 0 {
		return true
	}
	if len(mappings) == 0 {
		if _, statErr := fileutil.Stat(filepath.Dir(idx.FilePath)); statErr != nil && fileutil.IsNotExist(statErr) {
			return true
		}
	}
	return false
}

// Save saves the ID index to disk.
// Under the file lock, reload disk and merge so a stale in-memory snapshot cannot
// clobber a fresher index written by another process (sync-cas-index / heal).
// TRACK: follow-up in kernel backlog
func (idx *IDIndex) Save() error {
	if idx.shouldSkipEmptySave(idx.Mappings) {
		return nil
	}
	metrics := getSafeMetrics()
	return idx.withIndexFileLock(metrics, func() error {
		var mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string
		err := concurrency.RunInLockWithLogger(&idx.Mu, locknames.LockNameListingIndexSave, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
			preserved := idx.copyPreservedMappingsLocked()
			logging.LogSwallowedError(idx.LoadLocked())
			kindDir := filepath.Dir(idx.FilePath)
			idx.Mappings = MergeCASIndexMaps(kindDir, idx.Mappings, preserved)
			mappingsCopy, bucketKeysCopy, createdAtsCopy = idx.snapshotMapsLocked()
			return nil
		})
		if err != nil {
			return errfmt.Newf(ConstMiscFailedToAcquireLockForIndexSave).Wrap(err)
		}
		return idx.SaveMappingsLocked(mappingsCopy, bucketKeysCopy, createdAtsCopy)
	})
}

func (idx *IDIndex) withIndexFileLock(metrics StorageMetrics, fn func() error) error {
	lockHandle, lockErr := idx.acquireIndexFileLock(metrics)
	if lockErr != nil {
		return lockErr
	}
	defer func() {
		logging.LogSwallowedError(lockHandle.Release())
	}()
	return fn()
}

// saveMappingsLocked saves the provided mappings, optional bucket keys, and optional created_at to disk (must be called with lock held).
//
// IMPORTANT: "lock held" here means the caller holds the CAS index file lock (cross-process),
// not just idx.Mu. This avoids lost updates when multiple processes update the same index.
//
// Internal helper for use by the CAS index write queue worker.
// bucketKeys and createdAts may be nil; when non-nil they are written (created_at for OldestIDs).
func (idx *IDIndex) SaveMappingsLocked(mappings, bucketKeys, createdAts map[string]string) error {
	if idx.shouldSkipEmptySave(mappings) {
		return nil
	}
	return idx.saveMappingsNoLock(mappings, bucketKeys, createdAts)
}

// saveMappingsNoLock saves the provided mappings, optional bucket keys, and optional created_at to disk (internal helper, no file locking).
// Caller MUST hold the CAS index file lock.
func (idx *IDIndex) saveMappingsNoLock(mappings, bucketKeys, createdAts map[string]string) error {
	if idx.shouldSkipEmptySave(mappings) {
		return nil
	}
	// Create index structure for marshaling
	// CRITICAL: Access Version and Kind without lock (they're immutable after creation)
	indexData := struct {
		Version    string            `json:"version"`
		Kind       string            `json:"kind"`
		Mappings   map[string]string `json:"mappings"`
		BucketKeys map[string]string `json:"bucket_keys,omitempty"`
		CreatedAt  map[string]string `json:"created_at,omitempty"`
	}{
		Version:    idx.Version,
		Kind:       idx.Kind,
		Mappings:   mappings,
		BucketKeys: bucketKeys,
		CreatedAt:  createdAts,
	}

	// Use json.Marshal (not MarshalIndent) for smaller allocation and faster I/O on large indexes.
	data, err := json.Marshal(indexData)
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToMarshalIndex).Wrap(err)
	}
	data = append(data, '\n')

	// Ensure directory exists
	if err := fileutil.MkdirAll(filepath.Dir(idx.FilePath), paths.DirPerm755); err != nil {
		return errfmt.Newf(ErrMsgCreateDir).Wrap(err)
	}

	metrics := getSafeMetrics()
	saveStart := time.Now()
	dir := filepath.Dir(idx.FilePath)
	tmpFile, err := fileutil.CreateTemp(dir, filepath.Base(idx.FilePath)+".tmp-*")
	if err != nil {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToCreateTempIndexFile).Wrap(err)
	}
	tmpName := tmpFile.Name()
	tmpClosed := false
	tmpRenamed := false
	defer func() {
		if !tmpClosed {
			logging.LogSwallowedError(tmpFile.Close())
		}
		if !tmpRenamed {
			if rmErr := fileutil.RemoveFile(tmpName); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				logging.LogSwallowedError(rmErr)
			}
		}
	}()

	if err := fileutil.Chmod(tmpName, paths.FilePerm644); err != nil && !fileutil.IsNotExist(err) {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToChmodTempIndexFile).Wrap(err)
	}

	if _, err := tmpFile.Write(data); err != nil {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToWriteTempIndex).Wrap(err)
	}

	if err := tmpFile.Sync(); err != nil {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToSyncTempIndex).Wrap(err)
	}

	if err := tmpFile.Close(); err != nil {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToCloseTempIndex).Wrap(err)
	}
	tmpClosed = true

	// Atomic replace (POSIX): readers should never observe a partial index file.
	if err := fileutil.RenameFile(tmpName, idx.FilePath); err != nil {
		metrics.RecordIndexSave(time.Since(saveStart), err, len(mappings))
		return errfmt.Newf(ConstMiscFailedToRenameTempIndexIntoPlace).Wrap(err)
	}
	tmpRenamed = true
	// Best-effort: remove abandoned sibling temps from killed mid-write processes.
	// TRACK: follow-up in kernel backlog
	cleanupStaleCASIndexTempFiles(dir, filepath.Base(idx.FilePath), tmpName)

	// Best-effort directory sync to make rename durable on disk.
	if dirFD, err := fileutil.Open(dir); err == nil {
		logging.LogSwallowedError(dirFD.Sync())
		logging.LogSwallowedError(dirFD.Close())
	}

	metrics.RecordIndexSave(time.Since(saveStart), nil, len(mappings))
	return nil
}

// KnownHashesSet returns a snapshot set of all content hashes currently mapped in memory.
// Used by last-resort directory scans to avoid re-opening and peeking already-indexed CAS files.
func (idx *IDIndex) KnownHashesSet() map[string]struct{} {
	var hashes map[string]struct{}
	if err := concurrency.RunInRLockOrLog(&idx.Mu, locknames.LockNameListingIndexGetHash, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		hashes = make(map[string]struct{}, len(idx.Mappings))
		for _, h := range idx.Mappings {
			if h != emptyValue {
				hashes[h] = struct{}{}
			}
		}
		return nil
	}); err != nil {
		return nil
	}
	return hashes
}

// GetHash returns the hash for a given object ID
func (idx *IDIndex) GetHash(id string) (string, error) {
	var hash string
	var found bool
	err := concurrency.RunInRLockOrLog(&idx.Mu, locknames.LockNameListingIndexGetHash, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		if idx.Mappings != nil {
			hash, found = idx.Mappings[id]
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found {
		return hash, nil
	}
	return "", errfmt.Errorf(ConstMiscIdNotFoundInIndexS, id)
}

// GetBucketKey returns the bucket key for an object ID (from bucket strategy at create time).
// Empty string means the object is in the base kind dir, not a bucket subdir.
func (idx *IDIndex) GetBucketKey(objectID string) string {
	var key string
	var err_swallow_11 = concurrency.RunInRLockWithLogger(&idx.Mu, locknames.LockNameListingIndexGetBucketKey, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		if idx.BucketKeys != nil {
			key = idx.BucketKeys[objectID]
		}
		return nil
	})
	if err_swallow_11 !=

		// SetMapping sets the hash and optional bucket key and optional created_at for an object ID
		// CRITICAL: This must be atomic - load existing index, merge, and save
		// bucketKey is from the bucket strategy at create time; empty means base dir.
		// createdAtOpt is RFC3339 string for high-volume kinds (enables OldestIDs); pass at most one extra string after bucketKey.
		nil {
		logging.LogSwallowedError(err_swallow_11)
	}
	return key
}

func (idx *IDIndex) SetMapping(objectID, hash string, bucketKey ...string) error {
	mappings := map[string]string{objectID: hash}
	var bKeys map[string]string
	if len(bucketKey) > 0 && bucketKey[0] != emptyValue {
		bKeys = map[string]string{objectID: bucketKey[0]}
	}
	var cAts map[string]string
	if len(bucketKey) >= 2 && bucketKey[1] != emptyValue {
		cAts = map[string]string{objectID: bucketKey[1]}
	}
	if cAts != nil {
		return idx.SetMappings(mappings, bKeys, cAts)
	}
	return idx.SetMappings(mappings, bKeys)
}

// SetMappings sets multiple ID->hash mappings (and optional bucket keys and optional created_at) in one load/merge/save.
// Use this instead of multiple SetMapping calls when warming from cache to avoid O(n) index reads/writes.
// createdAts is optional: ID -> RFC3339 for high-volume kinds.
// When the merged result matches the on-disk index already loaded, the durable save is skipped
// (system check warm was rewriting every kind index every run — multi-second stall).
// TRACK: warm no-op; keep when: check warm stays <1s on warm caches.
func (idx *IDIndex) SetMappings(mappings, bucketKeys map[string]string, createdAts ...map[string]string) error {
	if len(mappings) == 0 {
		return nil
	}
	start := time.Now()
	metrics := getSafeMetrics()

	lockHandle, lockErr := idx.acquireIndexFileLock(metrics)
	if lockErr != nil {
		metrics.RecordSetMapping(time.Since(start), lockErr, false)
		return lockErr
	}
	defer func() {
		logging.LogSwallowedError(lockHandle.Release())
	}()

	var mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string
	reloaded := false
	unchanged := false
	err := concurrency.RunInLockWithLogger(&idx.Mu, locknames.LockNameListingIndexSetMappings, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		preservedMappings, preservedBucketKeys, preservedCreatedAt := idx.snapshotMapsLocked()
		var diskMappings, diskBucketKeys, diskCreatedAt map[string]string
		reloaded, diskMappings, diskBucketKeys, diskCreatedAt = idx.reloadAndSnapshotDiskLocked(metrics)

		idx.mergeExplicitMappingsLocked(mappings, bucketKeys, createdAts, preservedMappings, preservedBucketKeys, preservedCreatedAt)

		if reloaded &&
			StringMapsEqual(idx.Mappings, diskMappings) &&
			StringMapsEqual(idx.BucketKeys, diskBucketKeys) &&
			StringMapsEqual(idx.CreatedAt, diskCreatedAt) {
			unchanged = true
			return nil
		}

		mappingsCopy, bucketKeysCopy, createdAtsCopy = idx.snapshotMapsLocked()
		return nil
	})
	if err != nil {
		return errfmt.Newf(ConstMiscSettingMappings).Wrap(err)
	}
	if unchanged {
		metrics.RecordSetMapping(time.Since(start), nil, reloaded)
		confirmPendingMappings(idx.FilePath, mappings)
		return nil
	}

	saveErr := idx.SaveMappingsLocked(mappingsCopy, bucketKeysCopy, createdAtsCopy)
	metrics.RecordSetMapping(time.Since(start), saveErr, reloaded)
	if saveErr == nil {
		confirmPendingMappings(idx.FilePath, mappings)
	}
	return saveErr
}

func confirmPendingMappings(indexPath string, mappings map[string]string) {
	if ConfirmPendingAfterDurableMapping == nil {
		return
	}
	for id, hash := range mappings {
		ConfirmPendingAfterDurableMapping(indexPath, id, hash)
	}
}

func (idx *IDIndex) reloadAndSnapshotDiskLocked(metrics StorageMetrics) (bool, map[string]string, map[string]string, map[string]string) {
	stat, statErr := fileutil.Stat(idx.FilePath)
	if statErr != nil || stat.IsDir() {
		logging.LogSwallowedError(idx.LoadLocked())
		return false, nil, nil, nil
	}
	if loadErr := idx.LoadLocked(); loadErr != nil {
		return false, nil, nil, nil
	}
	metrics.RecordIndexReload()
	diskMappings, diskBucketKeys, diskCreatedAt := idx.snapshotMapsLocked()
	return true, diskMappings, diskBucketKeys, diskCreatedAt
}

func (idx *IDIndex) mergeExplicitMappingsLocked(
	mappings, bucketKeys map[string]string,
	createdAts []map[string]string,
	preservedMappings, preservedBucketKeys, preservedCreatedAt map[string]string,
) {
	kindDir := filepath.Dir(idx.FilePath)
	idx.Mappings = MergeCASIndexMaps(kindDir, idx.Mappings, preservedMappings)
	maps.Copy(idx.Mappings, mappings)

	if preservedBucketKeys != nil || bucketKeys != nil {
		if idx.BucketKeys == nil {
			idx.BucketKeys = make(map[string]string)
		}
		for id, key := range preservedBucketKeys {
			if _, ok := idx.BucketKeys[id]; !ok {
				idx.BucketKeys[id] = key
			}
		}
		maps.Copy(idx.BucketKeys, bucketKeys)
	}

	var explicitCreatedAts map[string]string
	if len(createdAts) > 0 {
		explicitCreatedAts = createdAts[0]
	}
	if preservedCreatedAt != nil || explicitCreatedAts != nil {
		if idx.CreatedAt == nil {
			idx.CreatedAt = make(map[string]string)
		}
		for id, t := range preservedCreatedAt {
			if _, ok := idx.CreatedAt[id]; !ok {
				idx.CreatedAt[id] = t
			}
		}
		maps.Copy(idx.CreatedAt, explicitCreatedAts)
	}
}

// StringMapsEqual reports whether two string maps have the same keys and values.
// Nil and empty maps are treated as equal.
func StringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

// RemoveMapping removes an object ID from the index
func (idx *IDIndex) RemoveMapping(objectID string) error {
	start := time.Now()
	metrics := getSafeMetrics()

	var saveErr error
	lockErr := idx.withIndexFileLock(metrics, func() error {
		var mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string
		err := concurrency.RunInLockWithLogger(&idx.Mu, locknames.LockNameListingIndexRemoveMapping, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
			logging.LogSwallowedError(idx.LoadLocked())
			delete(idx.Mappings, objectID)
			if idx.BucketKeys != nil {
				delete(idx.BucketKeys, objectID)
			}
			if idx.CreatedAt != nil {
				delete(idx.CreatedAt, objectID)
			}
			mappingsCopy, bucketKeysCopy, createdAtsCopy = idx.snapshotMapsLocked()
			return nil
		})
		if err != nil {
			return errfmt.Newf(ConstMiscTimeoutRemovingMapping).Wrap(err)
		}

		saveErr = idx.SaveMappingsLocked(mappingsCopy, bucketKeysCopy, createdAtsCopy)
		return saveErr
	})
	if lockErr != nil && saveErr == nil {
		saveErr = lockErr
	}
	metrics.RecordRemoveMapping(time.Since(start), saveErr)
	return lockErr
}

// SyncKindIndex ensures the on-disk index for the specified kind contains the mapping for objectID (GH-1005).
func SyncKindIndex(kindDir, kind, objectID string) error {
	cas := NewContentAddressableStorage(kindDir, kind)
	if cas == nil {
		return nil
	}
	if err := cas.EnsureIndexPopulated(); err != nil {
		return err
	}
	if objectID != "" {
		if _, err := cas.GetHashForID(objectID); err == nil {
			if err := cas.GetIndex().Save(); err != nil {
				return err
			}
		}
	}
	return nil
}
