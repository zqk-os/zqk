package object

import (
	"context"
	"fmt"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// backlogItemTerminalStatuses returns the backlog_item statuses to exclude from priority plan views,
// read from the lifecycle role rather than restated here.
//
// The list this replaced was complete, archived, and rejected, above a comment asserting it matched
// "backlog_item lifecycle: terminal: true". It did not: rejected is a status_mapping alias for
// archived rather than a status, so the set had a dead third entry and the comment documented a
// correspondence nothing verified.
func backlogItemTerminalStatuses() []any {
	values, err := objects.GetGlobalLifecycleLoader().StatusesForRole(
		objects.KindBacklogItem, objects.LifecycleRoleTerminal)
	if err != nil || len(values) == 0 {
		// Lifecycle plane unreadable. Fall back to the flag-derived terminal pair rather than an
		// empty $nin, which would silently show completed items in every plan view.
		return []any{objects.ObjectStatusComplete, objects.ObjectStatusArchived}
	}
	out := make([]any, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	return out
}

// statusFilterExcludingTerminal returns a filter value for backlog_item status that excludes terminal statuses
func statusFilterExcludingTerminal() map[string]any {
	return map[string]any{"$nin": backlogItemTerminalStatuses()}
}

// PriorityPlanInfo represents a priority plan with ordering information
type PriorityPlanInfo struct {
	ID          string
	Status      string
	ActiveOrder *int
	PlanDate    string
}

// findCurrentPriorityPlan finds the current priority plan
// Priority: in_progress > active (lowest active_order) > active (no active_order, by plan_date desc)
func findCurrentPriorityPlan(cmdCtx context.Context, storageProvider storage.ObjectStorageProvider) (*PriorityPlanInfo, error) {
	logger := logging.GetLoggerFromContext(cmdCtx)
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	// First, try to find in_progress plan
	filter := storage.ListFilter{
		Kind:    pplanKindPriorityPlan,
		Filters: map[string]any{pplanFieldStatus: pplanStatusInProgress},
	}

	result, err := storageProvider.List(cmdCtx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, errfmt.Newf("failed to query priority plans").Wrap(err)
	}

	if len(result.Objects) > 0 {
		// Return first in_progress plan (should only be one)
		plan := result.Objects[0]
		planID, _ := plan[objects.FieldKeyID].(string)
		status, _ := plan[pplanFieldStatus].(string)
		planDate, _ := plan[pplanFieldPlanDate].(string)
		var activeOrder *int
		switch ao := plan[pplanFieldActiveOrder].(type) {
		case int:
			activeOrder = &ao
		case float64:
			aoInt := int(ao)
			activeOrder = &aoInt
		}

		logging.FluentEvent(logger).Debug(fmt.Sprintf("Found in_progress plan: %s", planID)).Log()
		return &PriorityPlanInfo{
			ID:          planID,
			Status:      status,
			ActiveOrder: activeOrder,
			PlanDate:    planDate,
		}, nil
	}

	// If no in_progress, find active plans
	filter = storage.ListFilter{
		Kind:    pplanKindPriorityPlan,
		Filters: map[string]any{pplanFieldStatus: pplanStatusActive},
	}

	result, err = storageProvider.List(cmdCtx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, errfmt.Newf("failed to query active priority plans").Wrap(err)
	}

	if len(result.Objects) == 0 {
		return nil, errfmt.Errorf("no active or in_progress priority plans found")
	}

	// Build and sort active plans: lowest active_order first, then by plan_date desc
	plans := buildPriorityPlanList(result.Objects)
	if len(plans) == 0 {
		return nil, errfmt.Errorf("no valid priority plan found")
	}
	sortPriorityPlans(plans)

	logging.FluentEvent(logger).Debug(fmt.Sprintf("Found active plan: %s (active_order: %v)", plans[0].ID, plans[0].ActiveOrder)).Log()
	return &plans[0], nil
}
