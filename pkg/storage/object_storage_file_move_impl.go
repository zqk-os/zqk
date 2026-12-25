package storage

import (
	"context"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Move moves an object to a different directory/kind while preserving history
func (f *FileObjectStorage) Move(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, newKind string, updateReferences bool) error {
	existing, oldKind, newDir, err := ValidateMovePreconditions(ctx, secCtx, f, id, newKind)
	if err != nil {
		return err
	}
	if err := f.checkForBlockingIssuesBeforeWrite(ctx, "move", oldKind, id); err != nil {
		return err
	}
	if err := f.checkPermission(secCtx, "write", oldKind); err != nil {
		return errfmt.Errorf(ConstStreamPermissionDeniedForSourceKindStrErr, oldKind, err)
	}
	if err := f.checkPermission(secCtx, "write", newKind); err != nil {
		return errfmt.Errorf(ConstStreamPermissionDeniedForTargetKindStrErr, newKind, err)
	}

	oldFilePath, err := f.getObjectFilePath(id, oldKind)
	if err != nil {
		return err
	}

	config := GetStorageConfig()
	newDirPath := datacell.CellCASPrimaryDir(f.projectRoot, newDir)
	if err := fileutil.MkdirAll(newDirPath, config.DefaultDirPerm); err != nil {
		return errfmt.Newf(ConstStreamFailedToCreateTargetDirectory).Wrap(err)
	}
	newFilePath := filepath.Join(newDirPath, filepath.Base(oldFilePath))
	if _, err := fileutil.Stat(newFilePath); err == nil {
		return errfmt.Errorf(ConstStreamTargetFileAlreadyExistsStr, newFilePath)
	}

	fileData, err := fileutil.ReadFile(oldFilePath)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToReadSourceFile).Wrap(err)
	}
	if err := f.verifyMoveSourceIntegrity(ctx, oldKind, id, oldFilePath, fileData); err != nil {
		return err
	}

	existing[objects.FieldKeyKind] = newKind
	f.ensureObjectMetadata(ctx, existing, secCtx, false)
	status := f.reconcileMovedObjectStatus(ctx, existing, id, oldKind, newKind)
	if err := f.validateObject(ctx, existing, newKind, status); err != nil {
		return errfmt.Newf(ConstStreamValidationFailedForNewKind).Wrap(err)
	}

	if err := f.writeObjectFile(ctx, newFilePath, existing); err != nil {
		return errfmt.Newf(ConstStreamFailedToWriteObjectToNewLocation).Wrap(err)
	}
	if err := f.persistMovedObjectHash(ctx, id, newKind, newDirPath, newFilePath, fileData); err != nil {
		return err
	}

	f.finalizeMovedObjectArtifacts(ctx, secCtx, id, oldKind, newKind, oldFilePath, newFilePath, updateReferences)
	return nil
}

func (f *FileObjectStorage) verifyMoveSourceIntegrity(ctx context.Context, oldKind, id, oldFilePath string, fileData []byte) error {
	if f.usesContentAddressableStorage(oldKind) {
		cas, err := f.getContentAddressableStorage(oldKind)
		if err == nil {
			if expectedHash, hashErr := cas.GetHashForID(id); hashErr == nil {
				if err := VerifyContentHash(fileData, expectedHash); err != nil {
					return errfmt.Newf(ConstStreamSourceFileIntegrityCheckFailed).Wrap(err)
				}
			}
		}
		return nil
	}
	if isHashBasedFilename(filepath.Base(oldFilePath)) {
		if err := f.VerifyOrReconcileCASHash(ctx, oldKind, id, oldFilePath, fileData); err != nil {
			return errfmt.Newf(ConstStreamSourceFileIntegrityCheckFailed).Wrap(err)
		}
	}
	return nil
}

func (f *FileObjectStorage) reconcileMovedObjectStatus(ctx context.Context, existing map[string]any, id, oldKind, newKind string) string {
	status, _ := existing[objects.FieldKeyStatus].(string)
	if status == emptyValue {
		return status
	}
	if err := f.validateObject(ctx, existing, newKind, status); err == nil {
		return status
	}
	lifecycleLoader := objects.NewLifecycleLoader("")
	lifecycle, err := lifecycleLoader.LoadLifecycle(newKind)
	if err != nil || lifecycle == nil || len(lifecycle.Statuses) == 0 {
		delete(existing, objects.FieldKeyStatus)
		return ""
	}
	var defaultStatus string
	for _, s := range lifecycle.Statuses {
		if s.Origin {
			defaultStatus = s.Value
			break
		}
	}
	if defaultStatus == emptyValue {
		defaultStatus = lifecycle.Statuses[0].Value
	}
	existing[objects.FieldKeyStatus] = defaultStatus
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Info(LogEventStorageObjectMoveStatusLifecycleInfo).
		ObjectID(id).
		String("old_kind", oldKind).
		String("new_kind", newKind).
		String("old_status", status).
		String("new_status", defaultStatus).
		Log()
	return defaultStatus
}

func (f *FileObjectStorage) persistMovedObjectHash(ctx context.Context, id, newKind, newDirPath, newFilePath string, fileData []byte) error {
	newHashRegistry := f.newHashRegistry(ctx, newKind, newDirPath)
	if err := newHashRegistry.Load(); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectMoveHashRegistryLoadFailed).WithError(err).Log()
	}
	hash := f.calculateHash(fileData)
	newFilename := filepath.Base(newFilePath)
	newHashRegistry.SetHash(newFilename, hash)
	if err := f.saveHashRegistryWithRetry(newHashRegistry, id, newFilename, hash); err != nil {
		logging.LogSwallowedError(fileutil.Remove(newFilePath))
		return errfmt.Errorf(ConstStreamFailedToPersistHashRegistryForNewLocationErrMove, err)
	}
	return nil
}

func (f *FileObjectStorage) finalizeMovedObjectArtifacts(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	id, oldKind, newKind, oldFilePath, newFilePath string,
	updateReferences bool,
) {
	if err := fileutil.Remove(oldFilePath); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectMoveRemoveOldFileFailed).
			String("old_path", oldFilePath).
			WithError(err).
			Log()
	}

	oldHashRegistry := f.newHashRegistry(ctx, oldKind, filepath.Dir(oldFilePath))
	if err := oldHashRegistry.Load(); err == nil {
		oldHashRegistry.DeleteHash(filepath.Base(oldFilePath))
		logging.LogSwallowedError(f.saveHashRegistry(oldHashRegistry))
	}

	if updateReferences {
		if err := f.updateReferencesForMovedObject(ctx, secCtx, id, oldKind, newKind); err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Warn(LogEventStorageObjectMoveUpdateRefsFailed).WithError(err).Log()
		}
	}

	if err := executeCacheOperation(ctx, newFilePath); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectMoveCacheFailed).
			ObjectID(id).
			String("old_kind", oldKind).
			String("new_kind", newKind).
			WithError(err).
			Log()
	}

	if oldKind != newKind {
		f.InvalidateCachesForKind(oldKind)
	}
	RecordObjectStateChange(ctx, "move", id)

	previousStateForJournal := map[string]any{objects.FieldKeyKind: oldKind}
	updatesForJournal := map[string]any{objects.FieldKeyKind: newKind}
	if journalErr := createChangeJournalEntry(ctx, f.projectRoot, id, newKind, newFilePath, "move", previousStateForJournal, updatesForJournal, secCtx, f); journalErr != nil {
		logging.LogSwallowedError(journalErr)
	}
	logging.LogSwallowedError(createMoveAuditEvent(ctx, f.projectRoot, id, oldKind, newKind, oldFilePath, newFilePath, secCtx, f))
}

func (f *FileObjectStorage) updateReferencesForMovedObject(ctx context.Context, secCtx *pkgctx.SecurityContext, objectID string, oldKind, newKind string) error {
	// Find all objects that reference this object
	dependents, err := f.findDependents(ctx, objectID, oldKind)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToFindDependents).Wrap(err)
	}

	// Update each dependent's references
	for _, dependentID := range dependents {
		dependent, err := f.Read(ctx, secCtx, dependentID)
		if err != nil {
			// Skip if not found
			continue
		}

		// Find all reference fields and update them
		updated := false
		for fieldName, fieldValue := range dependent {
			if !strings.HasSuffix(fieldName, "_ref") && !strings.HasSuffix(fieldName, "_refs") {
				continue
			}
			switch

			// Handle single reference
			v := fieldValue.(type) {
			case string:
				if crud.ReferenceMatches(v, objectID, oldKind) {
					newRef := crud.BuildNewReference(v, objectID, newKind)
					dependent[fieldName] = newRef
					updated = true
				}
			case

				// Handle reference arrays
				[]any:
				updatedArray := false
				for i, refItem := range v {
					if refStr, ok := refItem.(string); ok {
						if crud.ReferenceMatches(refStr, objectID, oldKind) {
							v[i] = crud.BuildNewReference(refStr, objectID, newKind)
							updatedArray = true
						}
					}
				}
				if updatedArray {
					dependent[fieldName] = v
					updated = true
				}
			}
		}

		// Handle string arrays (common for reference fields)

		// Update dependent if references changed
		if updated {
			// Build updates map with changed reference fields
			updates := make(map[string]any)
			for fieldName, fieldValue := range dependent {
				if strings.HasSuffix(fieldName, "_ref") || strings.HasSuffix(fieldName, "_refs") {
					updates[fieldName] = fieldValue
				}
			}
			if err := f.Update(ctx, secCtx, dependentID, updates); err != nil {
				// Log but continue with other dependents
				logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
				StorageLog(logger).Warn(LogEventStorageObjectMoveUpdateDependentsFailed).
					String("dependent_id", dependentID).
					WithError(err).
					Log()
			}
		}
	}

	return nil
}

// Rename changes an object's ID (same kind). BLI-851.
