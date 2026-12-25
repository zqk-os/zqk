// Extracted from object_storage_file.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"github.com/zqk-os/zqk/pkg/when"

	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func (f *FileObjectStorage) getObjectFilePath(id, kind string) (string, error) {
	if StreamStorageEnabledForKind(kind) {
		if overlay := GetStreamBackedObjectFilePath(f.projectRoot, kind, id); overlay != emptyValue {
			return overlay, nil
		}
		if loc := f.getStreamLocation(id, kind); loc != emptyValue {
			return loc, nil
		}
		return "", errfmt.Errorf(ConstStreamObjectStrKindStrNotFoundInStreamErr, id, kind, ErrObjectNotFound)
	}

	if p := cachedLivePath(id); p != emptyValue {
		return p, nil
	}

	if globalCacheProvider != nil {
		if k, path, found := globalCacheProvider.LocateObject(id); found && (kind == emptyValue || k == kind) {
			if f.projectRoot == emptyValue || strings.HasPrefix(path, f.projectRoot) {
				if _, err := fileutil.Stat(path); err == nil {
					return path, nil
				}
			}
		}
	}

	kindDir := f.GetKindDir(kind)
	if kindDir == "" {
		return "", errfmt.Errorf(ConstStreamUnknownObjectKindStr, kind)
	}

	if f.usesContentAddressableStorage(kind) {
		return f.getCASObjectFilePath(id, kind, kindDir)
	}

	return f.getLegacyObjectFilePath(id, kind, kindDir)
}

func formatLegacyObjectFilename(id, kind string) string {
	config := GetStorageConfig()
	accountDir := objects.GetDirectoryFromKind(objects.KindAccount)
	var filename string
	when.When(func() bool {
		return accountDir == "accounts" && objects.GetDirectoryFromKind(kind) == accountDir && strings.HasPrefix(id, "account:")
	}).Then(func() {
		username := strings.TrimPrefix(id, "account:")
		filename = fmt.Sprintf("account-%s%s", username, config.YAMLExtension)
	}).OrElse(func() {
		filename = fmt.Sprintf("%s%s", id, config.YAMLExtension)
	}).Run()
	return filename
}

func (f *FileObjectStorage) getCASObjectFilePath(id, kind, kindDir string) (string, error) {
	var cas *filecas.ContentAddressableStorage
	if c, err := f.getContentAddressableStorage(kind); err == nil {
		cas = c
		if hashPath, err := cas.GetFilePathForID(id); err == nil {
			return hashPath, nil
		}
	}

	legacyPath := filepath.Join(kindDir, formatLegacyObjectFilename(id, kind))
	if _, statErr := fileutil.Stat(legacyPath); statErr == nil {
		return legacyPath, nil
	}

	if cas == nil {
		discoveredPath, _, scanErr := filecas.DiscoverCASFilePathByScanning(id, kindDir)
		if scanErr == nil {
			return discoveredPath, nil
		}
		if f.objectDraftPlaneExists(kind, id) {
			return f.objectDraftPlanePath(kind, id), nil
		}
		return "", errfmt.Errorf(ConstStreamObjectStrKindStrNotFoundValErr, id, kind, scanErr, ErrObjectNotFound)
	}
	if f.objectDraftPlaneExists(kind, id) {
		draftPath := f.objectDraftPlanePath(kind, id)
		logging.LogSwallowedError(coupleObjectIDCacheLivePath(id, kind, draftPath))
		return draftPath, nil
	}
	return "", errfmt.Errorf(ConstStreamObjectStrKindStrNotFoundValErr, id, kind, "cas index miss", ErrObjectNotFound)
}

func (f *FileObjectStorage) getLegacyObjectFilePath(id, kind, kindDir string) (string, error) {
	filename := formatLegacyObjectFilename(id, kind)
	if !f.usesBucketedStorage(kind, kindDir) {
		return filepath.Join(kindDir, filename), nil
	}

	now := time.Now()
	monthsToCheck := []string{
		now.Format("2006-01"),
		now.AddDate(0, -1, 0).Format("2006-01"),
		now.AddDate(0, -2, 0).Format("2006-01"),
	}
	for _, month := range monthsToCheck {
		filePath := filepath.Join(kindDir, month, filename)
		if _, err := fileutil.Stat(filePath); err == nil {
			return filePath, nil
		}
	}

	bucketNames, err := f.loadBucketDirNames(kindDir)
	if err != nil {
		return "", err
	}
	checkedSet := make(map[string]bool, len(monthsToCheck))
	for _, m := range monthsToCheck {
		checkedSet[m] = true
	}
	for _, bucketName := range bucketNames {
		if checkedSet[bucketName] {
			continue
		}
		filePath := filepath.Join(kindDir, bucketName, filename)
		if _, err := fileutil.Stat(filePath); err == nil {
			return filePath, nil
		}
	}
	return filepath.Join(kindDir, filename), nil
}

func (f *FileObjectStorage) loadBucketDirNames(kindDir string) ([]string, error) {
	if val, ok := f.bucketListCache.Load(kindDir); ok {
		return val.([]string), nil
	}
	entries, readErr := fileutil.ReadDir(kindDir)
	if readErr != nil {
		if !fileutil.IsNotExist(readErr) {
			return nil, errfmt.Newf(ConstStreamFailedToReadDirectory).Wrap(readErr)
		}
		return []string{}, nil
	}
	var bucketNames []string
	for _, entry := range entries {
		if entry.IsDir() {
			bucketNames = append(bucketNames, entry.Name())
		}
	}
	f.bucketListCache.Store(kindDir, bucketNames)
	return bucketNames, nil
}

// ============================================================================
// Extracted Operations
// ============================================================================
//
// The following operations have been extracted to separate files:
// - CRUD operations (Create, Read, Update, Delete, Move) -> object_storage_file_crud.go
// - Bulk operations (BulkCreate, BulkUpdate, BulkGet, BulkDelete) -> object_storage_file_bulk.go
// - Transaction operations (BeginTransaction, BeginEnhancedTransaction) -> object_storage_file_transaction.go
// - Graph operations (GetRelated, GetPath, GetNeighbors) -> object_storage_file_graph.go
// - List/Query operations (List, Query, Count, Exists) -> object_storage_file_list.go
// - Search operations -> object_storage_file_search.go
// - Validation operations -> object_storage_file_validation.go
// - Helper functions (file I/O, hash, metadata, permissions) -> object_storage_file_helpers.go
//
// This file now contains only core infrastructure:
// - Global variables and handlers
// - FileObjectStorage struct definition
// - NewFileObjectStorage() constructor
// - Core getters and infrastructure methods
// - CAS detection and management
// - Hash registry creation
// - File path resolution

type contextKeySkipWriteBehind struct{}
