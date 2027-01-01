package system

import (
	stdcontext "context"
	"fmt"
	"strings"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/verification"
)

func checkRegistration(obj *parser.ParsedObject, kind string) []Issue {
	return systemcheck.CheckRegistration(obj, kind)
}

func checkLifecycle(obj *parser.ParsedObject, kind string) []Issue {
	return systemcheck.CheckLifecycle(obj, kind)
}

func checkLifecycleWithLoader(obj *parser.ParsedObject, kind string, lifecycleLoader *objects.LifecycleLoader) []Issue {
	return systemcheck.CheckLifecycleWithLoader(obj, kind, lifecycleLoader)
}

func checkInstanceValidation(ctx *cli.Context, stdCtx stdcontext.Context, obj *parser.ParsedObject, kind string) []Issue {
	valCtx, issues := initializeInstanceValidationContext(ctx, stdCtx, obj, kind)
	if valCtx == nil {
		return issues
	}

	result, err := performValidation(valCtx)
	validationIssues := convertValidationResultsToIssues(result, err, obj.ID, kind, valCtx.ObjMap, valCtx.ProjectRoot, valCtx.StorageProvider)

	return validationIssues
}

// checkInstanceValidationWithValidatorAndData validates object instance using provided data map.
// When storageProvider is non-nil (e.g. async check path), it is reused to avoid creating a new
// StorageFactory and FileObjectStorage per object, which was causing extreme memory use (e.g. 17GB+).
func checkInstanceValidationWithValidatorAndData(ctx *cli.Context, stdCtx stdcontext.Context, obj *parser.ParsedObject, kind string, validator validation.Validator, objMap map[string]any, storageProvider storage.ObjectStorageProvider) []Issue {
	isDebugObject := obj.ID == "POL-DEBUG-001"
	logger := logging.GetLoggerFromProfile(ctx.Profile)
	if isDebugObject {
		logDebugValidatorInput(logger, kind, objMap)
	}

	currentState, _ := objMap[objects.FieldKeyStatus].(string)

	projectRoot := ProjectRootOrResolve(ctx.ProjectRoot)
	storage.BindReverseReferenceIndexProjectRoot(projectRoot)
	if storageProvider == nil {
		storageProvider = getStorageProviderForCache(projectRoot)
	}

	validateCtx, options := buildInstanceValidationOptions(stdCtx, projectRoot, currentState, storageProvider)
	result, err := validator.Validate(validateCtx, objMap, kind, options)
	if isDebugObject {
		logDebugValidatorResult(logger, result, err)
	}
	if err != nil {
		return []Issue{{
			Tier:     2,
			Category: "instance_validation",
			Message:  fmt.Sprintf("Instance validation error: %v", err),
		}}
	}

	validationIssues := convertValidationResultsToIssues(result, err, obj.ID, kind, objMap, projectRoot, storageProvider)
	validationIssues = append(validationIssues, checkPostValidationInvariants(obj, kind, currentState, objMap, options)...)
	return validationIssues
}

func logDebugValidatorInput(logger logging.Logger, kind string, objMap map[string]any) {
	logging.Fluent(logger).Info("=== POL-DEBUG-001 DEBUG: VALIDATOR INPUT ===").
		Int("objMap_len", len(objMap)).
		Kind(kind).
		Log()
	if len(objMap) == 0 {
		return
	}
	logDebugObjectMapFields(logger, "Validator input objMap state", objMap, false)
}

func logDebugValidatorResult(logger logging.Logger, result *validation.ValidationResult, err error) {
	if err != nil {
		logging.Fluent(logger).Warn("Validator returned error").WithError(err).Log()
		return
	}
	logging.Fluent(logger).Info("=== POL-DEBUG-001 DEBUG: VALIDATOR RESULT ===").
		Int("errors_count", len(result.Errors)).
		Int("warnings_count", len(result.Warnings)).
		Log()
	for i, validationError := range result.Errors {
		logging.Fluent(logger).Info("Validation error").
			Int("index", i).
			String("field", validationError.Field).
			String("message", validationError.Message).
			String("validation_rule", validationError.Rule).
			Log()
	}
}

func buildInstanceValidationOptions(stdCtx stdcontext.Context, projectRoot, currentState string, storageProvider storage.ObjectStorageProvider) (stdcontext.Context, *validation.ValidationOptions) {
	options := validation.DefaultValidationOptions()
	options.CurrentState = currentState
	lookupProvider := storageProvider
	if hybrid, ok := storageProvider.(*storage.HybridObjectStorage); ok {
		lookupProvider = hybrid.GetPrimary()
	}
	validateCtx := stdCtx
	if validateCtx == nil {
		validateCtx = pkgctx.NewSystemContext()
	}
	sp := storageProvider
	if sp == nil {
		sp = lookupProvider
	}
	if sp != nil {
		storage.BindValidationLookups(options, validateCtx, sp, pkgctx.NewSystemSecurityContext())
	}
	options.ProjectRoot = projectRoot
	fileStorage := extractFileStorage(sp)
	options.IsDraftPlaneOnly = func(id string) bool {
		return storage.IsDraftPlaneOnly(projectRoot, "", id)
	}
	options.IsCASBacked = func(k, id string) bool {
		if fileStorage != nil {
			if cas, casErr := fileStorage.GetContentAddressableStorage(k); casErr == nil && cas != nil {
				if _, hashErr := cas.GetHashForID(id); hashErr != nil {
					return false
				}
				fp, fpErr := cas.GetFilePathForID(id)
				if fpErr != nil {
					return false
				}
				_, statErr := fileutil.Stat(fp)
				return statErr == nil
			}
		}
		return storage.CasBackedObjectID(projectRoot, k, id)
	}
	return validateCtx, options
}

func checkPostValidationInvariants(obj *parser.ParsedObject, kind, currentState string, objMap map[string]any, options *validation.ValidationOptions) []Issue {
	var issues []Issue

	// Invariant: field 'title' must not contain raw YAML markup prefix (e.g. "id:" or "kind:")
	if title, ok := objMap[objects.FieldKeyTitle].(string); ok {
		trimmedTitle := strings.TrimSpace(title)
		if strings.HasPrefix(trimmedTitle, "id:") || strings.HasPrefix(trimmedTitle, "kind:") {
			issues = append(issues, Issue{
				Tier:        1,
				Category:    "instance_validation",
				Message:     fmt.Sprintf("Title contains raw YAML markup prefix: %q", trimmedTitle),
				AutoFixable: false,
			})
		}
	}

	if issue := checkPriorityPlanAllBLIsTerminal(obj.ID, kind, currentState, options); issue != nil {
		issues = append(issues, *issue)
	}
	if issue := checkGroomingPlanWithAdvancedBLIs(obj.ID, kind, currentState, options); issue != nil {
		issues = append(issues, *issue)
	}
	if issue := checkCriteriaTestCaseBinding(obj.ID, kind, currentState, objMap, options); issue != nil {
		issues = append(issues, *issue)
	}
	issues = append(issues, checkRequirementInvariants(obj.ID, kind, currentState, objMap, options)...)
	if issue := checkPlaceholderSkillInstructions(obj.ID, kind, currentState, objMap); issue != nil {
		issues = append(issues, *issue)
	}
	if issue := checkOffMainEvidenceAdvisory(obj.ID, kind, currentState, objMap, options); issue != nil {
		issues = append(issues, *issue)
	}
	return issues
}

func checkOffMainEvidenceAdvisory(objID, kind, currentState string, objMap map[string]any, options *validation.ValidationOptions) *Issue {
	if currentState != objects.ObjectStatusComplete || options == nil {
		return nil
	}
	root := strings.TrimSpace(options.ProjectRoot)
	if root == "" {
		return nil
	}
	form, err := validation.LoadCompletionEvidenceForm(root)
	if err != nil || !form.UsesGit() {
		return nil
	}
	idx, err := gitevidence.GetCachedMainlineIndex(root)
	if err != nil {
		return nil
	}
	switch kind {
	case objects.KindBacklogItem:
		var planObj map[string]any
		if planRef := strings.TrimSpace(objects.GetString(objMap, objects.FieldKeyPriorityPlanRef)); planRef != "" && options.ObjectLookup != nil {
			if p, pErr := options.ObjectLookup(planRef); pErr == nil {
				planObj = p
			}
		}
		in := validation.BuildAuditItemInput(objMap, planObj)
		if adv := idx.AuditSingleItem(in); adv != nil {
			return &Issue{
				Tier:        2,
				Category:    "evidence_integrity",
				Message:     fmt.Sprintf("Completed backlog_item %s has commit_hashes [%s] not reachable from %s or a merged PR (non-blocking advisory)", objID, strings.Join(adv.OffMainSHAs, ", "), adv.DefaultBranch),
				AutoFixable: false,
				FixCommand:  adv.RecoveryHint,
			}
		}
	case objects.KindPriorityPlan:
		if options.DependentsLookup == nil || options.ObjectLookup == nil {
			return nil
		}
		var offItems []string
		var firstHint string
		for _, depID := range options.DependentsLookup(objID) {
			if !strings.HasPrefix(depID, "BLI-") {
				continue
			}
			depObj, dErr := options.ObjectLookup(depID)
			if dErr != nil || depObj == nil {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(objects.GetString(depObj, objects.FieldKeyStatus)), objects.ObjectStatusComplete) {
				continue
			}
			in := validation.BuildAuditItemInput(depObj, objMap)
			if adv := idx.AuditSingleItem(in); adv != nil {
				offItems = append(offItems, fmt.Sprintf("%s [%s]", adv.BLIID, strings.Join(adv.OffMainSHAs, ", ")))
				if firstHint == "" {
					firstHint = adv.RecoveryHint
				}
			}
		}
		if len(offItems) > 0 {
			return &Issue{
				Tier:        2,
				Category:    "evidence_integrity",
				Message:     fmt.Sprintf("Completed priority_plan %s has linked complete BLI(s) with evidence off %s: %s (non-blocking advisory)", objID, idx.DefaultBranch, strings.Join(offItems, "; ")),
				AutoFixable: false,
				FixCommand:  firstHint,
			}
		}
	}
	return nil
}

func checkPlaceholderSkillInstructions(objID, kind, currentState string, objMap map[string]any) *Issue {
	if kind != objects.KindAgentSkill || !objects.IsPlaceholderSkillInstructions(objMap) {
		return nil
	}
	if currentState == objects.ObjectStatusArchived || currentState == "error" {
		return nil
	}
	return &Issue{
		Tier:        2,
		Category:    "instance_validation",
		Message:     fmt.Sprintf("agent_skill %s instructions are only the TODO placeholder; write real instructions before treating this skill as ready", objID),
		AutoFixable: false,
		FixCommand:  paths.CLIUsage("object", "update", objID, "--field", "instructions=<text>"),
	}
}

func checkPriorityPlanAllBLIsTerminal(objID, kind, currentState string, options *validation.ValidationOptions) *Issue {
	if kind != objects.KindPriorityPlan || currentState != objects.ObjectStatusInProgress {
		return nil
	}
	hasBLIs := false
	hasOpenBLIs := false
	totalBLIs := 0
	for _, depID := range options.DependentsLookup(objID) {
		depObj, readErr := options.ObjectLookup(depID)
		if readErr != nil || depObj == nil {
			continue
		}
		depKind, _ := depObj[objects.FieldKeyKind].(string)
		if depKind != objects.KindBacklogItem && !strings.HasPrefix(depID, "BLI-") {
			continue
		}
		hasBLIs = true
		totalBLIs++
		depStatus, _ := depObj[objects.FieldKeyStatus].(string)
		if depStatus != objects.ObjectStatusComplete && depStatus != objects.ObjectStatusArchived {
			hasOpenBLIs = true
			break
		}
	}
	if !hasBLIs || hasOpenBLIs {
		return nil
	}
	return &Issue{
		Tier:        1,
		Category:    "lifecycle",
		Message:     fmt.Sprintf("Priority plan %s is in_progress but all linked backlog items are terminal (%d complete/archived); plan should be transitioned to complete", objID, totalBLIs),
		AutoFixable: false,
		FixCommand:  paths.CLIUsage("object", "promote", objID),
	}
}

func checkGroomingPlanWithAdvancedBLIs(objID, kind, currentState string, options *validation.ValidationOptions) *Issue {
	if kind != objects.KindPriorityPlan || options == nil || options.DependentsLookup == nil || options.ObjectLookup == nil {
		return nil
	}
	drift := lifecycle.InspectGroomingPlanDriftWithLookup(objID, currentState, options.DependentsLookup(objID), options.ObjectLookup)
	if !drift.HasDrift {
		return nil
	}
	if drift.AllTerminal {
		return &Issue{
			Tier:        1,
			Category:    "lifecycle",
			Message:     fmt.Sprintf("Priority plan %s is %s (lifecycle drift) while all %d linked backlog item(s) are already terminal (%s); advance to complete or park", objID, currentState, drift.TotalBLIs, strings.Join(drift.PastPlannedIDs, ", ")),
			AutoFixable: false,
			FixCommand:  paths.CLIUsage("object", "promote", objID, "--to", objects.ObjectStatusComplete),
		}
	}
	return &Issue{
		Tier:        1,
		Category:    "lifecycle",
		Message:     fmt.Sprintf("Priority plan %s is %s (lifecycle drift) while %d linked backlog item(s) are already past planned (%s); advance with promote --to in_progress or park with object park --to archived", objID, currentState, len(drift.PastPlannedIDs), strings.Join(drift.PastPlannedIDs, ", ")),
		AutoFixable: false,
		FixCommand:  paths.CLIUsage("object", "promote", objID, "--to", objects.ObjectStatusInProgress),
	}
}

func checkCriteriaTestCaseBinding(objID, kind, currentState string, objMap map[string]any, options *validation.ValidationOptions) *Issue {
	if kind != objects.KindCriteria ||
		currentState == objects.ObjectStatusArchived ||
		currentState == "rejected" ||
		currentState == objects.ObjectStatusOriginated {
		return nil
	}
	category, _ := objMap[objects.FieldKeyCategory].(string)
	vMethod, _ := objMap["validation_method"].(string)
	if !strings.EqualFold(category, "test") && !strings.EqualFold(vMethod, "automated_test") {
		return nil
	}
	for _, depID := range options.DependentsLookup(objID) {
		if strings.HasPrefix(depID, "TST-") {
			return nil
		}
		if depObj, readErr := options.ObjectLookup(depID); readErr == nil && depObj != nil {
			if depKind, _ := depObj[objects.FieldKeyKind].(string); depKind == objects.KindTestCase {
				return nil
			}
		}
	}
	return &Issue{
		Tier:        1,
		Category:    "traceability",
		Message:     fmt.Sprintf("Test criterion %s has category=%q / validation_method=%q but is not bound to any test_case object", objID, category, vMethod),
		AutoFixable: false,
	}
}

func checkRequirementInvariants(objID, kind, currentState string, objMap map[string]any, options *validation.ValidationOptions) []Issue {
	if kind != objects.KindRequirement {
		return nil
	}
	var issues []Issue
	critRefs := lifecycle.StringRefsFromAny(objMap[objects.FieldKeyCriteriaRefs])

	if (currentState == objects.ObjectStatusActive || currentState == "proposed") && len(critRefs) > 0 {
		if allRequirementCriteriaAndTestsDone(objID, critRefs, options) {
			issues = append(issues, Issue{
				Tier:        1,
				Category:    "lifecycle",
				Message:     fmt.Sprintf("Requirement %s is %s but all criteria and linked test cases are complete; requirement must be transitioned to complete", objID, currentState),
				AutoFixable: false,
				FixCommand:  paths.CLIUsage("object", "promote", objID),
			})
		}
	}

	if currentState != objects.ObjectStatusComplete && currentState != objects.ObjectStatusArchived && currentState != "rejected" && len(critRefs) > 0 {
		if !requirementHasDocumentationCriteria(critRefs, options) {
			issues = append(issues, Issue{
				Tier:        2,
				Category:    "policy_compliance",
				Message:     fmt.Sprintf("Requirement %s does not have a criterion mandating documentation and doc_entry ref (POL-DOC-001)", objID),
				AutoFixable: false,
				FixCommand:  paths.CLIUsage("workflow", "gen-trace-pipeline", objID),
			})
		}
	}
	return issues
}

func allRequirementCriteriaAndTestsDone(objID string, critRefs []string, options *validation.ValidationOptions) bool {
	checker := objects.GetGlobalStatusChecker()
	for _, cid := range critRefs {
		cObj, cErr := options.ObjectLookup(cid)
		if cErr != nil || cObj == nil {
			return false
		}
		cStatus, _ := cObj[objects.FieldKeyStatus].(string)
		if !checker.IsSatisfied(objects.KindCriteria, cStatus) {
			return false
		}
	}
	for _, depID := range options.DependentsLookup(objID) {
		if !strings.HasPrefix(depID, "TST-") {
			continue
		}
		tObj, tErr := options.ObjectLookup(depID)
		if tErr == nil && tObj != nil {
			tStatus, _ := tObj[objects.FieldKeyStatus].(string)
			if tStatus != objects.ObjectStatusComplete && tStatus != objects.ObjectStatusArchived {
				return false
			}
		}
	}
	return true
}

func requirementHasDocumentationCriteria(critRefs []string, options *validation.ValidationOptions) bool {
	for _, cid := range critRefs {
		cObj, cErr := options.ObjectLookup(cid)
		if cErr != nil || cObj == nil {
			continue
		}
		cat, _ := cObj[objects.FieldKeyCategory].(string)
		cTitle, _ := cObj[objects.FieldKeyTitle].(string)
		cDesc, _ := cObj[objects.FieldKeyDescription].(string)
		combined := strings.ToLower(cat + " " + cTitle + " " + cDesc)
		if strings.Contains(combined, "doc_entry") || strings.Contains(combined, "documentation") || strings.Contains(combined, "knowledge base") {
			return true
		}
	}
	return false
}
func checkPolicy(obj *parser.ParsedObject, kind string) []Issue {
	return checkPolicyWithStorage(stdcontext.Background(), nil, obj, nil, kind)
}

func checkPolicyWithStorage(
	ctx stdcontext.Context,
	sp storage.ObjectStorageProvider,
	obj *parser.ParsedObject,
	objMap map[string]any,
	kind string,
) []Issue {
	if sp == nil || obj == nil {
		return nil
	}
	targetMap := objMap
	if targetMap == nil {
		targetMap = map[string]any{
			objects.FieldKeyID:     obj.ID,
			objects.FieldKeyKind:   kind,
			objects.FieldKeyStatus: obj.Status,
		}
	}
	failures := verification.EvaluateAutomatedPolicyOverlays(ctx, pkgctx.NewSystemSecurityContext(), sp, targetMap, kind)
	if len(failures) == 0 {
		return nil
	}
	issues := make([]Issue, 0, len(failures))
	for _, f := range failures {
		tier := 2
		if verification.IsBlockingSeverity(f.Severity) {
			tier = 1
		}
		issues = append(issues, Issue{
			Tier:        tier,
			Category:    "policy_compliance",
			Message:     fmt.Sprintf("Policy %s (%s) overlay %s failed: %s", f.PolicyID, f.Severity, f.OverlayLabel(), strings.TrimSpace(f.Feedback)),
			AutoFixable: false,
		})
	}
	return issues
}
func checkReferencesWithCache(ctx *cli.Context, obj *parser.ParsedObject, kind string, objectIDCache *ObjectIDCache, storageProvider storage.ObjectStorageProvider) []Issue {
	// Get storage provider if not provided (best effort)
	if storageProvider == nil {
		projectRoot := ctx.ProjectRoot
		projectRoot = ProjectRootOrResolve(projectRoot)
		storageProvider = getStorageProviderForCache(projectRoot)
	}

	refCtx := initializeReferenceCheckContext(ctx, obj, kind, storageProvider)

	var issues []Issue
	for fieldName, refValue := range refCtx.RefFields {
		if refValue == nil {
			continue
		}
		fieldIssues := processReferenceField(refCtx, fieldName, refValue, objectIDCache, true)
		issues = append(issues, fieldIssues...)
	}

	return issues
}
func checkDuplicateIDs(_ *cli.Context, objectID, _, filePath string, objectIDCache *ObjectIDCache) []Issue {
	var issues []Issue

	if objectIDCache == nil || objectID == emptyValue {
		return issues
	}

	// Scope to this ID only — never GetEntriesByKind (allocates/copies the whole kind bucket;
	// doc_entry alone is 2k+ entries and contended with async validation under RLock).
	duplicateEntries := objectIDCache.EntriesForID(objectID)
	if len(duplicateEntries) <= 1 {
		return issues
	}

	// Found duplicates - identify which file is the "correct" one
	// Strategy: The file with the most recent mtime is likely the correct one
	// Files with older mtimes or missing required fields are likely stale
	var latestEntry *ObjectIDCacheEntry
	var latestMTime time.Time
	for _, entry := range duplicateEntries {
		if entry.MTime.After(latestMTime) {
			latestMTime = entry.MTime
			latestEntry = entry
		}
	}

	// Check if current file is a duplicate (not the latest)
	if latestEntry != nil && filePath != latestEntry.FilePath {
		issues = append(issues, Issue{
			Tier:        1, // Blocking tier for duplicate-id orphans
			Category:    "registration",
			Message:     paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("Duplicate object ID '%s' detected. This file appears to be a duplicate of '%s' (which is newer). Quarantine via cleanup-duplicates or zqk object delete --unlink-references; never silent auto-delete.", objectID, latestEntry.FilePath)),
			AutoFixable: false,
		})
	}

	return issues
}

// isHashMismatchFixMode checks if we're in a mode where hash mismatches will be fixed
// This is used to determine if we should check objects sequentially to avoid race conditions
//
//nolint:unused // Helper function - reserved for future use

// isInternalKind checks if a kind has visibility: internal in its spec
// Internal kinds include audit_event, change_journal_entry, metrics, etc.

// Helper functions are now in check_impl_helpers.go
// Output functions are now in check_impl_output.go
// Audit buffer functions are now in check_impl_audit_buffer.go
