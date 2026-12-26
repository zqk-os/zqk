package storage

import (
	"context"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/config"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func syncAndCloseFileOrLog(file *fileutil.File) {
	if file == nil {
		return
	}
	if err := file.Sync(); err != nil {
		logging.LogSwallowedError(err)
	}
	closeCloserOrLog(file)
}

func (f *FileObjectStorage) syncObjectFileAndDir(oldFilePath string) {
	cfg := GetStorageConfig()
	if file, err := fileutil.OpenFile(oldFilePath, fileutil.O_RDWR, cfg.DefaultFilePerm); err == nil {
		syncAndCloseFileOrLog(file)
	}
	if dirFile, err := fileutil.Open(filepath.Dir(oldFilePath)); err == nil {
		syncAndCloseFileOrLog(dirFile)
	}
}

func (f *FileObjectStorage) readOrMarshalNonCASFileData(kind, id, oldFilePath string, existing map[string]any, failIfBothUnreadable bool) ([]byte, error) {
	fileData, readErr := fileutil.ReadFile(oldFilePath)
	if readErr == nil {
		return fileData, nil
	}
	data, marshalErr := f.yamlMarshalForPersistence(existing)
	if marshalErr == nil {
		return data, nil
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if failIfBothUnreadable {
		combinedErr := errfmt.Errorf(ErrMsgFileReadMarshalFallback, readErr, marshalErr)
		StorageLog(logger).Error(LogEventStorageObjectUpdateCalcHashFailedErr, combinedErr).
			ObjectID(id).
			Kind(kind).
			Log()
		return nil, errfmt.Errorf(ErrMsgCalcHashUpdate, id, readErr, marshalErr)
	}
	StorageLog(logger).Warn(LogEventStorageObjectUpdateCalcHashFailedWarn).
		Kind(kind).
		ObjectID(id).
		WithError(readErr).
		Log()
	return nil, nil
}

func (f *FileObjectStorage) updateNonCASHashRegistry(
	ctx context.Context,
	kind, id, oldFilePath string,
	existing map[string]any,
	queueFullEvent, persistFailEvent string,
	failIfBothUnreadable bool,
	logFileField bool,
) error {
	hashRegistry := f.newHashRegistry(ctx, kind, filepath.Dir(oldFilePath))
	if err := hashRegistry.Load(); err != nil {
		logging.LogSwallowedError(err)
	}
	fileData, err := f.readOrMarshalNonCASFileData(kind, id, oldFilePath, existing, failIfBothUnreadable)
	if err != nil {
		return err
	}
	if len(fileData) == 0 {
		return nil
	}
	hash := f.calculateHash(fileData)
	filename := filepath.Base(oldFilePath)
	hashRegistry.SetHash(filename, hash)
	if err := f.saveHashRegistryWithRetry(hashRegistry, id, filename, hash); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		event := persistFailEvent
		if IsHashRegistrySaveQueueFull(err) {
			event = queueFullEvent
			entry := StorageLog(logger).Warn(event).WithError(err).ObjectID(id).Kind(kind)
			if logFileField {
				entry = entry.String("file", oldFilePath)
			}
			entry.Log()
		} else {
			entry := StorageLog(logger).Error(event, err).ObjectID(id).Kind(kind)
			if logFileField {
				entry = entry.String("file", oldFilePath)
			}
			entry.Log()
		}
		return errfmt.Errorf(ErrMsgPersistHashRegUpdate, id, err)
	}
	return nil
}

func updateNonCASCacheBestEffort(ctx context.Context, kind, id, oldFilePath string) {
	if err := executeCacheOperation(ctx, oldFilePath); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectUpdateCacheAfterUpdateFailed).
			ObjectID(id).
			Kind(kind).
			WithError(err).
			Log()
	}
}

func collectUpdateChangedFields(updates map[string]any) []string {
	changedFields := make([]string, 0, len(updates))
	for field := range updates {
		if field != objects.FieldKeyUpdatedAt && field != objects.FieldKeyUpdatedBy && field != FieldKeyExpectedUpdatedAt {
			changedFields = append(changedFields, field)
		}
	}
	return changedFields
}

func logUnexpectedNonCASUpdateErr(err error) {
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

func (f *FileObjectStorage) emitNonCASUpdateEvents(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, id, oldFilePath string,
	existing, previousStateForJournal, journalUpdates map[string]any,
	updatesForAudit map[string]any,
) {
	RecordObjectStateChange(ctx, OpUpdate, id)
	if updatesForAudit != nil {
		changedFields := collectUpdateChangedFields(updatesForAudit)
		logUnexpectedNonCASUpdateErr(createUpdateAuditEvent(ctx, f.projectRoot, id, kind, oldFilePath, secCtx, changedFields, f))
	}
	logUnexpectedNonCASUpdateErr(createChangeJournalEntry(ctx, f.projectRoot, id, kind, oldFilePath, OpUpdate, previousStateForJournal, journalUpdates, secCtx, f))
	executeChangeNotification(ctx, OpUpdate, kind, id, existing)
}

func (f *FileObjectStorage) triggerNonCASUpdateLifecycleHook(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, id, oldState, newState string,
	existing map[string]any,
	validatePlanActivation bool,
) error {
	if newState == emptyValue || oldState == newState {
		return nil
	}
	if validatePlanActivation && kind == objects.KindPriorityPlan && newState == "active" && oldState != "active" {
		workflowValidator := NewWorkflowConstraintValidator(f)
		if err := workflowValidator.ValidatePriorityPlanActivation(ctx, secCtx, id); err != nil {
			return errfmt.Newf(ErrMsgWorkflowConstraintPlan).Wrap(err)
		}
	}
	hookCtx := pkgctx.WithLifecycleProjectRoot(ctx, f.projectRoot)
	logUnexpectedNonCASUpdateErr(executeLifecycleHook(hookCtx, kind, oldState, newState, existing))
	return nil
}

func (f *FileObjectStorage) applyTestModeOptimisticWrite(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, id, oldFilePath string,
	existing, updates map[string]any,
	expectedUpdatedAt string,
) error {
	err := concurrency.RunInLockWithLogger(&testModeUpdateMutex, locknames.LockNameTestModeUpdateSerialize, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		latest, err := f.readObjectFileNoCache(oldFilePath)
		if err != nil {
			return errfmt.Newf(ErrMsgReadOptLock).Wrap(err)
		}
		if objects.GetString(latest, objects.FieldKeyUpdatedAt) != expectedUpdatedAt {
			return ErrVersionConflict
		}
		for k, v := range latest {
			if _, wasUpdated := updates[k]; !wasUpdated {
				existing[k] = v
			}
		}
		f.ensureObjectMetadata(ctx, existing, secCtx, false)
		if pkgctx.HasLifecycleBreakGlass(ctx) {
			if explicitUpdatedAt, has := updates[objects.FieldKeyUpdatedAt]; has {
				existing[objects.FieldKeyUpdatedAt] = explicitUpdatedAt
			}
			if explicitUpdatedBy, has := updates[objects.FieldKeyUpdatedBy]; has {
				existing[objects.FieldKeyUpdatedBy] = explicitUpdatedBy
			}
		}
		if err := f.writeObjectFile(ctx, oldFilePath, existing); err != nil {
			return err
		}
		f.syncObjectFileAndDir(oldFilePath)
		f.invalidateNonCASUpdateCaches(kind, id)
		executeChangeNotification(ctx, OpUpdate, kind, id, existing)
		return nil
	})
	if err != nil {
		StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn(LogEventStorageObjectUpdateTestModeSerializationWarn).
			WithError(err).
			Log()
		return errfmt.Newf(ErrMsgTimeoutTestUpdate).Wrap(err)
	}
	return nil
}

func (f *FileObjectStorage) updateNonCASOptimisticTestMode(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, id, oldFilePath string,
	existing, updates, previousStateForJournal map[string]any,
	oldState, newState, expectedUpdatedAt string,
) error {
	if err := f.applyTestModeOptimisticWrite(ctx, secCtx, kind, id, oldFilePath, existing, updates, expectedUpdatedAt); err != nil {
		return err
	}
	time.Sleep(10 * time.Millisecond)

	if err := f.updateNonCASHashRegistry(
		ctx, kind, id, oldFilePath, existing,
		LogEventStorageObjectUpdateHashQueueFullTestModeRollback,
		LogEventStorageObjectUpdateHashPersistAfterUpdateTestFailed,
		false, false,
	); err != nil {
		return err
	}
	updateNonCASCacheBestEffort(ctx, kind, id, oldFilePath)
	updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, id, previousStateForJournal, existing)
	f.emitNonCASUpdateEvents(ctx, secCtx, kind, id, oldFilePath, existing, previousStateForJournal, updates, updates)
	return f.triggerNonCASUpdateLifecycleHook(ctx, secCtx, kind, id, oldState, newState, existing, false)
}

func (f *FileObjectStorage) updateNonCASOptimistic(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, id, oldFilePath string,
	existing, updates, previousStateForJournal map[string]any,
	oldState, newState, expectedUpdatedAt string,
) error {
	if config.TestingMode().OrDefault(false) || zqkenv.TestMode().Get() == "true" {
		return f.updateNonCASOptimisticTestMode(ctx, secCtx, kind, id, oldFilePath, existing, updates, previousStateForJournal, oldState, newState, expectedUpdatedAt)
	}

	if err := f.writeObjectFile(ctx, oldFilePath, existing); err != nil {
		return err
	}
	if err := f.updateNonCASHashRegistry(
		ctx, kind, id, oldFilePath, existing,
		LogEventStorageObjectUpdateHashQueueFullOptimisticRollback,
		LogEventStorageObjectUpdateHashPersistAfterUpdateOptFailed,
		false, false,
	); err != nil {
		return err
	}
	updateNonCASCacheBestEffort(ctx, kind, id, oldFilePath)
	f.InvalidateCachesForKind(kind)
	removeRuntimeDeltaOrLog(f.projectRoot, kind, id)
	f.emitNonCASUpdateEvents(ctx, secCtx, kind, id, oldFilePath, existing, previousStateForJournal, updates, updates)
	return f.triggerNonCASUpdateLifecycleHook(ctx, secCtx, kind, id, oldState, newState, existing, true)
}

func (f *FileObjectStorage) updateNonCASPathNormal(ctx context.Context, secCtx *pkgctx.SecurityContext, kind, id, oldFilePath string, existing, updates, previousStateForJournal map[string]any, oldState, newState string, effectiveUpdates map[string]any, expectedUpdatedAt string) error {
	if expectedUpdatedAt != emptyValue {
		return f.updateNonCASOptimistic(ctx, secCtx, kind, id, oldFilePath, existing, updates, previousStateForJournal, oldState, newState, expectedUpdatedAt)
	}

	if err := f.writeObjectFile(ctx, oldFilePath, existing); err != nil {
		return err
	}
	if err := f.updateNonCASHashRegistry(
		ctx, kind, id, oldFilePath, existing,
		LogEventStorageObjectUpdateHashQueueFullRollback,
		LogEventStorageObjectUpdateHashPersistAfterUpdateFailed,
		true, true,
	); err != nil {
		return err
	}
	updateNonCASCacheBestEffort(ctx, kind, id, oldFilePath)
	f.invalidateNonCASUpdateCaches(kind, id)
	updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, id, previousStateForJournal, existing)

	if err := f.touchProcessDirectory(); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageObjectUpdateTouchProcessDirFailedDebug).
			Kind(kind).
			ObjectID(id).
			WithError(err).
			Log()
	}

	f.emitNonCASUpdateEvents(ctx, secCtx, kind, id, oldFilePath, existing, previousStateForJournal, effectiveUpdates, nil)
	return f.triggerNonCASUpdateLifecycleHook(ctx, secCtx, kind, id, oldState, newState, existing, false)
}

func (f *FileObjectStorage) invalidateNonCASUpdateCaches(kind, id string) {
	f.InvalidateCachesForKind(kind)
	f.InvalidateCASCacheForKind(kind)
	removeRuntimeDeltaOrLog(f.projectRoot, kind, id)
}
