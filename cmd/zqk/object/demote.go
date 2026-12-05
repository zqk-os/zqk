package object

import (
	"fmt"
	"maps"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

const (
	demoteFlagTo     = "to"
	demoteFlagDryRun = "dry-run"
)

// NewDemoteCmd creates a new demote command
func NewDemoteCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectDemoteCommandBuilder()
	cmd.Flags().String(demoteFlagTo, "", "Target lifecycle status to demote to (walks valid downward hops)")
	cmd.Flags().Bool(demoteFlagDryRun, false, "Preview demotion plan and preconditions without mutating storage")
	cli.BindAsyncProgress(cmd, runDemote)
	return cmd
}

func runDemote(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		toStatus, _ := cmd.Flags().GetString(demoteFlagTo)
		toStatus = strings.TrimSpace(strings.ToLower(toStatus))
		if dryRun, _ := cmd.Flags().GetBool(demoteFlagDryRun); dryRun {
			return runDemoteDryRun(cmd, proc, args, toStatus)
		}
		return executeLifecycleTransitions(cmd, proc, args, "demote", "demotion", func(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
			return demoteTarget(cmd, proc, tc, target, toStatus)
		})
	})(cmd, args)
}

func formatInvalidDemoteTargetError(id, kind, currentStatus, toStatus string, validTargets []string) error {
	if len(validTargets) == 0 {
		return fmt.Errorf("%s (%s): invalid demote target '%s' from '%s'; no valid downward demote targets exist from '%s'",
			id, kind, toStatus, currentStatus, currentStatus)
	}
	return fmt.Errorf("%s (%s): invalid demote target '%s' from '%s'; valid demote targets: %s",
		id, kind, toStatus, currentStatus, strings.Join(validTargets, ", "))
}

func validateDemoteCandidate(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	workingObj map[string]any,
	fromStatus string,
	candidate string,
) (bool, string) {
	candidateObj := maps.Clone(workingObj)
	if candidateObj == nil {
		candidateObj = make(map[string]any)
	}
	koi.SetStatus(candidateObj, candidate)
	for _, field := range objects.TransitionClearFields(target.lifecycle, fromStatus, candidate) {
		delete(candidateObj, field)
	}

	valOptions := &validation.ValidationOptions{
		CurrentState:          fromStatus,
		ValidateLifecycle:     true,
		ValidateSemanticTypes: true,
	}
	storage.BindValidationLookups(valOptions, tc.ctx, proc.Storage(), tc.secCtx)

	valResult, valErr := tc.env.validator.Validate(tc.ctx, candidateObj, target.kind, valOptions)
	if valErr == nil && valResult != nil && valResult.IsValid {
		blockingConfig := storage.GetGlobalBlockingCheckConfig()
		blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
		if len(blockingErrors) == 0 {
			return true, ""
		}
		return false, formatValidationErrorList(blockingErrors)
	}
	return false, formatCandidateValidationFailure(valErr, valResult)
}

func applyDemoteHop(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	fromStatus string,
	toStatus string,
) error {
	updateMap := map[string]any{
		objects.FieldKeyStatus: toStatus,
	}
	for _, field := range objects.TransitionClearFields(target.lifecycle, fromStatus, toStatus) {
		updateMap[field] = storage.FieldUnset
	}
	demoteCtx := pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, "")
	demoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(demoteCtx))
	if err := proc.Storage().Update(demoteCtx, tc.secCtx, target.id, updateMap); err != nil {
		return fmt.Errorf("%s: failed to apply demotion to '%s': %v", target.id, toStatus, err)
	}
	return nil
}

func demoteTarget(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget, toStatus string) error {
	if target.currentIdx == -1 {
		return fmt.Errorf("%s (%s): current status '%s' is not defined in the lifecycle", target.id, target.kind, target.currentStatus)
	}

	if toStatus != "" {
		if strings.EqualFold(target.currentStatus, toStatus) {
			fmt.Fprintf(promoteProgressWriter(cmd), "✓ %s is already at '%s'\n", color.CyanString(target.id), color.GreenString(target.currentStatus))
			return nil
		}
		path, ok := objects.DemotePath(target.lifecycle, target.currentStatus, toStatus)
		if !ok || len(path) == 0 {
			validTargets := objects.ReachableDemoteTargets(target.lifecycle, target.currentStatus)
			return formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, validTargets)
		}

		workingObj := make(map[string]any, len(target.current))
		for k, v := range target.current {
			workingObj[k] = v
		}
		workingStatus := target.currentStatus
		for _, hopStatus := range path {
			valid, reason := validateDemoteCandidate(tc, proc, target, workingObj, workingStatus, hopStatus)
			if !valid {
				return fmt.Errorf("%s: cannot demote from '%s' to '%s': %s", target.id, workingStatus, hopStatus, reason)
			}
			if err := applyDemoteHop(tc, proc, target, workingStatus, hopStatus); err != nil {
				return err
			}
			koi.SetStatus(workingObj, hopStatus)
			for _, field := range objects.TransitionClearFields(target.lifecycle, workingStatus, hopStatus) {
				delete(workingObj, field)
			}
			workingStatus = hopStatus
		}

		fmt.Fprintf(promoteProgressWriter(cmd), "✓ Demoted %s from '%s' to '%s'\n", color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(workingStatus))
		tc.flushTracker.addWithBacklogCascade(target.kind)
		return nil
	}

	probeOrder := objects.DemoteTransitionTargets(target.lifecycle, target.currentStatus)
	probe := newCandidateProbeState(target.currentStatus)
	for _, candidate := range probeOrder {
		valid, reason := validateDemoteCandidate(tc, proc, target, target.current, target.currentStatus, candidate)
		if valid {
			probe.bestStatus = candidate
			break
		}
		probe.recordRejection(candidate, reason)
	}
	if probe.bestStatus == target.currentStatus {
		msg := formatStuckLifecycleTransition(target.id, target.currentStatus, "lowest", "demote", probe.rejectedOrder, probe.rejectionByStatus, true)
		fmt.Fprintln(promoteProgressWriter(cmd), msg)
		return fmt.Errorf("%s", msg)
	}

	if err := applyDemoteHop(tc, proc, target, target.currentStatus, probe.bestStatus); err != nil {
		return err
	}

	fmt.Fprintf(promoteProgressWriter(cmd), "✓ Demoted %s from '%s' to '%s'\n", color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(probe.bestStatus))
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}
