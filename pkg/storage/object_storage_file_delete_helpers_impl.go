package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func (f *FileObjectStorage) findDependents(ctx context.Context, id, _ string) ([]string, error) {
	index := GetGlobalReverseReferenceIndex()
	dependents, err := index.GetDependentsWithError(id)
	if err != nil {
		return nil, errfmt.Errorf("findDependents: failed to get dependents for %s: %w", id, err)
	}

	if len(dependents) > 0 {
		existingDependents := make([]string, 0, len(dependents))
		secCtx := pkgctx.NewSystemSecurityContext()
		for _, depID := range dependents {
			if depObj, err := f.Read(ctx, secCtx, depID); err == nil {
				for _, refID := range GetReferencedObjectIDs(depObj) {
					if refID == id {
						existingDependents = append(existingDependents, depID)
						break
					}
				}
			}
		}
		return existingDependents, nil
	}

	if index.IsReady() {
		return nil, nil
	}

	// Index not ready: try disk cache once. Align with ensureReverseReferenceIndexLoaded:
	// a missing or foreign-root cache leaves the index not ready, so the next mutation does
	// not persist an empty index as authoritative; LoadCache I/O error → fail closed.
	// Never processDir scan; --unlink-references reads object data separately.
	if f.projectRoot != emptyValue {
		loaded, err := index.LoadCache(f.projectRoot)
		if err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Warn(LogEventStorageReverseRefIndexLoadedDebug).
				WithError(err).
				String("op", "find_dependents_load_cache").
				ObjectID(id).
				Log()
			return nil, err
		}
		if !loaded {
			return nil, nil
		}
		dependents, err = index.GetDependentsWithError(id)
		if err != nil {
			return nil, errfmt.Errorf("findDependents: failed to get dependents for %s: %w", id, err)
		}
		if len(dependents) == 0 {
			return nil, nil
		}
		existingDependents := make([]string, 0, len(dependents))
		secCtx := pkgctx.NewSystemSecurityContext()
		for _, depID := range dependents {
			if _, err := f.Read(ctx, secCtx, depID); err == nil {
				existingDependents = append(existingDependents, depID)
			}
		}
		return existingDependents, nil
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Warn(LogEventStorageObjectDeleteReverseRefIndexMissFallbackScan).
		ObjectID(id).
		String("action", "refuse_process_dir_scan").
		Log()
	return nil, errfmt.Errorf("reverse reference index not ready for %s (refusing processDir scan); refresh caches then retry", id)
}

// applyDeleteFromBuffer persists a delete from the write-behind buffer (CAS + hash registry + audit).
// Used by ObjectWriteBehindWorker. Skips dependency checks and CLI check (already done before enqueue).
func (f *FileObjectStorage) applyDeleteFromBuffer(ctx context.Context, id, kind string, secCtx *pkgctx.SecurityContext) error {
	ctx = withSkipWriteBehind(ctx)

	if f.objectDraftPlaneExists(kind, id) {
		return f.applyDraftDeleteFromBuffer(ctx, id, kind, secCtx)
	}
	if !f.usesContentAddressableStorage(kind) {
		return f.applyNonCASDeleteFromBuffer(ctx, id, kind, secCtx)
	}
	if f.getStreamLocation(id, kind) != emptyValue {
		f.applyStreamDeleteFromBuffer(ctx, id, kind)
		return nil
	}
	return f.applyCASDeleteFromBuffer(ctx, id, kind, secCtx)
}

func (f *FileObjectStorage) applyDraftDeleteFromBuffer(ctx context.Context, id, kind string, secCtx *pkgctx.SecurityContext) error {
	draftPath := f.objectDraftPlanePath(kind, id)
	if err := createDeleteAuditEvent(ctx, f.projectRoot, id, kind, draftPath, false, secCtx, nil, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if err := f.deleteObjectDraftPlane(kind, id); err != nil {
		return err
	}
	if f.usesContentAddressableStorage(kind) && !StreamStorageEnabledForKind(kind) {
		if cas, casErr := f.getContentAddressableStorage(kind); casErr == nil && cas != nil {
			if delErr := cas.Delete(id); delErr != nil && !IsExpectedMissingErr(delErr) {
				logging.LogSwallowedError(delErr)
			}
		}
	}
	return f.finalizeBufferDelete(ctx, id, kind)
}

func (f *FileObjectStorage) applyNonCASDeleteFromBuffer(ctx context.Context, id, kind string, secCtx *pkgctx.SecurityContext) error {
	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil {
		return err
	}
	if err := createDeleteAuditEvent(ctx, f.projectRoot, id, kind, filePath, false, secCtx, nil, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	if _, _, ok := StreamPathAndOffset(filePath); ok {
		f.applyStreamDeleteFromBuffer(ctx, id, kind)
		return nil
	}
	if err := fileutil.Remove(filePath); err != nil && !fileutil.IsNotExist(err) {
		return errfmt.Newf(ErrMsgDeleteFile).Wrap(err)
	}
	hashRegistry := f.newHashRegistry(ctx, kind, filepath.Dir(filePath))
	if err := hashRegistry.Load(); err == nil {
		hashRegistry.DeleteHash(filepath.Base(filePath))
		if err := f.saveHashRegistry(hashRegistry); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
	return f.finalizeBufferDelete(ctx, id, kind)
}

func (f *FileObjectStorage) applyStreamDeleteFromBuffer(ctx context.Context, id, kind string) {
	f.markStreamObjectDeleted(id, kind)
	executeChangeNotification(ctx, OpDelete, kind, id, nil)
}

func (f *FileObjectStorage) applyCASDeleteFromBuffer(ctx context.Context, id, kind string, secCtx *pkgctx.SecurityContext) error {
	cas, err := f.getContentAddressableStorage(kind)
	if err != nil {
		return errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}

	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}

	if err := f.deleteCASThroughMembrane(ctx, id, kind, func() error {
		return cas.Delete(id)
	}); err != nil {
		if strings.Contains(err.Error(), "not found") {
			updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
			return nil
		}
		return errfmt.Newf(ErrMsgDeleteCASFail).Wrap(err)
	}
	kindDir := f.GetKindDir(kind)
	if kindDir == "" {
		return errfmt.Errorf(ConstStreamUnknownObjectKindStr, kind)
	}
	removeOrphanCASFilesForObjectID(id, kindDir)
	if err := RemoveRuntimeDeltaCurrentState(f.projectRoot, kind, id); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
	hashRegistry := f.newHashRegistry(ctx, kind, kindDir)
	if err := hashRegistry.Load(); err == nil {
		config := GetStorageConfig()
		filename := fmt.Sprintf("%s%s", id, config.YAMLExtension)
		hashRegistry.DeleteHash(filename)
		if err := f.saveHashRegistry(hashRegistry); err != nil && !IsExpectedMissingErr(err) {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}

	if err := createDeleteAuditEvent(ctx, f.projectRoot, id, kind, filePath, false, secCtx, nil, f); err != nil && !IsExpectedMissingErr(err) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}

	return f.finalizeBufferDelete(ctx, id, kind)
}

func (f *FileObjectStorage) finalizeBufferDelete(ctx context.Context, id, kind string) error {
	updateReverseReferenceIndexOnDeleteForProject(f.projectRoot, id)
	executeChangeNotification(ctx, OpDelete, kind, id, nil)
	return nil
}
