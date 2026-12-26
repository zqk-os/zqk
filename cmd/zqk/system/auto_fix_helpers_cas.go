package system

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// casFixWaitTimeout is the max time to wait for a CAS index update callback (avoids hanging tests/CLI).
const casFixWaitTimeout = 30 * time.Second

const (
	casErrAlreadyExists          = "already exists"
	casMsgRemoveStaleIndexFailed = "Failed to remove stale index entry (non-critical)"
	casMsgFlushIndexWarn         = "Failed to flush CAS index (non-critical, index will be saved eventually)"
)

// removeOldKindFileIfCASReplacementExists deletes oldPath only after newPath exists on disk
// and oldPath is under kindDir. Prevents wiping the sole blob when CAS create/index lied.
func removeOldKindFileIfCASReplacementExists(logger logging.Logger, objectID, oldPath, newPath, kindDir string) {
	if oldPath == emptyValue || oldPath == newPath {
		return
	}
	if _, err := fileutil.Stat(newPath); err != nil {
		logging.Fluent(logger).Warn("Refusing to remove old process file; CAS replacement missing").
			String("object_id", objectID).
			String("old_file", oldPath).
			String("new_file", newPath).
			WithError(err).
			Log()
		return
	}
	if !fileutil.Exists(oldPath) {
		return
	}
	oldDir := filepath.Dir(oldPath)
	if oldDir != kindDir && !strings.HasPrefix(oldDir, kindDir+string(fileutil.PathSeparator)) {
		return
	}
	if err := fileutil.RemoveFile(oldPath); err != nil && !fileutil.IsNotExist(err) {
		logging.Fluent(logger).Warn("Failed to remove old process file after CAS replacement (non-fatal)").
			String("object_id", objectID).
			String("old_file", oldPath).
			WithError(err).
			Log()
	}
}

// resolveCASFixFilePathAndContent resolves the file path and reads content for CAS auto-fix.
// If the discovery path fails to read (e.g. wrong-kind), it looks up by object ID and retries.
// Returns resolved filePath, kind, content, and error.
func resolveCASFixFilePathAndContent(projectRoot string, fixCtx *AutoFixContext, fixKind string) (filePath string, kind string, content []byte, err error) {
	filePath = fixCtx.FilePath
	kind = fixKind
	content, err = fileutil.ReadFile(filePath)
	if err != nil {
		if foundPath, foundKind := findObjectByID(projectRoot, fixCtx.Obj.ID); foundPath != emptyValue {
			filePath = foundPath
			fixCtx.FilePath = foundPath
			if foundKind != emptyValue {
				kind = foundKind
			}
			content, err = fileutil.ReadFile(filePath)
		}
	}
	return filePath, kind, content, err
}

func casFromStorageProvider(storageProvider storage.ObjectStorageProvider, fixKind string) *storage.ContentAddressableStorage {
	fileStorage := extractFileStorage(storageProvider)
	if fileStorage == nil {
		return nil
	}
	casFromStorage, casErr := fileStorage.GetContentAddressableStorage(fixKind)
	if casErr != nil {
		return nil
	}
	return casFromStorage
}

func resolveCachedOrDirectCAS(projectRoot, fixKind, kindDir string) *storage.ContentAddressableStorage {
	if c, ok := getCachedCASForKind(pkgctx.NewSystemContext(), projectRoot, fixKind); ok && c != nil {
		return c
	}
	return wave3CASStoreProvider(kindDir, fixKind)
}

func resolveCASForDriftFix(projectRoot, fixKind, kindDir string, storageProvider storage.ObjectStorageProvider) *storage.ContentAddressableStorage {
	if cas := casFromStorageProvider(storageProvider, fixKind); cas != nil {
		return cas
	}
	if storageFactory, sfErr := wave3StorageFactoryProvider(pkgctx.NewSystemContext(), projectRoot); sfErr == nil && storageFactory != nil {
		if cas := casFromStorageProvider(storageFactory.GetStorage(), fixKind); cas != nil {
			return cas
		}
	}
	return wave3CASStoreProvider(kindDir, fixKind)
}

func resolveCASForMissingHashFix(fixCtx *AutoFixContext, projectRoot, fixKind, kindDir string, storageProvider storage.ObjectStorageProvider) *storage.ContentAddressableStorage {
	if cas := casFromStorageProvider(storageProvider, fixKind); cas != nil {
		return cas
	}
	if c, ok := getCachedCASForKind(pkgctx.NewSystemContext(), projectRoot, fixKind); ok && c != nil {
		return c
	}
	storageFactory, err := wave3StorageFactoryProvider(pkgctx.NewSystemContext(), projectRoot)
	if err != nil {
		logging.Fluent(fixCtx.Logger).Warn("Failed to create storage factory, creating CAS directly").
			String("object_id", fixCtx.Obj.ID).
			WithError(err).
			Log()
		return wave3CASStoreProvider(kindDir, fixKind)
	}
	if sp := storageFactory.GetStorage(); sp != nil {
		if fileStorage, ok := sp.(*storage.FileObjectStorage); ok {
			if cas, casErr := fileStorage.GetContentAddressableStorage(fixKind); casErr == nil && cas != nil {
				return cas
			}
		}
	}
	return wave3CASStoreProvider(kindDir, fixKind)
}

func flushCASListingIndexBestEffort(logger logging.Logger, objectID, fixKind string) {
	if err := storage.FlushListingIndexForKind(fixKind); err != nil {
		logging.Fluent(logger).Warn(casMsgFlushIndexWarn).
			String("object_id", objectID).
			Kind(fixKind).
			WithError(err).
			Log()
	}
}

func isHashBasedCASFilename(filePath string) bool {
	filename := filepath.Base(filePath)
	return len(filename) == 69 && strings.HasSuffix(filename, ".yaml") && isHexString(filename[:64])
}

// fixCASIndexOutOfSync repairs CAS index drift by forcing the index mapping to match the content hash
// of the file on disk. If the file is not yet hash-addressed, this will also migrate it to CAS by
// writing the hash-addressed file and updating the mapping.
// storageProvider should be the same instance used for the check so fixes persist correctly.
func fixCASIndexOutOfSync(fixCtx *AutoFixContext, fixKind string, storageProvider storage.ObjectStorageProvider) (bool, string) {
	projectRoot := ProjectRootOrResolve(fixCtx.Ctx.ProjectRoot)
	if projectRoot == emptyValue {
		logging.Fluent(fixCtx.Logger).Warn("Cannot fix CAS index drift: no project root").
			String("object_id", fixCtx.Obj.ID).
			Log()
		return false, ""
	}

	filePath, fixKind, fileContent, err := resolveCASFixFilePathAndContent(projectRoot, fixCtx, fixKind)
	if err != nil {
		logging.Fluent(fixCtx.Logger).Warn("Cannot fix CAS index drift: failed to read file").
			String("object_id", fixCtx.Obj.ID).
			File(filePath).
			WithError(err).
			Log()
		return false, ""
	}
	if len(fileContent) == 0 {
		logging.Fluent(fixCtx.Logger).Warn("Cannot fix CAS index drift: file is empty").
			String("object_id", fixCtx.Obj.ID).
			File(filePath).
			Log()
		return false, ""
	}

	if k := inferKindFromID(fixCtx.Obj.ID); k != emptyValue {
		fixKind = k
	}
	dirName := objects.GetDirectoryFromKind(fixKind)
	if dirName == emptyValue {
		logging.Fluent(fixCtx.Logger).Warn("Cannot fix CAS index drift: unknown kind directory").
			String("object_id", fixCtx.Obj.ID).
			Kind(fixKind).
			Log()
		return false, ""
	}
	kindDir := datacell.CellCASPrimaryDir(projectRoot, dirName)
	cas := resolveCASForDriftFix(projectRoot, fixKind, kindDir, storageProvider)

	hashBytes := sha256.Sum256(fileContent)
	hash := hex.EncodeToString(hashBytes[:])

	if !isHashBasedCASFilename(filePath) || filepath.Base(filePath)[:64] != hash {
		if err := cas.Create(fixCtx.Obj.ID, fileContent); err != nil && !strings.Contains(err.Error(), casErrAlreadyExists) {
			logging.Fluent(fixCtx.Logger).Warn("Failed to ensure CAS hash file exists").
				String("object_id", fixCtx.Obj.ID).
				Kind(fixKind).
				String("hash", hash[:16]+"...").
				WithError(err).
				Log()
			return false, ""
		}
	}

	writeQueue := cas.GetWriteQueue()
	done, err := writeQueue.EnqueueUpdateWithCallback(fixKind, fixCtx.Obj.ID, hash, cas)
	if err != nil {
		logging.Fluent(fixCtx.Logger).Warn("Failed to queue CAS index update for drift fix").
			String("object_id", fixCtx.Obj.ID).
			Kind(fixKind).
			String("hash", hash[:16]+"...").
			WithError(err).
			Log()
		return false, ""
	}
	if !wave3WaitCASIndexUpdate(
		fixCtx.Logger,
		done,
		fixCtx.Obj.ID,
		fixKind,
		hash,
		"CAS index update did not complete within timeout",
		"CAS index update callback failed for drift fix",
	) {
		return false, ""
	}

	flushCASListingIndexBestEffort(fixCtx.Logger, fixCtx.Obj.ID, fixKind)
	hashFilePath := filepath.Join(kindDir, hash+".yaml")
	removeOldKindFileIfCASReplacementExists(fixCtx.Logger, fixCtx.Obj.ID, filePath, hashFilePath, kindDir)
	invalidateValidationCacheForObject(fixCtx, fixCtx.Obj.ID)

	fixedMsg := fmt.Sprintf("Repaired CAS index drift for %s (hash: %s...)", fixCtx.Obj.ID, hash[:16])
	logging.Fluent(fixCtx.Logger).Info("Auto-fixed CAS index drift").
		String("object_id", fixCtx.Obj.ID).
		Kind(fixKind).
		String("hash", hash[:16]+"...").
		Log()
	return true, fixedMsg
}

func scanCASBucketDirsForObject(kindDir, objectID string) (string, []byte, bool) {
	entries, readErr := fileutil.ReadDir(kindDir)
	if readErr != nil {
		return "", nil, false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		bucketDir := filepath.Join(kindDir, entry.Name())
		bucketEntries, bucketErr := fileutil.ReadDir(bucketDir)
		if bucketErr != nil {
			continue
		}
		for _, bucketEntry := range bucketEntries {
			if bucketEntry.IsDir() || !strings.HasSuffix(bucketEntry.Name(), ".yaml") {
				continue
			}
			bucketFile := filepath.Join(bucketDir, bucketEntry.Name())
			testContent, testErr := fileutil.ReadFile(bucketFile)
			if testErr != nil {
				continue
			}
			var testObj map[string]any
			if yaml.Unmarshal(testContent, &testObj) == nil && objects.GetString(testObj, objects.FieldKeyID) == objectID {
				return bucketFile, testContent, true
			}
		}
	}
	return "", nil, false
}

func locateMissingCASObjectFile(projectRoot string, fixCtx *AutoFixContext, fixKind string) ([]byte, bool) {
	dirName := objects.GetDirectoryFromKind(fixKind)
	if dirName == emptyValue {
		return nil, false
	}
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), dirName)
	cas := resolveCachedOrDirectCAS(projectRoot, fixKind, kindDir)

	if foundPath, pathErr := cas.GetFilePathForID(fixCtx.Obj.ID); pathErr == nil {
		if content, readErr := fileutil.ReadFile(foundPath); readErr == nil {
			fixCtx.FilePath = foundPath
			return content, true
		}
	}

	if bucketFile, bucketContent, ok := scanCASBucketDirsForObject(kindDir, fixCtx.Obj.ID); ok {
		fixCtx.FilePath = bucketFile
		return bucketContent, true
	}
	return nil, false
}

func cleanupMissingCASIndexEntry(projectRoot string, fixCtx *AutoFixContext, fixKind string) (bool, string) {
	if dirName := objects.GetDirectoryFromKind(fixKind); dirName != emptyValue {
		kindDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), dirName)
		cas := resolveCachedOrDirectCAS(projectRoot, fixKind, kindDir)
		if _, hashErr := cas.GetHashForID(fixCtx.Obj.ID); hashErr == nil {
			if delErr := cas.Delete(fixCtx.Obj.ID); delErr == nil {
				logging.Fluent(fixCtx.Logger).Warn("Removed stale CAS index entry for missing file").
					String("object_id", fixCtx.Obj.ID).
					Kind(fixKind).
					String("expected_file", fixCtx.FilePath).
					String("note", "CAS mapping existed but file could not be found; mapping removed").
					Log()
				return true, fmt.Sprintf("Removed stale CAS index entry for %s (missing file)", fixCtx.Obj.ID)
			}
		}
	}

	logging.Fluent(fixCtx.Logger).Info("Skipping CAS missing-hash fix - file not found (nothing to index)").
		String("object_id", fixCtx.Obj.ID).
		String("expected_file", fixCtx.FilePath).
		Kind(fixKind).
		Log()
	return true, fmt.Sprintf("Skipped - file not found for %s (nothing to index)", fixCtx.Obj.ID)
}

// fixCASMissingHash fixes missing hash for CAS files by indexing the existing file.
// This handles the case where a file exists but isn't in the CAS index.
// storageProvider should be the same instance used for the check so fixes persist correctly.
func fixCASMissingHash(fixCtx *AutoFixContext, fixKind string, storageProvider storage.ObjectStorageProvider) (bool, string) {
	projectRoot := ProjectRootOrResolve(fixCtx.Ctx.ProjectRoot)
	if projectRoot == emptyValue {
		logging.Fluent(fixCtx.Logger).Warn("Cannot fix CAS missing hash: no project root").
			String("object_id", fixCtx.Obj.ID).
			Log()
		return false, ""
	}

	_, fixKind, fileContent, err := resolveCASFixFilePathAndContent(projectRoot, fixCtx, fixKind)
	if err != nil {
		locatedContent, ok := locateMissingCASObjectFile(projectRoot, fixCtx, fixKind)
		if !ok {
			return cleanupMissingCASIndexEntry(projectRoot, fixCtx, fixKind)
		}
		fileContent = locatedContent
	}

	if len(fileContent) == 0 {
		logging.Fluent(fixCtx.Logger).Warn("File is empty, cannot index").
			String("object_id", fixCtx.Obj.ID).
			File(fixCtx.FilePath).
			Log()
		return false, ""
	}

	dirName := objects.GetDirectoryFromKind(fixKind)
	if dirName == emptyValue {
		logging.Fluent(fixCtx.Logger).Warn("Cannot determine kind directory for CAS indexing").
			String("object_id", fixCtx.Obj.ID).
			Kind(fixKind).
			Log()
		return false, ""
	}

	kindDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), dirName)
	cas := resolveCASForMissingHashFix(fixCtx, projectRoot, fixKind, kindDir, storageProvider)
	return fixCASMissingHashWithCAS(fixCtx, fixKind, kindDir, cas)
}

// removeStaleCASIndexEntry removes a stale CAS index entry when file doesn't exist
func removeStaleCASIndexEntry(fixCtx *AutoFixContext, cas wave3CASIndexAccessor, fixKind, objectID string) (bool, string) {
	logging.Fluent(fixCtx.Logger).Warn("CAS file does not exist, removing stale index entry").
		String("object_id", objectID).
		Kind(fixKind).
		Log()

	casIndex := cas.GetIndex()
	if casIndex != nil {
		if removeErr := casIndex.RemoveMapping(objectID); removeErr != nil {
			if !strings.Contains(removeErr.Error(), "object not found") && !strings.Contains(removeErr.Error(), "not found") {
				logging.Fluent(fixCtx.Logger).Debug(casMsgRemoveStaleIndexFailed).
					String("object_id", objectID).
					WithError(removeErr).
					Log()
			}
		}
		fixedMsg := fmt.Sprintf("Removed stale CAS index entry for %s (file does not exist)", objectID)
		logging.Fluent(fixCtx.Logger).Info("Removed stale CAS index entry").
			String("object_id", objectID).
			Log()
		return true, fixedMsg
	}
	fixedMsg := fmt.Sprintf("CAS file does not exist for %s (stale index entry)", objectID)
	return true, fixedMsg
}

func readFileForCASIndexing(fixCtx *AutoFixContext, cas wave3CASHandle) ([]byte, bool) {
	filePath := fixCtx.FilePath
	fileContent, err := fileutil.ReadFile(filePath)
	if err == nil {
		return fileContent, true
	}
	if foundPath, pathErr := cas.GetFilePathForID(fixCtx.Obj.ID); pathErr == nil {
		filePath = foundPath
		fileContent, err = fileutil.ReadFile(filePath)
	}
	if err != nil {
		logging.Fluent(fixCtx.Logger).Warn("Failed to read file for CAS indexing").
			String("object_id", fixCtx.Obj.ID).
			File(fixCtx.FilePath).
			String("searched_path", filePath).
			WithError(err).
			Log()
		return nil, false
	}
	fixCtx.FilePath = filePath
	return fileContent, true
}

func checkExistingCASIndexEntry(fixCtx *AutoFixContext, cas wave3CASHandle, fixKind, kindDir string) (bool, string) {
	casIndex := cas.GetIndex()
	if casIndex == nil {
		return false, ""
	}
	hash, err := casIndex.GetHash(fixCtx.Obj.ID)
	if err != nil {
		return false, ""
	}

	indexFile := filepath.Join(kindDir, fmt.Sprintf(".%s.index", fixKind))
	if _, statErr := fileutil.Stat(indexFile); statErr == nil {
		hashFile := filepath.Join(kindDir, hash+".yaml")
		if _, err := fileutil.Stat(hashFile); err == nil {
			fixedMsg := fmt.Sprintf("Object %s already indexed in CAS", fixCtx.Obj.ID)
			logging.Fluent(fixCtx.Logger).Info("Object already in CAS index").
				String("object_id", fixCtx.Obj.ID).
				Log()
			return true, fixedMsg
		}
	}

	logging.Fluent(fixCtx.Logger).Debug("Stale index entry detected, re-indexing").
		String("object_id", fixCtx.Obj.ID).
		Log()
	if removeErr := casIndex.RemoveMapping(fixCtx.Obj.ID); removeErr != nil {
		logging.Fluent(fixCtx.Logger).Debug(casMsgRemoveStaleIndexFailed).
			String("object_id", fixCtx.Obj.ID).
			WithError(removeErr).
			Log()
	}
	return false, ""
}

func indexExistingHashBasedCASFile(fixCtx *AutoFixContext, cas wave3CASHandle, fixKind, fileHash, hash string) (bool, string) {
	if fileHash != hash {
		logging.Fluent(fixCtx.Logger).Warn("Hash-based file has content mismatch, using computed hash").
			String("object_id", fixCtx.Obj.ID).
			String("filename_hash", fileHash[:16]+"...").
			String("computed_hash", hash[:16]+"...").
			Log()
	}

	done, err := wave3EnqueueGlobalCASIndexUpdate(fixKind, fixCtx.Obj.ID, hash, cas)
	if err != nil {
		logging.Fluent(fixCtx.Logger).Warn("Failed to queue object for CAS index update").
			String("object_id", fixCtx.Obj.ID).
			String("hash", hash[:16]+"...").
			WithError(err).
			Log()
		return false, ""
	}
	if !wave3WaitCASIndexUpdate(
		fixCtx.Logger,
		done,
		fixCtx.Obj.ID,
		fixKind,
		hash,
		"CAS index update (missing hash) did not complete within timeout",
		"Failed to add object to CAS index",
	) {
		return false, ""
	}

	flushCASListingIndexBestEffort(fixCtx.Logger, fixCtx.Obj.ID, fixKind)

	if fileHash != hash {
		correctHashFile := filepath.Join(filepath.Dir(fixCtx.FilePath), hash+".yaml")
		if err := fileutil.Rename(fixCtx.FilePath, correctHashFile); err != nil {
			logging.Fluent(fixCtx.Logger).Warn("Failed to rename hash file to match computed hash").
				String("object_id", fixCtx.Obj.ID).
				String("old_file", fixCtx.FilePath).
				String("new_file", correctHashFile).
				WithError(err).
				Log()
		}
	}

	invalidateValidationCacheForObject(fixCtx, fixCtx.Obj.ID)

	fixedMsg := fmt.Sprintf("Indexed existing CAS file %s (hash: %s)", fixCtx.Obj.ID, hash[:16]+"...")
	logging.Fluent(fixCtx.Logger).Info("Added object to CAS index").
		String("object_id", fixCtx.Obj.ID).
		String("hash", hash[:16]+"...").
		Log()
	return true, fixedMsg
}

func migrateIDBasedFileToCAS(fixCtx *AutoFixContext, cas wave3CASHandle, fixKind, kindDir string, fileContent []byte) (bool, string) {
	logging.Fluent(fixCtx.Logger).Info("Migrating ID-based file to CAS").
		String("object_id", fixCtx.Obj.ID).
		File(fixCtx.FilePath).
		String("kind_dir", kindDir).
		Int("content_size", len(fileContent)).
		Log()

	expectedHash := storage.CalculateSHA256Hash(fileContent)
	logging.Fluent(fixCtx.Logger).Debug("Expected hash for migration").
		String("object_id", fixCtx.Obj.ID).
		String("expected_hash", expectedHash[:16]+"...").
		Log()

	if err := cas.Create(fixCtx.Obj.ID, fileContent); err != nil {
		if strings.Contains(err.Error(), casErrAlreadyExists) {
			if _, checkErr := cas.GetHashForID(fixCtx.Obj.ID); checkErr == nil {
				fixedMsg := fmt.Sprintf("Object %s already exists in CAS (indexed by another process)", fixCtx.Obj.ID)
				logging.Fluent(fixCtx.Logger).Info("Object already in CAS").
					String("object_id", fixCtx.Obj.ID).
					Log()
				invalidateValidationCacheForObject(fixCtx, fixCtx.Obj.ID)
				return true, fixedMsg
			}
		}

		logging.Fluent(fixCtx.Logger).Error("Failed to create object in CAS (migration)", errfmt.Newf("CAS.Create() failed").Wrap(err)).
			String("object_id", fixCtx.Obj.ID).
			File(fixCtx.FilePath).
			String("kind_dir", kindDir).
			Int("content_size", len(fileContent)).
			String("expected_hash", expectedHash[:16]+"...").
			Log()
		return false, ""
	}

	logging.Fluent(fixCtx.Logger).Info("CAS.Create() succeeded").
		String("object_id", fixCtx.Obj.ID).
		String("expected_hash", expectedHash[:16]+"...").
		Log()

	flushCASListingIndexBestEffort(fixCtx.Logger, fixCtx.Obj.ID, fixKind)

	newHash, err := cas.GetHashForID(fixCtx.Obj.ID)
	if err != nil {
		cas2 := wave3CASStoreProvider(kindDir, fixKind)
		newHash2, err2 := cas2.GetHashForID(fixCtx.Obj.ID)
		if err2 != nil {
			logging.Fluent(fixCtx.Logger).Error("Object created in CAS but not found in index even after flush and reload", errfmt.Newf("CAS.Create() succeeded but GetHashForID() failed").Wrap(err2)).
				String("object_id", fixCtx.Obj.ID).
				String("kind_dir", kindDir).
				Log()
			return false, ""
		}
		newHash = newHash2
	}

	invalidateValidationCacheForObject(fixCtx, fixCtx.Obj.ID)

	newHashFile := filepath.Join(kindDir, newHash+".yaml")
	removeOldKindFileIfCASReplacementExists(fixCtx.Logger, fixCtx.Obj.ID, fixCtx.FilePath, newHashFile, kindDir)

	fixedMsg := fmt.Sprintf("Migrated and indexed object %s to CAS (hash: %s)", fixCtx.Obj.ID, newHash[:16]+"...")
	logging.Fluent(fixCtx.Logger).Info("Migrated object to CAS").
		String("object_id", fixCtx.Obj.ID).
		String("hash", newHash[:16]+"...").
		Log()
	return true, fixedMsg
}

// fixCASMissingHashWithCAS performs the actual fix using the provided CAS instance
func fixCASMissingHashWithCAS(fixCtx *AutoFixContext, fixKind, kindDir string, cas wave3CASHandle) (bool, string) {
	fileContent, ok := readFileForCASIndexing(fixCtx, cas)
	if !ok {
		return false, ""
	}
	if alreadyIndexed, msg := checkExistingCASIndexEntry(fixCtx, cas, fixKind, kindDir); alreadyIndexed {
		return true, msg
	}

	hashBytes := sha256.Sum256(fileContent)
	hash := hex.EncodeToString(hashBytes[:])

	if isHashBasedCASFilename(fixCtx.FilePath) {
		return indexExistingHashBasedCASFile(fixCtx, cas, fixKind, filepath.Base(fixCtx.FilePath)[:64], hash)
	}
	return migrateIDBasedFileToCAS(fixCtx, cas, fixKind, kindDir, fileContent)
}
