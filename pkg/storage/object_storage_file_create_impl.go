package storage

import (
	"context"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/storage/wal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func (f *FileObjectStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if f.closed.Load() {
		return ErrStorageClosed
	}
	// Kernel Mutation Pipeline entry (COMMIT re-enters with kernelcas.WithCommit).
	// TRACK: follow-up in kernel backlog
	if !kernelcas.IsCommit(ctx) {
		kind, _ := obj[objects.FieldKeyKind].(string)
		id, _ := obj[objects.FieldKeyID].(string)
		status, _ := obj[objects.FieldKeyStatus].(string)
		return kernelcas.RunCreate(ctx, nil, &kernelcas.Mutation{
			Kind:   kind,
			ID:     id,
			Status: status,
			Intent: kernelcas.IntentCreate,
			Reason: pkgctx.GetLifecycleBreakGlassReason(ctx),
			CommitFn: func(c context.Context) error {
				return f.Create(c, secCtx, obj)
			},
		})
	}

	startTime := time.Now()
	prepared, err := f.prepareObjectForCreateCommit(ctx, secCtx, obj)
	if err != nil {
		return err
	}

	// Pre-commit deadline check: fail cleanly before any durable write is applied.
	return withAtomicCommit(ctx, func(ctx context.Context) error {
		return f.commitPreparedObjectCreate(ctx, secCtx, obj, prepared, startTime)
	})
}

type preparedObjectCreate struct {
	id            string
	kind          string
	filePath      string
	data          []byte
	useDraftPlane bool
	stepStart     time.Time
}

func (f *FileObjectStorage) logCreatePersistenceStep(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	step PersistenceStep,
	objMeta, stepMeta map[string]any,
	duration time.Duration,
	stepErr error,
) {
	if err := f.trackPersistenceStep(ctx, secCtx, OpCreate, step, objMeta, stepMeta, duration, stepErr); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

func (f *FileObjectStorage) prepareObjectForCreateCommit(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	obj map[string]any,
) (*preparedObjectCreate, error) {
	kind, _ := obj[objects.FieldKeyKind].(string)
	id, _ := obj[objects.FieldKeyID].(string)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if f.projectRoot == emptyValue {
		StorageLog(logger).Warn(LogEventStorageObjectCreateEmptyProjectRoot).
			Kind(kind).
			ObjectID(id).
			Log()
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepEntry, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, 0, nil)

	if s := objects.GetString(obj, objects.FieldKeyStatus); s != emptyValue {
		canonical, canonErr := canonicalizePersistedLifecycleStatus(f.GetLifecycleLoader(), kind, s)
		if canonErr != nil {
			return nil, canonErr
		}
		obj[objects.FieldKeyStatus] = canonical
	}

	stepStart := time.Now()
	kind, err := f.validateAndPrepareObjectForCreation(ctx, obj, secCtx)
	if err != nil {
		StorageLog(logger).Error(LogEventStorageObjectCreateValidatePrepareFailed, err).Kind(kind).ObjectID(id).Log()
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepValidateAndPrepare, map[string]any{objects.FieldKeyKind: kind}, nil, time.Since(stepStart), err)
		return nil, err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepValidateAndPrepare, map[string]any{objects.FieldKeyKind: kind}, nil, time.Since(stepStart), nil)

	id, err = f.ensureObjectID(ctx, obj, kind)
	if err != nil {
		StorageLog(logger).Error(LogEventStorageObjectCreateEnsureObjectIDFailed, err).Kind(kind).ObjectID(id).Log()
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepEnsureID, map[string]any{objects.FieldKeyKind: kind}, nil, time.Since(stepStart), err)
		return nil, err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepEnsureID, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), nil)

	filePath, err := f.prepareObjectPath(id, kind)
	if err != nil {
		StorageLog(logger).Error(LogEventStorageObjectCreatePreparePathFailed, err).Kind(kind).ObjectID(id).Log()
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepPreparePath, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), err)
		return nil, err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepPreparePath, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id, objects.FieldKeyFilePath: filePath}, nil, time.Since(stepStart), nil)

	return f.validateAndMarshalCreateObject(ctx, secCtx, obj, id, kind, filePath, stepStart)
}

func (f *FileObjectStorage) validateAndMarshalCreateObject(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	obj map[string]any,
	id, kind, filePath string,
	stepStart time.Time,
) (*preparedObjectCreate, error) {
	if err := f.checkObjectExists(ctx, id, kind, filePath); err != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepCheckExists, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), err)
		return nil, err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepCheckExists, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), nil)

	if err := f.validateObjectBeforeCreation(ctx, obj, kind, secCtx); err != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepValidateBeforeWriteStep, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), err)
		return nil, err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepValidateBeforeWriteStep, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), nil)

	data, err := f.marshalObjectForCreation(obj, filePath)
	if err != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepMarshal, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(stepStart), err)
		return nil, err
	}
	if !StreamStorageEnabledForKind(kind) {
		if err := wal.ValidateRecordSize(OpCreate, kind, id, data); err != nil {
			f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepMarshal, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id, "data_size": len(data)}, nil, time.Since(stepStart), err)
			return nil, err
		}
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepMarshal, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id, "data_size": len(data)}, nil, time.Since(stepStart), nil)

	useDraftPlane := caspkg.UseObjectDraftPlane(kind, obj, pkgctx.GetPromoteOnCreate(ctx))
	if StreamStorageEnabledForKind(kind) {
		useDraftPlane = false
	}
	if useDraftPlane {
		if err := f.errIfDraftCreateWouldDualPlane(id, kind); err != nil {
			return nil, err
		}
	}
	return &preparedObjectCreate{
		id:            id,
		kind:          kind,
		filePath:      filePath,
		data:          data,
		useDraftPlane: useDraftPlane,
		stepStart:     stepStart,
	}, nil
}

func (f *FileObjectStorage) commitPreparedObjectCreate(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	obj map[string]any,
	p *preparedObjectCreate,
	startTime time.Time,
) error {
	writeMeta := map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id, "uses_cas": f.usesContentAddressableStorage(p.kind)}
	if err := f.writeObjectToStorage(ctx, p.id, p.kind, p.filePath, p.data, secCtx, p.useDraftPlane); err != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepWriteToStorage, writeMeta, nil, time.Since(p.stepStart), err)
		return err
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepWriteToStorage, writeMeta, nil, time.Since(p.stepStart), nil)

	if p.useDraftPlane && !f.objectDraftPlaneExists(p.kind, p.id) {
		path := f.objectDraftPlanePath(p.kind, p.id)
		_, statErr := fileutil.Stat(path)
		return errfmt.Errorf("create: draft-plane write reported success but file missing for %s (path=%s): %w", p.id, path, statErr)
	}
	if !p.useDraftPlane && f.usesContentAddressableStorage(p.kind) && !StreamStorageEnabledForKind(p.kind) && f.projectRoot != emptyValue && !crud.DeferListingIndexFlushForBulkCreate(ctx, p.kind) {
		stepFlush := time.Now()
		flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(f.projectRoot).FlushKindContext(ctx, p.kind, IndexFlushAfterCreateTimeout)
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepIndexFlush, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, nil, time.Since(stepFlush), flushErr)
		if flushErr != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Warn(LogEventStorageObjectCreateListingIndexFlushFailed).
				Kind(p.kind).
				ObjectID(p.id).
				WithError(flushErr).
				Log()
		}
	}
	if StreamStorageEnabledForKind(p.kind) {
		f.InvalidateCachesForKind(p.kind)
	}

	if proofErr := f.proveCreateVisibility(ctx, secCtx, p.id, p.kind, p.useDraftPlane); proofErr != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepExit, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, map[string]any{"success": false}, time.Since(startTime), proofErr)
		return proofErr
	}

	finalErr := f.finalizeObjectCreation(ctx, p.id, p.kind, p.filePath, secCtx)
	if finalErr != nil {
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepFinalize, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, nil, time.Since(p.stepStart), finalErr)
		f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepExit, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, map[string]any{"success": false}, time.Since(startTime), finalErr)
		return finalErr
	}
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepFinalize, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, nil, time.Since(p.stepStart), nil)

	updateReverseReferenceIndexOnCreateForProject(f.projectRoot, p.id, obj)

	actualPath := f.resolveActualObjectFilePath(p.id, p.kind, p.filePath)
	if p.useDraftPlane {
		actualPath = f.objectDraftPlanePath(p.kind, p.id)
	}
	if err := createChangeJournalEntry(ctx, f.projectRoot, p.id, p.kind, actualPath, OpCreate, nil, obj, secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}

	executeChangeNotificationWithPath(ctx, OpCreate, p.kind, p.id, actualPath, obj)
	f.logCreatePersistenceStep(ctx, secCtx, PersistenceStepExit, map[string]any{objects.FieldKeyKind: p.kind, objects.FieldKeyID: p.id}, map[string]any{"success": true}, time.Since(startTime), nil)

	if objects.GetString(obj, objects.FieldKeyStatus) == emptyValue {
		return errfmt.Errorf("create invariant violated: status empty after persist for %s", p.id)
	}
	process.TouchMeaningfulActivity()
	return nil
}

// proveCreateVisibility fail-closes create→get: draft plane via Stat+ReadFile (not Read, which
// can hit write-behind/pending), CAS via hash Stat+Read. TRACK: core-backlog
