package lifecycle

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const statusTesting = "testing"

// GroomingPlanDrift summarizes a priority_plan in grooming/originated whose
// linked backlog_items have already moved past the shovel-ready 'planned' stage.
type GroomingPlanDrift struct {
	PlanID          string
	PlanStatus      string
	TotalBLIs       int
	TerminalBLIs    int
	PastPlannedIDs  []string
	AllTerminal     bool
	SuggestedTarget string
	HasDrift        bool
}

// IsBacklogItemPastPlanned reports whether status represents backlog work that has
// already advanced past the shovel-ready 'planned' state (execution-locked or terminal).
func IsBacklogItemPastPlanned(status string) bool {
	norm := strings.ToLower(strings.TrimSpace(status))
	switch norm {
	case statusTesting, statusInProgress, statusComplete, statusArchived, objects.ObjectStatusRejected:
		return true
	case objects.ObjectStatusError, statusDeferred, objects.ObjectStatusCancelled:
		return false
	default:
		role := objects.GetGlobalStatusChecker().Role(kindBacklogItem, norm)
		return role == objects.LifecycleRoleExecutionLocked || role == objects.LifecycleRoleTerminal
	}
}

// InspectGroomingPlanDriftWithLookup checks whether a grooming or originated priority_plan
// has linked backlog_items that already moved past 'planned'.
func InspectGroomingPlanDriftWithLookup(planID, planStatus string, dependents []string, lookup func(string) (map[string]any, error)) GroomingPlanDrift {
	drift := GroomingPlanDrift{
		PlanID:     strings.TrimSpace(planID),
		PlanStatus: strings.ToLower(strings.TrimSpace(planStatus)),
	}
	if drift.PlanID == emptyValue || lookup == nil {
		return drift
	}
	if drift.PlanStatus != statusGrooming && drift.PlanStatus != objects.ObjectStatusOriginated {
		return drift
	}

	for _, depID := range dependents {
		depObj, err := lookup(depID)
		if err != nil || depObj == nil {
			continue
		}
		depKind, _ := depObj[objects.FieldKeyKind].(string)
		if depKind != kindBacklogItem && !strings.HasPrefix(depID, "BLI-") {
			continue
		}
		planRef, _ := depObj[objects.FieldKeyPriorityPlanRef].(string)
		if strings.TrimSpace(planRef) != drift.PlanID {
			continue
		}
		drift.TotalBLIs++
		depStatus := strings.ToLower(strings.TrimSpace(objects.GetString(depObj, objects.FieldKeyStatus)))
		if IsBacklogItemPastPlanned(depStatus) {
			drift.PastPlannedIDs = append(drift.PastPlannedIDs, fmt.Sprintf("%s (%s)", depID, depStatus))
		}
		if depStatus == statusComplete || depStatus == statusArchived || depStatus == objects.ObjectStatusRejected {
			drift.TerminalBLIs++
		}
	}

	if len(drift.PastPlannedIDs) == 0 {
		return drift
	}
	drift.HasDrift = true
	drift.AllTerminal = drift.TotalBLIs > 0 && drift.TerminalBLIs == drift.TotalBLIs
	if drift.AllTerminal {
		drift.SuggestedTarget = statusComplete
	} else {
		drift.SuggestedTarget = statusInProgress
	}
	return drift
}

// GroomingCatchUpPreconditions returns the seal and execution-lock evidence gates
// required to advance a drifted grooming plan directly to in_progress.
func GroomingCatchUpPreconditions() []string {
	return []string{
		validation.PrecondAllLinkedBacklogReadyOrLater,
		validation.PrecondTeamOrPersonaDispatchRefs,
		validation.PrecondPriorityPlanValidated,
		validation.PrecondWorkflowConstraintsIfSet,
	}
}

// EvaluateGroomingCatchUpToInProgress checks whether a drifted grooming priority_plan
// satisfies all evidence gates to catch up to in_progress without mutating storage.
func EvaluateGroomingCatchUpToInProgress(
	ctx context.Context,
	gv *validation.GoValidator,
	planObj map[string]any,
	valOptions *validation.ValidationOptions,
) ([]string, error) {
	if gv == nil {
		return []string{"validator is unavailable"}, nil
	}
	if planObj == nil {
		return []string{"priority_plan object is nil"}, nil
	}

	candidate := make(map[string]any, len(planObj))
	for k, v := range planObj {
		candidate[k] = v
	}
	candidate[objects.FieldKeyStatus] = statusInProgress
	delete(candidate, objects.FieldKeyActiveOrder)

	var blockers []string
	for _, precond := range GroomingCatchUpPreconditions() {
		met, recognized := gv.EvaluatePrecondition(precond, candidate, valOptions)
		if recognized && !met {
			blockers = append(blockers, validation.FormatUnmetPreconditionDetail(precond, candidate))
		}
	}

	nonLifecycleOpts := validation.DefaultValidationOptions()
	if valOptions != nil {
		*nonLifecycleOpts = *valOptions
	}
	nonLifecycleOpts.ValidateLifecycle = false
	nonLifecycleOpts.CurrentState = statusInProgress

	res, err := gv.Validate(ctx, candidate, kindPriorityPlan, nonLifecycleOpts)
	if err != nil {
		return blockers, err
	}
	if res != nil && !res.IsValid {
		blockingCfg := storage.GetGlobalBlockingCheckConfig()
		for _, ve := range blockingCfg.GetBlockingValidationErrors(res.Errors, kindPriorityPlan, "") {
			blockers = append(blockers, fmt.Sprintf("%s: %s", ve.Field, ve.Message))
		}
	}
	return blockers, nil
}

// ApplyGroomingCatchUpToInProgress advances a drifted grooming priority_plan to
// in_progress, clears active_order, and seeds remaining_open_count.
func ApplyGroomingCatchUpToInProgress(
	ctx context.Context,
	logger *logging.EventLogger,
	provider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	planID string,
) error {
	if provider == nil {
		return fmt.Errorf("storage provider is nil")
	}
	fromState := statusGrooming
	if planObj, err := provider.Read(ctx, secCtx, planID); err == nil && planObj != nil {
		if stored := strings.TrimSpace(objects.GetString(planObj, objects.FieldKeyStatus)); stored != "" {
			fromState = stored
		}
	}
	// Declared intent: grooming catch-up only advances priority_plan to in_progress
	// after EvaluateGroomingCatchUpToInProgress verifies all evidence gates, so
	// DECIDE accepts the trusted transition without an interactive --reason-code.
	trustedCtx := pkgctx.WithAllowCoreObjectDelete(
		pkgctx.WithLifecycleBreakGlass(pkgctx.WithTrustedLifecycleEvent(ctx, pkgctx.TrustedLifecycleEvent{
			EventID:   "grooming-catchup:" + planID + ":" + zqktime.NowRFC3339NanoUTC(),
			Version:   zqktime.NowRFC3339NanoUTC(),
			TargetID:  planID,
			TriggerID: planID,
			FromState: fromState,
			ToState:   statusInProgress,
		}), "grooming catch-up to in_progress after evidence gates passed"),
	)
	updates := map[string]any{
		objects.FieldKeyStatus:      statusInProgress,
		objects.FieldKeyActiveOrder: storage.FieldUnset,
	}
	if err := provider.Update(trustedCtx, secCtx, planID, updates); err != nil {
		return err
	}
	if err := SeedRemainingOpenCountFromMembers(ctx, provider, planID, false); err != nil {
		logging.FluentEvent(logger).Debug("grooming catch-up: seed remaining_open_count failed").
			String("plan_id", planID).
			WithError(err).
			Log()
	}
	return nil
}
