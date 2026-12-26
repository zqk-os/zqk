package object

import (
	"context"
	"fmt"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"

	"github.com/zqk-os/zqk/pkg/objects"
)

// NewUpdateCmd creates a new update command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewUpdateCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectUpdateCommandBuilder()
	cli.BindAsyncProgress(cmd, runUpdate)
	cmd.Aliases = []string{"edit"}
	cmd.Args = cobra.MinimumNArgs(0)
	ensureCmdAnnotations(cmd)
	cmd.Annotations[AnnotationKindValidate] = KindValidateUpdateAllKindFlag
	return cmd
}

func runUpdate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if wave2OptionalBoolFlag(cmd, "all") {
			return runUpdateAll(cmd, args)
		}

		rawIDs, err := resolveUpdateTargetIDs(cmd, args, proc)
		if err != nil {
			return err
		}
		if len(rawIDs) > 1 {
			return runMultiTargetUpdate(cmd, proc, rawIDs)
		}

		return runSingleTargetUpdate(cmd, proc, rawIDs)
	})(cmd, args)
}

func resolveUpdateTargetIDs(cmd *cobra.Command, args []string, proc *cli.Processor) ([]string, error) {
	// Positional kind before ID(s) can be provided symmetrically
	idArgs := args
	if len(args) >= 2 && !strings.Contains(args[0], ",") && !strings.Contains(args[0], "-") {
		if _, err := objects.ResolveAndValidateKindForProject(proc.ProjectRoot(), args[0]); err == nil {
			idArgs = args[1:]
		}
	}

	// positional comma lists must expand like delete.
	rawIDs := expandObjectIDArgs(cmd, idArgs)

	if len(rawIDs) == 0 {
		fileID, err := extractObjectIDFromUpdateFile(cmd, proc)
		if err != nil {
			return nil, cli.Guard(cmd).Err(err).Return()
		}
		if fileID != emptyValue {
			rawIDs = []string{fileID}
		}
	}

	if len(rawIDs) == 0 {
		return nil, cli.Guard(cmd).Require(false, "object ID is required (pass <ID> argument or include 'id' in --file)").Return()
	}
	return rawIDs, nil
}

func runMultiTargetUpdate(cmd *cobra.Command, proc *cli.Processor, rawIDs []string) error {
	relaxed := wave2OptionalBoolFlag(cmd, "relaxed")
	if relaxed {
		setCacheCheckerForBatchCreation(proc)
	}
	force := wave2OptionalBoolFlag(cmd, "force")
	override := wave2OptionalBoolFlag(cmd, "override")

	var bulkItems []storage.BulkUpdateItem
	var affectedKinds []string
	kindSet := make(map[string]bool)

	for _, arg := range rawIDs {
		item, kind, ok, err := buildMultiTargetUpdateItem(cmd, proc, arg, force, override)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		bulkItems = append(bulkItems, item)
		if kind != "" && !kindSet[kind] {
			kindSet[kind] = true
			affectedKinds = append(affectedKinds, kind)
		}
	}

	bulkCtx, err := buildBulkUpdateOperationContext(cmd, proc, relaxed, affectedKinds)
	if err != nil {
		return err
	}
	if isDryRunRequested(cmd) {
		return cli.FormatOutput(cmd, newMultiTargetUpdateDryRunResult(bulkItems))
	}
	result, err := proc.Storage().BulkUpdate(bulkCtx, proc.SecurityContext(), bulkItems)
	if err != nil {
		return cli.Guard(cmd).Err(err).Wrapf("bulk update failed").Return()
	}

	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	wave2LogBestEffortErr(storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, proc.Storage(), proc.ProjectRoot(), affectedKinds))
	proc.TriggerCacheFreshnessCheck("bulk_update", affectedKinds)

	outputBulkResult(cmd, result, string(proc.Format()), "update")
	return nil
}

// multiTargetUpdateDryRunResult previews a guarded multi-ID update without writing.
type multiTargetUpdateDryRunResult struct {
	Message string                     `json:"message" yaml:"message"`
	Items   []multiTargetUpdateDryItem `json:"items" yaml:"items"`
}

type multiTargetUpdateDryItem struct {
	ID      string         `json:"id" yaml:"id"`
	Updates map[string]any `json:"updates" yaml:"updates"`
}

func newMultiTargetUpdateDryRunResult(bulkItems []storage.BulkUpdateItem) multiTargetUpdateDryRunResult {
	items := make([]multiTargetUpdateDryItem, 0, len(bulkItems))
	for _, item := range bulkItems {
		items = append(items, multiTargetUpdateDryItem{ID: item.ID, Updates: item.Updates})
	}
	return multiTargetUpdateDryRunResult{
		Message: fmt.Sprintf("Would update %d objects (dry-run, no changes made)", len(items)),
		Items:   items,
	}
}

func buildMultiTargetUpdateItem(
	cmd *cobra.Command,
	proc *cli.Processor,
	arg string,
	force, override bool,
) (storage.BulkUpdateItem, string, bool, error) {
	id, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", arg)
	if err != nil {
		return storage.BulkUpdateItem{}, "", false, cli.Guard(cmd).Err(err).Wrapf("semantic routing failed").Return()
	}

	current, updates, ok := prepareMultiTargetUpdates(cmd, proc, id, force)
	if !ok {
		return storage.BulkUpdateItem{}, "", false, nil
	}

	if current != nil && proc.ProjectRoot() != emptyValue && !force && !override {
		updates = filterBulkUpdateFieldsByACL(proc, current, updates)
	}

	addOptimisticLocking(cmd, updates)
	kind := objects.GetString(updates, objects.FieldKeyKind)
	if current != nil {
		kind = objects.GetString(current, objects.FieldKeyKind)
	}
	if err := guardUpdateManualMutations(cmd, proc, id, kind, current, updates); err != nil {
		return storage.BulkUpdateItem{}, "", false, err
	}
	return storage.BulkUpdateItem{ID: id, Updates: updates}, kind, true, nil
}

func prepareMultiTargetUpdates(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	force bool,
) (map[string]any, map[string]any, bool) {
	current, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
	if err != nil && (!force || err != storage.ErrObjectNotFound && !strings.Contains(err.Error(), "not found")) {
		logging.FluentEvent(proc.Logger()).Error("Failed to read object", err).ObjectID(id).Log()
		return nil, nil, false
	}
	if force && err != nil {
		current = nil
	}

	updates, mapErr := buildUpdatesMap(cmd, proc, current)
	if mapErr != nil {
		wave2LogBestEffortErr(mapErr)
		return nil, nil, false
	}
	if len(updates) == 0 {
		return nil, nil, false
	}
	return current, updates, true
}

func filterBulkUpdateFieldsByACL(proc *cli.Processor, current, updates map[string]any) map[string]any {
	loader := objects.GetGlobalSpecLoader()
	sac := mcp.NewSpecAccessControlFromObjectsLoader(loader)
	if sac == nil {
		return updates
	}
	filtered := make(map[string]any)
	for k, v := range updates {
		if sac.HasFieldAccess(k, current, proc.SecurityContext(), "write") {
			filtered[k] = v
		}
	}
	return filtered
}

func buildBulkUpdateOperationContext(cmd *cobra.Command, proc *cli.Processor, relaxed bool, affectedKinds []string) (context.Context, error) {
	bulkCtx := proc.OperationContext()
	if relaxed {
		bulkCtx = pkgctx.WithRelaxedValidation(bulkCtx, true)
	}
	if len(wave2OptionalStringArrayFlag(cmd, "unset-field")) > 0 {
		bulkCtx = pkgctx.WithUnsetFieldOperation(bulkCtx, true)
	}
	for _, k := range affectedKinds {
		var glassErr error
		bulkCtx, glassErr = withUpdateBreakGlass(cmd, bulkCtx, k)
		if glassErr != nil {
			return nil, cli.Guard(cmd).Require(false, glassErr.Error()).Return()
		}
	}
	return bulkCtx, nil
}

func guardUpdateManualMutations(cmd *cobra.Command, proc *cli.Processor, id, kind string, current, updates map[string]any) error {
	if err := guardManualStatusUpdate(cmd, proc, id, kind, current, updates); err != nil {
		return err
	}
	if err := guardManualRefFieldUpdates(cmd, proc, id, kind, current, updates); err != nil {
		return err
	}
	return guardManualSystemProvenanceFields(cmd, proc, id, kind, current, updates)
}

func runSingleTargetUpdate(cmd *cobra.Command, proc *cli.Processor, rawIDs []string) error {
	id, err := resolveSingleObjectID(cmd, proc, rawIDs)
	if err != nil {
		return err
	}

	logging.FluentEvent(proc.Logger()).Debug("Updating object").
		ObjectID(id).
		Log()

	force := wave2OptionalBoolFlag(cmd, "force")
	current, reconstituteUnreadable, err := readSingleUpdateCurrentObject(cmd, proc, id, force)
	if err != nil {
		return err
	}

	updates, err := buildUpdatesMap(cmd, proc, current)
	if err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	override := wave2OptionalBoolFlag(cmd, "override")
	updates, err = applySingleUpdateWriteACL(cmd, proc, id, current, updates, force, override)
	if err != nil {
		return err
	}

	logging.FluentEvent(proc.Logger()).Debug("Prepared updates").
		ObjectID(id).
		Int("field_count", len(updates)).
		Log()

	addOptimisticLocking(cmd, updates)

	previewUpdates, err := preflightSingleUpdateDryRun(cmd, proc, id, current, updates, force, reconstituteUnreadable)
	if err != nil {
		return err
	}
	handled, err := handleDryRunAndRelaxed(cmd, proc, func() (bool, error) {
		return handleUpdateDryRun(cmd, id, current, previewUpdates, proc)
	})
	if err != nil {
		return err
	}
	if handled {
		return nil
	}

	if current == nil && force {
		if err := executeForceCreateUpdate(cmd, proc, id, updates); err != nil {
			return err
		}
	} else {
		current, err = executeNormalObjectUpdate(cmd, proc, id, current, updates, reconstituteUnreadable)
		if err != nil {
			return err
		}
	}

	return finalizeSingleObjectUpdate(cmd, proc, id, current, updates)
}

func readSingleUpdateCurrentObject(cmd *cobra.Command, proc *cli.Processor, id string, force bool) (map[string]any, bool, error) {
	current, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
	if err == nil {
		return current, false, nil
	}
	switch {
	case (err == storage.ErrObjectNotFound || strings.Contains(err.Error(), "not found")) && force:
		return nil, false, nil
	case storage.LiveCASBlobUnreadable(err):
		// Committed conflict / hash mismatch: --file rewrite replaces the live blob.
		return nil, true, nil
	default:
		logging.FluentEvent(proc.Logger()).Error("Failed to read object", err).
			ObjectID(id).
			Log()
		return nil, false, cli.Guard(cmd).Err(err).Wrapf("failed to read object: %w").Return()
	}
}

func applySingleUpdateWriteACL(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	current, updates map[string]any,
	force, override bool,
) (map[string]any, error) {
	requestedFieldCount := len(updates)
	deniedFields := make([]string, 0)
	if current != nil && proc.ProjectRoot() != emptyValue && !force && !override && !skipObjectGetFieldACL(proc.SecurityContext()) {
		loader := objects.GetGlobalSpecLoader()
		sac := mcp.NewSpecAccessControlFromObjectsLoader(loader)
		if sac != nil {
			filtered := make(map[string]any)
			for k, v := range updates {
				if storage.IsFieldUnset(v) || sac.HasFieldAccess(k, current, proc.SecurityContext(), "write") {
					filtered[k] = v
				} else {
					deniedFields = append(deniedFields, k)
				}
			}
			updates = filtered
		}
	}

	if len(updates) > 0 {
		return updates, nil
	}
	if requestedFieldCount > 0 && len(deniedFields) > 0 {
		logging.FluentEvent(proc.Logger()).Warn("All requested field updates denied by field-level permissions").
			ObjectID(id).
			Int("denied_field_count", len(deniedFields)).
			Log()
		return nil, cli.Guard(cmd).Require(false,
			fmt.Sprintf("all requested field updates denied by field-level permissions (denied: %s); use a writable field, elevate context, or --override",
				strings.Join(deniedFields, ", "))).Return()
	}
	logging.FluentEvent(proc.Logger()).Warn("No updates provided for object update").
		ObjectID(id).
		Log()
	return nil, cli.Guard(cmd).Require(false, "no updates provided (use --file, --data, --field, --add-ref/--remove-ref, --unset-field, --auto-status, or pipe from stdin)").Return()
}

func executeForceCreateUpdate(cmd *cobra.Command, proc *cli.Processor, id string, updates map[string]any) error {
	objKind := objects.GetString(updates, objects.FieldKeyKind)
	when.When(func() bool { return objKind == emptyValue }).Then(func() {
		when.When(func() bool { return strings.HasPrefix(id, "BLI-") }).Then(func() { objKind = pplanKindBacklogItem }).
			OrElseWhen(func() bool { return strings.HasPrefix(id, "GOAL-") }).Then(func() { objKind = "goal" }).
			OrElse(func() { objKind = pplanKindBacklogItem }).Run()
	}).Run()

	mergedObj := make(map[string]any, len(updates))
	mergedObj[objects.FieldKeyID] = id
	mergedObj[objects.FieldKeyKind] = objKind
	for k, v := range updates {
		mergedObj[k] = v
	}

	if normalizedObj, normErr := NormalizeObjectValues(mergedObj, objKind); normErr != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to normalize object values").
			WithError(normErr).
			Log()
	} else {
		mergedObj = normalizedObj
	}

	clipkg.EmitContextHUD(proc.OperationContext(), proc.SecurityContext(), mergedObj, "creating (via force)", id)

	createCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), id, objKind, "")
	if createErr := proc.Storage().Create(createCtx, proc.SecurityContext(), mergedObj); createErr != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to create object with --force", createErr).
			ObjectID(id).
			Log()
		return cli.Guard(cmd).Err(createErr).Wrapf("failed to create object with --force: %w").Return()
	}
	logging.FluentEvent(proc.Logger()).Info("Created object with --force (object didn't exist)").
		ObjectID(id).
		Log()
	return nil
}

// preparedObjectUpdate is the guarded, normalized mutation shared by commit and --dry-run.
type preparedObjectUpdate struct {
	current map[string]any
	updates map[string]any
	opCtx   context.Context
}

// prepareNormalObjectUpdate normalizes updates, arms break-glass, and runs the manual
// status/ref/provenance guards. It performs no writes.
func prepareNormalObjectUpdate(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	current, updates map[string]any,
	reconstituteUnreadable bool,
) (preparedObjectUpdate, error) {
	if current == nil {
		current = make(map[string]any, len(updates))
		for k, v := range updates {
			current[k] = v
		}
		current[objects.FieldKeyID] = id
	}
	objKind := objects.GetString(current, objects.FieldKeyKind)

	if normalizedUpdates, normErr := NormalizeObjectValues(updates, objKind); normErr != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to normalize update values").
			WithError(normErr).
			Log()
	} else {
		updates = normalizedUpdates
	}

	opCtx := buildUpdateCacheContext(proc, id, updates, objKind)
	if wave2OptionalBoolFlag(cmd, "relaxed") {
		opCtx = pkgctx.WithRelaxedValidation(opCtx, true)
	}
	if len(wave2OptionalStringArrayFlag(cmd, "unset-field")) > 0 {
		opCtx = pkgctx.WithUnsetFieldOperation(opCtx, true)
	}
	var glassErr error
	opCtx, glassErr = withUpdateBreakGlass(cmd, opCtx, objKind)
	if glassErr != nil {
		return preparedObjectUpdate{}, cli.Guard(cmd).Require(false, glassErr.Error()).Return()
	}

	// --file rewrite of an unreadable live blob reconstitutes occupancy; status in
	// the replacement map is the recovered value, not a lifecycle hop.
	if !reconstituteUnreadable {
		if err := guardUpdateManualMutations(cmd, proc, id, objKind, current, updates); err != nil {
			return preparedObjectUpdate{}, err
		}
	}
	return preparedObjectUpdate{current: current, updates: updates, opCtx: opCtx}, nil
}

// preflightSingleUpdateDryRun runs the commit path's preparation under --dry-run so a
// preview is refused exactly where the real update would be. Force-create has no guards.
func preflightSingleUpdateDryRun(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	current, updates map[string]any,
	force, reconstituteUnreadable bool,
) (map[string]any, error) {
	if !isDryRunRequested(cmd) || (current == nil && force) {
		return updates, nil
	}
	prepared, err := prepareNormalObjectUpdate(cmd, proc, id, current, updates, reconstituteUnreadable)
	if err != nil {
		return nil, err
	}
	return prepared.updates, nil
}

func executeNormalObjectUpdate(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	current, updates map[string]any,
	reconstituteUnreadable bool,
) (map[string]any, error) {
	prepared, err := prepareNormalObjectUpdate(cmd, proc, id, current, updates, reconstituteUnreadable)
	if err != nil {
		return nil, err
	}

	clipkg.EmitContextHUD(proc.OperationContext(), proc.SecurityContext(), prepared.current, "mutating", id)

	if err := proc.Storage().Update(prepared.opCtx, proc.SecurityContext(), id, prepared.updates); err != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to update object", err).
			ObjectID(id).
			Log()
		return nil, cli.Guard(cmd).Err(err).Wrapf("failed to update object: %w").Return()
	}
	return prepared.current, nil
}

func finalizeSingleObjectUpdate(cmd *cobra.Command, proc *cli.Processor, id string, current, updates map[string]any) error {
	objKind := resolveFinalUpdatedObjectKind(current, updates)

	// Write-behind: ensure next zqk process can read the object immediately after update/create-via-force.
	dur, err := executeDurabilityFlush(proc, []string{objKind})
	if err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Persist flush after object update timed out, but object is durable").
			WithError(err).
			ObjectID(id).
			String(objects.FieldKeyKind, objKind).
			Log()
		if id != emptyValue {
			fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString(fmt.Sprintf("Warning: Object '%s' updated successfully, but index refresh is delayed.", id)))
		} else {
			fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString("Warning: Object updated successfully, but index refresh is delayed."))
		}
	}
	logSlowCLIObjectMutationFlush(proc.Logger(), "update", id, []string{objKind}, dur, 0)
	proc.TriggerCacheFreshnessCheck("update", []string{objKind})

	objData, readErr := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
	if readErr != nil {
		objData = make(map[string]any)
		for k, v := range current {
			objData[k] = v
		}
		for k, v := range updates {
			objData[k] = v
		}
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONRPC || format == cli.FormatStream {
		return cli.FormatOutput(cmd, objData)
	}

	msg := clipkg.FormatUpdateSuccessMessage(id, false, "object", proc.Logger())
	return cli.WriteOutput(cmd, []byte(msg))
}

func resolveFinalUpdatedObjectKind(current, updates map[string]any) string {
	if current != nil {
		return objects.GetString(current, objects.FieldKeyKind)
	}
	if kind := objects.GetString(updates, objects.FieldKeyKind); kind != emptyValue {
		return kind
	}
	return pplanKindBacklogItem
}

func enforceActivePlanMembership(ctx context.Context, secCtx *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, id string) error {
	// Child-owned membership: BLI.priority_plan_ref must point at an execution-facing plan
	// (active = shovel-ready, in_progress = scope locked). Parent backlog_item_refs is not required.
	item, err := sp.Read(ctx, secCtx, id)
	if err != nil || item == nil {
		return fmt.Errorf("failed to read backlog item %s for plan membership check", id)
	}
	planID, _ := item[objects.FieldKeyPriorityPlanRef].(string)
	if planID == emptyValue {
		return fmt.Errorf("backlog item '%s' has no priority_plan_ref; cannot enter in_progress", id)
	}
	plan, err := sp.Read(ctx, secCtx, planID)
	if err != nil || plan == nil {
		return fmt.Errorf("priority_plan_ref %s not found for backlog item '%s'", planID, id)
	}
	planStatus, _ := plan[objects.FieldKeyStatus].(string)
	if validation.PlanStatusAllowsBacklogInProgress(planStatus) {
		return nil
	}
	return validation.ErrBacklogInProgressRequiresExecutionFacingPlan(id, planID, planStatus)
}

func enforcePriorityOrder(ctx context.Context, secCtx *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, id string) error {
	filter := storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
	}
	res, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return fmt.Errorf("failed to query active priority plans: %w", err)
	}
	if res == nil || len(res.Objects) == 0 {
		return nil
	}

	plan := res.Objects[0]
	if refs, ok := plan[objects.FieldKeyBacklogItemRefs].([]any); ok {
		var firstActiveItem string
		for _, ref := range refs {
			if strRef, ok := ref.(string); ok {
				item, err := sp.Read(ctx, secCtx, strRef)
				if err == nil && item != nil {
					status, _ := item[objects.FieldKeyStatus].(string)
					if status != "complete" && status != "archived" {
						firstActiveItem = strRef
						break
					}
				}
			}
		}

		if firstActiveItem != "" && firstActiveItem != id {
			return fmt.Errorf("priority order violation: item '%s' has higher priority and must be completed before '%s'. Use --force to override", firstActiveItem, id)
		}
	}
	return nil
}
