package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/validation"
)

// ============================================================================
// Validation Functions
// ============================================================================

// loadSpecForKind loads the resolved object spec for kind via the storage's SpecLoader
// (falling back to the global spec loader), logging unexpected load errors.
func (f *FileObjectStorage) loadSpecForKind(kind string) *objects.Spec {
	loader := f.specLoader
	if loader == nil {
		loader = objects.GetGlobalSpecLoader()
	}
	if loader == nil {
		return nil
	}
	spec, specErr := loader.LoadSpecWithInheritance(fmt.Sprintf("%s.yaml", kind))
	if specErr != nil && !IsExpectedMissingErr(specErr) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error(ErrMsgSwallowedError, specErr).Log()
	}
	return spec
}

// validateObjectBeforeCreation validates object before writing
func (f *FileObjectStorage) validateObjectBeforeCreation(ctx context.Context, obj map[string]any, kind string, secCtx *pkgctx.SecurityContext) error {
	// Check for blocking issues before write operations (except for automated kinds)
	id, _ := obj[objects.FieldKeyID].(string)
	if err := f.checkForBlockingIssuesBeforeWrite(ctx, OpCreate, kind, id); err != nil {
		return err
	}

	// Ensure kind field is set correctly (preserve the kind passed in, not ontology)
	obj[objects.FieldKeyKind] = kind
	objects.CoerceMutationFields(kind, obj)

	// Ensure metadata
	f.ensureObjectMetadata(ctx, obj, secCtx, true)

	// Fail-closed identity validation: title must not be empty, whitespace-only, or contain newlines (CRIT-CEF-S18-IDENTITY-CREATE-CAS-001).
	if titleVal, ok := obj[objects.FieldKeyTitle]; ok {
		if titleStr, ok := titleVal.(string); ok {
			trimmed := strings.TrimSpace(titleStr)
			if trimmed == "" || strings.Contains(titleStr, "\n") {
				return errfmt.Errorf("invalid object title %q: title must be non-empty and single line", titleStr)
			}
		}
	}

	// Fail-closed owner_ref format validation at create/mint time (#1347):
	// reject non-ACC-* values (e.g. PER-COMMUNITY-TPM) immediately instead of waiting until promotion.
	if ownerRef := objects.GetString(obj, objects.FieldKeyOwnerRef); strings.TrimSpace(ownerRef) != "" {
		if err := authcred.ValidateOwnerRefProduction(ownerRef); err != nil {
			return errfmt.Errorf("invalid owner_ref: %w", err)
		}
	}

	// Fail-closed spec field value restriction validation (enums, format regex, numeric bounds)
	// on create (both draft and --promote) so invalid enum values are rejected immediately
	// just like `object update` (#1405). Omitted fields are ignored so drafts remain valid.
	if err := objects.ValidateObjectFieldRestrictions(f.loadSpecForKind(kind), kind, obj); err != nil {
		return errfmt.Errorf("validation failed: %w", err)
	}

	// Validate object (spec, lifecycle, references)
	validateStart := time.Now()
	if err := f.validateObject(ctx, obj, kind, ""); err != nil {
		// Non-draft-plane CAS objects must fail closed. Incomplete criteria park
		// off CAS (create succeeds); hash persist is refused by the membrane.
		useDraftPlane := caspkg.UseObjectDraftPlane(kind, obj, pkgctx.GetPromoteOnCreate(ctx))
		if StreamStorageEnabledForKind(kind) {
			useDraftPlane = false
		}
		if !useDraftPlane || strings.Contains(err.Error(), "Security Gate:") || crud.IsPlanMembershipHardBlockError(err) || strings.Contains(err.Error(), "cross-plane reference prohibited") || strings.Contains(err.Error(), "no_draft_plane_refs_from_cas") || strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "invalid reference ") {
			var _err_hard = f.trackPersistenceStep(ctx, secCtx, OpValidateBeforeWrite, PersistenceStepValidateObject, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(validateStart), err)
			if _err_hard != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_hard).Log()
			}
			return err
		}
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn("object validation failed before creation, but proceeding with write to keep object outside the membrane until resolved").
			Kind(kind).
			ObjectID(id).
			WithError(err).
			Log()

		var _err_83719230 = f.trackPersistenceStep(ctx, secCtx, OpValidateBeforeWrite, PersistenceStepValidateObject, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, nil, time.Since(validateStart), err)
		if _err_83719230 != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_83719230).Log()
		}
		// Do not return errfmt.Newf(ConstStreamValidationFailed).Wrap(err) here!
	}
	validateDuration := time.Since(validateStart)
	if validateDuration > 100*time.Millisecond {
		var _err_83719579 = f.trackPersistenceStep(ctx, secCtx, OpValidateBeforeWrite, PersistenceStepValidateObject, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: id}, map[string]any{"duration_ms": float64(validateDuration.Nanoseconds()) / 1e6}, validateDuration, nil)
		if _err_83719579 != nil {
			logging.

				// checkForBlockingIssuesBeforeWrite checks for Tier 1 (blocking) issues before write operations
				// Uses the BlockingCheckContext pattern to trigger system-level checks
				// Now highly customizable via workflow profiles and per-kind/per-operation rules
				Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_83719579).Log()
		}
	}

	return nil
}

func (f *FileObjectStorage) checkForBlockingIssuesBeforeWrite(ctx context.Context, operationKind, kind, id string) error {
	// Check if this kind should bypass blocking checks (from external config)
	config := GetGlobalBlockingCheckConfig()
	if config.ShouldBypassBlockingCheck(kind) {
		return nil
	}

	// Check if system-level blocking is required for this kind/operation
	if !config.ShouldRequireSystemLevelCheck(kind, operationKind) {
		return nil // Skip system-level check if not required
	}

	// Create blocking check context
	blockingCtx := pkgctx.NewBlockingCheckContext(f.projectRoot, operationKind, kind, id)
	blockingCtx = blockingCtx.WithContext(ctx)

	// Process the context through the listener pipeline
	// This will trigger the registered blocking check handler
	resultChan := pkgctx.ProcessContext(blockingCtx)
	result := <-resultChan

	// Check if processing failed
	if finalErr := result.FinalError; finalErr != nil {
		// If check fails, log warning but don't block (best effort)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectValidationBlockingCheckFailedWarn).
			Kind(kind).
			WithError(result.FinalError).
			Log()
		logging.LogSwallowedError(finalErr)
		return nil // Don't block on check failures
	}

	// Check result from the handler
	if checkResult, ok := result.FinalResult.(*pkgctx.BlockingCheckResult); ok {
		if checkResult.HasBlockingIssues && len(checkResult.Issues) > 0 {
			// Format blocking issues for error message
			var issueMessages []string
			for i, issue := range checkResult.Issues {
				if i < 5 { // Limit to first 5 issues
					issueMessages = append(issueMessages, fmt.Sprintf("%s (%s): %s", issue.ObjectID, issue.ObjectKind, issue.Message))
				}
			}
			if len(checkResult.Issues) > 5 {
				issueMessages = append(issueMessages, fmt.Sprintf(ConstStreamEllipsisAndIntMoreBlockingIssues, len(checkResult.Issues)-5))
			}

			return errfmt.Errorf(
				ConstStreamBlockingIssuesDetectedResolveCriticalViolations+
					ConstStreamRunZqkSystemCheckToSeeAllIssuesN+
					"  Issues: %s",
				strings.Join(issueMessages, "; "))
		}
	}

	return nil
}

// validateObject validates an object against its spec, lifecycle, and references
// CRITICAL: This is called before ALL write operations (Create, Update, Move, Migration)
// Validation errors are immediately registered and prevent persistence of invalid objects
func (f *FileObjectStorage) validateObject(ctx context.Context, obj map[string]any, kind, currentState string) error {
	if kind == "" && obj != nil {
		kind = objects.GetString(obj, objects.FieldKeyKind)
	}
	if obj != nil {
		objects.CoerceMutationFields(kind, obj)
	}

	if err := crud.DetectPartialData(obj, kind); err != nil {
		f.registerValidationError(ctx, obj, kind, "partial_data", err.Error())
		return errfmt.Newf(ConstStreamPartialOrIncompleteDataDetected).Wrap(err)
	}

	kctx := &KindProcessorContext{
		Storage:       f,
		ProjectRoot:   f.projectRoot,
		CurrentStatus: currentState,
		IDValidator:   f.idValidator,
	}
	if err := f.GetKindProcessors().Process(ctx, kctx, kind, obj); err != nil {
		return err
	}

	if pkgctx.IsLifecycleBreakGlass(ctx) && IsCoreKernelKind(kind) {
		if !pkgctx.GetAllowCoreObjectDelete(ctx) && zqkenv.TestRoot().Get() == "" {
			return errfmt.Errorf("break_glass requires --reason-code for critical kind %s (Kernel Mutation Pipeline DECIDE)", kind)
		}
	}

	options := f.buildValidationOptions(ctx, currentState)
	result, err := f.validator.Validate(ctx, obj, kind, options)
	if err != nil {
		f.registerValidationError(ctx, obj, kind, ConstStreamValidationFailure, err.Error())
		return errfmt.Newf(ConstStreamSpecValidationFailed).Wrap(err)
	}

	if !result.IsValid {
		return f.handleInvalidSpecValidationResult(ctx, obj, kind, currentState, options, result)
	}

	return f.validateObjectReferencesWithBatchSupport(ctx, obj, kind)
}

func (f *FileObjectStorage) buildValidationOptions(ctx context.Context, currentState string) *validation.ValidationOptions {
	options := &validation.ValidationOptions{
		CurrentState:          currentState,
		ValidateLifecycle:     true,
		ValidateSemanticTypes: true,
		StrictMode:            zqkenv.SkipSpecSchemaValidation().Get() == "",
		ProjectRoot:           f.GetProjectRoot(),
		IsDraftPlaneOnly: func(id string) bool {
			if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
				if isDraft, ok := overlay.DraftPlane[id]; ok {
					return isDraft
				}
			}
			return f.IsDraftPlaneOnly(id)
		},
		IsCASBacked: func(k, id string) bool {
			if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
				if isDraft, ok := overlay.DraftPlane[id]; ok {
					return !isDraft
				}
			}
			return CasBackedObjectID(f.projectRoot, k, id)
		},
		ModifiedFields:              pkgctx.GetModifiedFields(ctx),
		RelaxedUnknownFields:        pkgctx.IsRelaxedValidation(ctx),
		SkipStatusHoldPreconditions: pkgctx.IsUnsetFieldOperation(ctx),
	}
	BindValidationLookups(options, ctx, f, pkgctx.NewSystemSecurityContext())
	if fn := pkgctx.GetValidationProgress(ctx); fn != nil {
		options.ProgressCallback = func(stage, message string) { fn(stage, message) }
	}
	options.OnValidationFailure = func(failObj map[string]any, failKind string, errors []validation.ValidationError) {}
	return options
}

func (f *FileObjectStorage) handleInvalidSpecValidationResult(
	ctx context.Context,
	obj map[string]any,
	kind, currentState string,
	options *validation.ValidationOptions,
	result *validation.ValidationResult,
) error {
	blockingConfig := GetGlobalBlockingCheckConfig()
	blockingErrors := blockingConfig.GetBlockingValidationErrors(result.Errors, kind, "")
	nonBlockingErrors := getNonBlockingValidationErrors(result.Errors, blockingConfig, kind, "")

	for _, validationErr := range result.Errors {
		errorMsg := fmt.Sprintf("%s: %s", validationErr.Field, validationErr.Message)
		f.registerValidationError(ctx, obj, kind, validationErr.Rule, errorMsg)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageObjectValidationErrorDetailDebug).
			String("field", validationErr.Field).
			String(ConstStreamValidationRule, validationErr.Rule).
			String("message", validationErr.Message).
			Kind(kind).
			ObjectID(crud.GetObjectID(obj)).
			Log()
	}

	allowNonBlocking := false
	if kindRules, ok := blockingConfig.PerKindRules[kind]; ok {
		allowNonBlocking = kindRules.AllowNonBlockingErrors
	}

	if len(blockingErrors) > 0 {
		var err error
		if currentState == "" {
			nonBlockingErrors, err = filterCreateBlockingErrors(ctx, blockingConfig, blockingErrors, nonBlockingErrors)
		} else {
			nonBlockingErrors, err = f.filterUpdateBlockingErrors(obj, kind, currentState, options, blockingConfig, blockingErrors, nonBlockingErrors)
		}
		if err != nil {
			return err
		}
	}

	if len(nonBlockingErrors) > 0 && allowNonBlocking {
		nonBlockingMessages := formatValidationErrorMessages(blockingConfig, nonBlockingErrors)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageObjectValidationNonBlockingWorkflowWarn).
			ObjectID(crud.GetObjectID(obj)).
			Kind(kind).
			String("errors", strings.Join(nonBlockingMessages, "; ")).
			Log()
	}
	return nil
}

func filterCreateBlockingErrors(
	ctx context.Context,
	blockingConfig *BlockingCheckConfig,
	blockingErrors, nonBlockingErrors []validation.ValidationError,
) ([]validation.ValidationError, error) {
	var hard []validation.ValidationError
	var soft []validation.ValidationError
	strictRequired := pkgctx.GetStrictCASRequiredFields(ctx)
	for _, err := range blockingErrors {
		if crud.IsPlanMembershipHardBlockOnCreate(err) || err.Rule == "no_draft_plane_refs_from_cas" || err.Rule == "owner_ref_no_prototype" || (strictRequired && (err.Rule == "required" || err.Rule == "minCount")) {
			hard = append(hard, err)
		} else {
			soft = append(soft, err)
		}
	}
	if len(hard) > 0 {
		detail := strings.Join(formatValidationErrorMessages(blockingConfig, hard), "; ")
		if missing := missingRequiredFieldNames(hard); len(missing) > 0 {
			return nonBlockingErrors, &RequiredFieldsMissingError{Fields: missing, Detail: detail}
		}
		return nonBlockingErrors, errfmt.Errorf(ConstStreamValidationErrorsBlockSaveStr, detail)
	}
	return append(nonBlockingErrors, soft...), nil
}

// RequiredFieldsMissingError is returned when a strict create (`--cas` / `--promote`) omits
// schema-required fields that have no machine default, so the object would land a Tier 1
// system-check blocker inside the CAS membrane.
type RequiredFieldsMissingError struct {
	Fields []string
	Detail string
}

func (e *RequiredFieldsMissingError) Error() string {
	return fmt.Sprintf(ConstStreamValidationErrorsBlockSaveStr, e.Detail)
}

func missingRequiredFieldNames(errs []validation.ValidationError) []string {
	var fields []string
	for _, err := range errs {
		if err.Rule == "required" || err.Rule == "minCount" {
			fields = append(fields, err.Field)
		}
	}
	return fields
}

func (f *FileObjectStorage) filterUpdateBlockingErrors(
	obj map[string]any,
	kind, currentState string,
	options *validation.ValidationOptions,
	blockingConfig *BlockingCheckConfig,
	blockingErrors, nonBlockingErrors []validation.ValidationError,
) ([]validation.ValidationError, error) {
	objID := crud.GetObjectID(obj)
	newStatus := objects.GetString(obj, objects.FieldKeyStatus)
	isSameStatusDraftEdit := currentState != "" && currentState == newStatus && IsDraftPlaneOnly(f.projectRoot, kind, objID) && len(options.ModifiedFields) > 0
	modSet := make(map[string]bool, len(options.ModifiedFields))
	for _, mf := range options.ModifiedFields {
		modSet[mf] = true
	}
	var effectiveBlocking []validation.ValidationError
	for _, err := range blockingErrors {
		if isSameStatusDraftEdit && err.Rule == "required" && !modSet[err.Field] {
			nonBlockingErrors = append(nonBlockingErrors, err)
			continue
		}
		effectiveBlocking = append(effectiveBlocking, err)
	}
	if len(effectiveBlocking) > 0 {
		return nonBlockingErrors, errfmt.Errorf(ConstStreamValidationErrorsBlockSaveStr, strings.Join(formatValidationErrorMessages(blockingConfig, effectiveBlocking), "; "))
	}
	return nonBlockingErrors, nil
}

func formatValidationErrorMessages(blockingConfig *BlockingCheckConfig, errs []validation.ValidationError) []string {
	msgs := make([]string, 0, len(errs))
	for _, err := range errs {
		tier := blockingConfig.GetTierForRule(err.Rule)
		msgs = append(msgs, fmt.Sprintf(ConstStreamStrTierIntStr, err.Field, tier, err.Message))
	}
	return msgs
}

func (f *FileObjectStorage) validateObjectReferencesWithBatchSupport(ctx context.Context, obj map[string]any, kind string) error {
	refValidateStart := time.Now()
	status, _ := obj[objects.FieldKeyStatus].(string)
	if status != "error" {
		if err := f.validateReferencesWithContext(ctx, obj, kind); err != nil {
			if trackErr := f.trackPersistenceStep(ctx, nil, OpValidateObject, PersistenceStepValidateReferences, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: crud.GetObjectID(obj)}, nil, time.Since(refValidateStart), err); trackErr != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, trackErr).Log()
			}
			f.registerValidationError(ctx, obj, kind, "reference", err.Error())
			return f.resolveReferenceValidationOutcome(ctx, obj, kind, err)
		}
	}
	refValidateDuration := time.Since(refValidateStart)
	if refValidateDuration > 100*time.Millisecond {
		if trackErr := f.trackPersistenceStep(ctx, nil, OpValidateObject, PersistenceStepValidateReferences, map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyID: crud.GetObjectID(obj)}, map[string]any{"duration_ms": float64(refValidateDuration.Nanoseconds()) / 1e6}, refValidateDuration, nil); trackErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, trackErr).Log()
		}
	}
	return nil
}

func (f *FileObjectStorage) resolveReferenceValidationOutcome(ctx context.Context, obj map[string]any, kind string, refErr error) error {
	blockingConfig := GetGlobalBlockingCheckConfig()
	tier := blockingConfig.GetTierForRule("reference")

	var cacheCheckerValue func(string) (string, bool)
	if val := cacheChecker.Load(); val != nil {
		cacheCheckerValue = val.(func(string) (string, bool))
	}
	isBatchMode := cacheCheckerValue != nil
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	StorageLog(logger).Info(LogEventStorageObjectValidationBatchModeInfo).
		ObjectID(crud.GetObjectID(obj)).
		Kind(kind).
		Bool("is_batch_mode", isBatchMode).
		Bool(ConstStreamCacheCheckerSet, cacheCheckerValue != nil).
		String(ConstStreamCacheCheckerAddr, fmt.Sprintf("%p", cacheCheckerValue)).
		Log()
	if !isBatchMode {
		isBatchMode = f.detectBatchCreationFromCache(ctx, obj, kind)
	}

	if isBatchMode && !strings.Contains(refErr.Error(), "cross-plane reference prohibited") {
		StorageLog(logger).Warn(LogEventStorageObjectValidationBatchRefWarn).
			ObjectID(crud.GetObjectID(obj)).
			Kind(kind).
			WithError(refErr).
			Log()
		return nil
	}
	if blockingConfig.IsBlockingTier(tier, kind, "") {
		return errfmt.Errorf(ConstStreamReferenceValidationFailedTierIntBlocksSaveErr, tier, refErr)
	}
	StorageLog(logger).Warn(LogEventStorageObjectValidationNonBlockingRefWarn).
		ObjectID(crud.GetObjectID(obj)).
		Kind(kind).
		WithError(refErr).
		Log()
	return nil
}
