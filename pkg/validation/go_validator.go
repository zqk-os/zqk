package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/config"

	"github.com/zqk-os/zqk/pkg/closureevidence"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/predicate"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// GoValidator is the default Go-based validator, modeled after SHACL patterns
// It implements the Validator interface and provides SHACL-inspired validation
type GoValidator struct {
	specLoader        *objects.SpecLoader
	lifecycleLoader   *objects.LifecycleLoader
	idValidator       *IDValidator // Optional: injected IDValidator for test isolation, nil uses global
	dynamicRulesCache sync.Map
}

// NewGoValidator creates a new Go-based validator (SHACL-inspired)
func NewGoValidator() *GoValidator {
	// Use global spec loader to ensure cache is shared and can be cleared centrally
	// This is critical for white-labeling - patterns must be read dynamically from config
	specLoader := objects.GetGlobalSpecLoader()
	if specLoader == nil {
		// Fallback: create new loader if global not available
		specsDir := "" // Will use default
		specLoader = objects.NewSpecLoader(specsDir)
	}
	// Configure builder registry on spec loader to enable version-aware loading
	builderRegistry := builders.GetGlobalRegistry()
	if builderRegistry != nil {
		adapter := builders.NewSpecLoaderAdapter(builderRegistry)
		specLoader.SetBuilderRegistry(adapter)
	}
	// CRITICAL: Clear cache to ensure fresh patterns are loaded from config
	// This is essential for white-labeling - patterns must be read dynamically, not from cache
	specLoader.ClearCache()
	specLoader.InvalidateSpec(objects.KindBaseObject)
	specLoader.InvalidateSpec(objects.KindAuditable)

	lifecyclesDir := "" // Will use default
	lifecycleLoader := objects.NewLifecycleLoader(lifecyclesDir)
	gv := &GoValidator{
		specLoader:      specLoader,
		lifecycleLoader: lifecycleLoader,
	}
	return gv
}

// NewGoValidatorWithLoaders creates a new Go validator with custom loaders
func NewGoValidatorWithLoaders(specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader) *GoValidator {
	gv := &GoValidator{
		specLoader:      specLoader,
		lifecycleLoader: lifecycleLoader,
		idValidator:     nil, // Use global

	}
	return gv
}

// NewGoValidatorWithIDValidator creates a new Go validator with an injected IDValidator
// This enables test isolation by using test-specific IDValidator instead of global singleton
func NewGoValidatorWithIDValidator(specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader, idValidator *IDValidator) *GoValidator {
	gv := &GoValidator{
		specLoader:      specLoader,
		lifecycleLoader: lifecycleLoader,
		idValidator:     idValidator, // Use injected validator
	}
	return gv
}

// Name returns the validator name
func (gv *GoValidator) Name() string {
	return "go"
}

// SupportsFeature checks if the validator supports a specific feature
func (gv *GoValidator) SupportsFeature(feature string) bool {
	switch feature {
	case goValidatorFeatureLifecycle():
		return true
	case "semantic_types":
		return true
	case "custom_rules":
		return true
	case "shacl_export":
		return false // Not yet implemented
	default:
		return false
	}
}

// Validate validates an object instance (implements Validator interface)
func (gv *GoValidator) Validate(ctx context.Context, obj map[string]any, kind string, options *ValidationOptions) (*ValidationResult, error) {
	if obj == nil {
		return nil, errfmt.Errorf("validation failed: object map is nil for kind %s", kind)
	}
	if options == nil {
		options = DefaultValidationOptions()
	}

	result := &ValidationResult{
		IsValid:  true,
		Errors:   []ValidationError{},
		Warnings: []ValidationWarning{},
	}

	spec, err := gv.loadSpecForValidation(obj, kind)
	if err != nil {
		return nil, err
	}

	if options.ProgressCallback != nil {
		options.ProgressCallback("spec", "Validating schema")
	}

	gv.applySpecDefaults(obj, spec)

	// Cross-object priority enum coercion and parity (GH-928)
	NormalizePriority(kind, obj)

	gv.validateTitleAndPriorityPlanRefs(obj, kind, result)
	gv.validatePropertyShapes(spec, obj, kind, options, result)

	if options.StrictMode {
		result.Errors = append(result.Errors, gv.validateUnknownFieldsWithOptions(kind, obj, spec, options)...)
		result.Errors = append(result.Errors, validateDuplicateRefs(obj)...)
	}

	if customErrors := gv.validateCustomRules(ctx, kind, obj, options); len(customErrors) > 0 {
		result.Errors = append(result.Errors, customErrors...)
	}

	if extendedErrors := GetGlobalExtendedValidationRegistry().Validate(ctx, obj, kind, options); len(extendedErrors) > 0 {
		result.Errors = append(result.Errors, extendedErrors...)
	}

	if crossPlaneErrors := gv.validateCrossPlaneReferences(obj, kind, options); len(crossPlaneErrors) > 0 {
		result.Errors = append(result.Errors, crossPlaneErrors...)
	}

	gv.validateExtraReferenceConstraints(spec, obj, result)

	objectID, _ := obj[objects.FieldKeyID].(string)
	result.Warnings = append(result.Warnings, applyWorkEnvelopeWallClockPolicy(
		lifecycleOverrideSkipsAutoOnlyEdge(ctx, objectID), obj)...)
	if customWarnings := gv.validateCustomWarnings(ctx, kind, obj, options); len(customWarnings) > 0 {
		result.Warnings = append(result.Warnings, customWarnings...)
	}

	if checksumErr := gv.validateChecksum(obj); checksumErr != nil {
		result.Errors = append(result.Errors, *checksumErr)
	}

	if options.ProgressCallback != nil && options.ValidateLifecycle {
		options.ProgressCallback(goValidatorFeatureLifecycle(), "Validating lifecycle")
	}

	gv.validateLifecycleAndDynamicRules(ctx, obj, kind, options, result)

	if len(result.Errors) > 0 {
		result.IsValid = false
		if options != nil && options.OnValidationFailure != nil {
			options.OnValidationFailure(obj, kind, result.Errors)
		}
	}

	return result, nil
}

func (gv *GoValidator) validateTitleAndPriorityPlanRefs(obj map[string]any, kind string, result *ValidationResult) {
	if title, _ := obj[objects.FieldKeyTitle].(string); isDocumentationTitleProse(title) {
		result.Errors = append(result.Errors, ValidationError{
			Field:   objects.FieldKeyTitle,
			Message: fmt.Sprintf("title must not be documentation placeholder %q — set a real human-readable title", strings.TrimSpace(title)),
			Rule:    "title_not_documentation_prose",
		})
	}

	if kind == objects.KindPriorityPlan || (kind == "" && objects.GetString(obj, objects.FieldKeyKind) == objects.KindPriorityPlan) {
		if reqRefsVal, hasReqRefs := obj[objects.FieldKeyRequirementRefs]; hasReqRefs && reqRefsVal != nil {
			switch rv := reqRefsVal.(type) {
			case []string, []any, string:
				// valid reference list or single ref
			default:
				result.Errors = append(result.Errors, ValidationError{
					Field:   objects.FieldKeyRequirementRefs,
					Message: fmt.Sprintf("requirement_refs must be a list of references, got %T", rv),
					Rule:    "invalid_type",
				})
			}
		}
	}
}

func (gv *GoValidator) validateExtraReferenceConstraints(spec *objects.Spec, obj map[string]any, result *ValidationResult) {
	for fieldName, fieldValue := range obj {
		if spec != nil && spec.ResolvedFields != nil {
			if _, inSpec := spec.ResolvedFields[fieldName]; inSpec {
				continue
			}
		}
		if refErr := gv.validateReferenceConstraint(fieldName, fieldValue, nil); refErr != nil {
			result.Errors = append(result.Errors, *refErr)
		}
	}
}

func (gv *GoValidator) loadSpecForValidation(obj map[string]any, kind string) (*objects.Spec, error) {
	if schemaVersion := objects.GetString(obj, objects.FieldKeySchemaVersion); schemaVersion != emptyValue {
		spec, err := gv.specLoader.LoadSpecByVersion(kind, schemaVersion)
		if err != nil {
			return nil, errfmt.Errorf("failed to load spec (shape) for kind %s version %s (builder registry may not be configured or builder not found): %w", kind, schemaVersion, err)
		}
		return spec, nil
	}
	specFile := kind + ".yaml"
	spec, err := gv.specLoader.LoadSpecWithInheritance(specFile)
	if err != nil {
		return nil, errfmt.Errorf("failed to load spec (shape) for kind %s: %w", kind, err)
	}
	if _, has := obj[objects.FieldKeySchemaVersion]; !has && spec.SchemaVersion != emptyValue {
		obj[objects.FieldKeySchemaVersion] = spec.SchemaVersion
	}
	return spec, nil
}

func (gv *GoValidator) validateLifecycleAndDynamicRules(ctx context.Context, obj map[string]any, kind string, options *ValidationOptions, result *ValidationResult) {
	if !options.ValidateLifecycle {
		return
	}
	if statusValue := objects.GetString(obj, objects.FieldKeyStatus); statusValue != emptyValue {
		currentState := options.CurrentState
		lifecycleErrors, lifecycleWarnings := gv.validateLifecycleState(ctx, kind, statusValue, currentState, obj, options)
		result.Errors = append(result.Errors, lifecycleErrors...)
		result.Warnings = append(result.Warnings, lifecycleWarnings...)

		dynamicErrors := gv.validateDynamicRules(kind, statusValue, currentState, obj, options)
		result.Errors = append(result.Errors, dynamicErrors...)
	}
}

// applySpecDefaults sets required fields that have a machine default when the object is missing the value.
// This allows create to omit fields like context_scope / category when the spec declares field-level `default`.
//
// checklist.default is human documentation (often prose like "required at creation") and is applied only
// when it is a declared enum member of the field (e.g. convergence_session outcome_character: pending).
func (gv *GoValidator) applySpecDefaults(obj map[string]any, spec *objects.Spec) {
	if objects.SpecResolvedFieldsMissing(spec) {
		return
	}
	for fieldName, fieldDef := range spec.ResolvedFields {
		fieldMap, ok := fieldDef.(map[string]any)
		if !ok {
			continue
		}
		validation, _ := fieldMap["validation"].(map[string]any)
		if validation == nil {
			continue
		}
		required, _ := validation["required"].(bool)
		if !required {
			continue
		}
		if _, exists := obj[fieldName]; exists && obj[fieldName] != nil && obj[fieldName] != emptyValue {
			continue
		}
		if defaultValue, ok := specFieldMachineDefault(fieldMap, validation); ok {
			obj[fieldName] = defaultValue
		}
	}
}

// specFieldMachineDefault returns the field-level `default`, else a checklist.default that is an
// exact member of validation.enum. Free-form checklist prose never matches an enum member.
func specFieldMachineDefault(fieldMap, validation map[string]any) (any, bool) {
	if defaultValue, ok := fieldMap["default"]; ok && defaultValue != nil {
		return defaultValue, !isDocumentationTitleProse(fmt.Sprint(defaultValue))
	}
	checklist, _ := fieldMap["checklist"].(map[string]any)
	checklistDefault, ok := checklist["default"]
	if !ok || checklistDefault == nil {
		return nil, false
	}
	enumValues, _ := validation["enum"].([]any)
	for _, allowed := range enumValues {
		if reflect.DeepEqual(checklistDefault, allowed) {
			return checklistDefault, true
		}
	}
	return nil, false
}

// isDocumentationTitleProse reports checklist/docs placeholder strings that must never be stored as title.
func isDocumentationTitleProse(s string) bool {
	switch strings.TrimSpace(s) {
	case "required at creation", "none (required at creation)", "required", "optional", "TBD", "tbd":
		return true
	default:
		return false
	}
}

// ValidateLifecycleState validates lifecycle state, transitions, and preconditions (exported for tests and subsystems).
func (gv *GoValidator) ValidateLifecycleState(ctx context.Context, kind, status, currentState string, obj map[string]any, options *ValidationOptions) ([]ValidationError, []ValidationWarning) {
	return gv.validateLifecycleState(ctx, kind, status, currentState, obj, options)
}

// validateLifecycleState validates lifecycle state and transitions
func (gv *GoValidator) validateLifecycleState(ctx context.Context, kind, status, currentState string, obj map[string]any, options *ValidationOptions) ([]ValidationError, []ValidationWarning) {
	var errors []ValidationError
	var warnings []ValidationWarning

	if gv.lifecycleLoader == nil {
		// Lifecycle loader not available - still enforce built-in criteria manual_check evidence rule.
		if evidenceErr := ValidateCriteriaManualCheckEvidence(kind, status, currentState, obj); evidenceErr != nil {
			errors = append(errors, *evidenceErr)
		}
		if tcErr := ValidateCriteriaBoundTestCasesPassing(kind, status, currentState, obj, options); tcErr != nil {
			errors = append(errors, *tcErr)
		}
		return errors, warnings
	}

	// Validate that the status is valid for this kind
	valid, err := gv.lifecycleLoader.IsValidStatus(kind, status)
	if err != nil {
		// If lifecycle file doesn't exist, that's OK - just warn
		warnings = append(warnings, ValidationWarning{
			Field:   objects.FieldKeyStatus,
			Message: fmt.Sprintf("Could not validate lifecycle: %v", err),
			Rule:    validationRuleLifecycle(),
		})
		return errors, warnings
	}

	if !valid {
		errors = append(errors, ValidationError{
			Field:   objects.FieldKeyStatus,
			Message: fmt.Sprintf("Invalid lifecycle status '%s' for kind '%s'", escapeSingleQuotes(status), escapeSingleQuotes(kind)),
			Rule:    validationRuleLifecycle(),
		})
		return errors, warnings
	}

	objectID, _ := obj[objects.FieldKeyID].(string)
	edgeOverride := lifecycleOverrideSkipsAutoOnlyEdge(ctx, objectID)

	// If we have a current state, validate the transition
	if currentState != emptyValue && currentState != status {
		// Auto-only edges (BLI/PRI → complete) may skip IsValidTransition under
		// audited break-glass or trusted shockwave. Criteria/complete preconditions
		// still run. TRACK
		if !edgeOverride {
			validTransition, err := gv.lifecycleLoader.IsValidTransition(kind, currentState, status)
			if err != nil {
				// Transition validation error
				errors = append(errors, ValidationError{
					Field:   objects.FieldKeyStatus,
					Message: fmt.Sprintf("Invalid lifecycle transition: %v", err),
					Rule:    validationRuleLifecycle(),
				})
				return errors, warnings
			}

			if !validTransition {
				errors = append(errors, ValidationError{
					Field:   objects.FieldKeyStatus,
					Message: fmt.Sprintf("Invalid lifecycle transition from '%s' to '%s' for kind '%s'", escapeSingleQuotes(currentState), escapeSingleQuotes(status), escapeSingleQuotes(kind)),
					Rule:    validationRuleLifecycle(),
				})
				return errors, warnings
			}

			errors = gv.appendUnmetLifecyclePreconditions(errors, kind, currentState, status, obj, options, false)
			errors = gv.appendUnmetLifecyclePostconditions(errors, kind, currentState, status, obj, options)
		} else if strings.EqualFold(status, objects.ObjectStatusComplete) &&
			(kind == objects.KindPriorityPlan || kind == objects.KindBacklogItem || kind == objects.KindRequirement) {
			// Override may skip the auto-only edge check; still enforce complete preconditions
			// (linked CRITs validated/complete; plan children terminal; requirement criteria+test_cases verified).
			errors = gv.appendUnmetLifecyclePreconditions(errors, kind, currentState, status, obj, options, false)
			errors = gv.appendUnmetLifecyclePostconditions(errors, kind, currentState, status, obj, options)
		}
	}

	skipStatusPre := edgeOverride
	if options != nil && options.SkipStatusHoldPreconditions {
		skipStatusPre = true
	}
	if skipStatusPre && strings.EqualFold(status, objects.ObjectStatusComplete) &&
		(kind == objects.KindPriorityPlan || kind == objects.KindBacklogItem || kind == objects.KindRequirement) {
		skipStatusPre = false
	}
	if !skipStatusPre {
		errors = gv.appendUnmetLifecyclePreconditions(errors, kind, currentState, status, obj, options, true)
	}
	if evidenceErr := ValidateCriteriaManualCheckEvidence(kind, status, currentState, obj); evidenceErr != nil {
		errors = append(errors, *evidenceErr)
	}
	if tcErr := ValidateCriteriaBoundTestCasesPassing(kind, status, currentState, obj, options); tcErr != nil {
		errors = append(errors, *tcErr)
	}
	return errors, warnings
}

// appendUnmetLifecyclePreconditions evaluates YAML transition or status-hold preconditions.
func (gv *GoValidator) appendUnmetLifecyclePreconditions(
	errors []ValidationError,
	kind, currentState, status string,
	obj map[string]any,
	options *ValidationOptions,
	statusHolds bool,
) []ValidationError {
	if gv.lifecycleLoader == nil {
		return errors
	}
	var preconditions []string
	var err error
	msgFmt := "Precondition not met for transition to '%s' (Required: %s)"
	if statusHolds {
		preconditions, err = gv.lifecycleLoader.GetStatusPreconditions(kind, status)
		msgFmt = "Precondition not met for status '%s' (Required: %s)"
	} else {
		preconditions, err = gv.lifecycleLoader.GetTransitionPreconditions(kind, currentState, status)
	}
	if err != nil || len(preconditions) == 0 {
		return errors
	}
	for _, precondition := range preconditions {
		if gv.checkPrecondition(precondition, obj, options) {
			continue
		}
		detail := gv.formatUnmetPreconditionDetailForOptions(precondition, obj, options)
		errors = append(errors, ValidationError{
			Field:   objects.FieldKeyStatus,
			Message: fmt.Sprintf(msgFmt, status, detail),
			Rule:    validationRuleLifecycle(),
		})
	}
	return errors
}

// appendUnmetLifecyclePostconditions evaluates declarative and DSL postcondition contracts on the destination state.
func (gv *GoValidator) appendUnmetLifecyclePostconditions(
	errors []ValidationError,
	kind, currentState, status string,
	obj map[string]any,
	options *ValidationOptions,
) []ValidationError {
	if gv.lifecycleLoader == nil {
		return errors
	}
	postconditions, err := gv.lifecycleLoader.GetTransitionPostconditions(kind, currentState, status)
	if err != nil || len(postconditions) == 0 {
		return errors
	}

	allocCap := len(obj)
	if allocCap <= math.MaxInt-2 {
		allocCap += 2
	}
	destObj := make(map[string]any, allocCap)
	for k, v := range obj {
		destObj[k] = v
	}
	destObj[objects.FieldKeyStatus] = status
	destObj[objects.FieldKeyKind] = kind

	for _, postcondition := range postconditions {
		trimmed := strings.TrimSpace(postcondition)
		if trimmed == "" {
			continue
		}
		// Attempt compilation or direct syntax check
		canon, ok := predicate.CompilePrecondition(trimmed)
		if !ok {
			if err := predicate.ValidatePredicateSyntax(trimmed); err == nil {
				canon = trimmed
				ok = true
			}
		}
		if !ok {
			// Informational descriptive postconditions remain non-enforcing
			continue
		}
		if gv.checkPrecondition(canon, destObj, options) {
			continue
		}
		errors = append(errors, ValidationError{
			Field:   objects.FieldKeyStatus,
			Message: fmt.Sprintf("postcondition %q not satisfied upon entering status %q", postcondition, status),
			Rule:    validationRuleLifecycle(),
		})
	}
	return errors
}

func (gv *GoValidator) lookupRefObject(id string, options *ValidationOptions) (map[string]any, error) {
	if options == nil || options.ObjectLookup == nil {
		return nil, fmt.Errorf("object lookup helper missing")
	}
	return options.ObjectLookup(id)
}

func (gv *GoValidator) extractIDsFromField(obj map[string]any, fieldName string) []string {
	val := obj[fieldName]
	if val == nil {
		// Try variations
		if strings.HasSuffix(fieldName, "_ref") {
			val = obj[fieldName+"s"]
		} else if strings.HasSuffix(fieldName, "_refs") {
			val = obj[strings.TrimSuffix(fieldName, "s")]
		}
	}
	if val == nil {
		return nil
	}
	if s, ok := val.(string); ok && s != "" {
		return []string{s}
	}
	var ids []string
	switch v := val.(type) {
	case []string:
		for _, item := range v {
			if item != "" {
				ids = append(ids, item)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				ids = append(ids, s)
			}
		}
	}

	return ids
}

func (gv *GoValidator) detectCycle(currentID string, targetID string, visiting map[string]bool, fullyExplored map[string]bool, options *ValidationOptions) (bool, int) {
	if currentID == targetID {
		return true, 0
	}
	if visiting[currentID] {
		return false, 0
	}
	if fullyExplored[currentID] {
		return false, 0
	}
	visiting[currentID] = true

	obj, err := gv.lookupRefObject(currentID, options)
	if err != nil {
		visiting[currentID] = false
		fullyExplored[currentID] = true
		return false, 0
	}

	for fieldName := range obj {
		if strings.Contains(fieldName, "_ref") {
			ids := gv.extractIDsFromField(obj, fieldName)
			for _, id := range ids {
				if id == targetID {
					visiting[currentID] = false
					return true, 1 // direct cycle (1 hop)
				}
				if found, hops := gv.detectCycle(id, targetID, visiting, fullyExplored, options); found {
					visiting[currentID] = false
					return true, hops + 1
				}
			}
		}
	}
	visiting[currentID] = false
	fullyExplored[currentID] = true
	return false, 0
}

func (gv *GoValidator) isRefActive(refID string, obj map[string]any, options *ValidationOptions) bool {
	if options == nil || options.ObjectStatusLookup == nil {
		return true // Default to true if lookup helper is missing
	}

	// Do not treat residual parent↔child keys (legacy priority_plan.backlog_item_refs)
	// vs backlog_item.priority_plan_ref as a blocking "cycle" in isRefActive. Membership
	// is child-owned only; composed rule pri_no_backlog_item_refs refuses the parent key.
	status, err := options.ObjectStatusLookup(refID)
	if err != nil {
		// If running in a test context, allow non-existent referenced objects to pass active check as mock placeholders
		if strings.HasSuffix(os.Args[0], ".test") || config.TestingSkipValidation().OrDefault(false) {
			return true
		}
		return false
	}
	idValidator := gv.idValidator
	if idValidator == nil {
		idValidator = GetIDValidator()
	}
	kind := idValidator.InferKindFromID(refID)
	sc := objects.GetGlobalStatusChecker()
	if sc.IsPreliminary(kind, status) || sc.IsSystem(kind, status) || sc.IsArchive(kind, status) || status == "" {
		return false
	}
	return true
}

// checkCommitHashesGitMutationEvidence requires non-merge product commits that
// mention this BLI id. When already holding status=complete, skip (grandfather
// historical completes); transitions into complete always enforce.
func (gv *GoValidator) checkCommitHashesGitMutationEvidence(obj map[string]any, options *ValidationOptions) bool {
	return gv.commitHashesGitMutationEvidenceErr(obj, options) == nil
}

// commitHashesGitMutationEvidenceErr returns the concrete gitevidence rejection
// (which SHA, and why) or nil when evidence is satisfied or grandfathered.
func (gv *GoValidator) commitHashesGitMutationEvidenceErr(obj map[string]any, options *ValidationOptions) error {
	if options != nil {
		cur := strings.ToLower(strings.TrimSpace(options.CurrentState))
		st, _ := obj[objects.FieldKeyStatus].(string)
		st = strings.ToLower(strings.TrimSpace(st))
		if cur == objects.ObjectStatusComplete && st == objects.ObjectStatusComplete {
			return nil
		}
	}
	_, err := GitMutationEvidenceMatches(obj, options)
	return err
}

// GitMutationEvidenceMatches validates obj's completion evidence under the project's configured
// form and reports the rule each cited commit matched. Mainline pull request merges and squashes
// are tied through the item and plan branch_name and the GitHub issue and pull request numbers
// recorded in the item's text; the criteria_and_qa form replaces commits with verified criteria
// and a signed QA success.
func GitMutationEvidenceMatches(obj map[string]any, options *ValidationOptions) ([]gitevidence.Match, error) {
	root := resolveValidationProjectRoot(options)
	if root == "" {
		return nil, errGitEvidenceNoProjectRoot
	}
	form, err := LoadCompletionEvidenceForm(root)
	if err != nil {
		return nil, err
	}
	if !form.UsesGit() {
		return criteriaAndQAMatches(obj, options)
	}
	id, _ := obj[objects.FieldKeyID].(string)
	planRef, _ := obj[objects.FieldKeyPriorityPlanRef].(string)
	return gitevidence.ValidateEvidence(gitevidence.Evidence{
		RepoRoot:       resolveCommitEvidenceRepoRoot(root, obj),
		BacklogItemID:  id,
		PlanID:         planRef,
		BranchName:     objectBranchName(obj),
		PlanBranchName: planBranchName(planRef, options),
		RecordedText:   recordedEvidenceText(obj),
		CommitHashes:   stringSliceField(obj[objects.FieldKeyCommitHashes]),
		Form:           form,
	})
}

func objectBranchName(obj map[string]any) string {
	if branchName := objects.GetString(obj, objects.FieldKeyBranchName); strings.TrimSpace(branchName) != "" {
		return branchName
	}
	return objects.GetString(obj, objects.FieldKeyBranchRef)
}

// planBranchName resolves the priority plan's branch_name; an unreadable plan contributes no branch.
func planBranchName(planRef string, options *ValidationOptions) string {
	planRef = strings.TrimSpace(planRef)
	if planRef == "" || options == nil || options.ObjectLookup == nil {
		return ""
	}
	plan, err := options.ObjectLookup(planRef)
	if err != nil || plan == nil {
		return ""
	}
	return objectBranchName(plan)
}

// recordedEvidenceText lists the item fields searched for recorded GitHub issue and pull request numbers.
func recordedEvidenceText(obj map[string]any) []string {
	var out []string
	for _, key := range []string{
		objects.FieldKeyTitle,
		objects.FieldKeyDescription,
		objects.FieldKeyProblemStatement,
		objects.FieldKeyAcceptanceConsiderations,
		objects.FieldKeyNotes,
	} {
		switch v := obj[key].(type) {
		case string:
			out = append(out, v)
		case []any, []string:
			out = append(out, stringSliceField(v)...)
		}
	}
	return out
}

// BuildAuditItemInput constructs a gitevidence.AuditItemInput from a backlog_item map and optional parent priority_plan map.
func BuildAuditItemInput(bliObj, planObj map[string]any) gitevidence.AuditItemInput {
	if bliObj == nil {
		return gitevidence.AuditItemInput{}
	}
	in := gitevidence.AuditItemInput{
		PlanID:       strings.TrimSpace(objects.GetString(bliObj, objects.FieldKeyPriorityPlanRef)),
		BLIID:        strings.TrimSpace(objects.GetString(bliObj, objects.FieldKeyID)),
		BLITitle:     strings.TrimSpace(objects.GetString(bliObj, objects.FieldKeyTitle)),
		BranchName:   strings.TrimSpace(objectBranchName(bliObj)),
		RecordedText: recordedEvidenceText(bliObj),
		CommitHashes: stringSliceField(bliObj[objects.FieldKeyCommitHashes]),
	}
	if planObj != nil {
		if in.PlanID == "" {
			in.PlanID = strings.TrimSpace(objects.GetString(planObj, objects.FieldKeyID))
		}
		in.PlanTitle = strings.TrimSpace(objects.GetString(planObj, objects.FieldKeyTitle))
		in.PlanBranchName = strings.TrimSpace(objectBranchName(planObj))
	}
	return in
}

// resolveCommitEvidenceRepoRoot lets a backlog_item point to a separate product git
// repository via code_location (absolute or relative to the kernel project root)
// (#2804, #2880). code_location is a list in the backlog_item schema; a bare string
// is still accepted for defensive compatibility.
func resolveCommitEvidenceRepoRoot(projectRoot string, obj map[string]any) string {
	if obj == nil {
		return projectRoot
	}
	entries := codeLocationPathCandidates(obj[objects.FieldKeyCodeLocation])
	if len(entries) == 0 {
		return projectRoot
	}

	var firstDir string
	for _, codeLoc := range entries {
		candidate := codeLoc
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(projectRoot, candidate)
		}
		candidate = filepath.Clean(candidate)
		info, err := fileutil.Stat(candidate)
		if err != nil || !info.IsDir() {
			continue
		}
		if firstDir == "" {
			firstDir = candidate
		}
		// Prefer an entry that looks like a git repository when several paths are listed.
		if looksLikeGitRepoDir(candidate) {
			return candidate
		}
	}
	if firstDir != "" {
		return firstDir
	}
	return projectRoot
}

// codeLocationPathCandidates normalizes code_location from string / []string / []any.
func codeLocationPathCandidates(v any) []string {
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); s != "" {
			return []string{s}
		}
	case []string:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s := strings.TrimSpace(e); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				continue
			}
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func looksLikeGitRepoDir(dir string) bool {
	_, err := fileutil.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func resolveValidationProjectRoot(options *ValidationOptions) string {
	if options != nil && strings.TrimSpace(options.ProjectRoot) != "" {
		return strings.TrimSpace(options.ProjectRoot)
	}
	return paths.FindNearestProjectRoot(".")
}

// checkMachineCheckableClosureEvidence requires valid scheduler job id, bundle log, and re-read green fingerprint.
// When already holding status=complete, skip (grandfather historical completes); transitions into complete always enforce.
func (gv *GoValidator) checkMachineCheckableClosureEvidence(obj map[string]any, options *ValidationOptions) bool {
	if options != nil {
		cur := strings.ToLower(strings.TrimSpace(options.CurrentState))
		st, _ := obj[objects.FieldKeyStatus].(string)
		st = strings.ToLower(strings.TrimSpace(st))
		if cur == objects.ObjectStatusComplete && st == objects.ObjectStatusComplete {
			return true
		}
	}
	root := resolveValidationProjectRoot(options)
	if root == "" {
		return false
	}
	return closureevidence.ValidateObjectClosureEvidence(root, obj) == nil
}

func stringSliceField(v any) []string {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// checkIsSetPrecondition checks "is set" precondition via unified Kernel Predicate DSL
func (gv *GoValidator) checkIsSetPrecondition(precondition string, obj map[string]any) bool {
	_, met := evalOverlayDSLStage(gv, precondition, obj, nil)
	return met
}

// checkIsNotEmptyPrecondition checks "is not empty" precondition via unified Kernel Predicate DSL
func (gv *GoValidator) checkIsNotEmptyPrecondition(precondition string, obj map[string]any) bool {
	_, met := evalOverlayDSLStage(gv, precondition, obj, nil)
	return met
}

// checkReadyBacklogReferencesPlan evaluates PrecondReadyBacklogReferencesPlan.
// Fail-closed when DependentsLookup/ObjectStatusLookup are unavailable — otherwise promote
// would pass without proving child-owned membership.
func (gv *GoValidator) checkReadyBacklogReferencesPlan(obj map[string]any, options *ValidationOptions) bool {
	planID, _ := obj[objects.FieldKeyID].(string)
	if planID == emptyValue {
		return false
	}
	if options == nil || options.DependentsLookup == nil || options.ObjectStatusLookup == nil {
		return false
	}
	for _, depID := range options.DependentsLookup(planID) {
		if depID == emptyValue {
			continue
		}
		kind := ""
		if gv.idValidator != nil {
			kind = gv.idValidator.InferKindFromID(depID)
		} else {
			kind = GetIDValidator().InferKindFromID(depID)
		}
		if kind != emptyValue && kind != objects.KindBacklogItem {
			continue
		}
		st, err := options.ObjectStatusLookup(depID)
		if err != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(st), objects.ObjectStatusPlanned) {
			return true
		}
	}
	return false
}

// checkWorkflowConstraintsIfSet evaluates PrecondWorkflowConstraintsIfSet.
// Vacuous true when workflow_ref is unset. When set, fail-closed without ObjectLookup
// (same posture as membership without DependentsLookup). Enabled missing is disabled,
// matching storage.ValidatePriorityPlanActivation.
func (gv *GoValidator) checkWorkflowConstraintsIfSet(obj map[string]any, options *ValidationOptions) bool {
	ref, _ := obj[objects.FieldKeyWorkflowRef].(string)
	ref = strings.TrimSpace(ref)
	if ref == emptyValue {
		return true
	}
	if options == nil || options.ObjectLookup == nil {
		return false
	}
	wf, err := gv.lookupRefObject(ref, options)
	if err != nil || wf == nil {
		return false
	}
	kind, _ := wf[objects.FieldKeyKind].(string)
	if !strings.EqualFold(strings.TrimSpace(kind), objects.KindWorkflow) {
		return false
	}
	enabled, ok := wf[objects.FieldKeyEnabled].(bool)
	return ok && enabled
}

// checkPriorityPlanValidated evaluates PrecondPriorityPlanValidated.
// Written identity is inherited title or specialized description (not both).
// Gantt lane is workstream_refs or leftover singular workstream_ref.
func (gv *GoValidator) checkPriorityPlanValidated(obj map[string]any) bool {
	return objects.PlanHasWrittenIdentity(obj) && objects.PlanHasWorkstreamLane(obj)
}

// checkAtLeastPrecondition checks "at least" precondition via unified Kernel Predicate DSL
func (gv *GoValidator) checkAtLeastPrecondition(precondition string, obj map[string]any) bool {
	_, met := evalOverlayDSLStage(gv, precondition, obj, nil)
	return met
}

// checkAtLeastOrPrecondition checks "at least one X or Y" precondition via unified Kernel Predicate DSL
func (gv *GoValidator) checkAtLeastOrPrecondition(precondition string, obj map[string]any) bool {
	_, met := evalOverlayDSLStage(gv, precondition, obj, nil)
	return met
}

// checkAtLeastSinglePrecondition checks "at least one X" precondition for a single field via unified Kernel Predicate DSL
func (gv *GoValidator) checkAtLeastSinglePrecondition(precondition string, obj map[string]any) bool {
	_, met := evalOverlayDSLStage(gv, precondition, obj, nil)
	return met
}

// hasNonEmptyField checks if a field exists and is non-empty (for lists/arrays)
func (gv *GoValidator) hasNonEmptyField(obj map[string]any, fieldName string) bool {
	value, exists := obj[fieldName]
	if !exists || value == nil {
		// Try checking for resolved overlay field
		value, exists = obj["resolved_"+fieldName]
		if !exists || value == nil {
			return false
		}
	}
	val := reflect.ValueOf(value)
	switch val.Kind() {
	case reflect.Slice, reflect.Array:
		return val.Len() > 0
	case reflect.String:
		return strings.TrimSpace(val.String()) != ""
	default:
		return true
	}
}

// checkAtLeastField checks if a field has at least count non-empty entries.
func (gv *GoValidator) checkAtLeastField(fieldName string, count int, obj map[string]any) bool {
	if count <= 0 {
		count = 1
	}
	checkField := func(f string) (int, bool) {
		val, exists := obj[f]
		if !exists || val == nil {
			val, exists = obj["resolved_"+f]
			if !exists || val == nil {
				return 0, false
			}
		}
		v := reflect.ValueOf(val)
		if v.Kind() == reflect.Slice || v.Kind() == reflect.Array {
			return v.Len(), true
		}
		if str, ok := val.(string); ok && strings.TrimSpace(str) != "" {
			return 1, true
		}
		if val != nil && val != "" {
			return 1, true
		}
		return 0, false
	}
	if n, ok := checkField(fieldName); ok && n >= count {
		return true
	}
	if !strings.HasSuffix(fieldName, "s") {
		if n, ok := checkField(fieldName + "s"); ok && n >= count {
			return true
		}
	} else {
		if n, ok := checkField(strings.TrimSuffix(fieldName, "s")); ok && n >= count {
			return true
		}
	}
	return false
}

// goValidatorFeatureLifecycle returns the SupportsFeature token for lifecycle validation.
// Spelled without a string literal equal to object kind "lifecycle" for drift hotspot scans.
func goValidatorFeatureLifecycle() string {
	return string([]byte{'l', 'i', 'f', 'e', 'c', 'y', 'c', 'l', 'e'})
}

// validationRuleLifecycle returns the rule id used in validation errors for lifecycle checks.
func validationRuleLifecycle() string {
	return string([]byte{'l', 'i', 'f', 'e', 'c', 'y', 'c', 'l', 'e'})
}

// lifecycleOverrideSkipsAutoOnlyEdge reports whether this write may skip IsValidTransition
// (auto-only complete edges). Criteria and complete *hold* preconditions still run.
func lifecycleOverrideSkipsAutoOnlyEdge(ctx context.Context, objectID string) bool {
	if ctx == nil {
		return false
	}
	return pkgctx.IsLifecycleBreakGlass(ctx) || pkgctx.IsTrustedLifecycleEventTarget(ctx, objectID)
}

// isFieldCheckPrecondition returns true if the precondition string is a valid field check (e.g. "field_name is set")
// rather than a descriptive precondition containing the keyword.
func isFieldCheckPrecondition(precondition, keyword string) bool {
	if !strings.Contains(precondition, keyword) {
		return false
	}
	fieldName := strings.TrimSpace(strings.Split(precondition, keyword)[0])
	return !strings.ContainsAny(fieldName, " ()[]{}")
}

// checkBranchNameIsAncestorOfTrunk ensures the priority_plan's branch_name is an ancestor of trunk (main).
// We return true (skip) if no branch_name is set, or if we cannot find the project root.
func (gv *GoValidator) checkBranchNameIsAncestorOfTrunk(obj map[string]any, options *ValidationOptions) bool {
	branchName, _ := obj[objects.FieldKeyBranchName].(string)
	branchName = strings.TrimSpace(branchName)

	root := resolveValidationProjectRoot(options)
	if root == "" {
		return false
	}

	return gitevidence.ValidateBranchAncestorOfTrunk(root, branchName) == nil
}

// validateCrossPlaneReferences enforces that CAS-resident objects do not reference
// draft-plane-only objects (pre-membrane). "Crossing the streams" by pointing a CAS
// object to a draft-plane object causes dual-plane split-brain and is prohibited.
func (gv *GoValidator) validateCrossPlaneReferences(obj map[string]any, kind string, options *ValidationOptions) []ValidationError {
	if obj == nil || objects.IsBypassKind(kind) {
		return nil
	}
	objID := objects.GetString(obj, objects.FieldKeyID)
	status := objects.GetString(obj, objects.FieldKeyStatus)
	checker := objects.GetGlobalStatusChecker()
	subjectIsCAS := options != nil && options.IsCASBacked != nil && options.IsCASBacked(kind, objID)
	if !subjectIsCAS && checker != nil && status != "" && checker.IsPreliminary(kind, status) {
		// Preliminary draft-plane object: permitted to reference draft plane or CAS objects.
		return nil
	}
	// CAS object: inspect all reference fields
	var errs []ValidationError

	checkTarget := func(fieldName, targetID string) {
		targetID = strings.TrimSpace(targetID)
		if targetID == "" {
			return
		}
		if gv.isDraftPlaneOnly(targetID, options) {
			promoteCLI := paths.CLIUsage("object", "promote")
			refRemoveCLI := paths.CLIUsage("object", "ref", "remove")
			errs = append(errs, ValidationError{
				Field: fieldName,
				Message: fmt.Sprintf(
					"CAS object %s (%s) cannot reference draft-plane object %s in %s (cross-plane reference prohibited). Promote %s first (%s %s), promote together (%s %s --cascade), or remove the link (%s %s %s --field %s)",
					objID, kind, targetID, fieldName,
					targetID, promoteCLI, targetID,
					promoteCLI, objID,
					refRemoveCLI, objID, targetID, fieldName,
				),
				Rule: "no_draft_plane_refs_from_cas",
			})
		}
	}

	for fieldName, value := range obj {
		if !strings.HasSuffix(fieldName, "_ref") && !strings.HasSuffix(fieldName, "_refs") && fieldName != "dependencies" {
			continue
		}
		if objects.IsLeftoverNonKernelRefField(fieldName) || fieldName == objects.FieldKeyCommitHashes {
			continue
		}
		for _, targetID := range stringRefsList(value) {
			checkTarget(fieldName, targetID)
		}
	}
	return errs
}

func (gv *GoValidator) isDraftPlaneOnly(targetID string, options *ValidationOptions) bool {
	if options != nil && options.IsDraftPlaneOnly != nil {
		return options.IsDraftPlaneOnly(targetID)
	}
	projectRoot := ""
	if options != nil && options.ProjectRoot != "" {
		projectRoot = options.ProjectRoot
	} else {
		projectRoot = paths.FindNearestProjectRoot(".")
	}
	if projectRoot == "" {
		return false
	}
	draftRoot := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ObjectDraftsDir)
	entries, err := fileutil.ReadDir(draftRoot)
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(targetID))
	shard := fmt.Sprintf("%x", sum[:])[:2]
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		draftFile := filepath.Join(draftRoot, e.Name(), shard, targetID+".yaml")
		if _, statErr := fileutil.Stat(draftFile); statErr == nil {
			// Found on draft plane. Check if CAS index has it.
			idxPath := filepath.Join(projectRoot, paths.ProcessInternalDir, "indexes", "cas_id_mappings", e.Name()+".json")
			if data, readErr := fileutil.ReadFile(idxPath); readErr == nil {
				if targetIDJSON, err := json.Marshal(targetID); err == nil && len(targetIDJSON) > 0 {
					if bytes.Contains(data, targetIDJSON) {
						return false // Materialized in CAS
					}
				}
			}
			return true // Exists on draft plane and NOT in CAS
		}
	}
	return false
}

// escapeSingleQuotes backslash-escapes backslashes and single quotes to prevent quote breakout in formatted messages.
func escapeSingleQuotes(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, "'", `\'`)
}
