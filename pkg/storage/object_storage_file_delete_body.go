// Extracted from object_storage_file_delete_impl.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

func (f *FileObjectStorage) appendDeleteToWAL(kind, id string) error {
	if f.loadWAL() == nil {
		return nil
	}
	return concurrency.RunInLockWithLogger(
		&f.walMu,
		locknames.LockNameDeleteAppendWal,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			wal := f.loadWAL()
			buf := f.loadWriteBuffer()
			if wal == nil || buf == nil {
				return nil
			}
			return AppendToWALAndBuffer(wal, buf, "delete", kind, id, nil, true)
		},
	)
}

func (f *FileObjectStorage) deleteImpl(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, cascade bool) error {
	if !IsCLIOperation(ctx, secCtx) {
		return errfmt.Errorf(ErrMsgDeleteRequiresCLI)
	}

	existing, err := f.Read(ctx, secCtx, id)
	if err != nil {
		return err
	}

	kind, ok := existing[objects.FieldKeyKind].(string)
	if !ok {
		return errfmt.Errorf(ErrMsgObjectNeedsKind)
	}

	if err := f.checkForBlockingIssuesBeforeWrite(ctx, OpDelete, kind, id); err != nil {
		return err
	}
	if err := f.checkPermission(secCtx, OpDelete, kind); err != nil {
		return errfmt.Errorf(ErrMsgPermissionDeniedDelete, err)
	}
	if kind == objects.KindSchedulerJob && id == "SCH-maintenance-wal" {
		return errfmt.Errorf(ErrMsgProtectedDelete)
	}
	if err := denyCoreKernelHardDelete(ctx, secCtx, kind, id); err != nil {
		return err
	}

	dependents, err := f.resolveDeleteDependents(ctx, secCtx, id, kind, cascade)
	if err != nil {
		return err
	}

	return withAtomicCommit(ctx, func(ctx context.Context) error {
		if IsCLIOperation(ctx, secCtx) && f.loadWriteBuffer() != nil && f.loadWAL() != nil {
			return f.applyCLIDurableDelete(ctx, secCtx, id, kind, existing)
		}

		skipWriteBehind := isSkipWriteBehind(ctx)
		if audit.HasCLIMarker(ctx) {
			skipWriteBehind = true
		}
		if !skipWriteBehind && f.loadWriteBuffer() != nil && f.loadWAL() != nil {
			return f.enqueueWriteBehindDelete(ctx, secCtx, id, kind, existing, cascade, dependents)
		}

		if f.objectDraftPlaneExists(kind, id) {
			return f.deleteDraftPlaneObject(ctx, secCtx, id, kind, existing, cascade, dependents)
		}

		if StreamStorageEnabledForKind(kind) {
			if loc := f.getStreamLocation(id, kind); loc != emptyValue {
				return f.deleteStreamBackedObject(ctx, secCtx, id, kind, existing)
			}
		}

		if f.usesContentAddressableStorage(kind) {
			return f.deleteCASObject(ctx, secCtx, id, kind, existing, cascade, dependents)
		}

		return f.deleteLegacyFileObject(ctx, secCtx, id, kind, existing, cascade, dependents)
	})
}

func (f *FileObjectStorage) resolveDeleteDependents(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, cascade bool) ([]string, error) {
	leafNodeKinds := map[string]bool{
		objects.KindAuditAggregationMetric: true,
		objects.KindBaseMetric:             true,
		objects.KindCommandMetric:          true,
		objects.KindChangeJournalEntry:     true,
		objects.KindSchedulerJob:           true,
	}

	var dependents []string
	var depErr error
	when.When(func() bool { return leafNodeKinds[kind] }).Then(func() {
		dependents = []string{}
	}).OrElse(func() {
		dependents, depErr = f.findDependents(ctx, id, kind)
	}).Run()
	if depErr != nil {
		return nil, errfmt.Newf(ErrMsgCheckDeps).Wrap(depErr)
	}
	if len(dependents) > 0 {
		dependents = filterBlockingDependents(dependents)
	}
	if len(dependents) == 0 {
		return dependents, nil
	}

	if UnlinkReferencesBeforeDelete(ctx) && !cascade {
		if err := UnlinkReferencesFromDependents(ctx, secCtx, f, id, dependents); err != nil {
			return nil, errfmt.Newf(ErrMsgUnlinkRefsFail).Wrap(err)
		}
		if f.projectRoot != emptyValue {
			if err := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(f.projectRoot, IndexFlushAfterCreateTimeout); err != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
			}
		}
		dependents, depErr = f.findDependents(ctx, id, kind)
		if depErr != nil {
			return nil, errfmt.Newf(ErrMsgCheckDepsAfterUnlink).Wrap(depErr)
		}
		dependents = filterBlockingDependents(dependents)
	}
	if len(dependents) > 0 {
		if !cascade {
			return nil, errfmt.Errorf(ErrMsgCannotDeleteDeps, id, len(dependents))
		}
		if err := f.cascadeDeleteDependentsBFS(ctx, secCtx, id); err != nil {
			return nil, err
		}
	}
	return dependents, nil
}

func (f *FileObjectStorage) enqueueDeleteWALAndNotify(kind, id string) error {
	if err := f.appendDeleteToWAL(kind, id); err != nil {
		return errfmt.Newf(ErrMsgEnqueueDeleteFail).Wrap(err)
	}
	if worker := f.loadWriteBehindWorker(); worker != nil {
		worker.Notify()
	}
	return nil
}

func (f *FileObjectStorage) applyCLIDurableDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any) error {
	if err := f.enqueueDeleteWALAndNotify(kind, id); err != nil {
		return err
	}
	if err := f.applyDeleteFromBuffer(ctx, id, kind, secCtx); err != nil {
		return err
	}
	RecordObjectStateChange(ctx, OpDelete, id)

	filePath, pathErr := f.getObjectFilePath(id, kind)
	if pathErr != nil && !IsExpectedMissingErr(pathErr) {
		logging.LogSwallowedError(pathErr)
	}
	if err := createChangeJournalEntry(ctx, f.projectRoot, id, kind, filePath, OpDelete, existing, nil, secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	return nil
}

func (f *FileObjectStorage) enqueueWriteBehindDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any, cascade bool, dependents []string) error {
	if err := f.enqueueDeleteWALAndNotify(kind, id); err != nil {
		return err
	}
	executeChangeNotification(ctx, OpDelete, kind, id, existing)

	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	f.recordDeleteAuditAndJournal(ctx, secCtx, id, kind, filePath, existing, cascade, dependents)
	return nil
}

func (f *FileObjectStorage) deleteDraftPlaneObject(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any, cascade bool, dependents []string) error {
	draftPath := f.objectDraftPlanePath(kind, id)
	f.recordDeleteAuditAndJournal(ctx, secCtx, id, kind, draftPath, existing, cascade, dependents)
	if err := f.deleteObjectDraftPlane(kind, id); err != nil {
		return err
	}
	if f.usesContentAddressableStorage(kind) && !StreamStorageEnabledForKind(kind) {
		if cas, casErr := f.getContentAddressableStorage(kind); casErr == nil && cas != nil {
			if err := cas.Delete(id); err != nil && !IsExpectedMissingErr(err) {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
			}
			if kindDir := f.GetKindDir(kind); kindDir != emptyValue {
				removeOrphanCASFilesForObjectID(id, kindDir)
			}
		}
	}
	updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
	executeChangeNotificationWithPath(ctx, OpDelete, kind, id, draftPath, existing)
	RecordObjectStateChange(ctx, OpDelete, id)
	return nil
}

func (f *FileObjectStorage) deleteStreamBackedObject(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any) error {
	if err := RemoveStreamBackedCurrentState(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	f.markStreamObjectDeleted(id, kind)
	if err := executeCacheOperation(ctx, ""); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectDeleteCacheAfterStreamFailed).
			Kind(kind).
			ObjectID(id).
			WithError(err).
			Log()
	}
	if err := f.touchProcessDirectory(); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	RecordObjectStateChange(ctx, OpDelete, id)
	executeChangeNotification(ctx, OpDelete, kind, id, existing)
	return nil
}

func (f *FileObjectStorage) markStreamObjectDeleted(id, kind string) {
	f.removeStreamLocation(id, kind)
	if err := AddStreamDeletedID(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	updateHighVolumeEventCacheOnDelete(id)
	updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
}

func (f *FileObjectStorage) deleteCASObject(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any, cascade bool, dependents []string) error {
	cas, err := f.getContentAddressableStorage(kind)
	if err != nil {
		return errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}
	kindDir := f.GetKindDir(kind)

	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}

	if err := f.deleteCASThroughMembrane(ctx, id, kind, func() error {
		return cas.Delete(id)
	}); err != nil {
		return errfmt.Newf(ErrMsgDeleteCASFail).Wrap(err)
	}
	if kindDir != emptyValue {
		removeOrphanCASFilesForObjectID(id, kindDir)
	}
	if err := RemoveRuntimeDeltaCurrentState(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}

	if kindDir != "" && !crud.ShouldSuppressHashRegistryUpdate(ctx) {
		hashRegistry := f.newHashRegistry(ctx, kind, kindDir)
		if err := hashRegistry.Load(); err == nil {
			config := GetStorageConfig()
			filename := fmt.Sprintf("%s%s", id, config.YAMLExtension)
			hashRegistry.DeleteHash(filename)
			if err := f.saveHashRegistry(hashRegistry); err != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSaveHashRegRetries, err).Log()
			}
		}
	}

	f.recordDeleteAuditAndJournal(ctx, secCtx, id, kind, filePath, existing, cascade, dependents)
	updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
	executeChangeNotificationWithPath(ctx, OpDelete, kind, id, filePath, existing)

	if kind == objects.KindAuditEvent || (len(kind) > 7 && kind[len(kind)-7:] == "_metric") {
		updateHighVolumeEventCacheOnDelete(id)
	}
	return nil
}

func (f *FileObjectStorage) deleteLegacyFileObject(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, existing map[string]any, cascade bool, dependents []string) error {
	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil {
		return err
	}
	f.recordDeleteAuditAndJournal(ctx, secCtx, id, kind, filePath, existing, cascade, dependents)

	if IsStreamCurrentPath(f.projectRoot, filePath) {
		return f.deleteStreamBackedObject(ctx, secCtx, id, kind, existing)
	}
	if segmentPath, _, ok := StreamPathAndOffset(filePath); ok && segmentPath != emptyValue {
		return f.deleteStreamBackedObject(ctx, secCtx, id, kind, existing)
	}

	if err := fileutil.Remove(filePath); err != nil {
		if fileutil.IsNotExist(err) {
			return ErrObjectNotFound
		}
		return errfmt.Newf(ErrMsgDeleteFile).Wrap(err)
	}

	hashRegistry := f.newHashRegistry(ctx, kind, filepath.Dir(filePath))
	if err := hashRegistry.Load(); err == nil {
		hashRegistry.DeleteHash(filepath.Base(filePath))
		if err := f.saveHashRegistry(hashRegistry); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}

	if err := executeCacheOperation(ctx, ""); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectDeleteCacheAfterDeletionFailed).
			Kind(kind).
			ObjectID(id).
			WithError(err).
			Log()
	}

	updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
	if kind == objects.KindAuditEvent || (len(kind) > 7 && kind[len(kind)-7:] == "_metric") {
		updateHighVolumeEventCacheOnDelete(id)
	}
	if err := f.touchProcessDirectory(); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageObjectDeleteTouchProcessDirFailed).
			Kind(kind).
			ObjectID(id).
			WithError(err).
			Log()
	}

	RecordObjectStateChange(ctx, OpDelete, id)
	executeChangeNotificationWithPath(ctx, OpDelete, kind, id, filePath, existing)
	return nil
}

func (f *FileObjectStorage) recordDeleteAuditAndJournal(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind, filePath string, existing map[string]any, cascade bool, dependents []string) {
	if err := createDeleteAuditEvent(ctx, f.projectRoot, id, kind, filePath, cascade, secCtx, dependents, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if err := createChangeJournalEntry(ctx, f.projectRoot, id, kind, filePath, OpDelete, existing, nil, secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

// findDependents finds all objects that reference the given object.
// Uses the reverse-reference index only. Never walks processDir on the delete
// hot path (that was O(all objects) and hang-prone).
