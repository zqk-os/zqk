package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func (f *FileObjectStorage) persistFileObjectUpdate(p *fileObjectUpdatePrep) error {
	return withAtomicCommit(p.ctx, func(ctx context.Context) error {
		effectiveStatus, _ := p.existing[objects.FieldKeyStatus].(string)
		onDraftPlane := f.objectDraftPlaneExists(p.kind, p.id)
		membranePark := caspkg.ParkCriteriaWithoutCategory(p.kind, p.existing) || caspkg.ParkObjectWithoutDescription(p.kind, p.existing)
		casBacked := CasBackedObjectID(f.projectRoot, p.kind, p.id)
		stayOnDraftPlane := shouldUseObjectDraftPlane(p.kind, effectiveStatus)
		if (!onDraftPlane || casBacked) && effectiveStatus != objects.ObjectStatusConceptual && effectiveStatus != objects.ObjectStatusIdentified {
			stayOnDraftPlane = false
		}
		if onDraftPlane && !casBacked && membranePark {
			stayOnDraftPlane = true
		}
		if onDraftPlane || stayOnDraftPlane {
			return f.persistDraftPlaneUpdate(ctx, p, onDraftPlane, stayOnDraftPlane)
		}

		handled, wbErr := f.persistWriteBehindUpdate(ctx, p)
		if wbErr != nil || handled {
			return wbErr
		}

		if StreamStorageEnabledForKind(p.kind) {
			return f.updateStreamBacked(ctx, p.id, p.kind, p.idUpdated, p.newID, p.existing, p.updates, p.previousStateForJournal, p.secCtx)
		}

		if f.usesContentAddressableStorage(p.kind) {
			return f.persistCASFileObjectUpdate(ctx, p)
		}

		return f.updateNonCASPath(ctx, p.secCtx, p.kind, p.id, p.newID, p.idUpdated, p.existing, p.updates, p.previousStateForJournal, p.oldState, p.newState, p.effectiveUpdates, p.expectedUpdatedAt)
	})
}

func (f *FileObjectStorage) persistDraftPlaneUpdate(ctx context.Context, p *fileObjectUpdatePrep, onDraftPlane, stayOnDraftPlane bool) error {
	targetID := p.id
	if p.idUpdated && p.newID != emptyValue {
		targetID = p.newID
	}
	if stayOnDraftPlane {
		data, marshalErr := f.yamlMarshalForPersistence(p.existing)
		if marshalErr != nil {
			return errfmt.Newf(ErrMsgMarshalUpdatedObj).Wrap(marshalErr)
		}
		if err := f.WriteObjectToDraftPlane(targetID, p.kind, data); err != nil {
			return err
		}
		targetPath := f.objectDraftPlanePath(p.kind, targetID)
		if p.idUpdated && targetID != p.id {
			if err := f.deleteObjectDraftPlane(p.kind, p.id); err != nil {
				return err
			}
			if err := executeCacheOperation(pkgctx.WithCacheIDChange(ctx, p.id, targetID, p.kind, targetPath), targetPath); err != nil {
				return errfmt.Newf("couple object-id-cache on rename").Wrap(err)
			}
		} else if err := coupleObjectIDCacheLivePath(targetID, p.kind, targetPath); err != nil {
			return err
		}
		if err := f.removeCASBlobIfDemotingToDraft(p.id, p.kind, onDraftPlane); err != nil {
			return err
		}
	} else {
		if err := f.materializeDraftPlaneUpdateToCAS(ctx, p); err != nil {
			return err
		}
	}

	f.invalidateCachesAndReverseRefOnUpdate(p)

	filePath := f.resolveObjectFilePathForAudit(targetID, p.kind)
	f.emitUpdateAuditAndJournal(ctx, targetID, p.kind, filePath, p.secCtx, p.previousStateForJournal, p.effectiveUpdates)
	f.finalizeUpdateStateAndHooks(ctx, p, filePath)
	return nil
}

func (f *FileObjectStorage) resolveObjectFilePathForAudit(id, kind string) string {
	filePath, pathErr := f.getObjectFilePath(id, kind)
	if pathErr != nil && !IsExpectedMissingErr(pathErr) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, pathErr).Log()
	}
	return filePath
}

func (f *FileObjectStorage) invalidateCachesAndReverseRefOnUpdate(p *fileObjectUpdatePrep) {
	f.InvalidateCachesForKind(p.kind)
	f.InvalidateCASCacheForKind(p.kind)
	if p.idUpdated && p.newID != emptyValue && p.newID != p.id {
		updateReverseReferenceIndexOnIDChangeForProject(f.projectRoot, p.id, p.newID, p.existing)
		return
	}
	updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, p.id, p.previousStateForJournal, p.existing)
}

func (f *FileObjectStorage) finalizeUpdateStateAndHooks(ctx context.Context, p *fileObjectUpdatePrep, filePath string) {
	RecordObjectStateChange(ctx, OpUpdate, p.id)
	executeChangeNotificationWithPath(ctx, OpUpdate, p.kind, p.id, filePath, p.existing)
	f.triggerUpdateLifecycleHook(ctx, p.kind, p.oldState, p.newState, p.existing)
}

func (f *FileObjectStorage) removeCASBlobIfDemotingToDraft(id, kind string, onDraftPlane bool) error {
	if onDraftPlane || !f.usesContentAddressableStorage(kind) || StreamStorageEnabledForKind(kind) {
		return nil
	}
	if cas, casErr := f.getContentAddressableStorage(kind); casErr == nil && cas != nil {
		if delErr := cas.Delete(id); delErr != nil && !strings.Contains(delErr.Error(), "not found") {
			return errfmt.Newf("object draft plane: demote remove CAS").Wrap(delErr)
		}
		if kindDir := f.GetKindDir(kind); kindDir != emptyValue {
			removeOrphanCASFilesForObjectID(id, kindDir)
		}
	}
	return nil
}

func (f *FileObjectStorage) materializeDraftPlaneUpdateToCAS(ctx context.Context, p *fileObjectUpdatePrep) error {
	if !hasNonEmptyMetadataValue(p.existing, objects.FieldKeyCreatedAt) {
		p.existing[objects.FieldKeyCreatedAt] = zqktime.NowRFC3339UTC()
	}
	if !hasNonEmptyMetadataValue(p.existing, objects.FieldKeyCreatedBy) {
		p.existing[objects.FieldKeyCreatedBy] = pkgctx.ActorIDForAttribution(p.secCtx.AccountID)
	}
	f.ensureObjectMetadata(ctx, p.existing, p.secCtx, false)
	if pkgctx.HasLifecycleBreakGlass(ctx) {
		if explicitUpdatedAt, has := p.updates[objects.FieldKeyUpdatedAt]; has {
			p.existing[objects.FieldKeyUpdatedAt] = explicitUpdatedAt
		}
		if explicitUpdatedBy, has := p.updates[objects.FieldKeyUpdatedBy]; has {
			p.existing[objects.FieldKeyUpdatedBy] = explicitUpdatedBy
		}
	}
	targetID := p.id
	if p.idUpdated && p.newID != emptyValue {
		targetID = p.newID
	}
	data, marshalErr := f.yamlMarshalForPersistence(p.existing)
	if marshalErr != nil {
		return errfmt.Newf(ErrMsgMarshalUpdatedObj).Wrap(marshalErr)
	}
	if err := f.writeCASThroughMembrane(ctx, targetID, p.kind, data, false, func() error {
		return f.writeObjectToCAS(ctx, targetID, p.kind, "", data, p.secCtx)
	}); err != nil {
		return errfmt.Newf("object draft plane: materialize to CAS").Wrap(err)
	}
	if err := f.deleteObjectDraftPlane(p.kind, p.id); err != nil {
		return errfmt.Newf("object draft plane: remove after CAS materialize").Wrap(err)
	}
	if f.projectRoot != emptyValue && !crud.DeferListingIndexFlushForBulkCreate(ctx, p.kind) {
		if flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(f.projectRoot).FlushKindContext(ctx, p.kind, IndexFlushAfterCreateTimeout); flushErr != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Warn(LogEventStorageObjectCreateListingIndexFlushFailed).
				Kind(p.kind).
				ObjectID(targetID).
				WithError(flushErr).
				Log()
		}
	}
	return nil
}

func (f *FileObjectStorage) persistWriteBehindUpdate(ctx context.Context, p *fileObjectUpdatePrep) (bool, error) {
	if f.loadWriteBuffer() == nil || f.loadWAL() == nil || p.idUpdated || p.kind == objects.KindSchedulerJob || p.kind == objects.KindKeystoreEntry || isSkipWriteBehind(ctx) {
		return false, nil
	}
	data, err := f.yamlMarshalForPersistence(p.existing)
	if err != nil {
		return true, errfmt.Newf(ErrMsgMarshalUpdatedObjWB).Wrap(err)
	}
	var appendErr error
	var didAppend bool
	if lockErr := concurrency.RunInLockWithLogger(&f.walMu, locknames.LockNameUpdateAppendWal, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		writeBuf := f.loadWriteBuffer()
		wal := f.loadWAL()
		if writeBuf != nil && wal != nil {
			didAppend = true
			appendErr = AppendToWALAndBuffer(wal, writeBuf, "update", p.kind, p.id, data, true)
		}
		return nil
	}); lockErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgLockFailedGen, lockErr).Log()
	}
	if !didAppend {
		return false, nil
	}
	if appendErr != nil {
		return true, errfmt.Newf(ErrMsgEnqueueUpdateWB).Wrap(appendErr)
	}

	filePath, applyErr := f.applyWriteBehindUpdateToCurrentState(ctx, p, data)
	if applyErr != nil {
		return true, applyErr
	}

	f.invalidateCachesAndReverseRefOnUpdate(p)
	if worker := f.loadWriteBehindWorker(); worker != nil {
		worker.Notify()
	}
	f.finalizeUpdateStateAndHooks(ctx, p, filePath)
	return true, nil
}

func (f *FileObjectStorage) applyWriteBehindUpdateToCurrentState(ctx context.Context, p *fileObjectUpdatePrep, data []byte) (string, error) {
	if StreamStorageEnabledForKind(p.kind) {
		if err := createChangeJournalEntry(ctx, f.projectRoot, p.id, p.kind, "", OpUpdate, p.previousStateForJournal, p.effectiveUpdates, p.secCtx, f); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
		if err := WriteStreamBackedCurrentState(f.projectRoot, p.kind, p.id, data); err != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Warn(LogEventStorageObjectUpdateWBStreamCurrentFailed).
				ObjectID(p.id).
				Kind(p.kind).
				WithError(err).
				Log()
		}
		return "", nil
	}
	if !f.usesContentAddressableStorage(p.kind) {
		return "", nil
	}
	if cas, err := f.getContentAddressableStorage(p.kind); err == nil {
		if applyErr := f.applyWriteBehindCASOrDelta(cas, p, data); applyErr != nil {
			return "", applyErr
		}
		filePath := f.resolveObjectFilePathForAudit(p.id, p.kind)
		f.emitUpdateAuditAndJournal(ctx, p.id, p.kind, filePath, p.secCtx, p.previousStateForJournal, p.effectiveUpdates)
		return filePath, nil
	}
	return "", nil
}

func (f *FileObjectStorage) applyWriteBehindCASOrDelta(cas casUpdateStore, p *fileObjectUpdatePrep, data []byte) error {
	if p.runtimeDeltaOnly {
		if err := WriteRuntimeDeltaCurrentState(f.projectRoot, p.kind, p.id, data); err != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Warn(LogEventStorageObjectUpdateWBRuntimeDeltaFailed).
				ObjectID(p.id).
				Kind(p.kind).
				WithError(err).
				Log()
		}
		return nil
	}
	if err := cas.Update(p.id, data); err != nil {
		StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn(LogEventStorageObjectUpdateWBCASApplyFailed).
			ObjectID(p.id).
			Kind(p.kind).
			WithError(err).
			Log()
		return errfmt.Newf("failed to persist CAS update for %s", p.id).Wrap(err)
	}
	return nil
}

type casUpdateStore interface {
	GetHashForID(id string) (string, error)
	Update(objectID string, data []byte, targetBucketDir ...string) error
	UpdateWithIDChange(oldID, newID string, data []byte) error
}

func (f *FileObjectStorage) persistCASFileObjectUpdate(ctx context.Context, p *fileObjectUpdatePrep) error {
	cas, err := f.getContentAddressableStorage(p.kind)
	if err != nil {
		return errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}
	data, err := f.yamlMarshalForPersistence(p.existing)
	if err != nil {
		return errfmt.Newf(ErrMsgMarshalUpdatedObj).Wrap(err)
	}

	var casStore casUpdateStore
	if cas != nil {
		casStore = cas
	}
	targetBucketDir := f.resolveUpdateTargetBucketDir(ctx, p.id, p.kind, p.existing)
	oldHash := f.readCASHashForUpdate(casStore, p.id)

	if err := f.commitCASOrRuntimeDeltaUpdate(ctx, casStore, p, data, targetBucketDir); err != nil {
		return err
	}

	f.InvalidateCachesForKind(p.kind)
	if p.idUpdated {
		updateReverseReferenceIndexOnIDChangeForProject(f.projectRoot, p.id, p.newID, p.existing)
	} else {
		updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, p.id, p.previousStateForJournal, p.existing)
	}

	if !p.runtimeDeltaOnly && !StreamStorageEnabledForKind(p.kind) {
		f.updateHashRegistryOnCASChange(ctx, p.kind, p.id, p.newID, p.idUpdated, data)
	}

	f.finalizeCASUpdateNotifications(ctx, p, oldHash)
	return nil
}

func (f *FileObjectStorage) resolveUpdateTargetBucketDir(ctx context.Context, id, kind string, existing map[string]any) string {
	registry := f.getBucketStrategyRegistry(ctx)
	if registry == nil {
		return ""
	}
	strategy, regErr := registry.GetStrategyForKind(ctx, kind)
	if regErr != nil || strategy == nil {
		return ""
	}
	bk := strategy.GetBucketKey(existing, "")
	if bk == emptyValue {
		return ""
	}
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == emptyValue {
		return ""
	}
	kindDir := filepath.Join(f.processDir, dirName)
	targetBucketDir := strategy.GetBucketDirectory(kindDir, bk)
	if targetBucketDir == emptyValue {
		return ""
	}
	if currentPath, pathErr := f.getObjectFilePath(id, kind); pathErr == nil && targetBucketDir == filepath.Dir(currentPath) {
		return ""
	}
	return targetBucketDir
}

func (f *FileObjectStorage) readCASHashForUpdate(cas casUpdateStore, id string) string {
	if cas == nil {
		return ""
	}
	oldHash, hashErr := cas.GetHashForID(id)
	if hashErr != nil && !IsExpectedMissingErr(hashErr) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, hashErr).Log()
	}
	return oldHash
}

func (f *FileObjectStorage) commitCASOrRuntimeDeltaUpdate(ctx context.Context, cas casUpdateStore, p *fileObjectUpdatePrep, data []byte, targetBucketDir string) error {
	var updateErr error
	when.When(func() bool { return p.runtimeDeltaOnly }).Then(func() {
		if err := WriteRuntimeDeltaCurrentState(f.projectRoot, p.kind, p.id, data); err != nil {
			updateErr = errfmt.Newf(ErrMsgWriteRuntimeDelta).Wrap(err)
		}
	}).OrElseWhen(func() bool { return p.idUpdated }).Then(func() {
		if err := f.renameCASThroughMembrane(ctx, p.id, p.newID, p.kind, func() error {
			if err := cas.UpdateWithIDChange(p.id, p.newID, data); err != nil {
				return errfmt.Newf(ErrMsgUpdateCASIDChange).Wrap(err)
			}
			return nil
		}); err != nil {
			updateErr = err
		}
	}).OrElse(func() {
		if err := f.writeCASThroughMembrane(ctx, p.id, p.kind, data, false, func() error {
			if targetBucketDir != emptyValue {
				if err := cas.Update(p.id, data, targetBucketDir); err != nil {
					return errfmt.Newf(ErrMsgUpdateCAS).Wrap(err)
				}
				return nil
			}
			if err := cas.Update(p.id, data); err != nil {
				return errfmt.Newf(ErrMsgUpdateCAS).Wrap(err)
			}
			return nil
		}); err != nil {
			updateErr = err
		}
	}).Run()
	return updateErr
}

func (f *FileObjectStorage) updateHashRegistryOnCASChange(ctx context.Context, kind, id, newID string, idUpdated bool, data []byte) {
	kindDir := f.GetKindDir(kind)
	if kindDir != emptyValue {
		hashRegistry := f.newHashRegistry(ctx, kind, kindDir)
		if hashRegistry != nil {
			if loadErr := hashRegistry.Load(); loadErr != nil && !IsExpectedMissingErr(loadErr) {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, loadErr).Log()
			}
			hash := CalculateSHA256Hash(data)
			objectIDForRegistry := id
			if idUpdated {
				objectIDForRegistry = newID
			}
			config := GetStorageConfig()
			filename := fmt.Sprintf("%s%s", objectIDForRegistry, config.YAMLExtension)
			hashRegistry.SetHash(filename, hash)
			if err := f.saveHashRegistry(hashRegistry); err != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSaveHashRegRetries, err).Log()
			}
		}
	}
	if err := RemoveRuntimeDeltaCurrentState(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

func (f *FileObjectStorage) finalizeCASUpdateNotifications(ctx context.Context, p *fileObjectUpdatePrep, oldHash string) {
	objectIDForAudit := p.id
	if p.idUpdated {
		objectIDForAudit = p.newID
	}
	filePath, err := f.getObjectFilePath(objectIDForAudit, p.kind)
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if filePath != emptyValue {
		if cacheErr := executeCacheOperation(ctx, filePath); cacheErr != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Warn(LogEventStorageObjectUpdateCacheAfterUpdateFailed).
				ObjectID(objectIDForAudit).
				Kind(p.kind).
				WithError(cacheErr).
				Log()
		}
	}
	f.emitUpdateAuditAndJournal(ctx, p.id, p.kind, filePath, p.secCtx, p.previousStateForJournal, p.effectiveUpdates)
	executeChangeNotificationWithHashes(ctx, OpUpdate, p.kind, objectIDForAudit, filePath, oldHash, p.existing)
	f.triggerUpdateLifecycleHook(ctx, p.kind, p.oldState, p.newState, p.existing)
}

func (f *FileObjectStorage) emitUpdateAuditAndJournal(ctx context.Context, id, kind, filePath string, secCtx *pkgctx.SecurityContext, previousStateForJournal, effectiveUpdates map[string]any) {
	changedFields := make([]string, 0, len(effectiveUpdates))
	for k := range effectiveUpdates {
		changedFields = append(changedFields, k)
	}
	if err := createUpdateAuditEvent(ctx, f.projectRoot, id, kind, filePath, secCtx, changedFields, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if err := createChangeJournalEntry(ctx, f.projectRoot, id, kind, filePath, OpUpdate, previousStateForJournal, effectiveUpdates, secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

func (f *FileObjectStorage) triggerUpdateLifecycleHook(ctx context.Context, kind, oldState, newState string, existing map[string]any) {
	if newState == emptyValue || oldState == newState {
		return
	}
	hookCtx := pkgctx.WithLifecycleProjectRoot(ctx, f.projectRoot)
	if err := executeLifecycleHook(hookCtx, kind, oldState, newState, existing); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}
