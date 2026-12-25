package system

import (
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

// fixIntegrityIssue fixes an integrity issue.
// storageProvider should be the same instance used for the check so fixes persist to the right backend.
func fixIntegrityIssue(fixCtx *AutoFixContext, issue Issue, registry storage.HashRegistryProvider, storageProvider storage.ObjectStorageProvider) (bool, string) {
	isHashMismatch := strings.Contains(issue.Message, "Hash mismatch detected")
	isMissingHash := strings.Contains(issue.Message, "No integrity hash recorded")
	isCASIndexOutOfSync := strings.Contains(issue.Message, "CAS index out of sync")
	isCASFileCorruption := strings.Contains(issue.Message, "CAS file corruption detected")

	if !isHashMismatch && !isMissingHash && !isCASIndexOutOfSync && !isCASFileCorruption {
		return false, ""
	}

	fixKind := determineFixKind(fixCtx)
	if fixKind == emptyValue {
		logging.Fluent(fixCtx.Logger).Warn("Cannot auto-fix: unable to determine object kind").
			ObjectID(fixCtx.Obj.ID).
			File(fixCtx.FilePath).
			Log()
		return false, ""
	}

	logging.Fluent(fixCtx.Logger).Debug("Determined fix kind").
		ObjectID(fixCtx.Obj.ID).
		String("fix_kind", fixKind).
		Log()

	isCASFile := resolveAutoFixIsCASFile(fixCtx, fixKind, storageProvider)
	logging.Fluent(fixCtx.Logger).Info("DEBUG isCASFile").
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		String("is_cas_file", fmt.Sprintf("%v", isCASFile)).
		String("storage_provider_type", fmt.Sprintf("%T", storageProvider)).
		Log()

	// CAS file corruption (filename hash != content hash) or index out-of-sync: force the index and file to match content.
	// Also treat "Hash mismatch detected" as CAS file corruption when the file is hash-named (64-hex.yaml).
	if isCASFile && (isCASIndexOutOfSync || isCASFileCorruption || (isHashMismatch && isCASHashNamedYAMLFile(fixCtx.FilePath))) {
		logging.Fluent(fixCtx.Logger).Info("Attempting to auto-fix CAS index drift").
			ObjectID(fixCtx.Obj.ID).
			Kind(fixKind).
			File(fixCtx.FilePath).
			Log()
		success, msg := fixCASIndexOutOfSync(fixCtx, fixKind, storageProvider)
		if success {
			return true, msg
		}
		return false, ""
	}

	if isCASFile {
		if fixed, msg, handled := fixCASIntegrityHashIssue(fixCtx, fixKind, isHashMismatch, isMissingHash, storageProvider); handled {
			return fixed, msg
		}
	}

	// CRITICAL: All kinds use CAS now - HashRegistry is deprecated
	// If we reach here, it means CAS fix failed - return error to stop masking issues
	logging.Fluent(fixCtx.Logger).Error("CAS auto-fix failed and no fallback available",
		errfmt.Errorf("object %s (kind: %s) uses CAS but auto-fix failed. HashRegistry is deprecated and cannot be used as fallback", fixCtx.Obj.ID, fixKind)).
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		File(fixCtx.FilePath).
		String("is_hash_mismatch", fmt.Sprintf("%v", isHashMismatch)).
		String("is_missing_hash", fmt.Sprintf("%v", isMissingHash)).
		Log()
	return false, ""
}

func resolveAutoFixIsCASFile(fixCtx *AutoFixContext, fixKind string, storageProvider storage.ObjectStorageProvider) bool {
	if storageProvider != nil && storage.UnwrapToFileObjectStorage(storageProvider) != nil {
		return true
	}
	projectRoot := ProjectRootOrResolve(fixCtx.Ctx.ProjectRoot)
	storageFactory, err := openWave9StorageFactory(fixCtx.Cmd.Context(), projectRoot)
	if err == nil && storageFactory != nil {
		return storageFactory.IsFileBackend(fixKind)
	}
	logging.Fluent(fixCtx.Logger).Warn("Failed to create storage factory for backend check, assuming file backend").WithError(err).Log()
	return true
}

func isCASHashNamedYAMLFile(filePath string) bool {
	base := filepath.Base(filePath)
	return len(base) == 69 && strings.HasSuffix(base, ".yaml") && isHexString(base[:64])
}

func fixCASIntegrityHashIssue(
	fixCtx *AutoFixContext,
	fixKind string,
	isHashMismatch, isMissingHash bool,
	storageProvider storage.ObjectStorageProvider,
) (fixed bool, msg string, handled bool) {
	var originalHash string
	if isHashMismatch {
		originalHash = getOriginalHash(fixCtx.FilePath, fixKind, fixCtx)
		resolved, resolvedMsg, promoteToMissing := fixCASHashMismatchByStaleIndexRemoval(fixCtx, fixKind, originalHash, storageProvider)
		if resolved {
			return true, resolvedMsg, true
		}
		if promoteToMissing {
			isMissingHash = true
		}
	}

	if !isMissingHash {
		return false, "", false
	}

	logging.Fluent(fixCtx.Logger).Info("Attempting to fix missing hash for CAS file").
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		File(fixCtx.FilePath).
		Log()
	success, fixMsg := fixCASMissingHash(fixCtx, fixKind, storageProvider)
	if success {
		logging.Fluent(fixCtx.Logger).Info("Successfully fixed missing hash for CAS file").
			ObjectID(fixCtx.Obj.ID).
			String("message", fixMsg).
			Log()
		return true, fixMsg, true
	}
	logging.Fluent(fixCtx.Logger).Error("Failed to fix missing hash for CAS file",
		errfmt.Errorf("fixCASMissingHash failed: %s", fixMsg)).
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		File(fixCtx.FilePath).
		Log()
	return false, "", true
}

func fixCASHashMismatchByStaleIndexRemoval(
	fixCtx *AutoFixContext,
	fixKind, originalHash string,
	storageProvider storage.ObjectStorageProvider,
) (fixed bool, msg string, promoteToMissing bool) {
	logging.Fluent(fixCtx.Logger).Info("Attempting to auto-fix hash mismatch by removing stale index entry").
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		File(fixCtx.FilePath).
		Log()

	projectRoot := ProjectRootOrResolve(fixCtx.Ctx.ProjectRoot)
	if projectRoot == emptyValue {
		success, fallbackMsg := fixImmutableObjectHash(fixCtx, fixKind, originalHash, true, storageProvider)
		return success, fallbackMsg, false
	}

	strategy := storage.NewRemoveStaleIndexStrategy(fixCtx.Logger)
	fixer := storage.NewHashMismatchFixer(strategy, fixCtx.Logger)
	results, err := fixer.FixHashMismatches(pkgctx.NewSystemContext(), []string{fixCtx.Obj.ID}, fixKind, projectRoot)
	if err == nil && len(results) > 0 && results[0].Fixed {
		logging.Fluent(fixCtx.Logger).Info("Successfully removed stale index entry for hash mismatch").
			ObjectID(fixCtx.Obj.ID).
			Kind(fixKind).
			String("strategy", results[0].Strategy).
			Log()
		return false, "", true
	}

	logging.Fluent(fixCtx.Logger).Warn("Failed to remove stale index entry for hash mismatch, trying alternative fix").
		ObjectID(fixCtx.Obj.ID).
		Kind(fixKind).
		WithError(err).
		Log()
	success, fallbackMsg := fixImmutableObjectHash(fixCtx, fixKind, originalHash, true, storageProvider)
	return success, fallbackMsg, false
}
