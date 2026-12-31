package object

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"gopkg.in/yaml.v3"
)

const (
	demoteDryRunActionDemote          = "demote"
	demoteDryRunActionAlreadyAtTarget = "already_at_target"
	demoteDryRunActionBlocked         = "blocked"
)

// DemoteDryRunStep captures the non-mutating preview for a single object demotion.
type DemoteDryRunStep struct {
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

// DemoteDryRunReport summarizes a non-mutating demotion preview and blast radius.
type DemoteDryRunReport struct {
	DryRun                  bool               `json:"dry_run" yaml:"dry_run"`
	TargetStatus            string             `json:"target_status,omitempty" yaml:"target_status,omitempty"`
	TotalObjects            int                `json:"total_objects" yaml:"total_objects"`
	ReadyCount              int                `json:"ready_count" yaml:"ready_count"`
	AlreadyAtTargetCount    int                `json:"already_at_target_count" yaml:"already_at_target_count"`
	BlockedCount            int                `json:"blocked_count" yaml:"blocked_count"`
	TotalAffectedDependents int                `json:"total_affected_dependents" yaml:"total_affected_dependents"`
	Steps                   []DemoteDryRunStep `json:"steps" yaml:"steps"`
}

func runDemoteDryRun(cmd *cobra.Command, proc *cli.Processor, rawArgs []string, toStatus, reason string, reverse bool) error {
	tc, err := setupTransitionContext(cmd, proc, rawArgs)
	if err != nil {
		return err
	}
	report := buildDemoteDryRunReportWithReverse(tc, proc, toStatus, reason, reverse)
	return writeDemoteDryRunReport(cmd, report)
}

func buildDemoteDryRunReport(tc *transitionContext, proc *cli.Processor, toStatus, reason string) DemoteDryRunReport {
	return buildDemoteDryRunReportWithReverse(tc, proc, toStatus, reason, false)
}

func buildDemoteDryRunReportWithReverse(tc *transitionContext, proc *cli.Processor, toStatus, reason string, reverse bool) DemoteDryRunReport {
	report := DemoteDryRunReport{
		DryRun:       true,
		TargetStatus: toStatus,
		TotalObjects: len(tc.args),
	}
	affectedDependents := make(map[string]struct{})

	for idx, rawID := range tc.args {
		step := evaluateDemoteDryRunStep(tc, proc, rawID, idx+1, toStatus, reason, reverse)
		for _, dep := range step.Dependents {
			affectedDependents[dep] = struct{}{}
		}
		switch step.Action {
		case demoteDryRunActionDemote:
			report.ReadyCount++
		case demoteDryRunActionAlreadyAtTarget:
			report.AlreadyAtTargetCount++
		default:
			report.BlockedCount++
		}
		report.Steps = append(report.Steps, step)
	}
	report.TotalAffectedDependents = len(affectedDependents)
	return report
}

func evaluateDemoteDryRunStep(
	tc *transitionContext,
	proc *cli.Processor,
	rawID string,
	order int,
	toStatus string,
	reason string,
	reverse bool,
) DemoteDryRunStep {
	target, err := resolveAndLoadLifecycleTarget(tc.ctx, tc.secCtx, proc, tc.env.lifecycleLoader, rawID)
	if err != nil {
		return DemoteDryRunStep{
			Order:    order,
			ID:       rawID,
			Action:   demoteDryRunActionBlocked,
			Blockers: []string{err.Error()},
		}
	}

	deps := storage.DependentsForID(tc.ctx, proc.Storage(), target.id)
	step := DemoteDryRunStep{
		Order:           order,
		ID:              target.id,
		Kind:            target.kind,
		CurrentStatus:   target.currentStatus,
		Dependents:      deps,
		DependentsCount: len(deps),
	}

	if target.currentIdx == -1 {
		step.Action = demoteDryRunActionBlocked
		step.Blockers = []string{fmt.Sprintf("current status '%s' is not defined in the lifecycle", target.currentStatus)}
		return step
	}

	if reverse {
		if err := strutil.ErrorOnBlank(
			reason,
			"%s (%s): --%s requires --reason \"<why>\" (audited transition reversal)",
			target.id, target.kind, demoteFlagReverse,
		); err != nil {
			step.Action = demoteDryRunActionBlocked
			step.Blockers = []string{err.Error()}
			return step
		}
		resolvedTarget, revErr := resolveReverseDemoteTarget(target)
		if revErr != nil {
			step.Action = demoteDryRunActionBlocked
			step.Blockers = []string{revErr.Error()}
			return step
		}
		if _, valErr := validateAuditedReversalTarget(target, resolvedTarget, reason); valErr != nil {
			step.Action = demoteDryRunActionBlocked
			step.Blockers = []string{valErr.Error()}
			return step
		}
		step.Action = demoteDryRunActionDemote
		step.NextStatus = resolvedTarget
		step.PlannedHops = []string{resolvedTarget}
		return step
	}

	if toStatus != "" {
		return evaluateDemoteDryRunExplicitTarget(tc, proc, target, step, toStatus, reason)
	}

	probeOrder := objects.DemoteTransitionTargets(target.lifecycle, target.currentStatus)
	if len(probeOrder) == 0 {
		step.Action = demoteDryRunActionBlocked
		if isTerminalDemoteSource(target.lifecycle, target.kind, target.currentStatus) {
			if _, termErr := validateAuditedTerminalDemote(target, "", reason); termErr != nil {
				step.Blockers = []string{termErr.Error()}
				return step
			}
		}
		step.Blockers = []string{fmt.Sprintf("no downward lifecycle transition available from '%s'", target.currentStatus)}
		return step
	}

	var blockers []string
	for _, candidate := range probeOrder {
		valid, rejectReason := validateDemoteCandidate(tc, proc, target, target.current, target.currentStatus, candidate)
		if valid {
			step.Action = demoteDryRunActionDemote
			step.NextStatus = candidate
			step.PlannedHops = []string{candidate}
			return step
		}
		blockers = append(blockers, fmt.Sprintf("%s: %s", candidate, rejectReason))
	}

	step.Action = demoteDryRunActionBlocked
	step.Blockers = blockers
	return step
}

func evaluateDemoteDryRunExplicitTarget(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	step DemoteDryRunStep,
	toStatus string,
	reason string,
) DemoteDryRunStep {
	if strings.EqualFold(target.currentStatus, toStatus) {
		step.Action = demoteDryRunActionAlreadyAtTarget
		step.NextStatus = target.currentStatus
		return step
	}
	path, ok := objects.DemotePath(target.lifecycle, target.currentStatus, toStatus)
	if !ok || len(path) == 0 {
		validTargets := objects.ReachableDemoteTargets(target.lifecycle, target.currentStatus)
		if usesAuditedTerminalDemote(target, validTargets, reason) {
			resolvedTarget, termErr := validateAuditedTerminalDemote(target, toStatus, reason)
			if termErr != nil {
				step.Action = demoteDryRunActionBlocked
				step.Blockers = []string{termErr.Error()}
				return step
			}
			step.Action = demoteDryRunActionDemote
			step.NextStatus = resolvedTarget
			step.PlannedHops = []string{resolvedTarget}
			return step
		}
		if reason != "" {
			resolvedTarget, revErr := validateAuditedReversalTarget(target, toStatus, reason)
			if revErr != nil {
				step.Action = demoteDryRunActionBlocked
				step.Blockers = []string{revErr.Error()}
				return step
			}
			step.Action = demoteDryRunActionDemote
			step.NextStatus = resolvedTarget
			step.PlannedHops = []string{resolvedTarget}
			return step
		}
		step.Action = demoteDryRunActionBlocked
		step.Blockers = []string{invalidExplicitDemoteTargetError(target, toStatus, validTargets).Error()}
		return step
	}

	workingObj := make(map[string]any, len(target.current))
	for k, v := range target.current {
		workingObj[k] = v
	}
	workingStatus := target.currentStatus
	for _, hopStatus := range path {
		valid, rejectReason := validateDemoteCandidate(tc, proc, target, workingObj, workingStatus, hopStatus)
		if !valid {
			step.Action = demoteDryRunActionBlocked
			step.Blockers = []string{fmt.Sprintf("%s: %s", hopStatus, rejectReason)}
			return step
		}
		step.PlannedHops = append(step.PlannedHops, hopStatus)
		koi.SetStatus(workingObj, hopStatus)
		for _, field := range objects.TransitionClearFields(target.lifecycle, workingStatus, hopStatus) {
			delete(workingObj, field)
		}
		workingStatus = hopStatus
	}
	step.Action = demoteDryRunActionDemote
	step.NextStatus = workingStatus
	return step
}

func formatDemoteDryRunText(report DemoteDryRunReport) string {
	var b strings.Builder
	b.WriteString("Demote Dry-Run Preview (no storage mutations)\n")
	b.WriteString("=============================================\n")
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
		case demoteDryRunActionDemote:
			path := strings.Join(step.PlannedHops, " -> ")
			fmt.Fprintf(&b, "  %d. [READY] %s (%s): %s -> %s (dependents: %d)\n",
				step.Order, step.ID, step.Kind, step.CurrentStatus, path, step.DependentsCount)
		case demoteDryRunActionAlreadyAtTarget:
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

func writeDemoteDryRunReport(cmd *cobra.Command, report DemoteDryRunReport) error {
	format := cli.GetFormat(cmd)
	switch format {
	case cli.FormatJSON:
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, append(raw, '\n'))
	case cli.FormatYAML:
		raw, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, raw)
	default:
		return cli.WriteOutput(cmd, []byte(formatDemoteDryRunText(report)))
	}
}
