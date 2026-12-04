package object

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqktime"
	"gopkg.in/yaml.v3"
)

const (
	promoteDryRunActionPromote         = "promote"
	promoteDryRunActionAlreadyAtTarget = "already_at_target"
	promoteDryRunActionBlocked         = "blocked"
	promoteDryRunMaxHops               = 8
)

// PromoteDryRunStep captures the non-mutating topological preview for a single object.
type PromoteDryRunStep struct {
	Order           int      `json:"order" yaml:"order"`
	ID              string   `json:"id" yaml:"id"`
	Kind            string   `json:"kind" yaml:"kind"`
	CurrentStatus   string   `json:"current_status" yaml:"current_status"`
	NextStatus      string   `json:"next_status,omitempty" yaml:"next_status,omitempty"`
	PlannedHops     []string `json:"planned_hops,omitempty" yaml:"planned_hops,omitempty"`
	Action          string   `json:"action" yaml:"action"`
	Blockers        []string `json:"blockers,omitempty" yaml:"blockers,omitempty"`
	Dependents      []string `json:"dependents,omitempty" yaml:"dependents,omitempty"`
	DependentsCount int      `json:"dependents_count" yaml:"dependents_count"`
}

// PromoteDryRunReport summarizes a non-mutating topological promotion preview and blast radius.
type PromoteDryRunReport struct {
	DryRun                  bool                `json:"dry_run" yaml:"dry_run"`
	TargetStatus            string              `json:"target_status,omitempty" yaml:"target_status,omitempty"`
	TotalObjects            int                 `json:"total_objects" yaml:"total_objects"`
	ReadyCount              int                 `json:"ready_count" yaml:"ready_count"`
	AlreadyAtTargetCount    int                 `json:"already_at_target_count" yaml:"already_at_target_count"`
	BlockedCount            int                 `json:"blocked_count" yaml:"blocked_count"`
	TotalAffectedDependents int                 `json:"total_affected_dependents" yaml:"total_affected_dependents"`
	Steps                   []PromoteDryRunStep `json:"steps" yaml:"steps"`
}

func runPromoteDryRun(cmd *cobra.Command, proc *cli.Processor, sortedArgs []string, toStatus string) error {
	tc, err := setupTransitionContext(cmd, proc, sortedArgs)
	if err != nil {
		return err
	}
	report := buildPromoteDryRunReport(tc.ctx, tc.secCtx, proc, tc.env, tc.args, toStatus)
	return writePromoteDryRunReport(cmd, report)
}

func buildPromoteDryRunReport(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	sortedArgs []string,
	toStatus string,
) PromoteDryRunReport {
	report := PromoteDryRunReport{
		DryRun:       true,
		TargetStatus: toStatus,
		TotalObjects: len(sortedArgs),
	}
	simulatedStatus := make(map[string]string, len(sortedArgs))
	affectedDependents := make(map[string]struct{})

	for idx, rawID := range sortedArgs {
		step := evaluatePromoteDryRunStep(ctx, secCtx, proc, env, rawID, idx+1, toStatus, simulatedStatus)
		for _, dep := range step.Dependents {
			affectedDependents[dep] = struct{}{}
		}
		switch step.Action {
		case promoteDryRunActionPromote:
			report.ReadyCount++
			if step.NextStatus != "" {
				simulatedStatus[step.ID] = step.NextStatus
			}
		case promoteDryRunActionAlreadyAtTarget:
			report.AlreadyAtTargetCount++
		default:
			report.BlockedCount++
		}
		report.Steps = append(report.Steps, step)
	}
	report.TotalAffectedDependents = len(affectedDependents)
	return report
}

func evaluatePromoteDryRunStep(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	rawID string,
	order int,
	toStatus string,
	simulatedStatus map[string]string,
) PromoteDryRunStep {
	target, err := resolveAndLoadLifecycleTarget(ctx, secCtx, proc, env.lifecycleLoader, rawID)
	if err != nil {
		return PromoteDryRunStep{
			Order:    order,
			ID:       rawID,
			Action:   promoteDryRunActionBlocked,
			Blockers: []string{err.Error()},
		}
	}

	deps := storage.DependentsForID(ctx, proc.Storage(), target.id)
	step := PromoteDryRunStep{
		Order:           order,
		ID:              target.id,
		Kind:            target.kind,
		CurrentStatus:   target.currentStatus,
		Dependents:      deps,
		DependentsCount: len(deps),
	}

	if toStatus != "" && strings.EqualFold(target.currentStatus, toStatus) {
		step.Action = promoteDryRunActionAlreadyAtTarget
		step.NextStatus = target.currentStatus
		return step
	}

	maxHops := 1
	if toStatus != "" {
		maxHops = promoteDryRunMaxHops
	}

	workingStatus := target.currentStatus
	for hop := 0; hop < maxHops; hop++ {
		if toStatus != "" && strings.EqualFold(workingStatus, toStatus) {
			break
		}
		nextStatus, blockers := probeNextPromoteStatusDryRun(ctx, secCtx, proc, env.validator, target, workingStatus, toStatus, simulatedStatus)
		if nextStatus == "" {
			step.Action = promoteDryRunActionBlocked
			step.Blockers = blockers
			return step
		}
		step.PlannedHops = append(step.PlannedHops, nextStatus)
		workingStatus = nextStatus
		if toStatus == "" {
			break
		}
	}

	if toStatus != "" && !strings.EqualFold(workingStatus, toStatus) {
		step.Action = promoteDryRunActionBlocked
		step.NextStatus = workingStatus
		step.Blockers = append(step.Blockers, fmt.Sprintf("could not reach target status '%s' within %d hops (stopped at '%s')", toStatus, promoteDryRunMaxHops, workingStatus))
		return step
	}

	step.Action = promoteDryRunActionPromote
	step.NextStatus = workingStatus
	return step
}

func probeNextPromoteStatusDryRun(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	gv *validation.GoValidator,
	target *loadedLifecycleTarget,
	currentStatus string,
	toStatus string,
	simulatedStatus map[string]string,
) (string, []string) {
	neighborSet := promoteTransitionTargets(target.lifecycle, currentStatus)
	currentPercent := objects.LifecycleProgressPercent(currentStatus, target.lifecycle.PercentComplete)
	explicitArchiveTarget := toStatus == objects.ObjectStatusArchived

	var probeOrder []string
	if len(neighborSet) > 0 {
		for _, swp := range target.sortedStatuses {
			if _, ok := neighborSet[swp.value]; !ok {
				continue
			}
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHop(currentStatus, swp.value)
			if isNonProgressLifecycleProbeCandidate(swp.value, lifecycleStatusByValue(target.lifecycle, swp.value)) && !archiveHop {
				continue
			}
			if swp.percent <= currentPercent && !isSuccessLifecycleTerminal(swp.value) && !archiveHop {
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	} else {
		for _, swp := range target.sortedStatuses {
			if swp.percent <= currentPercent {
				continue
			}
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHop(currentStatus, swp.value)
			if isNonProgressLifecycleProbeCandidate(swp.value, lifecycleStatusByValue(target.lifecycle, swp.value)) && !archiveHop {
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	}

	probeOrder = promoteForwardProbeOrder(currentStatus, probeOrder)
	if toStatus != "" {
		targetPercent := objects.LifecycleProgressPercent(toStatus, target.lifecycle.PercentComplete)
		var filtered []string
		for _, cand := range probeOrder {
			candPercent := objects.LifecycleProgressPercent(cand, target.lifecycle.PercentComplete)
			if candPercent <= targetPercent || strings.EqualFold(cand, toStatus) {
				filtered = append(filtered, cand)
			}
		}
		probeOrder = filtered
	}

	if len(probeOrder) == 0 {
		return "", []string{fmt.Sprintf("no forward lifecycle transition available from '%s'", currentStatus)}
	}

	var blockers []string
	for _, candidate := range probeOrder {
		if candidate == currentStatus {
			continue
		}
		candidateObj := buildDryRunCandidateObject(target.current, target.lifecycle, currentStatus, candidate, secCtx)
		valOptions := &validation.ValidationOptions{
			CurrentState:          currentStatus,
			ValidateLifecycle:     true,
			ValidateSemanticTypes: true,
			ObjectLookup: func(targetID string) (map[string]any, error) {
				obj, err := proc.Storage().Read(ctx, secCtx, targetID)
				if err != nil {
					return nil, err
				}
				if sim, ok := simulatedStatus[targetID]; ok {
					cloned := make(map[string]any, len(obj))
					for k, v := range obj {
						cloned[k] = v
					}
					koi.SetStatus(cloned, sim)
					return cloned, nil
				}
				return obj, nil
			},
			ObjectStatusLookup: func(targetID string) (string, error) {
				if sim, ok := simulatedStatus[targetID]; ok {
					return sim, nil
				}
				obj, err := proc.Storage().Read(ctx, secCtx, targetID)
				if err != nil {
					return "", err
				}
				return koi.Status(obj), nil
			},
			DependentsLookup: func(targetID string) []string {
				return storage.DependentsForID(ctx, proc.Storage(), targetID)
			},
		}

		valResult, valErr := gv.Validate(ctx, candidateObj, target.kind, valOptions)
		if valErr == nil && valResult != nil && valResult.IsValid {
			blockingConfig := storage.GetGlobalBlockingCheckConfig()
			blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
			if len(blockingErrors) == 0 {
				if (target.kind == objects.KindBacklogItem || target.kind == objects.KindAgentTask) &&
					objects.GetGlobalStatusChecker().IsWorkDone(target.kind, candidate) {
					gate := qa.NewAuditorGateForProject(proc.Storage(), proc.ProjectRoot())
					if err := gate.VerifyComplete(ctx, target.id); err != nil {
						blockers = append(blockers, fmt.Sprintf("%s: qa_success verification failed: %v", candidate, err))
						continue
					}
				}
				return candidate, nil
			}
			blockers = append(blockers, fmt.Sprintf("%s: %s", candidate, formatValidationErrorList(blockingErrors)))
			continue
		}
		blockers = append(blockers, fmt.Sprintf("%s: %s", candidate, formatCandidateValidationFailure(valErr, valResult)))
	}
	return "", blockers
}

func buildDryRunCandidateObject(
	current map[string]any,
	lifecycle *objects.Lifecycle,
	currentStatus string,
	candidate string,
	secCtx *pkgctx.SecurityContext,
) map[string]any {
	candidateObj := make(map[string]any, len(current))
	for k, v := range current {
		candidateObj[k] = v
	}
	koi.SetStatus(candidateObj, candidate)
	for _, field := range objects.TransitionClearFields(lifecycle, currentStatus, candidate) {
		delete(candidateObj, field)
	}
	if _, ok := candidateObj[objects.FieldKeyCreatedAt]; !ok || candidateObj[objects.FieldKeyCreatedAt] == nil || candidateObj[objects.FieldKeyCreatedAt] == "" {
		now := zqktime.NowRFC3339UTC()
		actor := objects.DefaultSystemAccountID
		if secCtx != nil && secCtx.AccountID != "" {
			actor = pkgctx.ActorIDForAttribution(secCtx.AccountID)
		}
		candidateObj[objects.FieldKeyCreatedAt] = now
		if _, ok := candidateObj[objects.FieldKeyCreatedBy]; !ok || candidateObj[objects.FieldKeyCreatedBy] == nil || candidateObj[objects.FieldKeyCreatedBy] == "" {
			candidateObj[objects.FieldKeyCreatedBy] = actor
		}
		if _, ok := candidateObj[objects.FieldKeyUpdatedAt]; !ok || candidateObj[objects.FieldKeyUpdatedAt] == nil || candidateObj[objects.FieldKeyUpdatedAt] == "" {
			candidateObj[objects.FieldKeyUpdatedAt] = now
		}
		if _, ok := candidateObj[objects.FieldKeyUpdatedBy]; !ok || candidateObj[objects.FieldKeyUpdatedBy] == nil || candidateObj[objects.FieldKeyUpdatedBy] == "" {
			candidateObj[objects.FieldKeyUpdatedBy] = actor
		}
	}
	return candidateObj
}

func formatPromoteDryRunText(report PromoteDryRunReport) string {
	var b strings.Builder
	b.WriteString("Promote Dry-Run Preview (no storage mutations)\n")
	b.WriteString("==============================================\n")
	if report.TargetStatus != "" {
		fmt.Fprintf(&b, "Target status: %s\n", report.TargetStatus)
	}
	fmt.Fprintf(&b, "Summary: total=%d ready=%d already_at_target=%d blocked=%d affected_dependents=%d\n\n",
		report.TotalObjects,
		report.ReadyCount,
		report.AlreadyAtTargetCount,
		report.BlockedCount,
		report.TotalAffectedDependents,
	)
	for _, step := range report.Steps {
		switch step.Action {
		case promoteDryRunActionPromote:
			path := strings.Join(step.PlannedHops, " -> ")
			fmt.Fprintf(&b, "  %d. [READY] %s (%s): %s -> %s (dependents: %d)\n",
				step.Order, step.ID, step.Kind, step.CurrentStatus, path, step.DependentsCount)
		case promoteDryRunActionAlreadyAtTarget:
			fmt.Fprintf(&b, "  %d. [NOOP]  %s (%s): already '%s' (dependents: %d)\n",
				step.Order, step.ID, step.Kind, step.CurrentStatus, step.DependentsCount)
		default:
			fmt.Fprintf(&b, "  %d. [BLOCKED] %s (%s): stuck at '%s' (dependents: %d)\n",
				step.Order, step.ID, step.Kind, step.CurrentStatus, step.DependentsCount)
			for _, bl := range step.Blockers {
				fmt.Fprintf(&b, "       - %s\n", bl)
			}
		}
	}
	return b.String()
}

func writePromoteDryRunReport(cmd *cobra.Command, report PromoteDryRunReport) error {
	format, _ := cmd.Flags().GetString("format")
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, append(raw, '\n'))
	case "yaml":
		raw, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, raw)
	default:
		return cli.WriteOutput(cmd, []byte(formatPromoteDryRunText(report)))
	}
}
