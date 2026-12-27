package storage

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/storage/crud"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	updateMutationClassRuntimeDelta = "runtime_delta"
	updateMutationClassStructural   = "structural"
	updateMutationClassIDChange     = "id_change"
)

// Update updates an existing object
//
//nolint:gocyclo // Function orchestrates multiple update phases including optimistic locking, CAS/file handling, and hash registry updates; complexity reduced via helper methods

// applyUpdateFromBuffer persists an update from the write-behind buffer to CAS or file.
// Used by ObjectWriteBehindWorker for "update" ops. Does not call FlushKind.
// When data is nil and kind is stream-only (minimal WAL replay), skips apply (best-effort: already in stream).
// For stream-backed kinds, updates go to change journal + stream_current overlay only (no CAS hash overhead).
func (f *FileObjectStorage) applyUpdateFromBuffer(ctx context.Context, id, kind string, data []byte, secCtx *pkgctx.SecurityContext) error {
	ctx = withSkipWriteBehind(ctx)

	if len(data) == 0 {
		if StreamStorageEnabledForKind(kind) {
			return nil
		}
		return errfmt.Errorf("applyUpdateFromBuffer: empty data for %s/%s", kind, id)
	}
	logicalPath := f.resolveUpdateBufferLogicalPath(id, kind)
	dirName, err := f.kindDirectoryName(kind)
	if err != nil {
		return err
	}

	if StreamStorageEnabledForKind(kind) {
		return f.applyStreamUpdateFromBuffer(ctx, id, kind, logicalPath, data, secCtx)
	}
	if f.usesContentAddressableStorage(kind) {
		return f.applyCASUpdateFromBuffer(ctx, id, kind, logicalPath, dirName, data, secCtx)
	}
	return f.applyFileUpdateFromBuffer(ctx, id, kind, data, secCtx)
}

func (f *FileObjectStorage) resolveUpdateBufferLogicalPath(id, kind string) string {
	logicalPath, err := f.getObjectFilePath(id, kind)
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if logicalPath == emptyValue {
		logicalPath, err = f.prepareObjectPath(id, kind)
		if err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
	return logicalPath
}

func (f *FileObjectStorage) applyStreamUpdateFromBuffer(
	ctx context.Context,
	id, kind, logicalPath string,
	data []byte,
	secCtx *pkgctx.SecurityContext,
) error {
	var previousState map[string]any
	if existing, readErr := f.Read(ctx, secCtx, id); readErr == nil {
		previousState = existing
	}
	var newObj map[string]any
	if err := yaml.Unmarshal(data, &newObj); err != nil {
		return errfmt.Newf(ErrMsgStreamUpdateUnmarshal).Wrap(err)
	}
	updates := crud.ComputeUpdatesMap(previousState, newObj)
	if err := createChangeJournalEntry(ctx, f.projectRoot, id, kind, logicalPath, OpUpdate, previousState, updates, secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if err := WriteStreamBackedCurrentState(f.projectRoot, kind, id, data); err != nil {
		return errfmt.Newf(ErrMsgStreamUpdateWriteState).Wrap(err)
	}
	f.InvalidateCachesForKind(kind)
	executeChangeNotification(ctx, OpUpdate, kind, id, nil)
	f.fireUpdateBufferLifecycleHook(ctx, kind, previousState, newObj)
	return nil
}

func (f *FileObjectStorage) applyCASUpdateFromBuffer(
	ctx context.Context,
	id, kind, logicalPath, dirName string,
	data []byte,
	secCtx *pkgctx.SecurityContext,
) error {
	cas, err := f.getContentAddressableStorage(kind)
	if err != nil {
		return errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}
	var oldObj map[string]any
	if existing, readErr := f.Read(ctx, secCtx, id); readErr == nil {
		oldObj = existing
	}
	var newObj map[string]any
	if err := yaml.Unmarshal(data, &newObj); err != nil {
		return errfmt.Newf(ErrMsgUnmarshalUpdateBuf).Wrap(err)
	}
	if updateIsRuntimeDeltaOnly(f.projectRoot, kind, crud.ComputeUpdatesMap(oldObj, newObj)) {
		return f.applyCASRuntimeDeltaUpdateFromBuffer(ctx, id, kind, logicalPath, data, secCtx, oldObj, newObj)
	}
	if err := cas.Update(id, data); err != nil {
		return errfmt.Newf(ErrMsgUpdateCAS).Wrap(err)
	}
	config := GetStorageConfig()
	kindDir := filepath.Join(f.processDir, dirName)
	hashRegistry := f.newHashRegistry(ctx, kind, kindDir)
	if err := hashRegistry.Load(); err == nil {
		hash := CalculateSHA256Hash(data)
		filename := fmt.Sprintf("%s%s", id, config.YAMLExtension)
		hashRegistry.SetHash(filename, hash)
		if err := f.saveHashRegistry(hashRegistry); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
	if newObj != nil {
		updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, id, oldObj, newObj)
	}
	if err := RemoveRuntimeDeltaCurrentState(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	f.finalizeUpdateBufferPersistence(ctx, id, kind, logicalPath, secCtx, oldObj, newObj, false)
	return nil
}

func (f *FileObjectStorage) applyCASRuntimeDeltaUpdateFromBuffer(
	ctx context.Context,
	id, kind, logicalPath string,
	data []byte,
	secCtx *pkgctx.SecurityContext,
	oldObj, newObj map[string]any,
) error {
	if err := WriteRuntimeDeltaCurrentState(f.projectRoot, kind, id, data); err != nil {
		return errfmt.Newf(ErrMsgWriteRuntimeDelta).Wrap(err)
	}
	if err := createChangeJournalEntry(ctx, f.projectRoot, id, kind, logicalPath, OpUpdate, oldObj, crud.ComputeUpdatesMap(oldObj, newObj), secCtx, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	f.finalizeUpdateBufferPersistence(ctx, id, kind, logicalPath, secCtx, oldObj, newObj, true)
	return nil
}

func (f *FileObjectStorage) applyFileUpdateFromBuffer(
	ctx context.Context,
	id, kind string,
	data []byte,
	secCtx *pkgctx.SecurityContext,
) error {
	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil {
		return err
	}
	var oldObj map[string]any
	if existing, readErr := f.Read(ctx, secCtx, id); readErr == nil {
		oldObj = existing
	}
	if err := f.writeObjectToFile(ctx, id, kind, filePath, data); err != nil {
		return errfmt.Newf(ErrMsgWriteUpdatedObjFile).Wrap(err)
	}
	var newObj map[string]any
	if err := yaml.Unmarshal(data, &newObj); err == nil {
		updateReverseReferenceIndexOnUpdateForProject(f.projectRoot, id, oldObj, newObj)
	}
	f.finalizeUpdateBufferPersistence(ctx, id, kind, filePath, secCtx, oldObj, newObj, true)
	return nil
}

func (f *FileObjectStorage) finalizeUpdateBufferPersistence(
	ctx context.Context,
	id, kind, auditPath string,
	secCtx *pkgctx.SecurityContext,
	oldObj, newObj map[string]any,
	invalidateCAS bool,
) {
	if err := createUpdateAuditEvent(ctx, f.projectRoot, id, kind, auditPath, secCtx, nil, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	f.InvalidateCachesForKind(kind)
	if invalidateCAS {
		f.InvalidateCASCacheForKind(kind)
	}
	executeChangeNotification(ctx, OpUpdate, kind, id, nil)
	f.fireUpdateBufferLifecycleHook(ctx, kind, oldObj, newObj)
}

func (f *FileObjectStorage) fireUpdateBufferLifecycleHook(ctx context.Context, kind string, oldObj, newObj map[string]any) {
	// The worker applies an op before removing it from the buffer, so oldObj came from the
	// buffer overlay (this op or a later one), not from persisted state. The writer that
	// enqueued the op already ran the lifecycle hook; firing here journaled no-op or reversed
	// transitions (GH #3556).
	if buf := f.loadWriteBuffer(); buf != nil && buf.GetPending(kind, objects.GetString(newObj, objects.FieldKeyID)) != nil {
		return
	}
	oldState, _ := oldObj[objects.FieldKeyStatus].(string)
	newState, _ := newObj[objects.FieldKeyStatus].(string)
	if newState != emptyValue && oldState != newState {
		hookCtx := pkgctx.WithLifecycleProjectRoot(ctx, f.projectRoot)
		if err := executeLifecycleHook(hookCtx, kind, oldState, newState, newObj); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
}

// dispatchStatusGateway is kept on the update path for binary compatibility.
// Status listeners are status_reactive kinds reached via executeLifecycleHook →
// ApplyDependencyRefEvents (catalyst outbound stubs, one hop). Do not walk parents here.
// TRACK: follow-up in kernel backlog
func (f *FileObjectStorage) dispatchStatusGateway(ctx context.Context, secCtx *SecurityContext, obj map[string]any, kind, oldState string) error {
	_ = ctx
	_ = secCtx
	_ = obj
	_ = kind
	_ = oldState
	return nil
}

// liveCASBlobUnreadable is true when Get found a live hash path but could not
// unmarshal (or hash-verify) it. Update cannot merge with that blob.
