package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const recoverStaleThreshold = 1 * time.Hour

// NewRecoverCmd creates the recover command
func NewRecoverCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentRecoverCommandBuilder()
	cmd.RunE = runRecover
	return cmd
}

func runRecover(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		sp := proc.Storage()
		if sp == nil {
			return errfmt.Errorf("storage provider is not available")
		}

		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()
		staleFlag := cli.OptionalBoolFlag(cmd, "stale")
		allFlag := cli.OptionalBoolFlag(cmd, "all")

		planID, err := resolveRecoverPlanID(ctx, proc, args, allFlag)
		if err != nil {
			return err
		}

		tasks, err := listRecoverCandidateTasks(ctx, proc, sp, secCtx, planID)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		recoveredCount := 0
		archivedCount := 0
		checker := objects.GetGlobalStatusChecker()

		for _, obj := range tasks {
			recovered, archived, taskErr := recoverCandidateTask(ctx, cmd, proc, sp, secCtx, checker, obj, now, staleFlag)
			if taskErr != nil {
				return taskErr
			}
			if recovered {
				recoveredCount++
			}
			if archived {
				archivedCount++
			}
		}

		if planID != "" {
			writeRecoverOutput(cmd, proc, fmt.Sprintf("\nRecovered %d task(s), archived %d task(s) for plan %s\n", recoveredCount, archivedCount, planID))
		} else {
			writeRecoverOutput(cmd, proc, fmt.Sprintf("\nRecovered %d task(s), archived %d orphaned task(s)\n", recoveredCount, archivedCount))
		}

		return nil
	})(cmd, args)
}

func writeRecoverOutput(cmd *cobra.Command, proc *cli.Processor, msg string) {
	if err := cli.WriteOutput(cmd, []byte(msg)); err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to write recover command output").
			WithError(err).
			Log()
	}
}

func resolveRecoverPlanID(ctx context.Context, proc *cli.Processor, args []string, allFlag bool) (string, error) {
	if len(args) == 0 || allFlag {
		return "", nil
	}
	planArg := args[0]
	planID, err := proc.ResolveSemanticArgument(ctx, objects.KindPriorityPlan, planArg)
	if err == nil {
		return planID, nil
	}
	pipelineID, pErr := proc.ResolveSemanticArgument(ctx, objects.KindPipeline, planArg)
	if pErr == nil {
		return pipelineID, nil
	}
	stratID, sErr := proc.ResolveSemanticArgument(ctx, objects.KindStrategicPlan, planArg)
	if sErr != nil {
		return "", errfmt.Newf("semantic routing failed for priority_plan, pipeline, and strategic_plan").Wrap(err)
	}
	return stratID, nil
}

func listRecoverCandidateTasks(
	ctx context.Context,
	proc *cli.Processor,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	planID string,
) ([]map[string]any, error) {
	storageCtx := proc.ResolvedStorageContext()
	if planID != "" {
		var listed []map[string]any
		for _, filter := range recoverAgentTaskListFilters(planID) {
			res, listErr := sp.List(ctx, secCtx, storageCtx, filter)
			if listErr != nil {
				return nil, errfmt.Newf("failed to query agent tasks").Wrap(listErr)
			}
			if res != nil {
				listed = append(listed, res.Objects...)
			}
		}
		resInProg, inProgErr := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
			Kind: objects.KindAgentTask,
			Filters: map[string]any{
				objects.FieldKeyPriorityPlanRef: planID,
				objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
			},
		})
		if inProgErr != nil {
			logging.FluentEvent(proc.Logger()).Warn("Failed to query in_progress agent tasks for recovery").
				String("plan_id", planID).
				WithError(inProgErr).
				Log()
		} else if resInProg != nil {
			listed = append(listed, resInProg.Objects...)
		}
		return mergeObjectsByID(listed), nil
	}

	// Cross-plan recovery: find all failed/error tasks and in_progress tasks
	var listed []map[string]any
	for _, st := range []string{objects.ObjectStatusError, objects.ObjectStatusFailed, objects.ObjectStatusInProgress} {
		res, listErr := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
			Kind: objects.KindAgentTask,
			Filters: map[string]any{
				objects.FieldKeyStatus: st,
			},
		})
		if listErr == nil && res != nil {
			listed = append(listed, res.Objects...)
		}
	}
	return mergeObjectsByID(listed), nil
}

func recoverCandidateTask(
	ctx context.Context,
	cmd *cobra.Command,
	proc *cli.Processor,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	checker objects.IStatusChecker,
	obj map[string]any,
	now time.Time,
	staleFlag bool,
) (recovered bool, archived bool, err error) {
	id := objects.GetString(obj, objects.FieldKeyID)
	title := objects.GetString(obj, objects.FieldKeyTitle)
	status := objects.GetString(obj, objects.FieldKeyStatus)
	planRef := objects.GetString(obj, objects.FieldKeyPriorityPlanRef)

	parentIsTerminal := isRecoverParentPlanTerminal(ctx, sp, secCtx, checker, planRef)

	if status == objects.ObjectStatusInProgress {
		// Only recover/archive in_progress tasks if:
		// 1. Parent plan is terminal, OR
		// 2. Task is stale (> recoverStaleThreshold and no active checkin lease), OR
		// 3. Explicitly targeted with staleFlag
		if !parentIsTerminal && !isRecoverTaskStale(proc.ProjectRoot(), obj, now) && !staleFlag {
			// Task is actively in progress within normal window, don't interrupt
			return false, false, nil
		}
	}

	if parentIsTerminal {
		// Parent plan is already complete or archived: archive the task
		obj[objects.FieldKeyStatus] = objects.ObjectStatusArchived
		obj[objects.FieldKeyClaimedBy] = storage.FieldUnset
		obj[objects.FieldKeyClaimedAt] = storage.FieldUnset

		updateCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.NewSystemContext(), "agent recover archive orphaned task")
		if err := sp.Update(updateCtx, secCtx, id, obj); err != nil {
			return false, false, errfmt.Newf("failed to archive agent task %s", id).Wrap(err)
		}
		writeRecoverOutput(cmd, proc, fmt.Sprintf(strutil.GlyphSuccess+" Archived orphaned task (parent plan terminal): %s (%s)\n", title, id))
		return false, true, nil
	}

	feedbackHistory := resetRecoverTaskSteps(obj)
	if len(feedbackHistory) > 0 {
		desc := objects.GetString(obj, objects.FieldKeyDescription)
		desc += "\n\n## Verification Feedback (Previous Failure)\n"
		for _, f := range feedbackHistory {
			desc += fmt.Sprintf("- %s\n", f)
		}
		obj[objects.FieldKeyDescription] = desc
	}

	// Transition status to approved and release claim
	obj[objects.FieldKeyStatus] = objects.ObjectStatusApproved
	obj[objects.FieldKeyClaimedBy] = storage.FieldUnset
	obj[objects.FieldKeyClaimedAt] = storage.FieldUnset

	updateCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.NewSystemContext(), "agent recover force")
	if err := sp.Update(updateCtx, secCtx, id, obj); err != nil {
		return false, false, errfmt.Newf("failed to update agent task %s", id).Wrap(err)
	}

	writeRecoverOutput(cmd, proc, fmt.Sprintf(strutil.GlyphSuccess+" Recovered task: %s (%s)\n", title, id))
	return true, false, nil
}

func isRecoverParentPlanTerminal(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	checker objects.IStatusChecker,
	planRef string,
) bool {
	if planRef == "" {
		return false
	}
	parentObj, err := sp.Read(ctx, secCtx, planRef)
	if err != nil || parentObj == nil {
		return false
	}
	parentStatus := objects.GetString(parentObj, objects.FieldKeyStatus)
	return checker.IsTerminal(objects.KindPriorityPlan, parentStatus)
}

func isRecoverTaskStale(projectRoot string, obj map[string]any, now time.Time) bool {
	// If another worker holds an active, unexpired checkin lease on this task, never treat it as stale (GH #3510).
	id := objects.GetString(obj, objects.FieldKeyID)
	claimedBy := objects.GetString(obj, objects.FieldKeyClaimedBy)
	if projectRoot != "" && id != "" && claimedBy != "" {
		if timer, err := agentclaim.LoadCheckin(projectRoot, id); err == nil && timer != nil {
			if exp, parseErr := time.Parse(time.RFC3339, timer.ExpiresAt); parseErr == nil && now.Before(exp) {
				return false
			}
		}
	}

	// Compare against the freshest activity timestamp among updated_at, claimed_at, and last_heartbeat
	// so a recently-claimed task whose updated_at lags is never mistaken for stale.
	var latest time.Time
	hasAny := false
	hasUnparseable := false
	for _, field := range []string{objects.FieldKeyUpdatedAt, objects.FieldKeyClaimedAt, objects.FieldKeyLastHeartbeat} {
		raw := objects.GetString(obj, field)
		if raw == "" {
			continue
		}
		hasAny = true
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			hasUnparseable = true
			continue
		}
		if latest.IsZero() || parsed.After(latest) {
			latest = parsed
		}
	}
	if !hasAny {
		return true
	}
	if latest.IsZero() && hasUnparseable {
		return false
	}
	return now.Sub(latest) >= recoverStaleThreshold
}

func resetRecoverTaskSteps(obj map[string]any) []string {
	var feedbackHistory []string
	stepsAny, ok := obj[objects.FieldKeyTaskSteps]
	if !ok {
		return nil
	}
	steps, ok := stepsAny.([]any)
	if !ok {
		return nil
	}
	for _, stepAny := range steps {
		stepMap, ok := stepAny.(map[string]any)
		if !ok {
			continue
		}
		stepStatus := objects.GetString(stepMap, objects.FieldKeyStatus)
		if stepStatus != objects.ObjectStatusFailed && stepStatus != objects.ObjectStatusRejected && stepStatus != objects.ObjectStatusError {
			continue
		}
		if feedback := objects.GetString(stepMap, objects.FieldKeyVerificationFeedback); feedback != "" {
			stepTitle := objects.GetString(stepMap, objects.FieldKeyTitle)
			feedbackHistory = append(feedbackHistory, fmt.Sprintf("Step '%s' failed with: %s", stepTitle, feedback))
		}
		// Reset step status to pending_verification so it can be retried
		stepMap[objects.FieldKeyStatus] = objects.ObjectStatusPendingVerification
		stepMap[objects.FieldKeyVerificationFeedback] = ""
	}
	return feedbackHistory
}
