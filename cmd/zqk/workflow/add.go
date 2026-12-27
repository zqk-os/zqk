package workflow

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewAddCmd creates the workflow add subcommand
func NewAddCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewWorkflowAddCommandBuilder()
	cmd.Flags().String("milestone", "", "Target milestone ID (e.g. MIL-001)")
	cmd.Flags().String("priority", "", "Backlog item priority (e.g. high, medium, low)")
	cmd.Flags().Bool("override", false, "Force transition via lifecycle break-glass")
	cmd.Flags().String("reason-code", "", "Reason code for audit compliance")
	cli.BindAsyncProgress(cmd, runAdd)
	cli.RequireStorage(cmd, true)
	return cmd
}

type addCmdOptions struct {
	bliIDs       []string
	planID       string
	activeOrder  int
	milestoneID  string
	priorityFlag string
	override     bool
	reasonCode   string
}

type validatedBacklogItem struct {
	id      string
	objKind string
	current map[string]any
}

func runAdd(cmd *cobra.Command, args []string) error {
	if len(args) < 1 {
		return cli.Guard(cmd).Require(false, "at least one backlog item ID is required").Return()
	}

	var flags clipkg.FlagBag
	milestoneID := flags.String(cmd, "milestone")
	priorityFlag := flags.String(cmd, "priority")
	_ = priorityFlag
	override := flags.Bool(cmd, "override")
	reasonCode := flags.String(cmd, "reason-code")
	if err := flags.Err(); err != nil {
		return err
	}

	if override && reasonCode == "" {
		return cli.Guard(cmd).Require(false, "--reason-code is required when using --override").Return()
	}

	bliIDs, planID, activeOrder, ok := parseAddArgs(args)
	if !ok {
		return cli.Guard(cmd).Require(false, "at least one backlog item ID is required").Return()
	}

	opts := addCmdOptions{
		bliIDs:       bliIDs,
		planID:       planID,
		activeOrder:  activeOrder,
		milestoneID:  milestoneID,
		priorityFlag: priorityFlag,
		override:     override,
		reasonCode:   reasonCode,
	}

	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		return executeAdd(cmd, proc, opts)
	})(cmd, args)
}

func parseAddArgs(args []string) (bliIDs []string, planID string, activeOrder int, ok bool) {
	activeOrder = 1
	lastArg := args[len(args)-1]
	isPlanOrOrder := false
	if strings.HasPrefix(lastArg, "PRI-") {
		planID = lastArg
		isPlanOrOrder = true
	} else {
		var val int
		if _, err := fmt.Sscan(lastArg, &val); err == nil {
			activeOrder = val
			isPlanOrOrder = true
		}
	}

	if isPlanOrOrder {
		bliIDs = args[:len(args)-1]
	} else {
		bliIDs = args
	}
	return bliIDs, planID, activeOrder, len(bliIDs) > 0
}

func executeAdd(cmd *cobra.Command, proc *cli.Processor, opts addCmdOptions) error {
	if opts.override {
		targetID := ""
		if len(opts.bliIDs) > 0 {
			targetID = opts.bliIDs[0]
		}
		if err := clipkg.EnforceOverrideFriction(cmd, proc.OperationContext(), proc.SecurityContext(), proc.Storage(), targetID, "backlog_item", opts.reasonCode); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}
	}

	// Validate explicit priority plan ID first (read-only) before validating backlog items
	// or scaffolding any resources.
	if opts.planID != "" {
		if _, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), opts.planID); err != nil {
			return cli.Guard(cmd).Err(err).Wrapf("priority plan not found: %w").Return()
		}
	}

	// Validate all target backlog items BEFORE scaffolding any goal/milestone/plan
	// so invalid or missing IDs leave zero orphan objects behind.
	validatedItems, err := validateAddBacklogItems(cmd, proc, opts.bliIDs)
	if err != nil {
		return err
	}

	if opts.milestoneID != "" {
		if _, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), opts.milestoneID); err != nil {
			return cli.Guard(cmd).Err(err).Wrapf("resolved milestone not found: %w").Return()
		}
	}

	resolvedPlanID, resolvedMilestoneID, autoGoalID, err := resolveAddTargets(cmd, proc, opts.planID, opts.milestoneID, opts.activeOrder)
	if err != nil {
		return err
	}

	updatedKinds := make([]string, 0, len(validatedItems))
	for _, item := range validatedItems {
		if err := applyAddItemUpdate(cmd, proc, item, resolvedPlanID, resolvedMilestoneID, autoGoalID, opts.priorityFlag, opts.override); err != nil {
			return err
		}
		updatedKinds = append(updatedKinds, item.objKind)
	}

	// Flush mutation visibility
	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if err := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, proc.Storage(), proc.ProjectRoot(), updatedKinds); err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString("Warning: Objects updated successfully, but index refresh is delayed."))
	}

	proc.TriggerCacheFreshnessCheck("update", updatedKinds)
	return nil
}

func validateAddBacklogItems(cmd *cobra.Command, proc *cli.Processor, bliIDs []string) ([]validatedBacklogItem, error) {
	validatedItems := make([]validatedBacklogItem, 0, len(bliIDs))
	for _, bliArg := range bliIDs {
		id, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", bliArg)
		if err != nil {
			return nil, cli.Guard(cmd).Err(err).Wrapf("failed to resolve item: %w").Return()
		}

		current, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
		if err != nil {
			return nil, cli.Guard(cmd).Err(err).Wrapf("failed to read backlog item: %w").Return()
		}

		objKind := objects.GetString(current, objects.FieldKeyKind)
		if objKind != "backlog_item" {
			return nil, cli.Guard(cmd).Require(false, fmt.Sprintf("object %s is of kind '%s', must be 'backlog_item'", id, objKind)).Return()
		}

		currentStatus := objects.GetString(current, objects.FieldKeyStatus)
		isTerminal, termErr := objects.GetGlobalLifecycleLoader().IsTerminalStatusForKind("backlog_item", currentStatus)
		if termErr == nil && isTerminal {
			return nil, cli.Guard(cmd).Require(false, fmt.Sprintf("backlog item %s is already in terminal status '%s'", id, currentStatus)).Return()
		}

		validatedItems = append(validatedItems, validatedBacklogItem{
			id:      id,
			objKind: objKind,
			current: current,
		})
	}
	return validatedItems, nil
}

func resolveAddTargets(cmd *cobra.Command, proc *cli.Processor, planID, milestoneID string, activeOrder int) (string, string, string, error) {
	resolvedPlanID := planID
	resolvedMilestoneID := ""
	autoGoalID := ""

	if resolvedPlanID == "" {
		resolvedPlanID = findPlanByActiveOrder(proc, activeOrder)
	}

	if resolvedPlanID == "" {
		fmt.Fprintln(cmd.OutOrStdout(), color.CyanString(fmt.Sprintf("No active plan found for active order %d. Scaffolding new plan, milestone, and goal...", activeOrder)))
		pID, mID, gID, err := scaffoldPlanMilestoneGoal(proc.OperationContext(), proc, activeOrder)
		if err != nil {
			return "", "", "", cli.Guard(cmd).Err(err).Wrapf("failed to scaffold plan resources: %w").Return()
		}
		resolvedPlanID = pID
		resolvedMilestoneID = mID
		autoGoalID = gID
		fmt.Fprintln(cmd.OutOrStdout(), color.CyanString(fmt.Sprintf("Scaffolded plan %s, milestone %s, and goal %s", pID, mID, gID)))
	}

	if resolvedMilestoneID == "" {
		resolvedMilestoneID = resolveMilestoneForPlan(proc, resolvedPlanID, milestoneID)
	}

	if resolvedMilestoneID != "" {
		if _, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), resolvedMilestoneID); err != nil {
			return "", "", "", cli.Guard(cmd).Err(err).Wrapf("resolved milestone not found: %w").Return()
		}
	}

	return resolvedPlanID, resolvedMilestoneID, autoGoalID, nil
}

func findPlanByActiveOrder(proc *cli.Processor, activeOrder int) string {
	listFilter := storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$in": []string{objects.ObjectStatusGrooming, objects.ObjectStatusPlanned},
			},
		},
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyActiveOrder},
	}
	planList, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), listFilter)
	if err != nil {
		return ""
	}
	for _, planObj := range planList.Objects {
		status := objects.GetString(planObj, objects.FieldKeyStatus)
		if status != objects.ObjectStatusGrooming && status != objects.ObjectStatusPlanned {
			continue
		}
		if extractPlanActiveOrder(planObj) == activeOrder {
			return objects.GetString(planObj, objects.FieldKeyID)
		}
	}
	return ""
}

func extractPlanActiveOrder(planObj map[string]any) int {
	orderVal, ok := planObj[objects.FieldKeyActiveOrder]
	if !ok || orderVal == nil {
		return 0
	}
	switch v := orderVal.(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func resolveMilestoneForPlan(proc *cli.Processor, resolvedPlanID, explicitMilestoneID string) string {
	if explicitMilestoneID != "" {
		return explicitMilestoneID
	}

	listFilter := storage.ListFilter{
		Kind: objects.KindMilestone,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$ne": objects.ObjectStatusArchived,
			},
		},
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyRelatedObjectRefs, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPriorityPlanRefs},
	}
	if milestoneList, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), listFilter); err == nil {
		for _, mObj := range milestoneList.Objects {
			if milestoneReferencesPlan(mObj, resolvedPlanID) {
				return objects.GetString(mObj, objects.FieldKeyID)
			}
		}
	}

	// Fallback: use first in_progress milestone in the system
	inProgFilter := storage.ListFilter{
		Kind: objects.KindMilestone,
		Filters: map[string]any{
			objects.FieldKeyStatus: "in_progress",
		},
		Limit:  1,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus},
	}
	if milestoneList, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), inProgFilter); err == nil {
		for _, mObj := range milestoneList.Objects {
			if objects.GetString(mObj, objects.FieldKeyStatus) == "in_progress" {
				return objects.GetString(mObj, objects.FieldKeyID)
			}
		}
	}
	return ""
}

func applyAddItemUpdate(cmd *cobra.Command, proc *cli.Processor, item validatedBacklogItem, resolvedPlanID, resolvedMilestoneID, autoGoalID, priorityFlag string, override bool) error {
	id := item.id
	objKind := item.objKind
	current := item.current

	updates := map[string]any{
		objects.FieldKeyPriorityPlanRef: resolvedPlanID,
		objects.FieldKeyMilestoneRefs:   appendUniqueAnyRef(extractAnySlice(current, objects.FieldKeyMilestoneRefs), resolvedMilestoneID),
	}

	goalRefs := extractAnySlice(current, objects.FieldKeyGoalRefs)
	reqRefs := extractAnySlice(current, objects.FieldKeyRequirementRefs)
	if len(goalRefs) == 0 && len(reqRefs) == 0 && autoGoalID != "" {
		goalRefs = append(goalRefs, autoGoalID)
		updates[objects.FieldKeyGoalRefs] = goalRefs
	}

	priority := priorityFlag
	if priority == "" {
		if existingPriority := objects.GetString(current, objects.FieldKeyPriority); existingPriority != "" {
			priority = existingPriority
		} else {
			priority = "medium"
		}
	}
	updates[objects.FieldKeyPriority] = priority
	updates[objects.FieldKeyPriorityTier] = resolveBacklogPriorityTier(current, priority)
	updates[objects.FieldKeyStatus] = "planned"

	opCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), id, objKind, "")
	if override {
		opCtx = pkgctx.WithLifecycleBreakGlass(opCtx, "workflow add force")
	}

	if err := proc.Storage().Update(opCtx, proc.SecurityContext(), id, updates); err != nil {
		return cli.Guard(cmd).Err(err).Wrapf("failed to update backlog item: %w").Return()
	}

	fmt.Fprintln(cmd.OutOrStdout(), color.GreenString(addedToPlanMessage(id, resolvedPlanID, resolvedMilestoneID, priority)))
	return nil
}

func addedToPlanMessage(id, planID, milestoneID, priority string) string {
	return fmt.Sprintf("%s Backlog item %s added to plan %s (milestone: %s, priority: %s, status: planned)", strutil.GlyphSuccess, id, planID, milestoneID, priority)
}

func extractAnySlice(obj map[string]any, key string) []any {
	if refsRaw, ok := obj[key]; ok && refsRaw != nil {
		if list, ok := refsRaw.([]any); ok {
			return list
		}
	}
	return nil
}

func appendUniqueAnyRef(refs []any, target string) []any {
	if target == "" {
		return refs
	}
	for _, r := range refs {
		if rStr, ok := r.(string); ok && rStr == target {
			return refs
		}
	}
	return append(refs, target)
}

func resolveBacklogPriorityTier(current map[string]any, priority string) string {
	if tier, ok := objects.PriorityToTier(priority); ok {
		return tier
	}
	if tier := strings.TrimSpace(objects.GetString(current, objects.FieldKeyPriorityTier)); tier != "" {
		return tier
	}
	return "P2"
}

// milestoneReferencesPlan reports whether a milestone object links to planID via
// related_object_refs (list) or legacy priority_plan_refs (list) / priority_plan_ref (singular).
func milestoneReferencesPlan(mObj map[string]any, planID string) bool {
	if planID == "" || mObj == nil {
		return false
	}
	if anyRefListContains(mObj[objects.FieldKeyRelatedObjectRefs], planID) {
		return true
	}
	if objects.GetString(mObj, objects.FieldKeyPriorityPlanRef) == planID {
		return true
	}
	return anyRefListContains(mObj[objects.FieldKeyPriorityPlanRefs], planID)
}

func anyRefListContains(raw any, target string) bool {
	if raw == nil {
		return false
	}
	switch refs := raw.(type) {
	case []any:
		for _, r := range refs {
			if s, ok := r.(string); ok && s == target {
				return true
			}
		}
	case []string:
		for _, s := range refs {
			if s == target {
				return true
			}
		}
	}
	return false
}

func scaffoldPlanMilestoneGoal(ctx context.Context, proc *cli.Processor, activeOrder int) (string, string, string, error) {
	timestamp := time.Now().UnixNano()
	planID := fmt.Sprintf("PRI-AUTO-%d", timestamp)
	milestoneID := fmt.Sprintf("MIL-AUTO-%d", timestamp)
	goalID := fmt.Sprintf("GOAL-AUTO-%d", timestamp)

	secCtx := proc.SecurityContext()

	nowUTC := zqktime.NowRFC3339UTC()

	// 1. Create Goal
	goal := map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        "goal",
		objects.FieldKeyTitle:       fmt.Sprintf("Auto-generated Goal %d", timestamp),
		objects.FieldKeyDescription: "Auto-generated Goal to satisfy hierarchical integrity",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyMetric:      "Auto-scaffolded plan completion",
		objects.FieldKeyTarget:      "100%",
		objects.FieldKeyNamespaceID: "zqk:kernel",
		objects.FieldKeyCreatedAt:   nowUTC,
		objects.FieldKeyCreatedBy:   objects.DefaultSystemAccountID,
		objects.FieldKeyUpdatedAt:   nowUTC,
		objects.FieldKeyUpdatedBy:   objects.DefaultSystemAccountID,
	}
	if err := proc.Storage().Create(ctx, secCtx, goal); err != nil {
		return "", "", "", errfmt.Newf("failed to create auto goal").Wrap(err)
	}

	// 2. Create Priority Plan
	plan := map[string]any{
		objects.FieldKeyID:          planID,
		objects.FieldKeyKind:        "priority_plan",
		objects.FieldKeyTitle:       fmt.Sprintf("Auto-generated Plan (Active Order %d)", activeOrder),
		objects.FieldKeyDescription: "Auto-generated Priority Plan via workflow add",
		objects.FieldKeyStatus:      objects.ObjectStatusGrooming,
		objects.FieldKeyActiveOrder: activeOrder,
		objects.FieldKeyNamespaceID: "zqk:kernel",
		objects.FieldKeyCreatedAt:   nowUTC,
		objects.FieldKeyCreatedBy:   objects.DefaultSystemAccountID,
		objects.FieldKeyUpdatedAt:   nowUTC,
		objects.FieldKeyUpdatedBy:   objects.DefaultSystemAccountID,
	}
	if err := proc.Storage().Create(ctx, secCtx, plan); err != nil {
		return "", "", "", errfmt.Newf("failed to create auto priority plan").Wrap(err)
	}

	// 3. Create Milestone
	milestone := map[string]any{
		objects.FieldKeyID:                milestoneID,
		objects.FieldKeyKind:              "milestone",
		objects.FieldKeyTitle:             fmt.Sprintf("Auto-generated Milestone %d", timestamp),
		objects.FieldKeyDescription:       "Auto-generated Milestone linking auto plan and goal",
		objects.FieldKeyStatus:            objects.ObjectStatusNotStarted,
		objects.FieldKeyRelatedObjectRefs: []any{planID},
		objects.FieldKeyGoalRefs:          []any{goalID},
		objects.FieldKeyNamespaceID:       "zqk:kernel",
		objects.FieldKeyCreatedAt:         nowUTC,
		objects.FieldKeyCreatedBy:         objects.DefaultSystemAccountID,
		objects.FieldKeyUpdatedAt:         nowUTC,
		objects.FieldKeyUpdatedBy:         objects.DefaultSystemAccountID,
	}
	if err := proc.Storage().Create(ctx, secCtx, milestone); err != nil {
		return "", "", "", errfmt.Newf("failed to create auto milestone").Wrap(err)
	}

	// Flush mutation visibility for the newly scaffolded kinds to ensure they are visible for validation
	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if flushErr := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, proc.Storage(), proc.ProjectRoot(), []string{"goal", "priority_plan", "milestone"}); flushErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn("Delayed index visibility after scaffolding plan resources").
			String("error", flushErr.Error()).
			Log()
	}

	return planID, milestoneID, goalID, nil
}
