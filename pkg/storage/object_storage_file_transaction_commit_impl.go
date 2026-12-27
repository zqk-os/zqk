package storage

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"path/filepath"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	"github.com/zqk-os/zqk/pkg/when"
	"gopkg.in/yaml.v3"
)

func (tx *FileObjectTransaction) commitStageWriteBehindBatchWAL(ctx context.Context, secCtx *pkgctx.SecurityContext, f *FileObjectStorage, allDeletes bool) (done bool, err error) {
	writeBuf := f.loadWriteBuffer()
	if f.loadWAL() == nil || writeBuf == nil || len(tx.ops) == 0 || allDeletes {
		return false, nil
	}

	recs, transitions, prepErr := f.prepareBatchWALRecords(ctx, secCtx, tx.ops)
	var gateErr *batchWALGateError
	if errors.As(prepErr, &gateErr) {
		return true, gateErr.err
	}
	if prepErr != nil || len(recs) != len(tx.ops) {
		logging.LogSwallowedError(prepErr)
		return false, nil
	}

	var appendErr error
	runStorageLock(&f.walMu, locknames.LockNameCommitBatchWal, func() {
		activeWAL := f.loadWAL()
		if activeWAL == nil {
			appendErr = errfmt.Errorf("WAL closed during commit")
			return
		}
		if err := activeWAL.AppendBatch(recs); err != nil {
			appendErr = err
			logging.LogSwallowedError(err)
			return
		}
		appendErr = activeWAL.Sync()
	})
	if failedAppend := appendErr; failedAppend != nil {
		logging.LogSwallowedError(failedAppend)
		return false, nil
	}

	// Enqueue outside walMu so buffer back-pressure (e.g. maxReplayBacklog) doesn't hold the lock.
	for _, rec := range recs {
		var data []byte
		if rec.DataB64 != emptyValue {
			var decodeErr error
			data, decodeErr = base64.StdEncoding.DecodeString(rec.DataB64)
			if decodeErr != nil {
				appendErr = errfmt.Errorf(ConstStreamDecodeRecordDataForStrStrErr, rec.Kind, rec.ID, decodeErr)
				break
			}
		}
		writeBuf.Enqueue(rec.Op, rec.Kind, rec.ID, rec.Seq, data)
	}
	if failedAppend := appendErr; failedAppend != nil {
		logging.LogSwallowedError(failedAppend)
		return false, nil
	}
	for _, tr := range transitions {
		f.triggerUpdateLifecycleHook(ctx, tr.kind, tr.from, tr.to, tr.obj)
	}

	if worker := f.loadWriteBehindWorker(); worker != nil {
		worker.Notify()
	}
	for _, op := range tx.ops {
		RecordObjectStateChange(ctx, op.opType, op.id)
		obj := op.obj
		if op.opType == OpUpdate {
			var _err_83883913 error
			obj, _err_83883913 = f.Read(ctx, secCtx, op.id)
			if _err_83883913 != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_83883913).Log()
			}
			if obj != nil {
				applyFieldUpdates(obj, op.updates)
			}
		}
		if obj == nil && op.opType == OpDelete {
			obj = map[string]any{objects.FieldKeyID: op.id, objects.FieldKeyKind: op.kind}
		}
		if obj != nil {
			executeChangeNotification(ctx, op.opType, op.kind, op.id, obj)
		}
	}
	tx.committed = true
	return true, nil
}

// purgeDraftPlaneDeletes removes draft-plane files for this transaction's delete ops.
//
// The batched stream/CAS paths below only know the post-membrane plane, so a bulk delete
// of lifecycle-preliminary objects reported success while the YAML stayed on disk and
// readable by Get. The per-op path does not need this: it calls storage.Delete, which
// already dual-deletes. Best-effort — a draft that is already gone is not an error.
func (tx *FileObjectTransaction) purgeDraftPlaneDeletes(f *FileObjectStorage) {
	if f == nil {
		return
	}
	for _, op := range tx.ops {
		if op.opType != OpDelete || op.kind == emptyValue {
			continue
		}
		if !f.objectDraftPlaneExists(op.kind, op.id) {
			continue
		}
		if err := f.deleteObjectDraftPlane(op.kind, op.id); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
}

// commitStageApplyAllDeletesBatch applies delete-only transactions using batched stream/CAS paths per kind.
func (tx *FileObjectTransaction) commitStageApplyAllDeletesBatch(ctx context.Context, secCtx *pkgctx.SecurityContext, f *FileObjectStorage) (deleteErrors []error) {
	tx.purgeDraftPlaneDeletes(f)
	byKind := make(map[string][]fileTransactionOp)
	for _, op := range tx.ops {
		byKind[op.kind] = append(byKind[op.kind], op)
	}
	for kind, ops := range byKind {
		when.When(func() bool { return StreamStorageEnabledForKind(kind) }).Then(func() {
			ids := make([]string, 0, len(ops))
			for _, op := range ops {
				ids = append(ids, op.id)
				f.removeStreamLocation(op.id, kind)
				if overlayErr := RemoveStreamBackedCurrentState(f.projectRoot, kind, op.id); overlayErr != nil {
					logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, overlayErr).Log()
				}
			}
			if err := BatchAddStreamDeletedIDs(f.projectRoot, kind, ids); err != nil {
				deleteErrors = append(deleteErrors, errfmt.Errorf(ConstStreamBatchStreamDeletedStrErr, kind, err))
			}
			for _, op := range ops {
				updateHighVolumeEventCacheOnDelete(op.id)
				updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, op.id)
				RecordObjectStateChange(ctx, OpDelete, op.id)
				executeChangeNotification(ctx, OpDelete, kind, op.id, nil)
			}
		}).OrElseWhen(func() bool { return f.usesContentAddressableStorage(kind) }).Then(func() {
			cas, casErr := f.getContentAddressableStorage(kind)
			if casErr == nil && cas != nil {
				ids := make([]string, 0, len(ops))
				for _, op := range ops {
					ids = append(ids, op.id)
				}
				if batchErr := cas.BatchDelete(ids); batchErr != nil {
					deleteErrors = append(deleteErrors, errfmt.Errorf(ConstStreamBatchCasDeleteStrErr, kind, batchErr))
				} else {
					var kindDir string
					if dirName := objects.GetDirectoryFromKind(kind); dirName != emptyValue {
						kindDir = filepath.Join(f.processDir, dirName)
					}
					// One orphan walk for the whole ID set (not N×full-dir scans).
					if kindDir != emptyValue {
						want := make(map[string]struct{}, len(ops))
						for _, op := range ops {
							want[op.id] = struct{}{}
						}
						removeOrphanCASFilesForObjectIDs(want, kindDir)
					}
					for _, op := range ops {
						var _err_83886061 = RemoveRuntimeDeltaCurrentState(f.projectRoot, kind, op.id)
						if _err_83886061 != nil {
							logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_83886061).Log()
						}
						updateHighVolumeEventCacheOnDelete(op.id)
						updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, op.id)
						RecordObjectStateChange(ctx, OpDelete, op.id)
						executeChangeNotification(ctx, OpDelete, kind, op.id, nil)
					}
				}
			} else {
				for _, op := range ops {
					if err := tx.storage.Delete(ctx, secCtx, op.id, false); err != nil && !errors.Is(err, ErrObjectNotFound) {
						deleteErrors = append(deleteErrors, errfmt.Errorf(ConstStreamFailedToDeleteObjectStrErr, op.id, err))
					}
				}
			}
		}).OrElse(func() {
			batchCtx := WithSuppressHashRegistryUpdate(ctx)
			for _, op := range ops {
				if err := tx.storage.Delete(batchCtx, secCtx, op.id, false); err != nil && !errors.Is(err, ErrObjectNotFound) {
					deleteErrors = append(deleteErrors, errfmt.Errorf(ConstStreamFailedToDeleteObjectStrErr, op.id, err))
				}
			}

			if len(ops) > 0 {
				kindDir := tx.storage.GetKindDir(kind)
				if kindDir != emptyValue {
					hashRegistry := tx.storage.newHashRegistry(ctx, kind, kindDir)
					if err := hashRegistry.Load(); err == nil {
						config := GetStorageConfig()
						for _, op := range ops {
							hashRegistry.DeleteHash(op.id + config.YAMLExtension)
							hashRegistry.DeleteHash(op.id + config.YAMLAltExtension)
						}
						if saveErr := tx.storage.saveHashRegistry(hashRegistry); saveErr != nil {
							logging.LogSwallowedError(saveErr)
						}
					}
				}
			}
		}).Run()
	}
	tx.committed = true
	return deleteErrors
}

// commitStageApplyPerOpMixed applies create/update/delete in order; create/update failures roll back and return a fatal error.
func (tx *FileObjectTransaction) commitStageApplyPerOpMixed(ctx context.Context, secCtx *pkgctx.SecurityContext) (deleteErrors []error, err error) {
	for _, op := range tx.ops {
		switch op.opType {
		case OpCreate:
			if err := tx.storage.Create(ctx, secCtx, op.obj); err != nil {
				tx.rollbackAndLog(ctx)
				return nil, errfmt.Errorf(ConstStreamFailedToCreateObjectStrErr, op.id, err)
			}
			tx.applied = append(tx.applied, appliedTxOp{opType: OpCreate, id: op.id})
		case OpUpdate:
			var prevObj map[string]any
			if existing, getErr := tx.storage.Read(ctx, secCtx, op.id); getErr == nil && existing != nil {
				prevObj = maps.Clone(existing)
			}
			if err := tx.storage.Update(ctx, secCtx, op.id, op.updates); err != nil {
				tx.rollbackAndLog(ctx)
				return nil, errfmt.Errorf(ConstStreamFailedToUpdateObjectStrErr, op.id, err)
			}
			tx.applied = append(tx.applied, appliedTxOp{opType: OpUpdate, id: op.id, prevObj: prevObj})
		case OpDelete:
			var prevObj map[string]any
			if existing, getErr := tx.storage.Read(ctx, secCtx, op.id); getErr == nil && existing != nil {
				prevObj = maps.Clone(existing)
			}
			if err := tx.storage.Delete(ctx, secCtx, op.id, false); err != nil {
				if !errors.Is(err, ErrObjectNotFound) {
					deleteErrors = append(deleteErrors, errfmt.Errorf(ConstStreamFailedToDeleteObjectStrErr, op.id, err))
				}
			} else {
				tx.applied = append(tx.applied, appliedTxOp{opType: OpDelete, id: op.id, prevObj: prevObj})
			}
		}
	}
	if !tx.committed {
		tx.committed = true
	}
	return deleteErrors, nil
}

// commitStageFinalize marks the transaction committed (if not already) and logs non-fatal delete errors from batch delete paths.
func (tx *FileObjectTransaction) commitStageFinalize(deleteErrors []error) {
	if len(deleteErrors) > 0 {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		for _, err := range deleteErrors {
			StorageLog(logger).Warn(LogEventStorageObjectTransactionDeleteFailedDuringCommit).WithError(err).Log()
		}
	}
	// Ensure high-volume event cache is saved to disk so subsequent CLI/daemon processes see updated counts (e.g. after retention).
	if tx.storage != nil {
		SaveHighVolumeEventCache(tx.storage.projectRoot)
	}
	tx.committed = true
}

// batchWALStatusTransition is a status change committed through the write-behind batch path. The
// committing writer journals it once the batch is enqueued: the worker applies the op later against
// the buffer overlay, where the prior status is no longer visible (GH #3556).
type batchWALStatusTransition struct {
	kind string
	from string
	to   string
	obj  map[string]any
}

// batchWALGateError is a kind-gate refusal (for example agent_task commit evidence). It fails the
// commit rather than falling back to the per-op path.
type batchWALGateError struct{ err error }

func (e *batchWALGateError) Error() string { return e.err.Error() }

func (e *batchWALGateError) Unwrap() error { return e.err }

// batchWALStatusGate runs the kind processors that validateObject runs on the per-op path, for a
// status change that the batch path would otherwise persist unchecked.
func (f *FileObjectStorage) batchWALStatusGate(ctx context.Context, kind, fromStatus string, merged map[string]any) error {
	kctx := &KindProcessorContext{
		Storage:       f,
		ProjectRoot:   f.projectRoot,
		CurrentStatus: fromStatus,
		IDValidator:   f.idValidator,
	}
	if err := f.GetKindProcessors().Process(ctx, kctx, kind, merged); err != nil {
		return &batchWALGateError{err: err}
	}
	return nil
}

// prepareBatchWALRecords builds WAL records for transaction ops for write-behind batch append, plus the
// status transitions to journal after enqueue. Returns (recs, transitions, nil) only when all ops can be
// prepared; a *batchWALGateError fails the commit, any other error makes Commit fall back to per-op.
func (f *FileObjectStorage) prepareBatchWALRecords(ctx context.Context, secCtx *pkgctx.SecurityContext, ops []fileTransactionOp) ([]*WALRecord, []batchWALStatusTransition, error) {
	recs := make([]*WALRecord, 0, len(ops))
	var transitions []batchWALStatusTransition
	for _, op := range ops {
		var rec WALRecord
		switch op.opType {
		case OpCreate:
			filePath, err := f.prepareObjectPath(op.id, op.kind)
			if err != nil {
				return nil, nil, errfmt.Errorf(ConstStreamPreparePathStrErr, op.id, err)
			}
			if err := f.checkObjectExists(ctx, op.id, op.kind, filePath); err != nil {
				return nil, nil, errfmt.Errorf(ConstStreamCheckExistsStrErr, op.id, err)
			}
			if err := f.validateObjectBeforeCreation(ctx, op.obj, op.kind, secCtx); err != nil {
				return nil, nil, errfmt.Errorf(ConstStreamValidateStrErr, op.id, err)
			}
			data, err := f.marshalObjectForCreation(op.obj, filePath)
			if err != nil {
				return nil, nil, errfmt.Errorf(ConstStreamMarshalStrErr, op.id, err)
			}
			rec = WALRecord{Op: "create", Kind: op.kind, ID: op.id, DataB64: base64.StdEncoding.EncodeToString(data)}
		case OpUpdate:
			updateRec, tr, err := f.prepareBatchWALUpdate(ctx, secCtx, op)
			if err != nil {
				return nil, nil, err
			}
			if tr != nil {
				transitions = append(transitions, *tr)
			}
			rec = updateRec
		case OpDelete:
			rec = WALRecord{Op: "delete", Kind: op.kind, ID: op.id}
		default:
			return nil, nil, errfmt.Errorf(ConstStreamUnknownOpTypeQuote, op.opType)
		}
		recs = append(recs, &rec)
	}
	return recs, transitions, nil
}

func (f *FileObjectStorage) prepareBatchWALUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, op fileTransactionOp) (WALRecord, *batchWALStatusTransition, error) {
	// Skip ID-change updates; Commit will fall back to per-op for the whole transaction
	if newID := objects.GetString(op.updates, objects.FieldKeyID); newID != "" && newID != op.id {
		return WALRecord{}, nil, errfmt.Errorf(ConstStreamUpdateStrChangesIdUsePerOpPath, op.id)
	}
	existing, err := f.Read(ctx, secCtx, op.id)
	if err != nil {
		return WALRecord{}, nil, errfmt.Errorf("read %s: %w", op.id, err)
	}
	fromStatus := objects.GetString(existing, objects.FieldKeyStatus)
	applyFieldUpdates(existing, op.updates)

	var tr *batchWALStatusTransition
	if toStatus := objects.GetString(existing, objects.FieldKeyStatus); toStatus != emptyValue && toStatus != fromStatus {
		kind := op.kind
		if kind == emptyValue {
			kind = objects.GetString(existing, objects.FieldKeyKind)
		}
		if err := f.batchWALStatusGate(ctx, kind, fromStatus, existing); err != nil {
			return WALRecord{}, nil, err
		}
		tr = &batchWALStatusTransition{kind: kind, from: fromStatus, to: toStatus, obj: maps.Clone(existing)}
	}

	data, err := yaml.Marshal(existing)
	if err != nil {
		return WALRecord{}, nil, errfmt.Errorf(ConstStreamMarshalUpdateStrErr, op.id, err)
	}
	return WALRecord{Op: "update", Kind: op.kind, ID: op.id, DataB64: base64.StdEncoding.EncodeToString(data)}, tr, nil
}

func (tx *FileObjectTransaction) rollbackAndLog(ctx context.Context) {
	if err := tx.Rollback(ctx); err != nil {
		logging.LogSwallowedError(err)
	}
}

func prepareRollbackRestoreMap(prevObj map[string]any) map[string]any {
	restore := maps.Clone(prevObj)
	for k, v := range restore {
		if s, ok := v.(string); ok && s == "" {
			delete(restore, k)
		}
	}
	// Strip immutable/auto-managed provenance metadata so rollback restoration
	// never collides with provenance guards or updated_at optimistic checks.
	delete(restore, objects.FieldKeyUpdatedAt)
	delete(restore, objects.FieldKeyUpdatedBy)
	delete(restore, objects.FieldKeyCreatedAt)
	delete(restore, objects.FieldKeyCreatedBy)
	delete(restore, "cas_address")
	delete(restore, "hash")
	return restore
}

func (tx *FileObjectTransaction) rollbackApplied(ctx context.Context, secCtx *pkgctx.SecurityContext) {
	cliCtx := pkgctx.WithAllowCoreObjectDelete(kernelcas.WithCommit(WithCLIOperation(ctx)))
	for i := len(tx.applied) - 1; i >= 0; i-- {
		act := tx.applied[i]
		var rbErr error
		switch act.opType {
		case OpCreate:
			rbErr = tx.storage.Delete(cliCtx, secCtx, act.id, false)
		case OpUpdate:
			if act.prevObj != nil {
				rbErr = tx.storage.Update(cliCtx, secCtx, act.id, prepareRollbackRestoreMap(act.prevObj))
			}
		case OpDelete:
			if act.prevObj != nil {
				rbErr = tx.storage.Create(cliCtx, secCtx, act.prevObj)
			}
		}
		if rbErr != nil {
			logging.LogSwallowedError(rbErr)
		}
	}
	tx.applied = nil
}

// Rollback rolls back the transaction, reverting any mutations applied prior to an abort
func (tx *FileObjectTransaction) Rollback(ctx context.Context) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.committed {
		return errfmt.Errorf(ConstStreamTransactionAlreadyCommitted)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	tx.rollbackApplied(ctx, secCtx)
	tx.rolledBack = true
	tx.ops = nil
	return nil
}
