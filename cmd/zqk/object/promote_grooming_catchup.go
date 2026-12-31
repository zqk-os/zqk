package object

import (
	"context"
	"fmt"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	zqklifecycle "github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func shouldAttemptGroomingCatchUp(kind, currentStatus, toStatus string) bool {
	if kind != objects.KindPriorityPlan {
		return false
	}
	if !strings.EqualFold(currentStatus, objects.ObjectStatusGrooming) &&
		!strings.EqualFold(currentStatus, objects.ObjectStatusOriginated) {
		return false
	}
	return toStatus == "" || strings.EqualFold(toStatus, objects.ObjectStatusInProgress)
}

func inspectGroomingDriftForPromote(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	planID, currentStatus string,
	valOptions *validation.ValidationOptions,
) zqklifecycle.GroomingPlanDrift {
	deps := storage.DependentsForID(ctx, proc.Storage(), planID)
	lookup := func(id string) (map[string]any, error) {
		if valOptions != nil && valOptions.ObjectLookup != nil {
			return valOptions.ObjectLookup(id)
		}
		return proc.Storage().Read(ctx, secCtx, id)
	}
	return zqklifecycle.InspectGroomingPlanDriftWithLookup(planID, currentStatus, deps, lookup)
}

func tryGroomingPlanCatchUpPromote(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	toStatus string,
) (bool, error) {
	if !shouldAttemptGroomingCatchUp(target.kind, target.currentStatus, toStatus) {
		return false, nil
	}
	valOptions := newPromoteValidationOptions(tc.ctx, tc.secCtx, proc.Storage(), proc.ProjectRoot(), target.currentStatus)
	drift := inspectGroomingDriftForPromote(tc.ctx, tc.secCtx, proc, target.id, target.currentStatus, valOptions)
	if !drift.HasDrift || drift.AllTerminal || drift.SuggestedTarget != objects.ObjectStatusInProgress {
		return false, nil
	}

	gv := tc.env.validator
	if gv == nil {
		return false, nil
	}
	blockers, err := zqklifecycle.EvaluateGroomingCatchUpToInProgress(tc.ctx, gv, target.current, valOptions)
	if err != nil {
		return true, fmt.Errorf("%s: grooming catch-up validation failed: %w", target.id, err)
	}
	if len(blockers) > 0 {
		return true, fmt.Errorf("%s cannot catch up from '%s' to '%s': %s",
			target.id, target.currentStatus, objects.ObjectStatusInProgress, strings.Join(blockers, "; "))
	}

	promoteCtx := pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, "")
	promoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(promoteCtx))
	if err := zqklifecycle.ApplyGroomingCatchUpToInProgress(promoteCtx, logging.NewEventLogger(promoteCtx), proc.Storage(), tc.secCtx, target.id); err != nil {
		return true, fmt.Errorf("%s: failed to apply grooming catch-up to '%s': %w", target.id, objects.ObjectStatusInProgress, err)
	}

	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Promoted %s from '%s' to '%s' (grooming catch-up)\n",
		color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(objects.ObjectStatusInProgress))
	tc.flushTracker.add(target.kind)
	return true, nil
}

func evaluateGroomingCatchUpDryRun(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	gv *validation.GoValidator,
	target *loadedLifecycleTarget,
	currentStatus, toStatus string,
	simulatedStatus map[string]string,
) (bool, []string) {
	if !shouldAttemptGroomingCatchUp(target.kind, currentStatus, toStatus) {
		return false, nil
	}
	valOptions := buildDryRunValidationOptions(ctx, secCtx, proc, currentStatus, simulatedStatus)
	drift := inspectGroomingDriftForPromote(ctx, secCtx, proc, target.id, currentStatus, valOptions)
	if !drift.HasDrift || drift.AllTerminal || drift.SuggestedTarget != objects.ObjectStatusInProgress {
		return false, nil
	}
	blockers, err := zqklifecycle.EvaluateGroomingCatchUpToInProgress(ctx, gv, target.current, valOptions)
	if err != nil {
		return false, []string{fmt.Sprintf("catch-up in_progress: %v", err)}
	}
	if len(blockers) > 0 {
		return false, []string{fmt.Sprintf("catch-up in_progress: %s", strings.Join(blockers, "; "))}
	}
	return true, nil
}
