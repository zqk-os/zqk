package object

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

const (
	demoteFlagTo      = "to"
	demoteFlagDryRun  = "dry-run"
	demoteFlagReason  = "reason"
	demoteFlagReverse = "reverse"

	auditedTerminalDemoteWindow = 15 * time.Minute
)

// NewDemoteCmd creates a new demote command
func NewDemoteCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectDemoteCommandBuilder()
	cmd.Flags().String(demoteFlagTo, "", "Target lifecycle status to demote to (walks valid downward hops)")
	cmd.Flags().Bool(demoteFlagDryRun, false, "Preview demotion plan and preconditions without mutating storage")
	cmd.Flags().String(demoteFlagReason, "", "Audited reason required for terminal demote or audited transition reversal")
	cmd.Flags().Bool(demoteFlagReverse, false, "Reverse the last lifecycle transition (requires --reason)")
	cli.BindAsyncProgress(cmd, runDemote)
	return cmd
}

func runDemote(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		toStatus, err := cmd.Flags().GetString(demoteFlagTo)
		if err != nil {
			return fmt.Errorf("read --%s flag: %w", demoteFlagTo, err)
		}
		toStatus = strings.TrimSpace(strings.ToLower(toStatus))
		reason, err := cmd.Flags().GetString(demoteFlagReason)
		if err != nil {
			return fmt.Errorf("read --%s flag: %w", demoteFlagReason, err)
		}
		reason = strings.TrimSpace(reason)
		reverse, err := cmd.Flags().GetBool(demoteFlagReverse)
		if err != nil {
			return fmt.Errorf("read --%s flag: %w", demoteFlagReverse, err)
		}
		if reverse && toStatus != "" {
			return fmt.Errorf("--%s cannot be combined with --%s", demoteFlagReverse, demoteFlagTo)
		}
		dryRun, err := cmd.Flags().GetBool(demoteFlagDryRun)
		if err != nil {
			return fmt.Errorf("read --%s flag: %w", demoteFlagDryRun, err)
		}
		if dryRun {
			return runDemoteDryRun(cmd, proc, args, toStatus, reason, reverse)
		}
		return executeLifecycleTransitions(cmd, proc, args, "demote", "demotion", func(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
			return demoteTarget(cmd, proc, tc, target, toStatus, reason, reverse)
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

func applyDemoteUpdate(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	fromStatus string,
	toStatus string,
	auditReason string,
) error {
	updateMap := map[string]any{
		objects.FieldKeyStatus: toStatus,
	}
	for _, field := range objects.TransitionClearFields(target.lifecycle, fromStatus, toStatus) {
		updateMap[field] = storage.FieldUnset
	}
	demoteCtx := pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, "")
	if auditReason != "" {
		demoteCtx = pkgctx.WithAllowCoreObjectDelete(
			pkgctx.WithLifecycleBreakGlassWindow(demoteCtx, auditReason, auditedTerminalDemoteWindow),
		)
	}
	demoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(demoteCtx))
	if err := proc.Storage().Update(demoteCtx, tc.secCtx, target.id, updateMap); err != nil {
		return fmt.Errorf("%s: failed to apply demotion to '%s': %v", target.id, toStatus, err)
	}
	if auditReason != "" && proc.Logger() != nil {
		logging.FluentEvent(proc.Logger()).Info("Audited lifecycle transition reversal").
			ObjectID(target.id).
			Kind(target.kind).
			String("from", fromStatus).
			String("to", toStatus).
			String("reason", auditReason).
			Log()
	}
	return nil
}

func applyDemoteHop(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	fromStatus string,
	toStatus string,
) error {
	return applyDemoteUpdate(tc, proc, target, fromStatus, toStatus, "")
}

func isTerminalDemoteSource(lifecycle *objects.Lifecycle, kind, status string) bool {
	if st := lifecycleStatusByValue(lifecycle, status); st.Value != "" {
		return st.Terminal
	}
	return objects.GetGlobalStatusChecker().IsTerminal(kind, status)
}

// usesAuditedTerminalDemote reports whether an explicit --to with no lifecycle demote path takes the
// audited terminal-recovery route: always when a terminal source has no downward edge, and with
// --reason when its edges do not reach the target (agent_task implemented -> pending_verification,
// where the only edge is implemented -> in_progress, which requires claimed_by).
func usesAuditedTerminalDemote(target *loadedLifecycleTarget, validTargets []string, reason string) bool {
	if !isTerminalDemoteSource(target.lifecycle, target.kind, target.currentStatus) {
		return false
	}
	return len(validTargets) == 0 || reason != ""
}

func invalidExplicitDemoteTargetError(target *loadedLifecycleTarget, toStatus string, validTargets []string) error {
	err := formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, validTargets)
	recovery := objects.ValidTerminalDemoteTargets(target.lifecycle, target.currentStatus)
	if len(recovery) == 0 {
		return err
	}
	if isTerminalDemoteSource(target.lifecycle, target.kind, target.currentStatus) {
		return fmt.Errorf("%w; with --reason \"<why>\" an audited terminal recovery can target: %s", err, strings.Join(recovery, ", "))
	}
	return fmt.Errorf("%w; with --reason \"<why>\" an audited transition reversal can target: %s", err, strings.Join(recovery, ", "))
}

func validateAuditedTerminalDemote(target *loadedLifecycleTarget, toStatus, reason string) (string, error) {
	validTargets := objects.ValidTerminalDemoteTargets(target.lifecycle, target.currentStatus)
	if len(validTargets) == 0 {
		return "", formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, nil)
	}
	if toStatus == "" {
		return "", fmt.Errorf("%s (%s): demoting out of terminal status '%s' requires explicit --to <status> and --reason \"<why>\"; valid non-terminal targets: %s",
			target.id, target.kind, target.currentStatus, strings.Join(validTargets, ", "))
	}
	if !slices.Contains(validTargets, toStatus) {
		return "", formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, validTargets)
	}
	if err := strutil.ErrorOnBlank(
		reason,
		"%s (%s): demoting out of terminal status '%s' requires --reason \"<why>\" (audited terminal recovery); valid non-terminal targets: %s",
		target.id, target.kind, target.currentStatus, strings.Join(validTargets, ", "),
	); err != nil {
		return "", err
	}
	return toStatus, nil
}

func demoteFromTerminalStatus(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	toStatus string,
	reason string,
) error {
	resolvedTarget, err := validateAuditedTerminalDemote(target, toStatus, reason)
	if err != nil {
		return err
	}
	auditReason := fmt.Sprintf("audited terminal demote (%s -> %s): %s", target.currentStatus, resolvedTarget, reason)
	if err := applyDemoteUpdate(tc, proc, target, target.currentStatus, resolvedTarget, auditReason); err != nil {
		return err
	}
	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Demoted %s from terminal '%s' to '%s' (reason: %s)\n",
		color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(resolvedTarget), reason)
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}

func validateAuditedReversalTarget(target *loadedLifecycleTarget, toStatus, reason string) (string, error) {
	validTargets := objects.ValidTerminalDemoteTargets(target.lifecycle, target.currentStatus)
	if len(validTargets) == 0 {
		return "", formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, nil)
	}
	if !slices.Contains(validTargets, toStatus) {
		return "", formatInvalidDemoteTargetError(target.id, target.kind, target.currentStatus, toStatus, validTargets)
	}
	if err := strutil.ErrorOnBlank(
		reason,
		"%s (%s): reversing transition from '%s' to '%s' requires --reason \"<why>\" (audited transition reversal)",
		target.id, target.kind, target.currentStatus, toStatus,
	); err != nil {
		return "", err
	}
	return toStatus, nil
}

func resolveReverseDemoteTarget(target *loadedLifecycleTarget) (string, error) {
	if history, err := objects.GetStatusHistory(target.current); err == nil && len(history) > 0 {
		for i := len(history) - 1; i >= 0; i-- {
			prev := strings.TrimSpace(history[i].Status)
			if prev == "" || strings.EqualFold(prev, target.currentStatus) {
				continue
			}
			if meta := lifecycleStatusByValue(target.lifecycle, prev); meta.Value != "" {
				return meta.Value, nil
			}
		}
	}

	currentPercent := objects.LifecycleProgressPercent(target.currentStatus, target.lifecycle.PercentComplete)
	var bestLower string
	var bestLowerPct float64 = -1
	var bestAny string
	var bestAnyPct float64 = -1
	for _, tr := range target.lifecycle.Transitions {
		if !strings.EqualFold(tr.To, target.currentStatus) || tr.From == "" || tr.From == "*" || strings.EqualFold(tr.From, target.currentStatus) {
			continue
		}
		meta := lifecycleStatusByValue(target.lifecycle, tr.From)
		if meta.Value == "" || meta.Terminal || meta.Archive || meta.System || meta.Preliminary {
			continue
		}
		pct := objects.LifecycleProgressPercent(meta.Value, target.lifecycle.PercentComplete)
		if pct < currentPercent && pct > bestLowerPct {
			bestLower = meta.Value
			bestLowerPct = pct
		}
		if pct > bestAnyPct {
			bestAny = meta.Value
			bestAnyPct = pct
		}
	}
	if bestLower != "" {
		return bestLower, nil
	}
	if bestAny != "" {
		return bestAny, nil
	}
	if normal := objects.DemoteTransitionTargets(target.lifecycle, target.currentStatus); len(normal) > 0 {
		return normal[0], nil
	}
	if recovery := objects.ValidTerminalDemoteTargets(target.lifecycle, target.currentStatus); len(recovery) > 0 {
		return recovery[0], nil
	}
	return "", fmt.Errorf("%s (%s): cannot determine previous status to reverse from '%s'; specify --to <status> --reason \"<why>\"",
		target.id, target.kind, target.currentStatus)
}

func demoteAuditedReversal(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	toStatus string,
	reason string,
) error {
	resolvedTarget, err := validateAuditedReversalTarget(target, toStatus, reason)
	if err != nil {
		return err
	}
	auditReason := fmt.Sprintf("audited transition reversal (%s -> %s): %s", target.currentStatus, resolvedTarget, reason)
	if err := applyDemoteUpdate(tc, proc, target, target.currentStatus, resolvedTarget, auditReason); err != nil {
		return err
	}
	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Reversed %s from '%s' to '%s' (reason: %s)\n",
		color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(resolvedTarget), reason)
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}

func demoteTarget(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget, toStatus, reason string, reverse bool) error {
	if target.currentIdx == -1 {
		return fmt.Errorf("%s (%s): current status '%s' is not defined in the lifecycle", target.id, target.kind, target.currentStatus)
	}

	if reverse {
		if err := strutil.ErrorOnBlank(
			reason,
			"%s (%s): --%s requires --reason \"<why>\" (audited transition reversal)",
			target.id, target.kind, demoteFlagReverse,
		); err != nil {
			return err
		}
		resolvedTarget, err := resolveReverseDemoteTarget(target)
		if err != nil {
			return err
		}
		return demoteAuditedReversal(cmd, proc, tc, target, resolvedTarget, reason)
	}

	if toStatus != "" {
		if strings.EqualFold(target.currentStatus, toStatus) {
			fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" %s is already at '%s'\n", color.CyanString(target.id), color.GreenString(target.currentStatus))
			return nil
		}
		path, ok := objects.DemotePath(target.lifecycle, target.currentStatus, toStatus)
		if !ok || len(path) == 0 {
			validTargets := objects.ReachableDemoteTargets(target.lifecycle, target.currentStatus)
			if usesAuditedTerminalDemote(target, validTargets, reason) {
				return demoteFromTerminalStatus(cmd, proc, tc, target, toStatus, reason)
			}
			if reason != "" {
				return demoteAuditedReversal(cmd, proc, tc, target, toStatus, reason)
			}
			return invalidExplicitDemoteTargetError(target, toStatus, validTargets)
		}

		workingObj := make(map[string]any, len(target.current))
		for k, v := range target.current {
			workingObj[k] = v
		}
		workingStatus := target.currentStatus
		for _, hopStatus := range path {
			valid, rejectReason := validateDemoteCandidate(tc, proc, target, workingObj, workingStatus, hopStatus)
			if !valid {
				return fmt.Errorf("%s: cannot demote from '%s' to '%s': %s", target.id, workingStatus, hopStatus, rejectReason)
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

		fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Demoted %s from '%s' to '%s'\n", color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(workingStatus))
		tc.flushTracker.addWithBacklogCascade(target.kind)
		return nil
	}

	probeOrder := objects.DemoteTransitionTargets(target.lifecycle, target.currentStatus)
	if len(probeOrder) == 0 && isTerminalDemoteSource(target.lifecycle, target.kind, target.currentStatus) {
		return demoteFromTerminalStatus(cmd, proc, tc, target, "", reason)
	}
	probe := newCandidateProbeState(target.currentStatus)
	for _, candidate := range probeOrder {
		valid, rejectReason := validateDemoteCandidate(tc, proc, target, target.current, target.currentStatus, candidate)
		if valid {
			probe.bestStatus = candidate
			break
		}
		probe.recordRejection(candidate, rejectReason)
	}
	if probe.bestStatus == target.currentStatus {
		msg := formatStuckLifecycleTransition(target.id, target.currentStatus, "lowest", "demote", probe.rejectedOrder, probe.rejectionByStatus, true)
		fmt.Fprintln(promoteProgressWriter(cmd), msg)
		return fmt.Errorf("%s", msg)
	}

	if err := applyDemoteHop(tc, proc, target, target.currentStatus, probe.bestStatus); err != nil {
		return err
	}

	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Demoted %s from '%s' to '%s'\n", color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(probe.bestStatus))
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}
