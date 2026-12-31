package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

func (f *FileObjectStorage) detectBatchCreationFromCache(_ context.Context, obj map[string]any, _ string) bool {
	// If cacheChecker is available, use it to check if referenced objects are in cache
	// This is the primary auto-detection mechanism
	// Lock-free read using atomic.Value
	var cacheCheckerValue func(string) (string, bool)
	if val := cacheChecker.Load(); val != nil {
		cacheCheckerValue = val.(func(string) (string, bool))
	}
	if cacheCheckerValue != nil {
		// Extract reference fields
		yamlParser := parser.NewYAMLParser()
		refFields := yamlParser.ExtractReferenceFields(obj)

		// Check if any referenced objects are in cache but file doesn't exist on disk
		for fieldName, refValue := range refFields {
			if refValue == nil {
				continue
			}

			// Skip leftover non-kernel *_ref names (git hashes, paths, tokens).
			if objects.IsLeftoverNonKernelRefField(fieldName) {
				continue
			}

			// Handle both single references (_ref) and lists (_refs)
			var refIDs []string
			switch v := refValue.(type) {
			case string:
				if v != emptyValue {
					refIDs = []string{v}
				}
			case []any:
				for _, item := range v {
					if str, ok := item.(string); ok && str != emptyValue {
						refIDs = append(refIDs, str)
					}
				}
			case []string:
				refIDs = v
			}

			// Check each referenced ID
			for _, refID := range refIDs {
				// Use cacheChecker to check if object is in cache
				cachedFilePath, existsInCache := cacheCheckerValue(refID)
				if existsInCache && cachedFilePath != emptyValue {
					// Object is in cache - check if file exists on disk
					if _, err := fileutil.Stat(cachedFilePath); fileutil.IsNotExist(err) {
						// Object is in cache but file doesn't exist yet
						// This indicates it's being created in the same batch
						return true
					}
				}
			}
		}
	}

	// Can't access cache directly without circular dependency
	// Return false - explicit cascade mode or cacheChecker setup is required
	return false
}

// getNonBlockingValidationErrors filters validation errors to only those that should NOT block saves
func getNonBlockingValidationErrors(validationErrors []validation.ValidationError, blockingConfig *BlockingCheckConfig, kind, operation string) []validation.ValidationError {
	var nonBlockingErrors []validation.ValidationError
	for _, err := range validationErrors {
		tier := blockingConfig.GetTierForRule(err.Rule)
		if !blockingConfig.IsBlockingTier(tier, kind, operation) {
			nonBlockingErrors = append(nonBlockingErrors, err)
		}
	}
	return nonBlockingErrors
}

// registerValidationError registers a validation error immediately
// This ensures validation errors are tracked even if the object is not persisted
func (f *FileObjectStorage) registerValidationError(_ context.Context, obj map[string]any, kind, rule, message string) {
	// Extract object ID for logging
	objectID, _ := obj[objects.FieldKeyID].(string)
	if objectID == emptyValue {
		objectID = "<unknown>"
	}

	// Log validation error immediately
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Warn(LogEventStorageObjectValidationBeforePersistWarn).
		ObjectID(objectID).
		Kind(kind).
		String(ConstStreamValidationRule, rule).
		String("message", message).
		Log()

	// TODO: In the future, we could also update validation state cache here
	// to track validation errors for objects that failed validation
	// This would help with reporting and debugging
}

// validateReferences validates that all referenced objects exist
func (f *FileObjectStorage) validateReferences(obj map[string]any, kind string) error {
	return f.validateReferencesWithContext(context.Background(), obj, kind)
}

func (f *FileObjectStorage) validateReferencesWithContext(ctx context.Context, obj map[string]any, kind string) error {
	refFields := parser.NewYAMLParser().ExtractReferenceFields(obj)
	checkedRefs := make(map[string]bool)

	for fieldName, refValue := range refFields {
		if refValue == nil {
			continue
		}
		for _, refID := range ExtractReferenceIDs(refValue) {
			if checkedRefs[refID] {
				continue
			}
			checkedRefs[refID] = true
			if err := f.validateSingleReference(ctx, obj, kind, fieldName, refID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *FileObjectStorage) validateSingleReference(ctx context.Context, obj map[string]any, kind, fieldName, refID string) error {
	if objects.IsLeftoverNonKernelRefField(fieldName) || fieldName == objects.FieldKeyCommitHashes {
		return nil
	}
	if f.isLenientCodeRefWorkItem(kind, fieldName, refID) {
		return nil
	}
	if kind == objects.KindChangeJournalEntry && fieldName == objects.FieldKeyObjectRef {
		return nil
	}

	refKind, actualRefID := f.resolveReferenceKindAndID(refID)
	if err := f.checkCrossPlaneReferenceAllowedWithContext(ctx, obj, kind, fieldName, refID, refKind, actualRefID); err != nil {
		return err
	}
	if refKind == emptyValue {
		StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn(LogEventStorageObjectValidationSkipInferRefKindWarn).
			String("ref_id", refID).
			String("field", fieldName).
			String("object_kind", kind).
			String("note", ConstStreamReferenceValueIsNotAValidObjectIdOrNamespaced).
			Log()
		return nil
	}
	if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
		if overlay.Deleted[actualRefID] {
			if refFilePath, err := f.getObjectFilePath(actualRefID, refKind); err == nil {
				return buildMissingReferenceDiagnosticError(refID, refKind, fieldName, refFilePath)
			}
			return errfmt.Errorf("referenced object %s (%s) in field %s was deleted in transaction", refID, refKind, fieldName)
		}
		if _, exists := overlay.Objects[actualRefID]; exists {
			return f.validateReferencedTargetStateWithContext(ctx, obj, kind, fieldName, refKind, actualRefID)
		}
	}
	if f.isReferenceInBatchCache(refID, actualRefID, fieldName) {
		return nil
	}
	if err := f.verifyReferenceFileExists(refID, actualRefID, refKind, fieldName); err != nil {
		return err
	}
	return f.validateReferencedTargetStateWithContext(ctx, obj, kind, fieldName, refKind, actualRefID)
}

func (f *FileObjectStorage) isLenientCodeRefWorkItem(kind, fieldName, refID string) bool {
	if kind != objects.KindCodeReference {
		return false
	}
	if fieldName != objects.FieldKeyBacklogItemRefs &&
		fieldName != objects.FieldKeyMilestoneRefs &&
		fieldName != objects.FieldKeyGoalRefs &&
		fieldName != objects.FieldKeyWorkstreamRefs &&
		fieldName != objects.FieldKeyRequirementRefs {
		return false
	}
	refKind := f.idValidator.InferKindFromID(refID)
	if refKind != emptyValue {
		if refFilePath, err := f.getObjectFilePath(refID, refKind); err == nil {
			if _, statErr := fileutil.Stat(refFilePath); statErr == nil {
				return true
			}
		}
		return true
	}
	return false
}

func (f *FileObjectStorage) resolveReferenceKindAndID(refID string) (string, string) {
	if strings.HasPrefix(refID, "account:") {
		return objects.KindAccount, refID
	}
	refKind := ""
	actualRefID := refID
	parsed := validation.ParseNamespace(refID)
	when.When(func() bool { return parsed != nil && parsed.ObjectType != emptyValue }).Then(func() {
		refKind = parsed.ObjectType
		actualRefID = parsed.ObjectID
	}).OrElseWhen(func() bool { return strings.Contains(refID, ":") }).Then(func() {
		parts := strings.SplitN(refID, ":", 2)
		if len(parts) != 2 {
			refKind = f.idValidator.InferKindFromID(refID)
			return
		}
		refKind = parts[0]
		actualRefID = parts[1]
		if isNamespaceLayerPrefix(refKind) {
			refKind = f.idValidator.InferKindFromID(refID)
			actualRefID = refID
		}
	}).OrElse(func() {
		refKind = f.idValidator.InferKindFromID(refID)
	}).Run()
	return refKind, actualRefID
}

func isNamespaceLayerPrefix(refKind string) bool {
	if config := validation.GetGlobalNamespacesConfig(); config != nil {
		return config.IsValidNamespaceLayer(refKind)
	}
	return refKind == "zqk" || refKind == "domain" || refKind == "integration"
}

func (f *FileObjectStorage) checkCrossPlaneReferenceAllowed(obj map[string]any, kind, fieldName, refID, refKind, actualRefID string) error {
	return f.checkCrossPlaneReferenceAllowedWithContext(context.Background(), obj, kind, fieldName, refID, refKind, actualRefID)
}

func (f *FileObjectStorage) checkCrossPlaneReferenceAllowedWithContext(ctx context.Context, obj map[string]any, kind, fieldName, refID, refKind, actualRefID string) error {
	subjID := objects.GetString(obj, objects.FieldKeyID)
	subjStatus := objects.GetString(obj, objects.FieldKeyStatus)
	checker := objects.GetGlobalStatusChecker()
	isSubjectDraftPlane := !CasBackedObjectID(f.projectRoot, kind, subjID) &&
		((checker != nil && subjStatus != "" && checker.IsPreliminary(kind, subjStatus)) ||
			caspkg.ParkCriteriaWithoutCategory(kind, obj) ||
			caspkg.ParkObjectWithoutDescription(kind, obj))
	isTargetDraftPlane := IsDraftPlaneOnly(f.projectRoot, refKind, actualRefID)
	if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
		if isDraft, ok := overlay.DraftPlane[actualRefID]; ok {
			isTargetDraftPlane = isDraft
		}
	}
	if !isSubjectDraftPlane && isTargetDraftPlane {
		return errfmt.Errorf("CAS object %s (%s) cannot reference draft-plane object %s in field %s: cross-plane reference prohibited. Promote %s first, or remove the link from %s", subjID, kind, refID, fieldName, actualRefID, fieldName)
	}
	return nil
}

func (f *FileObjectStorage) isReferenceInBatchCache(refID, actualRefID, fieldName string) bool {
	val := cacheChecker.Load()
	if val == nil {
		return false
	}
	cacheCheckerValue := val.(func(string) (string, bool))
	if cacheCheckerValue == nil {
		return false
	}
	cachedFilePath, existsInCache := cacheCheckerValue(actualRefID)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Debug(LogEventStorageObjectValidationCacheCheckerResultDebug).
		String("ref_id", refID).
		String("actual_ref_id", actualRefID).
		String("field_name", fieldName).
		Bool(ConstStreamExistsInCache, existsInCache).
		String(ConstStreamCachedFilePath, cachedFilePath).
		Log()
	if !existsInCache {
		return false
	}
	if cachedFilePath != emptyValue {
		if _, err := fileutil.Stat(cachedFilePath); err == nil {
			return true
		}
		return true
	}
	return true
}

func (f *FileObjectStorage) verifyReferenceFileExists(refID, actualRefID, refKind, fieldName string) error {
	refFilePath, err := f.getObjectFilePath(actualRefID, refKind)
	if err != nil {
		return errfmt.Errorf(ConstStreamInvalidReferenceStrInFieldStrErr, refID, fieldName, err)
	}
	fileInfo, err := fileutil.Stat(refFilePath)
	if fileutil.IsNotExist(err) {
		if draftPath := f.objectDraftPlanePath(refKind, actualRefID); draftPath != emptyValue {
			if dInfo, dErr := fileutil.Stat(draftPath); dErr == nil && !dInfo.IsDir() {
				return nil
			}
		}
		return buildMissingReferenceDiagnosticError(refID, refKind, fieldName, refFilePath)
	}
	if err != nil {
		return errfmt.Errorf(ConstStreamReferencedObjectStrKindStrInFieldStrExistsAtStr, refID, refKind, fieldName, refFilePath, err)
	}
	if fileInfo != nil && fileInfo.IsDir() {
		return errfmt.Errorf(ConstStreamReferencedObjectStrKindStrInFieldStrPathStr, refID, refKind, fieldName, refFilePath)
	}
	return nil
}

func buildMissingReferenceDiagnosticError(refID, refKind, fieldName, refFilePath string) error {
	var diagnosticMsg strings.Builder
	fmt.Fprintf(&diagnosticMsg, ConstStreamReferencedObjectStrKindStrInFieldStrDoesNotExist, refID, refKind, fieldName, refFilePath)

	refDir := filepath.Dir(refFilePath)
	config := GetStorageConfig()
	if dirInfo, dirErr := fileutil.Stat(refDir); dirErr == nil && dirInfo.IsDir() {
		fmt.Fprintf(&diagnosticMsg, ConstStreamNDirectoryExistsStr, refDir)
		fmt.Fprintf(&diagnosticMsg, ConstStreamNExpectedFileStr, filepath.Base(refFilePath))
		diagnosticMsg.WriteString(ConstStreamNDiagnosticSteps)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN1CheckIfFileExistsLsLaStr, refDir)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN2VerifyObjectExistsZqkObjectGetStr, refID)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN3SearchForFileFindStrNameStrstr, paths.ProcessDir, refID, config.YAMLExtension)
		diagnosticMsg.WriteString(ConstStreamNIfObjectExistsButFileDoesnTThisMayIndicate)
		diagnosticMsg.WriteString(ConstStreamNObjectIsStoredInGraphBackendInsteadOfFileBackend)
		diagnosticMsg.WriteString(ConstStreamNFilePathResolutionIssueCheckNamespaceOrBucketing)
		diagnosticMsg.WriteString(ConstStreamNObjectWasCreatedOutsideFileStorage)
	} else {
		fmt.Fprintf(&diagnosticMsg, ConstStreamNDirectoryDoesNotExistStr, refDir)
		diagnosticMsg.WriteString(ConstStreamNDiagnosticSteps)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN1VerifyObjectExistsZqkObjectGetStr, refID)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN2SearchForFileFindStrNameStrstr, paths.ProcessDir, refID, config.YAMLExtension)
		fmt.Fprintf(&diagnosticMsg, ConstStreamN3CheckIfKindDirectoryExistsLsLaStr, filepath.Dir(refDir))
	}
	return errfmt.Errorf("%s", diagnosticMsg.String())
}

func (f *FileObjectStorage) validateReferencedTargetState(obj map[string]any, kind, fieldName, refKind, actualRefID string) error {
	return f.validateReferencedTargetStateWithContext(context.Background(), obj, kind, fieldName, refKind, actualRefID)
}

func (f *FileObjectStorage) validateReferencedTargetStateWithContext(ctx context.Context, obj map[string]any, kind, fieldName, refKind, actualRefID string) error {
	if fieldName != objects.FieldKeyCriteriaRefs && fieldName != "criteria_ref" &&
		fieldName != objects.FieldKeyTestCaseRefs && (kind != objects.KindTestCase || refKind != objects.KindCriteria) {
		return nil
	}
	if refData, rErr := f.readWithDryRunOverlay(ctx, pkgctx.NewSystemSecurityContext(), actualRefID); rErr == nil && refData != nil {
		refStatus, _ := refData[objects.FieldKeyStatus].(string)
		refStatus = strings.ToLower(strings.TrimSpace(refStatus))
		subjStatus := objects.GetString(obj, objects.FieldKeyStatus)
		isSubjFinished := subjStatus == objects.ObjectStatusArchived || subjStatus == objects.ObjectStatusComplete || subjStatus == "completed"
		switch refKind {
		case objects.KindCriteria:
			if (refStatus == objects.ObjectStatusArchived && !isSubjFinished) || refStatus == "rejected" {
				return errfmt.Errorf("cannot link %s to criteria %s: criterion is in %s status", kind, actualRefID, refStatus)
			}
		case objects.KindTestCase:
			if (refStatus == objects.ObjectStatusArchived && !isSubjFinished) || refStatus == "error" {
				return errfmt.Errorf("cannot link %s to test_case %s: test_case is in %s status", kind, actualRefID, refStatus)
			}
		}
	}
	return nil
}
