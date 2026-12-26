package system

import (
	"fmt"
	"maps"
	"reflect"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/when"

	"github.com/zqk-os/zqk/pkg/objects"
)

// ExecuteFixCommandOnly runs the issue's FixCommand (e.g. for registration, lifecycle, policy).
// Used when the issue has a fix command but is not instance_validation so it wasn't handled by FixInstanceValidationIssueWithStorage.
func (saf *SpecBasedAutoFixer) ExecuteFixCommandOnly(
	fixCtx *AutoFixContext,
	issue Issue,
	storageProvider storage.ObjectStorageProvider,
) (bool, string) {
	if storageProvider == nil || issue.FixCommand == emptyValue {
		return false, ""
	}
	return executeFixCommand(fixCtx.Ctx, fixCtx, issue, storageProvider, saf.specLoader)
}

// FixInstanceValidationIssue attempts to fix an instance validation issue using the spec
// Returns (success, fixMessage, updatedObject)
//
// Deprecated: Use FixInstanceValidationIssueWithStorage to avoid redundant storage factory creation
func (saf *SpecBasedAutoFixer) FixInstanceValidationIssue(
	fixCtx *AutoFixContext,
	issue Issue,
) (bool, string, map[string]any) {
	// Create storage provider for backward compatibility
	projectRoot := getProjectRootFromContext(saf.ctx)
	stdctx := pkgctx.NewSystemContext()
	storageFactory, err := openWave9StorageFactory(stdctx, projectRoot)
	if err != nil || storageFactory == nil {
		logging.Fluent(saf.logger).Debug("Failed to create storage factory for fix command").
			String("object_id", fixCtx.Obj.ID).
			WithError(err).
			Log()
		return saf.fixInstanceValidationIssueLayer1(fixCtx, issue)
	}
	storageProvider := storageFactory.GetStorage()
	return saf.FixInstanceValidationIssueWithStorage(fixCtx, issue, storageProvider)
}

// FixInstanceValidationIssueWithStorage attempts to fix an instance validation issue using the spec
// Accepts a storage provider to avoid redundant creation
// Returns (success, fixMessage, updatedObject)
func (saf *SpecBasedAutoFixer) FixInstanceValidationIssueWithStorage(
	fixCtx *AutoFixContext,
	issue Issue,
	storageProvider storage.ObjectStorageProvider,
) (bool, string, map[string]any) {
	// Only handle instance_validation category
	if issue.Category != "instance_validation" {
		return false, "", nil
	}

	// Layer 2: Check if fix command exists (lifecycle violations, reference linking)
	if issue.FixCommand != emptyValue {
		// Execute fix command synchronously
		if storageProvider == nil {
			logging.Fluent(saf.logger).Debug("Storage provider is nil for fix command, skipping").
				String("object_id", fixCtx.Obj.ID).
				Log()
			// Fall through to Layer 1 (simple fixes)
		} else {
			logging.Fluent(saf.logger).Debug("Executing fix command").
				String("object_id", fixCtx.Obj.ID).
				String("command", issue.FixCommand).
				Log()
			success, msg := executeFixCommand(fixCtx.Ctx, fixCtx, issue, storageProvider, saf.specLoader)
			if success {
				logging.Fluent(saf.logger).Info("Fix command executed successfully").
					String("object_id", fixCtx.Obj.ID).
					String("message", msg).
					Log()
				// Fix command executed successfully - executeFixCommand already updated the object
				// Return nil to signal that applySpecFix should NOT be called
				return true, msg, nil
			} else {
				logging.Fluent(saf.logger).Debug("Fix command execution failed").
					String("object_id", fixCtx.Obj.ID).
					String("command", issue.FixCommand).
					Log()
			}
		}
		// If fix command execution fails, fall through to Layer 1 (simple fixes)
	}

	return saf.fixInstanceValidationIssueLayer1(fixCtx, issue)
}

// fixInstanceValidationIssueLayer1 handles Layer 1: Simple spec-based fixes (missing fields with defaults)
// Separated for clarity and reuse
func (saf *SpecBasedAutoFixer) fixInstanceValidationIssueLayer1(
	fixCtx *AutoFixContext,
	issue Issue,
) (bool, string, map[string]any) {
	// Parse the issue message to extract field name
	parts := strings.SplitN(issue.Message, ":", 2)
	if len(parts) < 2 {
		return false, "", nil
	}

	fieldName := strings.TrimSpace(parts[0])
	errorMessage := strings.TrimSpace(parts[1])

	// Load spec for the object kind
	fixKind := determineFixKind(fixCtx)
	if fixKind == emptyValue {
		return false, "", nil
	}

	spec, err := saf.specLoader.LoadSpecWithInheritance(fixKind + ".yaml")
	if err != nil {
		logging.Fluent(saf.logger).Debug("Cannot auto-fix: spec not found").
			Kind(fixKind).
			WithError(err).
			Log()
		return false, "", nil
	}

	// Check if field exists in spec
	fieldDef, fieldExists := spec.ResolvedFields[fieldName]
	if !fieldExists {
		return false, "", nil
	}

	fieldMap, ok := fieldDef.(map[string]any)
	if !ok {
		return false, "", nil
	}

	// Convert object to map for modification
	// Start with a copy of the full object so we preserve all fields
	objMap := make(map[string]any)
	maps.Copy(objMap, fixCtx.Obj.Properties)

	// Ensure we have the object ID and kind in the map (needed for Update)
	if fixCtx.Obj.ID != emptyValue {
		objMap[objects.FieldKeyID] = fixCtx.Obj.ID
	}
	if fixCtx.Obj.Kind != emptyValue {
		objMap[objects.FieldKeyKind] = fixCtx.Obj.Kind
	}

	// Layer 1: Simple spec-based fixes (missing fields with defaults)
	// Use a helper to attempt fixes in order until one succeeds
	fixed, fixMessage := saf.attemptFixes(fixCtx, fixKind, fieldName, errorMessage, objMap, fieldMap)

	if !fixed {
		logging.Fluent(saf.logger).Debug("Could not auto-fix issue").
			String("object_id", fixCtx.Obj.ID).
			String("field", fieldName).
			String("error_message", errorMessage).
			String("category", issue.Category).
			Log()
		return false, "", nil
	}

	logging.Fluent(saf.logger).Info("Auto-fix prepared").
		String("object_id", fixCtx.Obj.ID).
		String("field", fieldName).
		String("message", fixMessage).
		Log()

	return true, fixMessage, objMap
}

type specAutoFixStrategy struct {
	keywords []string
	tryFix   func() (value any, msg string)
}

// attemptFixes tries various fix strategies in order until one succeeds.
// Messages name the concrete source (lifecycle origin, field checklist default, wire-type normalize, …).
func (saf *SpecBasedAutoFixer) attemptFixes(
	fixCtx *AutoFixContext,
	fixKind, fieldName, errorMessage string,
	objMap, fieldMap map[string]any,
) (bool, string) {
	strategies := saf.buildSpecAutoFixStrategies(fixCtx, fixKind, fieldName, errorMessage, objMap, fieldMap)
	for _, strategy := range strategies {
		if !matchesAnyFixKeyword(errorMessage, strategy.keywords) {
			continue
		}
		fixedValue, msg := strategy.tryFix()
		if fixedValue == nil {
			continue
		}
		strPtr, strPtrOk := fixedValue.(*string)
		if strPtrOk && strPtr == nil {
			continue
		}
		when.When(func() bool { return strPtrOk && strPtr != nil }).Then(func() {
			objMap[fieldName] = *strPtr
		}).OrElse(func() {
			objMap[fieldName] = fixedValue
		}).Run()
		return true, msg
	}
	return false, ""
}

func matchesAnyFixKeyword(errorMessage string, keywords []string) bool {
	for _, keyword := range keywords {
		if strings.Contains(errorMessage, keyword) {
			return true
		}
	}
	return false
}

func (saf *SpecBasedAutoFixer) buildSpecAutoFixStrategies(
	fixCtx *AutoFixContext,
	fixKind, fieldName, errorMessage string,
	objMap, fieldMap map[string]any,
) []specAutoFixStrategy {
	return []specAutoFixStrategy{
		{
			keywords: []string{"required", "is required"},
			tryFix: func() (any, string) {
				return resolveMissingRequiredFieldFix(fixKind, fieldName, fieldMap)
			},
		},
		{
			keywords: []string{"type", "invalid type", "datatype"},
			tryFix: func() (any, string) {
				before := objMap[fieldName]
				after := coerceType(fieldName, before, fieldMap, saf.logger)
				if after == nil || reflect.DeepEqual(before, after) {
					return nil, ""
				}
				return after, describeWireTypeNormalization(fieldName, before, after)
			},
		},
		{
			keywords: []string{"invalid value", "not in enum", "must be one of"},
			tryFix: func() (any, string) {
				return resolveEnumValidationFix(fixKind, fieldName, objMap[fieldName], fieldMap)
			},
		},
		{
			keywords: []string{"pattern", "does not match"},
			tryFix: func() (any, string) {
				v := fixPatternViolation(fieldName, objMap[fieldName], fieldMap, saf.logger)
				if v == nil {
					return nil, ""
				}
				return v, fmt.Sprintf("Rewrote field %q to match field validation pattern on %s", fieldName, fixKind)
			},
		},
		{
			keywords: []string{"display_length", "exceeds"},
			tryFix: func() (any, string) {
				logging.Fluent(saf.logger).Debug("Skipping display_length auto-fix - display fields created on the fly for table views").
					String("object_id", fixCtx.Obj.ID).
					String("field", fieldName).
					Log()
				return nil, ""
			},
		},
		{
			keywords: []string{"too short", "minimum length", "requires at least"},
			tryFix: func() (any, string) {
				return saf.resolveMinLengthFix(fixKind, fieldName, errorMessage, objMap[fieldName], fieldMap)
			},
		},
		{
			keywords: []string{"too long", "maximum length", "exceeds maximum"},
			tryFix: func() (any, string) {
				return saf.resolveMaxLengthFix(fixKind, fieldName, errorMessage, objMap[fieldName], fieldMap)
			},
		},
	}
}

func resolveMissingRequiredFieldFix(fixKind, fieldName string, fieldMap map[string]any) (any, string) {
	v, _, detail := resolveRequiredFieldDefault(fixKind, fieldName, fieldMap)
	if v != nil {
		return v, fmt.Sprintf("Added missing required field %q using %s", fieldName, detail)
	}
	if fieldName == "account_id" || fieldName == "created_by" || fieldName == "updated_by" {
		return pkgctx.SystemAccountID,
			fmt.Sprintf("Added missing required field %q using system account attribution (%s)", fieldName, pkgctx.SystemAccountID)
	}
	return nil, ""
}

func resolveEnumValidationFix(fixKind, fieldName string, currentVal any, fieldMap map[string]any) (any, string) {
	if fieldName == objects.FieldKeyStatus {
		// Lifecycle status repairs belong strictly to processInvalidLifecycleStatusIssue;
		// never fall back to spec enum[0] (e.g. "exploring"), which silently regresses valid statuses.
		return nil, ""
	}
	if fieldName == objects.FieldKeyModelTier {
		canonical, changed, ok := normalizeLegacyModelTier(currentVal)
		if !ok || !changed {
			return nil, ""
		}
		return canonical, fmt.Sprintf("Normalized legacy model_tier %q to canonical %q on %s", currentVal, canonical, fixKind)
	}
	v := extractEnumValue(fieldMap)
	if v == nil {
		return nil, ""
	}
	return v, fmt.Sprintf("Set field %q to first allowed enum value %v (field validation on %s)", fieldName, v, fixKind)
}

func (saf *SpecBasedAutoFixer) resolveMinLengthFix(fixKind, fieldName, errorMessage string, currentVal any, fieldMap map[string]any) (any, string) {
	isArray := strings.Contains(errorMessage, "requires at least") && strings.Contains(errorMessage, "items")
	var v any
	if isArray {
		v = padArrayToMinLength(fieldName, currentVal, fieldMap, saf.logger)
	} else {
		v = padToMinLength(fieldName, currentVal, fieldMap, saf.logger)
	}
	if v == nil {
		return nil, ""
	}
	if isArray {
		return v, fmt.Sprintf("Padded array field %q to meet field validation min_items on %s", fieldName, fixKind)
	}
	return v, fmt.Sprintf("Padded field %q to meet field validation min_length on %s", fieldName, fixKind)
}

func (saf *SpecBasedAutoFixer) resolveMaxLengthFix(fixKind, fieldName, errorMessage string, currentVal any, fieldMap map[string]any) (any, string) {
	isArray := strings.Contains(errorMessage, "exceeds maximum") && strings.Contains(errorMessage, "items")
	var v any
	if isArray {
		v = truncateArrayToMaxLength(fieldName, currentVal, fieldMap, saf.logger)
	} else {
		v = truncateToMaxLength(fieldName, currentVal, fieldMap, saf.logger)
	}
	if v == nil {
		return nil, ""
	}
	if isArray {
		return v, fmt.Sprintf("Truncated array field %q to meet field validation max_items on %s", fieldName, fixKind)
	}
	return v, fmt.Sprintf("Truncated field %q to meet field validation max_length on %s", fieldName, fixKind)
}
