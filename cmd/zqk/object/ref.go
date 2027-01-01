package object

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

type refAddOptions struct {
	explicitField string
	override      bool
	reasonCode    string
}

type refRemoveOptions struct {
	allFlag       bool
	kindFlag      string
	explicitField string
	parkFlag      bool
}

type refSourceState struct {
	id   string
	kind string
	spec *objects.Spec
	obj  map[string]any
}

type refRemoveStatusChange struct {
	ObjectID string `json:"object_id"`
	Before   string `json:"status_before"`
	After    string `json:"status_after"`
	Reason   string `json:"status_change_reason"`
}

type refRemoveJSONResult struct {
	SourceID           string `json:"source_id"`
	TargetID           string `json:"target_id,omitempty"`
	Removed            bool   `json:"removed"`
	StatusObjectID     string `json:"status_object_id,omitempty"`
	StatusBefore       string `json:"status_before,omitempty"`
	StatusAfter        string `json:"status_after,omitempty"`
	StatusChangeReason string `json:"status_change_reason,omitempty"`
}

// NewRefCmd creates the top-level 'object ref' command.
func NewRefCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectRefCommandBuilder()
	cmd.AddCommand(NewRefAddCmd())
	cmd.AddCommand(NewRefRemoveCmd())
	return cmd
}

// NewRefAddCmd creates the 'object ref add' subcommand.
func NewRefAddCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectRefAddCommandBuilder()
	cli.BindAsyncProgress(cmd, runRefAdd)
	return cmd
}

func readStringFlagOrDefault(cmd *cobra.Command, name string) string {
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return ""
	}
	return val
}

func readRefAddOptions(cmd *cobra.Command) refAddOptions {
	override := cli.OptionalBoolFlag(cmd, "override")
	if cli.OptionalBoolFlag(cmd, "force") {
		override = true
	}
	return refAddOptions{
		explicitField: readStringFlagOrDefault(cmd, "field"),
		override:      override,
		reasonCode:    readStringFlagOrDefault(cmd, "reason-code"),
	}
}

func readRefRemoveOptions(cmd *cobra.Command) refRemoveOptions {
	return refRemoveOptions{
		allFlag:       cli.OptionalBoolFlag(cmd, "all"),
		kindFlag:      readStringFlagOrDefault(cmd, "kind"),
		explicitField: readStringFlagOrDefault(cmd, "field"),
		parkFlag:      cli.OptionalBoolFlag(cmd, "park"),
	}
}

func buildRefUpdateContext(cmd *cobra.Command, proc *cli.Processor, objID, objKind string, override bool, reasonCode string) (context.Context, error) {
	updateCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), objID, objKind, "")
	if !override {
		return updateCtx, nil
	}
	rc := reasonCode
	if rc == "" {
		rc = "cli object ref add --override"
	}
	updateCtx = pkgctx.WithLifecycleBreakGlass(updateCtx, rc)
	if storage.IsCoreKernelKind(objKind) {
		coreCtx, coreErr := withCoreDeleteReasonFromFlags(cmd, updateCtx)
		if coreErr != nil {
			return nil, coreErr
		}
		updateCtx = coreCtx
	}
	return updateCtx, nil
}

func flushRefMutationVisibility(proc *cli.Processor, op string, affectedKinds []string) {
	if len(affectedKinds) == 0 {
		if err := storage.FlushPendingReverseReferenceIndexPersistForProject(proc.ProjectRoot()); err != nil {
			logging.FluentEvent(proc.Logger()).Warn(op + ": reverse-reference index flush failed").
				WithError(err).
				Log()
		}
		return
	}
	flushObjectMutationVisibility(proc, op, affectedKinds)
}

func runRefAdd(cmd *cobra.Command, args []string) error {
	sourceRawIDs := strings.Split(args[0], ",")
	targetRawIDs := args[1:]
	opts := readRefAddOptions(cmd)

	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		for _, sourceRawID := range sourceRawIDs {
			sourceRawID = strings.TrimSpace(sourceRawID)
			if sourceRawID == "" {
				continue
			}
			if err := runRefAddForSource(cmd, proc, sourceRawID, targetRawIDs, opts); err != nil {
				return err
			}
		}
		return nil
	})(cmd, args)
}

func finishRefMutationSuccess(cmd *cobra.Command, proc *cli.Processor, op string, affectedKinds []string, msg string) {
	flushRefMutationVisibility(proc, op, affectedKinds)
	logging.FluentEvent(proc.Logger()).Info(msg).Log()
	cmd.Println(msg)
	// Ensure post-print processor cleanup/close cannot turn a committed,
	// printed success into a timeout exit code (GH-1370).
	process.MarkCommandCommitted()
}

func resolveRefFormat(cmd *cobra.Command, proc *cli.Processor) cli.OutputFormat {
	if cmd != nil && cmd.Flags().Changed(cli.FlagFormat) {
		if f, err := cmd.Flags().GetString(cli.FlagFormat); err == nil && strings.TrimSpace(f) != "" {
			return cli.OutputFormat(strings.ToLower(strings.TrimSpace(f)))
		}
	}
	return proc.Format()
}

func resolveRefRemoveStatusChange(objID, objKind string, obj map[string]any, fieldName, removedRefID string, updates map[string]any) *refRemoveStatusChange {
	statusChecker := objects.GetGlobalStatusChecker()
	beforeStatus := objects.GetString(obj, objects.FieldKeyStatus)
	if statusChecker.Role(objKind, beforeStatus) != objects.LifecycleRoleShovelReady {
		return nil
	}
	afterStatus := demoteUnlinkedChildStatus(objKind, beforeStatus)
	if afterStatus == "" || afterStatus == beforeStatus {
		return nil
	}
	updates[objects.FieldKeyStatus] = afterStatus
	return &refRemoveStatusChange{
		ObjectID: objID,
		Before:   beforeStatus,
		After:    afterStatus,
		Reason:   fmt.Sprintf("removing %s %s invalidated %s lifecycle preconditions", fieldName, removedRefID, beforeStatus),
	}
}

func formatRefRemoveMessage(baseMsg string, statusChange *refRemoveStatusChange) string {
	if statusChange == nil {
		return baseMsg
	}
	return fmt.Sprintf("%s\nstatus changed: %s %s -> %s (%s)", baseMsg, statusChange.ObjectID, statusChange.Before, statusChange.After, statusChange.Reason)
}

func finishRefRemoveSuccess(cmd *cobra.Command, proc *cli.Processor, affectedKinds []string, sourceID, targetID, baseMsg string, statusChange *refRemoveStatusChange) error {
	msg := formatRefRemoveMessage(baseMsg, statusChange)
	if resolveRefFormat(cmd, proc) != cli.FormatJSON {
		finishRefMutationSuccess(cmd, proc, "ref_remove", affectedKinds, msg)
		return nil
	}
	flushRefMutationVisibility(proc, "ref_remove", affectedKinds)
	logging.FluentEvent(proc.Logger()).Info(strings.ReplaceAll(msg, "\n", "; ")).Log()
	result := refRemoveJSONResult{
		SourceID: sourceID,
		TargetID: targetID,
		Removed:  true,
	}
	if statusChange != nil {
		result.StatusObjectID = statusChange.ObjectID
		result.StatusBefore = statusChange.Before
		result.StatusAfter = statusChange.After
		result.StatusChangeReason = statusChange.Reason
	}
	if err := cli.FormatOutputAs(cmd, cli.FormatJSON, result); err != nil {
		return cli.Guard(cmd).Err(errfmt.Errorf("failed to format ref remove output: %w", err)).Return()
	}
	// Ensure post-print processor cleanup/close cannot turn a committed,
	// printed success into a timeout exit code (GH-1370).
	process.MarkCommandCommitted()
	return nil
}

func loadRefSourceState(cmd *cobra.Command, proc *cli.Processor, sourceRawID string) (refSourceState, error) {
	sourceID, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", sourceRawID)
	if err != nil {
		return refSourceState{}, cli.Guard(cmd).Err(errfmt.Errorf("failed to resolve source ID %s: %w", sourceRawID, err)).Return()
	}
	sourceObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), sourceID)
	if err != nil {
		return refSourceState{}, cli.Guard(cmd).Err(errfmt.Errorf("source object %s not found: %w", sourceID, err)).Return()
	}
	sourceKind := objects.GetString(sourceObj, objects.FieldKeyKind)
	return refSourceState{
		id:   sourceID,
		kind: sourceKind,
		spec: loadSpecForKind(sourceKind),
		obj:  sourceObj,
	}, nil
}

func resolveInvertedRefField(source refSourceState, targetKind string, targetObj map[string]any, explicitField string) (string, bool, bool) {
	if explicitField != "" || hasSpecificRefField(source.spec, source.obj, targetKind) {
		return "", false, false
	}
	targetSpec := loadSpecForKind(targetKind)
	if !hasSpecificRefField(targetSpec, targetObj, source.kind) {
		return "", false, false
	}
	invField, invIsSlice := resolveSpecificRefField(targetSpec, targetObj, source.kind)
	if invField == "" {
		return "", false, false
	}
	return invField, invIsSlice, true
}

func runRefAddForSource(cmd *cobra.Command, proc *cli.Processor, sourceRawID string, targetRawIDs []string, opts refAddOptions) error {
	source, err := loadRefSourceState(cmd, proc, sourceRawID)
	if err != nil {
		return err
	}

	updates := make(map[string]any)
	kinds := newFlushKindTracker(len(targetRawIDs) + 1)
	kinds.add(source.kind)
	var associatedLivePlanID string
	invertedHandled := false

	for _, rawTarget := range targetRawIDs {
		targetID, targetKind, targetObj, readErr := resolveAndReadRefTarget(cmd, proc, source.id, rawTarget)
		if readErr != nil {
			return readErr
		}
		handled, invErr := tryAddInvertedRef(cmd, proc, source, targetID, targetKind, targetObj, opts)
		if invErr != nil {
			return invErr
		}
		if handled {
			invertedHandled = true
			continue
		}
		livePlanID, applyErr := applyDirectRefTarget(cmd, proc, source, targetID, targetKind, targetObj, opts, updates)
		if applyErr != nil {
			return applyErr
		}
		if livePlanID != "" {
			associatedLivePlanID = livePlanID
		}
		kinds.add(targetKind)
	}

	if len(updates) == 0 {
		if !invertedHandled {
			cmd.Println("No reference changes required (idempotent).")
		}
		return nil
	}

	cleanLegacyKeys(source.obj, updates)
	updateCtx, ctxErr := buildRefUpdateContext(cmd, proc, source.id, source.kind, opts.override, opts.reasonCode)
	if ctxErr != nil {
		return cli.Guard(cmd).Err(ctxErr).Return()
	}
	if err := proc.Storage().Update(updateCtx, proc.SecurityContext(), source.id, updates); err != nil {
		return cli.Guard(cmd).Err(errfmt.Errorf("failed to update references on %s: %w", source.id, err)).Return()
	}
	if associatedLivePlanID != "" {
		lifecycle.NoteOpenCountableMemberEntered(context.WithoutCancel(proc.OperationContext()), proc.Storage(), associatedLivePlanID)
	}

	msg := fmt.Sprintf(strutil.GlyphSuccess+" Successfully added reference(s) to %s", source.id)
	finishRefMutationSuccess(cmd, proc, "ref_add", kinds.kinds(), msg)
	return nil
}

func resolveAndReadRefTarget(cmd *cobra.Command, proc *cli.Processor, sourceID, rawTarget string) (string, string, map[string]any, error) {
	targetID, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", rawTarget)
	if err != nil {
		return "", "", nil, cli.Guard(cmd).Err(errfmt.Errorf("failed to resolve target ID %s: %w", rawTarget, err)).Return()
	}
	if sourceID == targetID {
		return "", "", nil, cli.Guard(cmd).Err(errfmt.Errorf("cannot reference self (%s)", sourceID)).Return()
	}
	targetObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), targetID)
	if err != nil {
		return "", "", nil, cli.Guard(cmd).Err(errfmt.Errorf("target object %s not found: %w", targetID, err)).Return()
	}
	return targetID, objects.GetString(targetObj, objects.FieldKeyKind), targetObj, nil
}

func validatePlanAssociationGate(cmd *cobra.Command, childKind, childID, childStatus, planID, planStatus string, opts refAddOptions) (string, error) {
	statusRole := objects.GetGlobalStatusChecker()
	if statusRole.Role(childKind, childStatus) == objects.LifecycleRoleTerminal {
		return "", cli.Guard(cmd).Err(errfmt.Errorf("association denied: %s %s is in terminal status %s", childKind, childID, childStatus)).Return()
	}
	if statusRole.Role(objects.KindPriorityPlan, planStatus) == objects.LifecycleRoleTerminal {
		return "", cli.Guard(cmd).Err(errfmt.Errorf("association denied: priority plan %s is in terminal status %s", planID, planStatus)).Return()
	}
	if planStatus == objects.ObjectStatusInProgress || planStatus == objects.ObjectStatusActive {
		if !opts.override {
			return "", cli.Guard(cmd).Err(errfmt.Errorf("association denied: priority plan %s is '%s' (sealed / execution-facing); pass --override --reason-code <reason> to attach with a recorded reason, reopen grooming with '%s', or open a grooming plan for new work instead of stuffing the locked column", planID, planStatus, paths.CLIUsage("object", "demote", planID, "--to", "grooming"))).Return()
		}
		if opts.reasonCode == "" {
			return "", cli.Guard(cmd).Require(false, "--reason-code is required when using --override on sealed priority plans").Return()
		}
		return planID, nil
	}
	return "", nil
}

func tryAddInvertedRef(cmd *cobra.Command, proc *cli.Processor, source refSourceState, targetID, targetKind string, targetObj map[string]any, opts refAddOptions) (bool, error) {
	invField, invIsSlice, ok := resolveInvertedRefField(source, targetKind, targetObj, opts.explicitField)
	if !ok {
		return false, nil
	}
	if !storage.IsDraftPlaneOnly(proc.ProjectRoot(), targetKind, targetID) && storage.IsDraftPlaneOnly(proc.ProjectRoot(), source.kind, source.id) {
		return true, cli.Guard(cmd).Err(formatCrossPlaneRefError(targetID, targetKind, source.id, source.kind, source.obj)).Return()
	}

	statusRole := objects.GetGlobalStatusChecker()
	targetStatus := objects.GetString(targetObj, objects.FieldKeyStatus)
	sourceStatus := objects.GetString(source.obj, objects.FieldKeyStatus)
	if source.kind == objects.KindPriorityPlan {
		if _, err := validatePlanAssociationGate(cmd, targetKind, targetID, targetStatus, source.id, sourceStatus, opts); err != nil {
			return true, err
		}
	} else {
		if statusRole.Role(targetKind, targetStatus) == objects.LifecycleRoleTerminal {
			return true, cli.Guard(cmd).Err(errfmt.Errorf("association denied: %s %s is in terminal status %s", targetKind, targetID, targetStatus)).Return()
		}
		if statusRole.Role(source.kind, sourceStatus) == objects.LifecycleRoleTerminal {
			return true, cli.Guard(cmd).Err(errfmt.Errorf("association denied: %s %s is in terminal status %s", source.kind, source.id, sourceStatus)).Return()
		}
	}

	targetUpdates := make(map[string]any)
	if err := applyRefValue(cmd, targetObj, targetUpdates, targetID, invField, invIsSlice, source.id, true); err != nil {
		return true, err
	}
	if len(targetUpdates) == 0 {
		cmd.Printf("Reference %s -> %s is already up to date (idempotent).\n", targetID, source.id)
		return true, nil
	}

	cleanLegacyKeys(targetObj, targetUpdates)
	updateCtx, ctxErr := buildRefUpdateContext(cmd, proc, targetID, targetKind, opts.override, opts.reasonCode)
	if ctxErr != nil {
		return true, cli.Guard(cmd).Err(ctxErr).Return()
	}
	if err := proc.Storage().Update(updateCtx, proc.SecurityContext(), targetID, targetUpdates); err != nil {
		return true, cli.Guard(cmd).Err(errfmt.Errorf("failed to link %s to %s: %w", targetID, source.id, err)).Return()
	}
	if source.kind == objects.KindPriorityPlan {
		lifecycle.NoteOpenCountableMemberEntered(proc.OperationContext(), proc.Storage(), source.id)
	}
	msg := fmt.Sprintf(strutil.GlyphSuccess+" Successfully linked %s %s to %s %s", targetKind, targetID, source.kind, source.id)
	finishRefMutationSuccess(cmd, proc, "ref_add", []string{targetKind, source.kind}, msg)
	return true, nil
}

func applyDirectRefTarget(cmd *cobra.Command, proc *cli.Processor, source refSourceState, targetID, targetKind string, targetObj map[string]any, opts refAddOptions, updates map[string]any) (string, error) {
	targetField := opts.explicitField
	isSlice := false
	if targetField != "" {
		isSlice = isSliceField(source.spec, source.obj, targetField)
	} else {
		var resolveErr error
		targetField, isSlice, resolveErr = resolveRefFieldForTarget(source.spec, source.obj, targetKind, targetID)
		if resolveErr != nil {
			return "", cli.Guard(cmd).Err(resolveErr).Return()
		}
	}

	if !storage.IsDraftPlaneOnly(proc.ProjectRoot(), source.kind, source.id) && storage.IsDraftPlaneOnly(proc.ProjectRoot(), targetKind, targetID) {
		return "", cli.Guard(cmd).Err(formatCrossPlaneRefError(source.id, source.kind, targetID, targetKind, targetObj)).Return()
	}

	var associatedLivePlanID string
	if targetField == objects.FieldKeyPriorityPlanRef || targetKind == objects.KindPriorityPlan {
		sourceStatus := objects.GetString(source.obj, objects.FieldKeyStatus)
		targetStatus := objects.GetString(targetObj, objects.FieldKeyStatus)
		livePlanID, err := validatePlanAssociationGate(cmd, source.kind, source.id, sourceStatus, targetID, targetStatus, opts)
		if err != nil {
			return "", err
		}
		associatedLivePlanID = livePlanID
	}

	if targetField == objects.FieldKeyRelatedObjectRefs {
		if err := validateRelatedObjectRef(cmd, proc, source.id, source.obj, updates, targetID, targetObj); err != nil {
			return "", err
		}
	}

	if err := applyRefValue(cmd, source.obj, updates, source.id, targetField, isSlice, targetID, false); err != nil {
		return "", err
	}
	return associatedLivePlanID, nil
}

func validateRelatedObjectRef(cmd *cobra.Command, proc *cli.Processor, sourceID string, sourceObj, updates map[string]any, targetID string, targetObj map[string]any) error {
	if sourceID != "" && sourceID == targetID {
		return cli.Guard(cmd).Err(errfmt.Errorf("cannot reference self (%s)", sourceID)).Return()
	}
	if typedField := findInTypedRefFields(sourceObj, updates, targetID); typedField != "" {
		return cli.Guard(cmd).Err(errfmt.Errorf("association denied: target %s is already referenced in typed field '%s'; redundant reference in related_object_refs prohibited", targetID, typedField)).Return()
	}
	for _, rs := range getRefSlice(targetObj, nil, objects.FieldKeyRelatedObjectRefs) {
		if sourceID != "" && refIDFromRef(rs) == sourceID {
			return cli.Guard(cmd).Err(errfmt.Errorf("cycle detected: target %s already references %s in related_object_refs; bidirectional cycle prohibited", targetID, sourceID)).Return()
		}
	}
	if sourceID != "" && hasTransitiveCycle(proc.OperationContext(), proc.SecurityContext(), proc.Storage(), targetID, sourceID, 5) {
		return cli.Guard(cmd).Err(errfmt.Errorf("cycle detected: adding %s to %s.related_object_refs creates a cycle across transitive links", targetID, sourceID)).Return()
	}
	return nil
}

func applyRefValue(cmd *cobra.Command, ownerObj, updates map[string]any, ownerID, field string, isSlice bool, refID string, includeOwnerInErr bool) error {
	if isSlice {
		currentSlice := getRefSlice(ownerObj, updates, field)
		for _, item := range currentSlice {
			if item == refID {
				return nil
			}
		}
		updates[field] = stringSliceToAny(append(currentSlice, refID))
		return nil
	}
	currentVal := getRefScalar(ownerObj, updates, field)
	if currentVal != "" && currentVal != refID {
		if includeOwnerInErr {
			return cli.Guard(cmd).Err(errfmt.Errorf("cannot overwrite scalar reference '%s' on %s (currently pointing to %s); remove existing reference first", field, ownerID, currentVal)).Return()
		}
		return cli.Guard(cmd).Err(errfmt.Errorf("cannot overwrite scalar reference '%s' (currently pointing to %s); remove existing reference first", field, currentVal)).Return()
	}
	if currentVal == refID {
		return nil
	}
	updates[field] = refID
	return nil
}

// NewRefRemoveCmd creates the 'object ref remove' subcommand.
func NewRefRemoveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectRefRemoveCommandBuilder()
	cli.BindAsyncProgress(cmd, runRefRemove)
	return cmd
}

func runRefRemove(cmd *cobra.Command, args []string) error {
	sourceRawID := args[0]
	targetRawIDs := args[1:]
	opts := readRefRemoveOptions(cmd)

	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if !opts.allFlag && opts.kindFlag == "" && opts.explicitField == "" && len(targetRawIDs) == 0 {
			return cli.Guard(cmd).Err(errfmt.Errorf("must specify target ID(s), --kind, --field, or --all to remove references")).Return()
		}

		source, err := loadRefSourceState(cmd, proc, sourceRawID)
		if err != nil {
			return err
		}

		updates, clearedPlanRef, earlyDone, err := collectRefRemoveUpdates(cmd, proc, source, targetRawIDs, opts)
		if err != nil || earlyDone {
			return err
		}
		if len(updates) == 0 {
			if resolveRefFormat(cmd, proc) == cli.FormatJSON {
				result := refRemoveJSONResult{
					SourceID: source.id,
					Removed:  false,
				}
				if err := cli.FormatOutputAs(cmd, cli.FormatJSON, result); err != nil {
					return cli.Guard(cmd).Err(errfmt.Errorf("failed to format ref remove output: %w", err)).Return()
				}
				return nil
			}
			cmd.Println("No matching references found to remove.")
			return nil
		}

		return commitDirectRefRemove(cmd, proc, source, updates, clearedPlanRef, opts.parkFlag)
	})(cmd, args)
}

func collectRefRemoveUpdates(cmd *cobra.Command, proc *cli.Processor, source refSourceState, targetRawIDs []string, opts refRemoveOptions) (map[string]any, string, bool, error) {
	switch {
	case opts.allFlag:
		updates, cleared := collectRefRemoveAll(source.obj, opts.explicitField)
		return updates, cleared, false, nil
	case opts.kindFlag != "":
		updates, cleared := collectRefRemoveByKind(proc, source.obj, opts.kindFlag, opts.explicitField)
		return updates, cleared, false, nil
	case opts.explicitField != "" && len(targetRawIDs) == 0:
		updates, cleared := collectRefRemoveByField(source.obj, opts.explicitField)
		return updates, cleared, false, nil
	default:
		return collectRefRemoveByTargets(cmd, proc, source, targetRawIDs, opts)
	}
}

func unsetRefField(updates map[string]any, key string, val any) string {
	if isSliceVal(val) {
		updates[key] = []any{}
		return ""
	}
	clearedPlan := ""
	if key == objects.FieldKeyPriorityPlanRef {
		if oldPlan, ok := val.(string); ok && oldPlan != "" {
			clearedPlan = oldPlan
		}
	}
	updates[key] = storage.FieldUnset
	return clearedPlan
}

func collectRefRemoveAll(sourceObj map[string]any, explicitField string) (map[string]any, string) {
	updates := make(map[string]any)
	clearedPlanRef := ""
	for k, v := range sourceObj {
		if !strings.HasSuffix(k, "_refs") && (!strings.HasSuffix(k, "_ref") || k == objects.FieldKeyID) {
			continue
		}
		if explicitField != "" && k != explicitField {
			continue
		}
		if cleared := unsetRefField(updates, k, v); cleared != "" {
			clearedPlanRef = cleared
		}
	}
	return updates, clearedPlanRef
}

func collectRefRemoveByKind(proc *cli.Processor, sourceObj map[string]any, kindFlag, explicitField string) (map[string]any, string) {
	updates := make(map[string]any)
	clearedPlanRef := ""
	targetKindCanonical := strings.ToLower(strings.TrimSpace(kindFlag))
	for k, v := range sourceObj {
		if !strings.HasSuffix(k, "_ref") && !strings.HasSuffix(k, "_refs") {
			continue
		}
		if explicitField != "" && k != explicitField {
			continue
		}
		if strings.HasPrefix(k, targetKindCanonical+"_") || strings.Contains(k, targetKindCanonical) {
			if cleared := unsetRefField(updates, k, v); cleared != "" {
				clearedPlanRef = cleared
			}
		} else if k == objects.FieldKeyRelatedObjectRefs {
			updates[k] = filterRelatedRefsExcludingKind(proc, sourceObj, k, targetKindCanonical)
		}
	}
	return updates, clearedPlanRef
}

func filterRelatedRefsExcludingKind(proc *cli.Processor, sourceObj map[string]any, field, targetKindCanonical string) []any {
	slice := getRefSlice(sourceObj, nil, field)
	var kept []string
	for _, itemID := range slice {
		if obj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), itemID); err == nil {
			if strings.EqualFold(objects.GetString(obj, objects.FieldKeyKind), targetKindCanonical) {
				continue
			}
		}
		kept = append(kept, itemID)
	}
	return stringSliceToAny(kept)
}

func collectRefRemoveByField(sourceObj map[string]any, explicitField string) (map[string]any, string) {
	updates := make(map[string]any)
	v, exists := sourceObj[explicitField]
	if !exists {
		return updates, ""
	}
	return updates, unsetRefField(updates, explicitField, v)
}

func collectRefRemoveByTargets(cmd *cobra.Command, proc *cli.Processor, source refSourceState, targetRawIDs []string, opts refRemoveOptions) (map[string]any, string, bool, error) {
	targetIDs := make([]string, 0, len(targetRawIDs))
	for _, raw := range targetRawIDs {
		resolved, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", raw)
		if err != nil {
			return nil, "", false, cli.Guard(cmd).Err(errfmt.Errorf("failed to resolve target ID %s: %w", raw, err)).Return()
		}
		targetIDs = append(targetIDs, resolved)
	}

	var directTargetIDs []string
	for _, tid := range targetIDs {
		handled, err := tryRemoveInvertedRef(cmd, proc, source, tid, opts)
		if err != nil {
			return nil, "", false, err
		}
		if !handled {
			directTargetIDs = append(directTargetIDs, tid)
		}
	}
	if len(directTargetIDs) == 0 {
		return nil, "", true, nil
	}

	updates, clearedPlanRef := filterSourceRefsRemovingTargets(source.obj, directTargetIDs, opts.explicitField)
	return updates, clearedPlanRef, false, nil
}

func tryRemoveInvertedRef(cmd *cobra.Command, proc *cli.Processor, source refSourceState, tid string, opts refRemoveOptions) (bool, error) {
	targetObj, readErr := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), tid)
	if readErr != nil {
		//nolint:nilerr // unreadable target falls back to direct reference removal on source
		return false, nil
	}
	targetKind := objects.GetString(targetObj, objects.FieldKeyKind)
	invField, invIsSlice, ok := resolveInvertedRefField(source, targetKind, targetObj, opts.explicitField)
	if !ok {
		return false, nil
	}

	targetUpdates, isReferenced := buildInvertedRemovalUpdates(targetObj, invField, invIsSlice, source.id)
	if !isReferenced {
		return false, nil
	}

	statusChange := resolveRefRemoveStatusChange(tid, targetKind, targetObj, invField, source.id, targetUpdates)
	updateCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), tid, targetKind, "")
	if err := proc.Storage().Update(updateCtx, proc.SecurityContext(), tid, targetUpdates); err != nil {
		return true, cli.Guard(cmd).Err(errfmt.Errorf("failed to unlink %s from %s: %w", tid, source.id, err)).Return()
	}
	if invField == objects.FieldKeyPriorityPlanRef || source.kind == objects.KindPriorityPlan {
		lifecycle.ApplyPlanChildMembershipRemoved(
			proc.OperationContext(),
			proc.Logger(),
			proc.Storage(),
			proc.ProjectRoot(),
			source.id,
			tid,
			lifecycle.WithPark(opts.parkFlag),
		)
	}
	msg := fmt.Sprintf(strutil.GlyphSuccess+" Successfully removed %s %s association from %s %s", targetKind, tid, source.kind, source.id)
	if err := finishRefRemoveSuccess(cmd, proc, []string{targetKind, source.kind}, source.id, tid, msg, statusChange); err != nil {
		return true, err
	}
	return true, nil
}

func buildInvertedRemovalUpdates(targetObj map[string]any, invField string, invIsSlice bool, sourceID string) (map[string]any, bool) {
	targetUpdates := make(map[string]any)
	if invIsSlice {
		slice := getRefSlice(targetObj, nil, invField)
		var kept []string
		found := false
		for _, item := range slice {
			if item != sourceID {
				kept = append(kept, item)
			} else {
				found = true
			}
		}
		if found {
			targetUpdates[invField] = stringSliceToAny(kept)
		}
		return targetUpdates, found
	}
	if getRefScalar(targetObj, nil, invField) == sourceID {
		targetUpdates[invField] = storage.FieldUnset
		return targetUpdates, true
	}
	return targetUpdates, false
}

func filterSourceRefsRemovingTargets(sourceObj map[string]any, directTargetIDs []string, explicitField string) (map[string]any, string) {
	targetSet := make(map[string]bool, len(directTargetIDs))
	for _, tid := range directTargetIDs {
		targetSet[tid] = true
	}

	updates := make(map[string]any)
	clearedPlanRef := ""
	for k, v := range sourceObj {
		if !strings.HasSuffix(k, "_ref") && !strings.HasSuffix(k, "_refs") {
			continue
		}
		if explicitField != "" && k != explicitField {
			continue
		}
		if isSliceVal(v) {
			slice := getRefSlice(sourceObj, nil, k)
			var kept []string
			for _, itemID := range slice {
				if !targetSet[itemID] {
					kept = append(kept, itemID)
				}
			}
			if len(kept) != len(slice) {
				if len(kept) == 0 {
					updates[k] = storage.FieldUnset
				} else {
					updates[k] = stringSliceToAny(kept)
				}
			}
		} else if scalarVal, ok := v.(string); ok && (targetSet[scalarVal] || (scalarVal == "" && explicitField == k)) {
			if k == objects.FieldKeyPriorityPlanRef {
				clearedPlanRef = scalarVal
			}
			updates[k] = storage.FieldUnset
		}
	}
	return updates, clearedPlanRef
}

func commitDirectRefRemove(cmd *cobra.Command, proc *cli.Processor, source refSourceState, updates map[string]any, clearedPlanRef string, parkFlag bool) error {
	var statusChange *refRemoveStatusChange
	if clearedPlanRef != "" {
		statusChange = resolveRefRemoveStatusChange(source.id, source.kind, source.obj, objects.FieldKeyPriorityPlanRef, clearedPlanRef, updates)
	}

	updateCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), source.id, source.kind, "")
	if err := proc.Storage().Update(updateCtx, proc.SecurityContext(), source.id, updates); err != nil {
		return cli.Guard(cmd).Err(errfmt.Errorf("failed to remove references on %s: %w", source.id, err)).Return()
	}

	affectedKinds := []string{source.kind}
	if clearedPlanRef != "" {
		lifecycle.ApplyPlanChildMembershipRemoved(
			proc.OperationContext(),
			proc.Logger(),
			proc.Storage(),
			proc.ProjectRoot(),
			clearedPlanRef,
			source.id,
			lifecycle.WithPark(parkFlag),
		)
		affectedKinds = append(affectedKinds, objects.KindPriorityPlan)
	}
	msg := fmt.Sprintf(strutil.GlyphSuccess+" Successfully removed reference(s) from %s", source.id)
	return finishRefRemoveSuccess(cmd, proc, affectedKinds, source.id, "", msg, statusChange)
}

// demoteUnlinkedChildStatus finds the demoted status when an unlinked child leaves shovel_ready.
// Uses lifecycle roles dynamically: returns the highest-ranking grooming or realign status.
func demoteUnlinkedChildStatus(childKind, currentStatus string) string {
	loader := objects.GetGlobalLifecycleLoader()
	if loader == nil {
		if childKind == objects.KindBacklogItem {
			return "validated"
		}
		return "grooming"
	}

	// 1. Try LifecycleRoleGrooming
	if statuses, err := loader.StatusesForRole(childKind, objects.LifecycleRoleGrooming); err == nil && len(statuses) > 0 {
		return statuses[0]
	}

	// 2. Try LifecycleRoleRealign (e.g. backlog_item has "validated", "exploring")
	if statuses, err := loader.StatusesForRole(childKind, objects.LifecycleRoleRealign); err == nil && len(statuses) > 0 {
		for _, s := range statuses {
			if s == "validated" {
				return s
			}
		}
		return statuses[0]
	}

	if childKind == objects.KindBacklogItem {
		return "validated"
	}
	return "grooming"
}

func specOrObjectHasField(spec *objects.Spec, sourceObj map[string]any, name string) bool {
	if spec != nil {
		if spec.ResolvedFields != nil {
			if _, ok := spec.ResolvedFields[name]; ok {
				return true
			}
		}
		if spec.Fields != nil {
			if _, ok := spec.Fields[name]; ok {
				return true
			}
		}
	}
	if _, ok := sourceObj[name]; ok {
		return true
	}
	return false
}

// hasSpecificRefField reports whether kind/obj contains a typed reference field for targetKind
// (i.e. not the generic related_object_refs).
func hasSpecificRefField(spec *objects.Spec, sourceObj map[string]any, targetKind string) bool {
	f, _ := resolveSpecificRefField(spec, sourceObj, targetKind)
	return f != ""
}

// resolveSpecificRefField resolves a typed reference field (non-related_object_refs) for targetKind.
func resolveSpecificRefField(spec *objects.Spec, sourceObj map[string]any, targetKind string) (string, bool) {
	kindClean := strings.ToLower(strings.TrimSpace(targetKind))

	// 1. Exact typed slice: <target_kind>_refs
	pluralField := kindClean + "_refs"
	if specOrObjectHasField(spec, sourceObj, pluralField) {
		return pluralField, true
	}

	// 2. Exact typed scalar: <target_kind>_ref
	singularField := kindClean + "_ref"
	if specOrObjectHasField(spec, sourceObj, singularField) {
		return singularField, false
	}

	// 3. Known ontology synonyms / mappings
	synonymMap := map[string][]struct {
		field   string
		isSlice bool
	}{
		"criteria": {
			{"criteria_refs", true},
			{"validation_criteria_refs", true},
		},
		"test_case": {
			{"test_case_refs", true},
			{"test_refs", true},
		},
		"persona": {
			{"assignee_persona_ref", false},
			{"stakeholder_persona_refs", true},
		},
		"backlog_item": {
			{"backlog_item_ref", false},
			{"backlog_item_refs", true},
		},
		"priority_plan": {
			{"priority_plan_ref", false},
			{"priority_plan_refs", true},
		},
		"policy": {
			{"policy_refs", true},
			{objects.FieldKeyInteractionPolicyRefs, true},
		},
		"agent_skill": {
			{objects.FieldKeyAgentSkillRefs, true},
		},
		"skill": {
			{objects.FieldKeyAgentSkillRefs, true},
		},
		"goal": {
			{"goal_refs", true},
		},
		"requirement": {
			{"requirement_refs", true},
		},
		"workstream": {
			{"workstream_ref", false},
			{"workstream_refs", true},
		},
		"account": {
			{"owner_ref", false},
		},
	}

	if syns, ok := synonymMap[kindClean]; ok {
		for _, s := range syns {
			if specOrObjectHasField(spec, sourceObj, s.field) {
				return s.field, s.isSlice
			}
		}
	}

	return "", false
}

// resolveRefFieldForTarget determines the appropriate reference field on source for targetKind.
func resolveRefFieldForTarget(spec *objects.Spec, sourceObj map[string]any, targetKind, targetID string) (field string, isSlice bool, err error) {
	if f, slice := resolveSpecificRefField(spec, sourceObj, targetKind); f != "" {
		return f, slice, nil
	}

	if specOrObjectHasField(spec, sourceObj, objects.FieldKeyRelatedObjectRefs) {
		return objects.FieldKeyRelatedObjectRefs, true, nil
	}

	sourceKind := objects.GetString(sourceObj, objects.FieldKeyKind)
	return "", false, errfmt.Errorf("no compatible reference field found on %s (kind: %s) for target %s (kind: %s)", sourceObj[objects.FieldKeyID], sourceKind, targetID, targetKind)
}

func isSliceField(spec *objects.Spec, sourceObj map[string]any, field string) bool {
	if spec != nil {
		if fieldDefTypeIsSlice(spec.ResolvedFields, field) || fieldDefTypeIsSlice(spec.Fields, field) {
			return true
		}
	}
	if v, ok := sourceObj[field]; ok {
		return isSliceVal(v)
	}
	return strings.HasSuffix(field, "_refs")
}

func fieldDefTypeIsSlice(fields map[string]any, field string) bool {
	if fields == nil {
		return false
	}
	fDef, ok := fields[field].(map[string]any)
	if !ok {
		return false
	}
	typeVal := objects.GetString(fDef, "type")
	return typeVal == "list" || typeVal == "array"
}

func isSliceVal(v any) bool {
	if v == nil {
		return false
	}
	switch v.(type) {
	case []any, []string:
		return true
	default:
		return false
	}
}

func getRefSlice(sourceObj, updates map[string]any, field string) []string {
	var raw any
	if u, ok := updates[field]; ok {
		raw = u
	} else {
		raw = sourceObj[field]
	}
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func getRefScalar(sourceObj, updates map[string]any, field string) string {
	if u, ok := updates[field]; ok {
		if s, ok := u.(string); ok {
			return s
		}
	}
	if s, ok := sourceObj[field].(string); ok {
		return s
	}
	return ""
}

func findInTypedRefFields(sourceObj, updates map[string]any, targetID string) string {
	checkObj := func(m map[string]any) string {
		for k, v := range m {
			if k == objects.FieldKeyRelatedObjectRefs || (!strings.HasSuffix(k, "_ref") && !strings.HasSuffix(k, "_refs")) {
				continue
			}
			switch val := v.(type) {
			case string:
				if val == targetID {
					return k
				}
			case []any:
				for _, item := range val {
					if is, ok := item.(string); ok && is == targetID {
						return k
					}
				}
			case []string:
				for _, is := range val {
					if is == targetID {
						return k
					}
				}
			}
		}
		return ""
	}

	if f := checkObj(updates); f != "" {
		return f
	}
	return checkObj(sourceObj)
}

// hasTransitiveCycle performs bounded BFS to detect if targetID reaches sourceID via related_object_refs.
func hasTransitiveCycle(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, startID, goalID string, maxDepth int) bool {
	visited := make(map[string]bool)
	queue := []string{startID}
	depth := 0

	for len(queue) > 0 && depth < maxDepth {
		levelSize := len(queue)
		for i := 0; i < levelSize; i++ {
			curr := queue[0]
			queue = queue[1:]

			if curr == goalID {
				return true
			}
			if visited[curr] {
				continue
			}
			visited[curr] = true

			obj, err := store.Read(ctx, secCtx, curr)
			if err != nil {
				continue
			}
			for _, rs := range getRefSlice(obj, nil, objects.FieldKeyRelatedObjectRefs) {
				nextID := refIDFromRef(rs)
				if nextID != "" && !visited[nextID] {
					queue = append(queue, nextID)
				}
			}
		}
		depth++
	}
	return false
}

func cleanLegacyKeys(existingObj map[string]any, updates map[string]any) {
	kind := objects.GetString(existingObj, objects.FieldKeyKind)
	legacyFields := []string{
		"phase", "date_captured", "group", "origin_project", "origin_system",
		"spec_adherence", "date", "spec_refs",
		"collection_count", "cron_restarts", "first_seen", "health_check_duration_ms",
		"health_checks", "last_seen", "measurement_window_end", "measurement_window_start",
		"metric_type", "missed_triggers", "recovered_jobs", "event_type",
	}

	kindFields := loadKindFieldsForLegacyCleanup(kind)
	for _, f := range legacyFields {
		if kindFieldsContains(kindFields, f) {
			continue
		}
		if _, ok := existingObj[f]; ok {
			updates[f] = storage.FieldUnset
		}
	}

	if _, ok := existingObj["category"]; ok {
		if !kindFieldsContains(kindFields, "category") && kind != objects.KindCriteria {
			updates["category"] = storage.FieldUnset
		}
	}
}

func loadKindFieldsForLegacyCleanup(kind string) *objects.KindFields {
	reg := objects.GetGlobalFieldRegistry()
	if reg == nil || kind == "" {
		return nil
	}
	if kf, loaded := reg.GetFieldsForKindIfLoaded(kind); loaded && kf != nil {
		return kf
	}
	kf, err := reg.GetFieldsForKind(kind)
	if err != nil {
		return nil
	}
	return kf
}

func kindFieldsContains(kindFields *objects.KindFields, fieldName string) bool {
	if kindFields == nil {
		return false
	}
	for _, f := range kindFields.AllFields {
		if f.Name == fieldName {
			return true
		}
	}
	for _, f := range kindFields.CommonFields {
		if f.Name == fieldName {
			return true
		}
	}
	for _, f := range kindFields.SpecializedFields {
		if f.Name == fieldName {
			return true
		}
	}
	return false
}
