// Package lifecycle: helpers to emit criterion_satisfied when remaining-open drains (and other criteria).

package lifecycle

import (
	"context"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// backlogItemTerminalStatuses was a package var listing complete, archived, and rejected. Only the
// first two are backlog_item statuses; rejected is a status_mapping alias for archived, so it never
// matched anything read back from storage. isBacklogItemTerminalStatus answers the same question
// from the lifecycle role.

// StorageProviderForCriterion is an alias for StorageProvider for backwards compatibility.
type StorageProviderForCriterion = StorageProvider

func appendAndSyncCriterionSatisfied(projectRoot, criterion string, scope map[string]string) {
	wal, err := GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return
	}
	if appendErr := AppendCriterionSatisfied(wal, criterion, scope); appendErr != nil {
		logging.LogSwallowedError(appendErr)
	}
	if syncErr := wal.Sync(); syncErr != nil {
		logging.LogSwallowedError(syncErr)
	}
}

func completeObjectWithUpdatesAndEmitShockwaves(ctx context.Context, provider storage.ObjectStorageProvider, projectRoot, kind, id, oldStatus, reason string, extraUpdates map[string]any) (map[string]any, bool) {
	secCtx := pkgctx.NewSystemSecurityContext()
	trustedCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.WithAllowCoreObjectDelete(ctx), reason)
	updates := map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete}
	for k, v := range extraUpdates {
		updates[k] = v
	}
	if updateErr := provider.Update(trustedCtx, secCtx, id, updates); updateErr != nil {
		return nil, false
	}
	EnsureStatusTransitionInWAL(projectRoot, kind, id, oldStatus, objects.ObjectStatusComplete)
	if flushErr := storage.FlushListingIndexForProjectRoot(projectRoot, kind); flushErr != nil {
		logging.LogSwallowedError(flushErr)
	}
	updated, readErr := provider.Read(ctx, secCtx, id)
	if readErr != nil || updated == nil {
		return nil, false
	}
	ApplyDependencyRefEvents(ctx, logging.NewEventLogger(ctx), provider, projectRoot, kind, id, oldStatus, objects.ObjectStatusComplete, updated)
	return updated, true
}

func completeObjectAndEmitShockwaves(ctx context.Context, provider storage.ObjectStorageProvider, projectRoot, kind, id, oldStatus, reason string) {
	_, _ = completeObjectWithUpdatesAndEmitShockwaves(ctx, provider, projectRoot, kind, id, oldStatus, reason, nil)
}

func areAllLinkedCriteriaSatisfied(ctx context.Context, provider storage.ObjectStorageProvider, critIDs []string) bool {
	if len(critIDs) == 0 {
		return false
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, cid := range critIDs {
		co, err := provider.Read(ctx, secCtx, cid)
		if err != nil || co == nil {
			return false
		}
		cst, _ := co[objects.FieldKeyStatus].(string)
		if !CriterionStatusMeetsMilestoneGateForMilestone(cst) {
			return false
		}
		minGrade := strings.TrimSpace(objects.GetString(co, objects.FieldKeyMinEvidenceGrade))
		if minGrade != "" {
			actualGrade := strings.TrimSpace(objects.GetString(co, objects.FieldKeyEvidenceGrade))
			ok, gradeErr := objects.MeetsMinimumEvidenceGrade(actualGrade, minGrade)
			if gradeErr != nil || !ok {
				return false
			}
		}
	}
	return true
}

func forEachObjectContainingCriterion(ctx context.Context, projectRoot, criterionID, kind string, getStorage StorageProviderForCriterion, fn func(id string)) {
	provider, ok := resolveStorageProvider(getStorage, projectRoot)
	if !ok || criterionID == emptyValue {
		return
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()
	filter := storage.ListFilter{
		Kind: kind,
		Filters: map[string]any{
			objects.FieldKeyCriteriaRefs: map[string]any{"$has": criterionID},
		},
	}
	result, err := provider.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return
	}
	for _, obj := range result.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		if id != emptyValue {
			fn(id)
		}
	}
}

func readObjectForCriterion(
	ctx context.Context,
	projectRoot, objectID string,
	getStorage StorageProviderForCriterion,
) (storage.ObjectStorageProvider, map[string]any, bool) {
	if objectID == emptyValue {
		return nil, nil, false
	}
	provider, ok := resolveStorageProvider(getStorage, projectRoot)
	if !ok {
		return nil, nil, false
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := provider.Read(ctx, secCtx, objectID)
	if err != nil || obj == nil {
		return nil, nil, false
	}
	return provider, obj, true
}

func criteriaRefsFromObject(obj map[string]any) ([]string, bool) {
	critAny, ok := obj[objects.FieldKeyCriteriaRefs]
	if !ok {
		return nil, false
	}
	critAny, ok = nildecode.DecodeNonNilPayload[any](critAny)
	if !ok {
		return nil, false
	}
	return StringRefsFromAny(critAny), true
}

// TryEmitRemainingOpenDrained emits criterion_satisfied when remaining_open_count is 0.
// Unset field fail-closes (no member List).
func TryEmitRemainingOpenDrained(ctx context.Context, projectRoot, containerID string, getStorage StorageProviderForCriterion) {
	_, container, ok := readObjectForCriterion(ctx, projectRoot, containerID, getStorage)
	if !ok {
		return
	}
	n, counted := remainingOpenCountFrom(container)
	if !counted || n != 0 {
		return
	}
	EmitTrustedRemainingOpenDrained(projectRoot, containerID)
}

// TryEmitAllCriteriaCompleteForMilestone checks whether every criterion in the milestone's criteria_refs
// is in a status that counts toward milestone completion (validated or complete). If so, appends
// CriterionSatisfied(all_criteria_complete_for_milestone, milestone_id=milestoneID) to the lifecycle WAL.
// No-op if milestone is already terminal, has no criteria_refs, or any linked criterion is not satisfied.
func TryEmitAllCriteriaCompleteForMilestone(ctx context.Context, projectRoot, milestoneID string, getStorage StorageProviderForCriterion) {
	provider, milObj, ok := readObjectForCriterion(ctx, projectRoot, milestoneID, getStorage)
	if !ok {
		return
	}
	kind, _ := milObj[objects.FieldKeyKind].(string)
	if kind != objects.KindMilestone {
		return
	}
	st, _ := milObj[objects.FieldKeyStatus].(string)
	switch st {
	case statusComplete, statusDeferred, statusArchived:
		return
	}
	critIDs, ok := criteriaRefsFromObject(milObj)
	if !ok || !areAllLinkedCriteriaSatisfied(ctx, provider, critIDs) {
		return
	}

	scope := map[string]string{scopeMilestoneID: milestoneID}
	appendAndSyncCriterionSatisfied(projectRoot, criterionAllCriteriaCompleteForMilestone, scope)
	completeObjectAndEmitShockwaves(ctx, provider, projectRoot, objects.KindMilestone, milestoneID, st, "milestone all criteria complete")
}

// TryEmitForMilestonesContainingCriterion lists milestones whose criteria_refs include criterionID,
// then evaluates TryEmitAllCriteriaCompleteForMilestone for each. Call when a criterion transitions
// toward a satisfied state so milestones can auto-complete when their linked criteria are all met.
func TryEmitForMilestonesContainingCriterion(ctx context.Context, projectRoot, criterionID string, getStorage StorageProviderForCriterion) {
	forEachObjectContainingCriterion(ctx, projectRoot, criterionID, objects.KindMilestone, getStorage, func(id string) {
		TryEmitAllCriteriaCompleteForMilestone(ctx, projectRoot, id, getStorage)
	})
}

// TryEmitForBacklogItemsContainingCriterion lists backlog items whose criteria_refs include criterionID,
// then evaluates TryEmitAllAcceptanceCriteriaMetForBacklogItem for each. Call when a criterion transitions
// toward a satisfied state so backlog items can auto-complete when their linked criteria are all met.
func TryEmitForBacklogItemsContainingCriterion(ctx context.Context, projectRoot, criterionID string, getStorage StorageProviderForCriterion) {
	forEachObjectContainingCriterion(ctx, projectRoot, criterionID, objects.KindBacklogItem, getStorage, func(id string) {
		TryEmitAllAcceptanceCriteriaMetForBacklogItem(ctx, projectRoot, id, getStorage)
	})
}

// TryEmitAllAcceptanceCriteriaMetForBacklogItem appends all_acceptance_criteria_met_for_backlog_item when every
// CRIT-* listed in the backlog item's criteria_refs is validated/complete and the item is in_progress.
func TryEmitAllAcceptanceCriteriaMetForBacklogItem(ctx context.Context, projectRoot, backlogItemID string, getStorage StorageProviderForCriterion) {
	provider, bli, ok := readObjectForCriterion(ctx, projectRoot, backlogItemID, getStorage)
	if !ok {
		return
	}
	if k, _ := bli[objects.FieldKeyKind].(string); k != objects.KindBacklogItem {
		return
	}
	st, _ := bli[objects.FieldKeyStatus].(string)
	if st != statusInProgress {
		return
	}
	critIDs := StringRefsFromAny(bli[objects.FieldKeyCriteriaRefs])
	if !areAllLinkedCriteriaSatisfied(ctx, provider, critIDs) {
		return
	}

	scope := map[string]string{scopeBacklogItemID: backlogItemID}
	appendAndSyncCriterionSatisfied(projectRoot, criterionAllAcceptanceCriteriaMetForBacklogItem, scope)
}

// CriterionStatusMeetsMilestoneGateForMilestone returns true if criteria.status counts as satisfied
// for milestone completion. Lifecycle YAML `satisfied: true` is SSOT (validated, complete).
func CriterionStatusMeetsMilestoneGateForMilestone(status string) bool {
	return objects.GetGlobalStatusChecker().IsSatisfied(objects.KindCriteria, status)
}

func StringRefsFromAny(v any) []string {
	switch t := v.(type) {
	case string:
		if t == emptyValue {
			return nil
		}
		return []string{t}
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok && s != emptyValue {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func collectBacklogItemsForMilestone(ctx context.Context, provider storage.ObjectStorageProvider, milestoneID string) map[string]map[string]any {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()
	seen := make(map[string]map[string]any)
	filters := []storage.ListFilter{
		{
			Kind:    objects.KindBacklogItem,
			Filters: map[string]any{objects.FieldKeyMilestoneRef: milestoneID},
		},
		{
			Kind:    objects.KindBacklogItem,
			Filters: map[string]any{objects.FieldKeyMilestoneRefs: map[string]any{"$has": milestoneID}},
		},
	}
	for _, f := range filters {
		if res, err := provider.List(ctx, secCtx, storageCtx, f); err == nil && res != nil {
			for _, obj := range res.Objects {
				if id, _ := obj[objects.FieldKeyID].(string); id != "" {
					seen[id] = obj
				}
			}
		}
	}
	return seen
}

// TryEmitAllBacklogItemsCompleteForMilestone checks whether all backlog items referencing milestoneID
// are in a terminal status. If so, appends CriterionSatisfied(all_backlog_items_complete_for_milestone, milestone_id=milestoneID)
// to the lifecycle WAL.
func TryEmitAllBacklogItemsCompleteForMilestone(ctx context.Context, projectRoot, milestoneID string, getStorage StorageProviderForCriterion) {
	provider, milObj, ok := readObjectForCriterion(ctx, projectRoot, milestoneID, getStorage)
	if !ok {
		return
	}
	st, _ := milObj[objects.FieldKeyStatus].(string)
	if isTerminalStatus(st) {
		return
	}

	seen := collectBacklogItemsForMilestone(ctx, provider, milestoneID)
	if len(seen) == 0 {
		return
	}
	for _, obj := range seen {
		status, _ := obj[objects.FieldKeyStatus].(string)
		if !isBacklogItemTerminalStatus(status) {
			return
		}
	}

	scope := map[string]string{scopeMilestoneID: milestoneID}
	appendAndSyncCriterionSatisfied(projectRoot, criterionAllBacklogCompleteForMilestone, scope)
	completeObjectAndEmitShockwaves(ctx, provider, projectRoot, objects.KindMilestone, milestoneID, st, "milestone all backlog complete")
}

// EvaluateTestCaseCriteriaProgress inspects every criterion in a test_case's criteria_refs
// and returns (openCount, totalCount, allTerminal). Fail-closes (allTerminal=false) when
// criteria_refs is empty or any linked criterion cannot be read or is non-terminal.
func EvaluateTestCaseCriteriaProgress(ctx context.Context, provider storage.ObjectStorageProvider, tc map[string]any) (openCount int, totalCount int, allTerminal bool) {
	if provider == nil || tc == nil {
		return 0, 0, false
	}
	critIDs := StringRefsFromAny(tc[objects.FieldKeyCriteriaRefs])
	if len(critIDs) == 0 {
		return 0, 0, false
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	seen := make(map[string]struct{}, len(critIDs))
	for _, cid := range critIDs {
		cid = strings.TrimSpace(cid)
		if cid == emptyValue {
			continue
		}
		if _, dup := seen[cid]; dup {
			continue
		}
		seen[cid] = struct{}{}
		totalCount++
		co, err := provider.Read(ctx, secCtx, cid)
		if err != nil || co == nil {
			openCount++
			continue
		}
		st, _ := co[objects.FieldKeyStatus].(string)
		if st != objects.ObjectStatusComplete && st != objects.ObjectStatusArchived {
			openCount++
		}
	}
	return openCount, totalCount, totalCount > 0 && openCount == 0
}

func collectTestCasesForCriterion(ctx context.Context, provider storage.ObjectStorageProvider, criterionID string) ([]map[string]any, bool) {
	secCtx := pkgctx.NewSystemSecurityContext()
	filter := storage.ListFilter{
		Kind: objects.KindTestCase,
		Filters: map[string]any{
			objects.FieldKeyCriteriaRefs: map[string]any{"$has": criterionID},
		},
	}
	seen := make(map[string]struct{})
	var testCases []map[string]any

	result, listErr := provider.List(ctx, secCtx, nil, filter)
	if listErr == nil && result != nil {
		for _, tc := range result.Objects {
			tcID, _ := tc[objects.FieldKeyID].(string)
			tcID = strings.TrimSpace(tcID)
			if tcID == emptyValue {
				continue
			}
			if _, ok := seen[tcID]; ok {
				continue
			}
			seen[tcID] = struct{}{}
			testCases = append(testCases, tc)
		}
	}

	critObj, readErr := provider.Read(ctx, secCtx, criterionID)
	if readErr == nil && critObj != nil {
		for _, tcID := range StringRefsFromAny(critObj[objects.FieldKeyTestCaseRefs]) {
			tcID = strings.TrimSpace(tcID)
			if tcID == emptyValue {
				continue
			}
			if _, ok := seen[tcID]; ok {
				continue
			}
			tcObj, tcReadErr := provider.Read(ctx, secCtx, tcID)
			if tcReadErr != nil || tcObj == nil {
				continue
			}
			seen[tcID] = struct{}{}
			testCases = append(testCases, tcObj)
		}
	}

	if listErr != nil && len(testCases) == 0 {
		return nil, false
	}
	return testCases, len(testCases) > 0
}

// TryEmitForTestCasesContainingCriterion lists test cases whose criteria_refs include criterionID
// (as well as forward test_case_refs on the criterion), reconciles remaining_open_count against the
// true count of non-terminal criteria, and auto-transitions the test_case to complete only when
// every criterion in criteria_refs is terminal (complete or archived).
func TryEmitForTestCasesContainingCriterion(ctx context.Context, projectRoot, criterionID string, getStorage StorageProviderForCriterion) {
	if criterionID == emptyValue {
		return
	}
	provider, ok := resolveStorageProvider(getStorage, projectRoot)
	if !ok {
		return
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	if critObj, err := provider.Read(ctx, secCtx, criterionID); err == nil && critObj != nil {
		st, _ := critObj[objects.FieldKeyStatus].(string)
		if st != objects.ObjectStatusComplete && st != objects.ObjectStatusArchived {
			return
		}
	}

	testCases, found := collectTestCasesForCriterion(ctx, provider, criterionID)
	if !found {
		return
	}
	for _, tc := range testCases {
		tcID, _ := tc[objects.FieldKeyID].(string)
		tcID = strings.TrimSpace(tcID)
		if tcID == emptyValue {
			continue
		}
		latestTC, readErr := provider.Read(ctx, secCtx, tcID)
		if readErr != nil || latestTC == nil {
			continue
		}
		tcStatus, _ := latestTC[objects.FieldKeyStatus].(string)
		if isTerminalStatus(tcStatus) {
			continue
		}
		openCount, totalCount, allTerminal := EvaluateTestCaseCriteriaProgress(ctx, provider, latestTC)
		if totalCount == 0 {
			continue
		}
		if err := ensureRemainingOpenCount(ctx, provider, tcID, openCount); err != nil {
			logging.LogSwallowedError(err)
			continue
		}
		if !allTerminal {
			continue
		}
		if updatedTc, completed := completeObjectWithUpdatesAndEmitShockwaves(ctx, provider, projectRoot, objects.KindTestCase, tcID, tcStatus, "test_case criteria drained", map[string]any{
			objects.FieldKeyRemainingOpenCount: 0,
		}); completed {
			for _, reqID := range StringRefsFromAny(updatedTc[objects.FieldKeyRequirementRefs]) {
				TryEmitAllCriteriaCompleteForRequirement(ctx, projectRoot, reqID, getStorage)
			}
		}
	}
}

// TryEmitForRequirementsContainingCriterion lists requirements whose criteria_refs include criterionID,
// then evaluates TryEmitAllCriteriaCompleteForRequirement for each. Call when a criterion transitions
// toward a satisfied state so requirements can auto-complete when their linked criteria are all met.
func TryEmitForRequirementsContainingCriterion(ctx context.Context, projectRoot, criterionID string, getStorage StorageProviderForCriterion) {
	forEachObjectContainingCriterion(ctx, projectRoot, criterionID, objects.KindRequirement, getStorage, func(id string) {
		TryEmitAllCriteriaCompleteForRequirement(ctx, projectRoot, id, getStorage)
	})
}

func hasCompleteLinkedMilestoneForRequirement(ctx context.Context, provider storage.ObjectStorageProvider, reqObj map[string]any) bool {
	if provider == nil || reqObj == nil {
		return false
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	milIDs := StringRefsFromAny(reqObj[objects.FieldKeyMilestoneRefs])
	milIDs = append(milIDs, StringRefsFromAny(reqObj[objects.FieldKeyMilestoneRef])...)
	for _, milID := range milIDs {
		milID = strings.TrimSpace(milID)
		if milID == emptyValue {
			continue
		}
		milObj, err := provider.Read(ctx, secCtx, milID)
		if err != nil || milObj == nil {
			continue
		}
		st, _ := milObj[objects.FieldKeyStatus].(string)
		if strings.EqualFold(strings.TrimSpace(st), objects.ObjectStatusComplete) || strings.EqualFold(strings.TrimSpace(st), objects.ObjectStatusCompleted) {
			return true
		}
	}
	return false
}

func collectTestCaseIDsForRequirement(ctx context.Context, provider storage.ObjectStorageProvider, reqObj map[string]any, critIDs []string, overrideTriggerID string) ([]string, bool) {
	reqID, _ := reqObj[objects.FieldKeyID].(string)
	reqID = strings.TrimSpace(reqID)
	secCtx := pkgctx.NewSystemSecurityContext()

	collector := strutil.NewUniqueTrimmedCollector(0)
	addID := func(id string) {
		collector.Add(id)
	}

	for _, tcID := range StringRefsFromAny(reqObj[objects.FieldKeyTestCaseRefs]) {
		addID(tcID)
	}

	if reqID != emptyValue {
		tcFilter := storage.ListFilter{
			Kind: objects.KindTestCase,
			Filters: map[string]any{
				objects.FieldKeyRequirementRefs: map[string]any{"$has": reqID},
			},
		}
		tcResult, tcErr := provider.List(ctx, secCtx, nil, tcFilter)
		if tcErr != nil {
			return nil, false
		}
		if tcResult != nil {
			for _, tcObj := range tcResult.Objects {
				if id, _ := tcObj[objects.FieldKeyID].(string); id != emptyValue {
					addID(id)
				}
			}
		}
	}

	for _, cid := range critIDs {
		cid = strings.TrimSpace(cid)
		if cid == emptyValue {
			continue
		}
		critTCFilter := storage.ListFilter{
			Kind: objects.KindTestCase,
			Filters: map[string]any{
				objects.FieldKeyCriteriaRefs: map[string]any{"$has": cid},
			},
		}
		critTCResult, critTCErr := provider.List(ctx, secCtx, nil, critTCFilter)
		if critTCErr != nil {
			return nil, false
		}
		if critTCResult != nil {
			for _, tcObj := range critTCResult.Objects {
				if id, _ := tcObj[objects.FieldKeyID].(string); id != emptyValue {
					addID(id)
				}
			}
		}
		if critObj, readErr := provider.Read(ctx, secCtx, cid); readErr == nil && critObj != nil {
			for _, tcID := range StringRefsFromAny(critObj[objects.FieldKeyTestCaseRefs]) {
				addID(tcID)
			}
		}
	}

	if overrideTriggerID != emptyValue {
		addID(overrideTriggerID)
	}
	return collector.Values(), true
}

const statusPassing = "passing"

func isTestCaseStatusCompleteOrArchived(status string) (completeOrPassing, archived bool) {
	st := strings.ToLower(strings.TrimSpace(status))
	if st == objects.ObjectStatusArchived {
		return false, true
	}
	if st == objects.ObjectStatusComplete || st == objects.ObjectStatusCompleted || st == statusPassing {
		return true, false
	}
	return false, false
}

// EvaluateRequirementCompletionReady checks fail-closed completion readiness for a requirement:
// either a linked milestone is complete, OR all linked criteria_refs are satisfied (validated/complete)
// AND at least one linked test_case exists AND every linked test_case (reverse requirement_refs,
// reverse criteria_refs, forward test_case_refs) is complete/archived.
// When overrideTriggerID is non-empty, overrideStatus is treated as authoritative for that test_case ID
// to tolerate in-flight CAS index lag during synchronous shockwave dispatch.
func EvaluateRequirementCompletionReady(ctx context.Context, provider storage.ObjectStorageProvider, reqObj map[string]any, overrideTriggerID, overrideStatus string) bool {
	if provider == nil || reqObj == nil {
		return false
	}
	if overrideTriggerID == emptyValue && hasCompleteLinkedMilestoneForRequirement(ctx, provider, reqObj) {
		return true
	}
	critIDs, ok := criteriaRefsFromObject(reqObj)
	if !ok || !areAllLinkedCriteriaSatisfied(ctx, provider, critIDs) {
		return false
	}

	testCaseIDs, listed := collectTestCaseIDsForRequirement(ctx, provider, reqObj, critIDs, overrideTriggerID)
	if !listed || len(testCaseIDs) == 0 {
		return false
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	satisfied, archived := 0, 0
	for _, tcID := range testCaseIDs {
		var tcStatus string
		if overrideTriggerID != emptyValue && tcID == overrideTriggerID && isTerminalStatus(overrideStatus) {
			tcStatus = overrideStatus
		} else {
			tcObj, readErr := provider.Read(ctx, secCtx, tcID)
			if readErr != nil || tcObj == nil {
				return false
			}
			tcStatus, _ = tcObj[objects.FieldKeyStatus].(string)
		}
		okComplete, okArchived := isTestCaseStatusCompleteOrArchived(tcStatus)
		if okArchived {
			archived++
			continue
		}
		if !okComplete {
			return false
		}
		satisfied++
	}
	return satisfied > 0 || archived == len(testCaseIDs)
}

// TryEmitAllCriteriaCompleteForRequirement checks whether every criterion in the requirement's criteria_refs
// is satisfied (validated or complete) AND all linked test cases are complete (or a linked milestone is complete).
// If so, appends CriterionSatisfied(all_criteria_complete_for_requirement, requirement_id=requirementID) to the
// lifecycle WAL, transitions the requirement to complete, and propagates shockwaves.
func TryEmitAllCriteriaCompleteForRequirement(ctx context.Context, projectRoot, requirementID string, getStorage StorageProviderForCriterion) {
	provider, reqObj, ok := readObjectForCriterion(ctx, projectRoot, requirementID, getStorage)
	if !ok {
		return
	}
	kind, _ := reqObj[objects.FieldKeyKind].(string)
	if kind != objects.KindRequirement {
		return
	}
	st, _ := reqObj[objects.FieldKeyStatus].(string)
	if isTerminalStatus(st) {
		return
	}
	if !EvaluateRequirementCompletionReady(ctx, provider, reqObj, emptyValue, emptyValue) {
		return
	}

	scope := map[string]string{scopeRequirementID: requirementID}
	appendAndSyncCriterionSatisfied(projectRoot, criterionAllCriteriaCompleteForRequirement, scope)
	completeObjectAndEmitShockwaves(ctx, provider, projectRoot, objects.KindRequirement, requirementID, st, "requirement all criteria complete")
}
