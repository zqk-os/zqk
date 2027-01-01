package object

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

const (
	promoteDryRunActionPromote         = "promote"
	promoteDryRunActionAlreadyAtTarget = "already_at_target"
	promoteDryRunActionBlocked         = "blocked"
	promoteDryRunMaxHops               = 8
	promoteFormatFlag                  = "format"
	promoteFormatJSON                  = "json"
	promoteFormatYAML                  = "yaml"
	promoteArtifactsExampleFlagValue   = `'artifacts=["path/to/deliverable"]'`
	promoteArtifactsBlockerMsgFmt      = "%s: deliverable artifacts check failed (populate 'artifacts' via '%s'): %v"
	promoteQASuccessBlockerMsgFmt      = "%s: qa_success verification failed (run '%s' or ensure scheduler daemon runs qa.AuditorService / SCH-truth-sentinel): %v"
	promoteArtifactsHintFmt            = "populate the 'artifacts' field via '%s' before promoting to complete"
	promoteQASuccessHintFmt            = "issue QASuccess via '%s' (or ensure scheduler daemon runs qa.AuditorService / SCH-truth-sentinel) before promoting to complete"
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
	FixHints        []string `json:"fix_hints,omitempty" yaml:"fix_hints,omitempty"`
	Dependents      []string `json:"dependents,omitempty" yaml:"dependents,omitempty"`
	DependentsCount int      `json:"dependents_count" yaml:"dependents_count"`
}

// PromoteDryRunReport summarizes a non-mutating topological promotion preview and blast radius.
type PromoteDryRunReport struct {
	DryRun                  bool                `json:"dry_run" yaml:"dry_run"`
	Cascade                 bool                `json:"cascade,omitempty" yaml:"cascade,omitempty"`
	TargetStatus            string              `json:"target_status,omitempty" yaml:"target_status,omitempty"`
	OrderedIDs              []string            `json:"ordered_ids" yaml:"ordered_ids"`
	CyclesBroken            []string            `json:"cycles_broken,omitempty" yaml:"cycles_broken,omitempty"`
	AffectedDependents      []string            `json:"affected_dependents,omitempty" yaml:"affected_dependents,omitempty"`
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
	report.Cascade = isCascadeEnabled(cmd)
	report.CyclesBroken = detectPromoteOrderCycles(tc.ctx, tc.secCtx, proc, tc.args)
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
		OrderedIDs:   make([]string, 0, len(sortedArgs)),
		TotalObjects: len(sortedArgs),
	}
	simulatedStatus := make(map[string]string, len(sortedArgs))
	affectedDependents := make(map[string]struct{})

	for idx, rawID := range sortedArgs {
		step := evaluatePromoteDryRunStep(ctx, secCtx, proc, env, rawID, idx+1, toStatus, simulatedStatus)
		report.OrderedIDs = append(report.OrderedIDs, step.ID)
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
	if len(affectedDependents) > 0 {
		deps := make([]string, 0, len(affectedDependents))
		for dep := range affectedDependents {
			deps = append(deps, dep)
		}
		sort.Strings(deps)
		report.AffectedDependents = deps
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
			FixHints: []string{paths.RewriteCanonicalCLIInvocations(
				fmt.Sprintf("verify object ID '%s' exists via 'zqk object list' or create it via 'zqk new <kind>'", rawID),
			)},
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
	if toStatus != "" {
		if parkErr := checkPromoteParkOnlyOrNonTerminalArchive(target, toStatus); parkErr != nil {
			step.Action = promoteDryRunActionBlocked
			step.Blockers = []string{parkErr.Error()}
			step.FixHints = []string{paths.RewriteCanonicalCLIInvocations(
				fmt.Sprintf("use 'zqk object park %s --to %s' for lateral/archive exits", target.id, toStatus),
			)}
			return step
		}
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
		nextStatus, blockers, hints, rejectionByStatus := probeNextPromoteStatusDryRun(ctx, secCtx, proc, env.validator, target, workingStatus, toStatus, simulatedStatus)
		if nextStatus == "" {
			step.Action = promoteDryRunActionBlocked
			if toStatus != "" {
				for _, failure := range probeRemainingPathBlockersDryRun(ctx, secCtx, proc, env.validator, target, workingStatus, toStatus, rejectionByStatus, simulatedStatus) {
					blockers = append(blockers, fmt.Sprintf(promoteDryRunRemainingHopFmt, failure.Status, failure.Reason))
				}
			}
			step.Blockers = blockers
			step.FixHints = hints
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
		step.FixHints = append(step.FixHints, paths.RewriteCanonicalCLIInvocations(
			fmt.Sprintf("inspect intermediate transitions via 'zqk object requirements %s'", target.id),
		))
		return step
	}

	step.Action = promoteDryRunActionPromote
	step.NextStatus = workingStatus
	return step
}

func computeDryRunProbeOrder(target *loadedLifecycleTarget, currentStatus, toStatus string) []string {
	neighborSet := promoteTransitionTargets(target.lifecycle, currentStatus)
	currentPercent := objects.LifecycleProgressPercent(currentStatus, target.lifecycle.PercentComplete)
	explicitArchiveTarget := toStatus == objects.ObjectStatusArchived

	var probeOrder []string
	if len(neighborSet) > 0 {
		for _, swp := range target.sortedStatuses {
			if _, ok := neighborSet[swp.value]; !ok {
				continue
			}
			meta := lifecycleStatusByValue(target.lifecycle, swp.value)
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(currentStatus, lifecycleStatusByValue(target.lifecycle, currentStatus), swp.value)
			haltedHop := isExplicitHaltedPromoteCandidate(toStatus, swp.value, meta)
			if isNonProgressLifecycleProbeCandidate(swp.value, meta) && !archiveHop && !haltedHop {
				continue
			}
			if swp.percent <= currentPercent && !isSuccessLifecycleTerminalStatus(swp.value, meta) && !archiveHop && !(haltedHop && swp.percent >= currentPercent) {
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	} else {
		for _, swp := range target.sortedStatuses {
			if swp.percent <= currentPercent {
				continue
			}
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(currentStatus, lifecycleStatusByValue(target.lifecycle, currentStatus), swp.value)
			if isNonProgressLifecycleProbeCandidate(swp.value, lifecycleStatusByValue(target.lifecycle, swp.value)) && !archiveHop {
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	}

	probeOrder = promoteForwardProbeOrder(currentStatus, probeOrder)
	if toStatus == "" {
		return probeOrder
	}
	targetPercent := objects.LifecycleProgressPercent(toStatus, target.lifecycle.PercentComplete)
	var filtered []string
	for _, cand := range probeOrder {
		candPercent := objects.LifecycleProgressPercent(cand, target.lifecycle.PercentComplete)
		if candPercent <= targetPercent || strings.EqualFold(cand, toStatus) {
			filtered = append(filtered, cand)
		}
	}
	return filtered
}

func buildDryRunValidationOptions(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	currentStatus string,
	simulatedStatus map[string]string,
) *validation.ValidationOptions {
	opts := &validation.ValidationOptions{
		CurrentState:          currentStatus,
		ValidateLifecycle:     true,
		ValidateSemanticTypes: true,
		ProjectRoot:           proc.ProjectRoot(),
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
		IsDraftPlaneOnly: func(targetID string) bool {
			if sim, ok := simulatedStatus[targetID]; ok {
				if simObj, err := proc.Storage().Read(ctx, secCtx, targetID); err == nil && simObj != nil {
					checker := objects.GetGlobalStatusChecker()
					if checker != nil && !checker.IsPreliminary(koi.Kind(simObj), sim) {
						return false
					}
				}
			}
			return storage.IsDraftPlaneOnly(proc.ProjectRoot(), "", targetID)
		},
	}
	bindQASuccessVerifier(opts, ctx, proc.Storage(), proc.ProjectRoot())
	return opts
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
) (string, []string, []string, map[string]string) {
	probeOrder := computeDryRunProbeOrder(target, currentStatus, toStatus)
	if len(probeOrder) == 0 {
		blocker := fmt.Sprintf("no forward lifecycle transition available from '%s'", currentStatus)
		hints := buildNoTransitionFixHints(target, currentStatus)
		return "", []string{blocker}, hints, nil
	}

	var blockers []string
	var collectedValErrs []validation.ValidationError
	rejectionByStatus := make(map[string]string, len(probeOrder))
	for _, candidate := range probeOrder {
		if candidate == currentStatus {
			continue
		}
		ok, blocker, valErrs := evaluateDryRunCandidate(ctx, secCtx, proc, gv, target, currentStatus, candidate, simulatedStatus)
		if ok {
			return candidate, nil, nil, nil
		}
		blockers = append(blockers, blocker)
		rejectionByStatus[candidate] = strings.TrimSpace(strings.TrimPrefix(blocker, candidate+":"))
		collectedValErrs = append(collectedValErrs, valErrs...)
	}
	if ok, catchUpBlockers := evaluateGroomingCatchUpDryRun(ctx, secCtx, proc, gv, target, currentStatus, toStatus, simulatedStatus); ok {
		return objects.ObjectStatusInProgress, nil, nil, nil
	} else if len(catchUpBlockers) > 0 {
		blockers = append(blockers, catchUpBlockers...)
	}
	hints := buildPromoteFixHints(target.id, target.kind, currentStatus, blockers, collectedValErrs)
	return "", blockers, hints, rejectionByStatus
}

func evaluateDryRunCandidate(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	gv *validation.GoValidator,
	target *loadedLifecycleTarget,
	currentStatus string,
	candidate string,
	simulatedStatus map[string]string,
) (bool, string, []validation.ValidationError) {
	candidateObj := buildCandidateForRequirements(secCtx, target, currentStatus, candidate)
	valOptions := buildDryRunValidationOptions(ctx, secCtx, proc, currentStatus, simulatedStatus)

	valResult, valErr := gv.Validate(ctx, candidateObj, target.kind, valOptions)
	if valErr == nil && valResult != nil && valResult.IsValid {
		blockingConfig := storage.GetGlobalBlockingCheckConfig()
		blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
		if len(blockingErrors) == 0 {
			if (target.kind == objects.KindBacklogItem || target.kind == objects.KindAgentTask) &&
				objects.GetGlobalStatusChecker().IsWorkDone(target.kind, candidate) {
				gate := qa.NewAuditorGateForProject(proc.Storage(), proc.ProjectRoot())
				if err := gate.VerifyComplete(ctx, target.id); err != nil {
					return false, formatCompleteGateFailure(target.id, candidate, err), nil
				}
			}
			return true, "", nil
		}
		return false, fmt.Sprintf("%s: %s", candidate, formatValidationErrorList(blockingErrors)), blockingErrors
	}
	var errs []validation.ValidationError
	if valResult != nil {
		errs = valResult.Errors
	}
	return false, fmt.Sprintf("%s: %s", candidate, formatCandidateValidationFailure(valErr, valResult)), errs
}

func buildNoTransitionFixHints(target *loadedLifecycleTarget, currentStatus string) []string {
	if isSuccessLifecycleTerminalStatus(currentStatus, lifecycleStatusByValue(target.lifecycle, currentStatus)) {
		neighbors := promoteTransitionTargets(target.lifecycle, currentStatus)
		if _, hasArchive := neighbors[objects.ObjectStatusArchived]; hasArchive {
			return []string{paths.RewriteCanonicalCLIInvocations(
				fmt.Sprintf("to archive explicitly, run: zqk object promote %s --to archived", target.id),
			)}
		}
	}
	return []string{paths.RewriteCanonicalCLIInvocations(
		fmt.Sprintf("inspect allowed lifecycle transitions via 'zqk object requirements %s'", target.id),
	)}
}

func buildPromoteFixHints(id, kind, currentStatus string, blockers []string, valErrs []validation.ValidationError) []string {
	seen := make(map[string]bool)
	var hints []string
	addHint := func(raw string) {
		h := strings.TrimSpace(paths.RewriteCanonicalCLIInvocations(raw))
		if h != "" && !seen[h] {
			seen[h] = true
			hints = append(hints, h)
		}
	}

	for _, ve := range valErrs {
		if h := buildFixHintForValidationError(id, ve); h != "" {
			addHint(h)
		}
	}
	for _, bl := range blockers {
		if h := buildFixHintFromBlockerText(id, bl); h != "" {
			addHint(h)
		}
	}
	if len(hints) == 0 {
		addHint(fmt.Sprintf("inspect preconditions via '%s', resolve blockers for %s (%s from '%s'), then re-run '%s'",
			paths.CLIUsage("object", "requirements", id), id, kind, currentStatus, paths.CLIUsage("object", "promote", id)))
	}
	return hints
}

func buildFixHintForValidationError(id string, ve validation.ValidationError) string {
	lowerMsg := strings.ToLower(ve.Message)
	lowerRule := strings.ToLower(ve.Rule)
	switch {
	case strings.Contains(lowerMsg, "cross-plane") || strings.Contains(lowerMsg, "draft") || strings.Contains(lowerRule, "membrane"):
		return fmt.Sprintf("promote referenced draft objects first or re-run '%s'", paths.CLIUsage("object", "promote", id, "--family"))
	case ve.Field != "" && (strings.Contains(lowerMsg, "required") || strings.Contains(lowerMsg, "missing") || strings.Contains(lowerMsg, "must be") || strings.Contains(lowerRule, "required")):
		return fmt.Sprintf("populate required field %q via %q", ve.Field, paths.CLIUsage("object", "update", id, "--set", ve.Field+"=<value>"))
	case ve.Field != "":
		return fmt.Sprintf("update field %q via %q to satisfy %q", ve.Field, paths.CLIUsage("object", "update", id), ve.Message)
	default:
		return ""
	}
}

func isDeliverableArtifactsLatchError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, qa.ErrMissingDeliverables) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "latch 1") ||
		strings.Contains(lower, strings.ToLower(qa.ReasonMissingArtifacts)) ||
		strings.Contains(lower, "artifact file")
}

func formatCompleteGateFailure(id, contextLabel string, err error) string {
	if isDeliverableArtifactsLatchError(err) {
		return fmt.Sprintf(promoteArtifactsBlockerMsgFmt,
			contextLabel,
			paths.CLIUsage("object", "update", id, "--field", promoteArtifactsExampleFlagValue),
			err,
		)
	}
	return fmt.Sprintf(promoteQASuccessBlockerMsgFmt,
		contextLabel,
		paths.CLIUsage("system", "truth-sentinel", "--once", "--ids", id),
		err,
	)
}

func buildFixHintFromBlockerText(id, blocker string) string {
	lower := strings.ToLower(blocker)
	switch {
	case strings.Contains(lower, strings.ToLower(qa.ReasonMissingArtifacts)) ||
		strings.Contains(lower, "latch 1") ||
		strings.Contains(lower, "deliverable artifacts") ||
		strings.Contains(lower, "artifact file"):
		return fmt.Sprintf(promoteArtifactsHintFmt,
			paths.CLIUsage("object", "update", id, "--field", promoteArtifactsExampleFlagValue))
	case strings.Contains(lower, "qa_success") || strings.Contains(lower, "qasuccess"):
		return fmt.Sprintf(promoteQASuccessHintFmt,
			paths.CLIUsage("system", "truth-sentinel", "--once", "--ids", id))
	case strings.Contains(lower, "cross-plane") || strings.Contains(lower, "draft plane"):
		return fmt.Sprintf("promote referenced draft objects first or re-run '%s'", paths.CLIUsage("object", "promote", id, "--family"))
	case strings.Contains(lower, strings.ToLower(validation.PrecondPriorityPlanRefExecutionFacing)) ||
		strings.Contains(lower, "priority_plan_ref target must be in active") ||
		strings.Contains(lower, "promote the plan first"):
		return "promote the referenced priority_plan to active or in_progress first via '" + paths.CLIUsage("object", "promote", "<plan-id>") + "'"
	case strings.Contains(lower, strings.ToLower(validation.PrecondAllLinkedBacklogReadyOrLater)):
		return fmt.Sprintf(
			"mixed-status plan %s: promote remaining exploring/originated child backlog_items to 'planned' via '%s' (or park/defer them, or move unready items to another plan via '%s') before re-running '%s'",
			id,
			paths.CLIUsage("object", "promote", "<bli-id>", "--to", objects.ObjectStatusPlanned),
			paths.CLIUsage("pplan", "add", "<new-plan-id>", "<bli-id>"),
			paths.CLIUsage("object", "promote", id, "--to", objects.ObjectStatusInProgress),
		)
	case strings.Contains(lower, "not found"):
		return fmt.Sprintf("verify object ID '%s' exists via '%s' or create it via '%s'", id, paths.CLIUsage("object", "list"), paths.CLIUsage("new", "<kind>"))
	case strings.Contains(lower, "missing required field"):
		return fmt.Sprintf("populate missing required field(s) via '%s' (inspect with '%s')", paths.CLIUsage("object", "update", id), paths.CLIUsage("object", "requirements", id))
	default:
		return ""
	}
}

func formatPromoteDryRunText(report PromoteDryRunReport) string {
	var b strings.Builder
	b.WriteString("Promote Dry-Run Preview (no storage mutations)\n")
	b.WriteString("==============================================\n")
	if report.TargetStatus != "" {
		fmt.Fprintf(&b, "Target status: %s\n", report.TargetStatus)
	}
	if report.Cascade {
		b.WriteString("Cascade: enabled (family draft dependencies expanded)\n")
	}
	if len(report.OrderedIDs) > 0 {
		fmt.Fprintf(&b, "Topological order: %s\n", strings.Join(report.OrderedIDs, " -> "))
	}
	if len(report.CyclesBroken) > 0 {
		fmt.Fprintf(&b, "Cycle guard: broke cycle(s) via ontological rank at %s\n", strings.Join(report.CyclesBroken, ", "))
	}
	fmt.Fprintf(&b, "Summary: total=%d ready=%d already_at_target=%d blocked=%d affected_dependents=%d\n",
		report.TotalObjects,
		report.ReadyCount,
		report.AlreadyAtTargetCount,
		report.BlockedCount,
		report.TotalAffectedDependents,
	)
	if len(report.AffectedDependents) > 0 {
		fmt.Fprintf(&b, "Blast radius dependents: %s\n", strings.Join(report.AffectedDependents, ", "))
	}
	b.WriteString("\n")
	for _, step := range report.Steps {
		formatPromoteDryRunStepText(&b, step)
	}
	return b.String()
}

func formatPromoteDryRunStepText(b *strings.Builder, step PromoteDryRunStep) {
	switch step.Action {
	case promoteDryRunActionPromote:
		path := strings.Join(step.PlannedHops, " -> ")
		fmt.Fprintf(b, "  %d. [READY] %s (%s): %s -> %s (dependents: %d)\n",
			step.Order, step.ID, step.Kind, step.CurrentStatus, path, step.DependentsCount)
	case promoteDryRunActionAlreadyAtTarget:
		fmt.Fprintf(b, "  %d. [NOOP]  %s (%s): already '%s' (dependents: %d)\n",
			step.Order, step.ID, step.Kind, step.CurrentStatus, step.DependentsCount)
	default:
		fmt.Fprintf(b, "  %d. [BLOCKED] %s (%s): stuck at '%s' (dependents: %d)\n",
			step.Order, step.ID, step.Kind, step.CurrentStatus, step.DependentsCount)
		for _, bl := range step.Blockers {
			fmt.Fprintf(b, "       - %s\n", bl)
		}
		for _, hint := range step.FixHints {
			fmt.Fprintf(b, "       fix: %s\n", hint)
		}
	}
}

func writePromoteDryRunReport(cmd *cobra.Command, report PromoteDryRunReport) error {
	format, err := cmd.Flags().GetString(promoteFormatFlag)
	if err != nil {
		format = ""
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case promoteFormatJSON:
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, append(raw, '\n'))
	case promoteFormatYAML:
		raw, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, raw)
	default:
		return cli.WriteOutput(cmd, []byte(formatPromoteDryRunText(report)))
	}
}
