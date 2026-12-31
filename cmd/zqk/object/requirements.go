package object

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/kernelcas/compose"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/shovelready"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	requirementsTargetShovelReady      = "shovel-ready"
	requirementsTargetShovelReadyAlias = "shovel_ready"

	reqKindRef          = "ref"
	reqKindScalar       = "scalar"
	reqKindPrecondition = "precondition"
	reqKindLifecycle    = "lifecycle"
	reqKindBlocker      = "blocker"
)

var (
	minLenMsgPattern                = regexp.MustCompile(`(?i)at least (\d+) characters?`)
	preconditionReasonPrefixPattern = regexp.MustCompile(`(?i)^precondition not met for (?:transition to|status) '([^']+)'\s*`)
)

// MissingRequirement describes a single unmet precondition or schema/lifecycle guard
// preventing an object from moving to a target status or readiness gate.
type MissingRequirement struct {
	Field   string `json:"field" yaml:"field"`
	Kind    string `json:"kind" yaml:"kind"`
	Accepts string `json:"accepts,omitempty" yaml:"accepts,omitempty"`
	MinLen  int    `json:"min_len,omitempty" yaml:"min_len,omitempty"`
	Reason  string `json:"reason" yaml:"reason"`
	Fix     string `json:"fix,omitempty" yaml:"fix,omitempty"`
}

// ObjectRequirementsReport is the diagnostic payload returned by `object requirements`.
type ObjectRequirementsReport struct {
	ID            string               `json:"id" yaml:"id"`
	Kind          string               `json:"kind" yaml:"kind"`
	CurrentStatus string               `json:"current_status" yaml:"current_status"`
	Target        string               `json:"target" yaml:"target"`
	Ready         bool                 `json:"ready" yaml:"ready"`
	Missing       []MissingRequirement `json:"missing" yaml:"missing"`
	// EvidenceForm is the project's completion evidence form when the target carries the git mutation evidence gate.
	EvidenceForm gitevidence.Form `json:"evidence_form,omitempty" yaml:"evidence_form,omitempty"`
	// GitEvidence names the rule that accepted the item's completion evidence under EvidenceForm.
	GitEvidence []gitevidence.Match `json:"git_evidence,omitempty" yaml:"git_evidence,omitempty"`
}

// NewRequirementsCmd creates the `object requirements` diagnostic command.
func NewRequirementsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectRequirementsCommandBuilder()
	cmd.RunE = runRequirements
	return cmd
}

func runRequirements(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		env, err := initObjectTransitionEnv(ctx, proc.ProjectRoot())
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		target, err := resolveAndLoadLifecycleTarget(ctx, secCtx, proc, env.lifecycleLoader, args[0])
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		var flags clipkg.FlagBag
		toFlag := flags.String(cmd, "to")
		if err := flags.Err(); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}
		report, err := evaluateObjectRequirements(ctx, secCtx, proc, env, target, toFlag)
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		switch resolveRequirementsFormat(cmd, proc) {
		case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
			return cli.FormatOutputAs(cmd, resolveRequirementsFormat(cmd, proc), report)
		default:
			return outputRequirementsTable(cmd, report)
		}
	})(cmd, args)
}

func resolveRequirementsFormat(cmd *cobra.Command, proc *cli.Processor) cli.OutputFormat {
	if cmd != nil && cmd.Flags().Changed("format") {
		if f, err := cmd.Flags().GetString("format"); err == nil && strings.TrimSpace(f) != "" {
			return cli.OutputFormat(strings.ToLower(strings.TrimSpace(f)))
		}
	}
	return proc.Format()
}

func evaluateObjectRequirements(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	target *loadedLifecycleTarget,
	rawTo string,
) (*ObjectRequirementsReport, error) {
	spec := loadSpecForRequirements(env.specLoader, target.current, target.kind)
	to := strings.ToLower(strings.TrimSpace(rawTo))

	if to == requirementsTargetShovelReady || to == requirementsTargetShovelReadyAlias {
		missing := evaluateShovelReadyRequirements(ctx, secCtx, proc, env, target, spec)
		return &ObjectRequirementsReport{
			ID:            target.id,
			Kind:          target.kind,
			CurrentStatus: target.currentStatus,
			Target:        requirementsTargetShovelReady,
			Ready:         len(missing) == 0,
			Missing:       missing,
		}, nil
	}

	if to == "" {
		nextStatus, err := resolveNextPromotionStatus(target)
		if err != nil {
			return nil, err
		}
		to = nextStatus
	} else {
		valid, err := env.lifecycleLoader.IsValidStatus(target.kind, to)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): failed to validate target status %q: %w", target.id, target.kind, to, err)
		}
		if !valid {
			return nil, fmt.Errorf("%s (%s): invalid target status %q (valid statuses: %s, %s)",
				target.id, target.kind, to, strings.Join(target.statuses, ", "), requirementsTargetShovelReady)
		}
	}

	missing := evaluateLifecycleTargetRequirements(ctx, secCtx, proc, env, target, spec, to)
	evidence := describeCompletionEvidenceForCandidate(target.lifecycle, target.current, to,
		buildValidationOptionsForRequirements(ctx, secCtx, proc, target.currentStatus))
	return &ObjectRequirementsReport{
		ID:            target.id,
		Kind:          target.kind,
		CurrentStatus: target.currentStatus,
		Target:        to,
		Ready:         len(missing) == 0,
		Missing:       missing,
		EvidenceForm:  evidence.Form,
		GitEvidence:   evidence.Matches,
	}, nil
}

func loadSpecForRequirements(specLoader *objects.SpecLoader, obj map[string]any, kind string) *objects.Spec {
	if specLoader == nil || kind == "" {
		return nil
	}
	if schemaVersion := objects.GetString(obj, objects.FieldKeySchemaVersion); schemaVersion != "" {
		if spec, err := specLoader.LoadSpecByVersion(kind, schemaVersion); err == nil && spec != nil {
			return spec
		}
	}
	if spec, err := specLoader.LoadSpecWithInheritance(kind + ".yaml"); err == nil && spec != nil {
		return spec
	}
	return nil
}

func resolveNextPromotionStatus(target *loadedLifecycleTarget) (string, error) {
	if target.currentIdx == -1 {
		for _, st := range target.lifecycle.Statuses {
			if st.Origin || st.Preliminary {
				return st.Value, nil
			}
		}
		if len(target.sortedStatuses) > 0 {
			return target.sortedStatuses[0].value, nil
		}
		return "", fmt.Errorf("%s (%s): no lifecycle statuses defined", target.id, target.kind)
	}

	probeOrder := buildForwardProbeOrder(target)
	if len(probeOrder) == 0 {
		return "", fmt.Errorf("%s (%s): no further promotion status from '%s'", target.id, target.kind, target.currentStatus)
	}
	return probeOrder[0], nil
}

func buildForwardProbeOrder(target *loadedLifecycleTarget) []string {
	neighborSet := promoteTransitionTargets(target.lifecycle, target.currentStatus)
	currentPercent := objects.LifecycleProgressPercent(target.currentStatus, target.lifecycle.PercentComplete)
	var probeOrder []string

	if len(neighborSet) > 0 {
		for _, swp := range target.sortedStatuses {
			if _, ok := neighborSet[swp.value]; !ok {
				continue
			}
			// Bare promote never auto-archives (requires explicit --to archived).
			if isNonProgressLifecycleProbeCandidate(swp.value, lifecycleStatusByValue(target.lifecycle, swp.value)) {
				continue
			}
			if swp.percent <= currentPercent && !isSuccessLifecycleTerminalStatus(swp.value, lifecycleStatusByValue(target.lifecycle, swp.value)) {
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	} else {
		for i := target.currentIdx + 1; i < len(target.statuses); i++ {
			cand := target.statuses[i]
			if isNonProgressLifecycleProbeCandidate(cand, lifecycleStatusByValue(target.lifecycle, cand)) {
				continue
			}
			probeOrder = append(probeOrder, cand)
		}
	}
	return promoteForwardProbeOrder(target.currentStatus, probeOrder)
}

func evaluateShovelReadyRequirements(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	target *loadedLifecycleTarget,
	spec *objects.Spec,
) []MissingRequirement {
	acc := newMissingAccumulator()
	exe := brand.ExecutableName()

	sr := shovelready.NewEvaluator(shovelready.WithStrictEffort(true)).Evaluate(target.current)
	for _, token := range sr.Missing {
		acc.add(shovelReadyTokenToMissing(exe, target.id, token))
	}

	// Also evaluate the lifecycle's shovel_ready role status (e.g. "planned" for backlog_item)
	// so structural DoR guards (milestone_refs, priority_plan_ref, problem_statement, etc.)
	// are reported in the same call.
	if srStatus := findShovelReadyRoleStatus(target.lifecycle); srStatus != "" {
		lifecycleMissing := evaluateLifecycleTargetRequirements(ctx, secCtx, proc, env, target, spec, srStatus)
		for _, item := range lifecycleMissing {
			acc.add(item)
		}
	}

	return acc.items()
}

func findShovelReadyRoleStatus(lifecycle *objects.Lifecycle) string {
	if lifecycle == nil {
		return ""
	}
	for _, st := range lifecycle.Statuses {
		if strings.EqualFold(strings.TrimSpace(st.Role), string(objects.LifecycleRoleShovelReady)) {
			return st.Value
		}
	}
	return ""
}

func evaluateLifecycleTargetRequirements(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	target *loadedLifecycleTarget,
	spec *objects.Spec,
	destStatus string,
) []MissingRequirement {
	acc := newMissingAccumulator()
	exe := brand.ExecutableName()

	// Same-status hold check.
	if strings.EqualFold(target.currentStatus, destStatus) {
		for _, item := range validateCandidateForTransition(ctx, secCtx, proc, env, target, spec, target.currentStatus, destStatus) {
			acc.add(item)
		}
		for _, item := range evaluateCompletionLatches(ctx, proc, target, destStatus) {
			acc.add(item)
		}
		return acc.items()
	}

	directValid, validErr := env.lifecycleLoader.IsValidTransition(target.kind, target.currentStatus, destStatus)
	if validErr != nil {
		logging.LogSwallowedError(validErr)
	}
	if directValid {
		directMissing := validateCandidateForTransition(ctx, secCtx, proc, env, target, spec, target.currentStatus, destStatus)
		for _, item := range directMissing {
			acc.add(item)
		}
		for _, item := range evaluateCompletionLatches(ctx, proc, target, destStatus) {
			acc.add(item)
		}
		if len(directMissing) == 0 {
			return acc.items()
		}
		// When the direct hop is blocked, also surface unmet preconditions along the
		// canonical stepwise progression path (e.g. exploring -> validated -> planned)
		// so operators see all grooming + planning guards in a single call.
		if stepPath := findStepwiseForwardPath(target.lifecycle, target.currentStatus, destStatus); len(stepPath) > 2 {
			for i := 1; i < len(stepPath)-1; i++ {
				hopMissing := validateCandidatePreconditionsOnly(ctx, secCtx, proc, env, target, spec, stepPath[i-1], stepPath[i])
				for _, item := range hopMissing {
					acc.add(item)
				}
			}
		}
		return acc.items()
	}

	// Multi-hop transition: walk shortest forward path in lifecycle graph.
	path := findShortestTransitionPath(target.lifecycle, target.currentStatus, destStatus)
	if len(path) >= 2 {
		for i := 1; i < len(path)-1; i++ {
			hopMissing := validateCandidatePreconditionsOnly(ctx, secCtx, proc, env, target, spec, path[i-1], path[i])
			for _, item := range hopMissing {
				acc.add(item)
			}
		}
		finalMissing := validateCandidateForTransition(ctx, secCtx, proc, env, target, spec, path[len(path)-2], destStatus)
		for _, item := range finalMissing {
			acc.add(item)
		}
		for _, item := range evaluateCompletionLatches(ctx, proc, target, destStatus) {
			acc.add(item)
		}
		return acc.items()
	}

	// Unreachable status: report lifecycle barrier AND still collect schema/hold requirements.
	acc.add(MissingRequirement{
		Field:  objects.FieldKeyStatus,
		Kind:   reqKindLifecycle,
		Reason: fmt.Sprintf("no lifecycle transition path from '%s' to '%s' for kind '%s'", target.currentStatus, destStatus, target.kind),
		Fix:    fmt.Sprintf("%s object promote %s", exe, target.id),
	})
	for _, item := range validateCandidateForTransition(ctx, secCtx, proc, env, target, spec, "", destStatus) {
		acc.add(item)
	}
	for _, item := range evaluateCompletionLatches(ctx, proc, target, destStatus) {
		acc.add(item)
	}
	return acc.items()
}

// evaluateCompletionLatches checks the runtime completion latches enforced by `object promote`
// for work-done transitions on execution work units (backlog_item, agent_task):
// Latch 1 (deliverable artifacts existence) and Latches 2-3 (signed QASuccess auditor gate).
func evaluateCompletionLatches(
	ctx context.Context,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	destStatus string,
) []MissingRequirement {
	if target == nil || proc == nil {
		return nil
	}
	if (target.kind != objects.KindBacklogItem && target.kind != objects.KindAgentTask) ||
		!objects.GetGlobalStatusChecker().IsWorkDone(target.kind, destStatus) {
		return nil
	}
	exe := brand.ExecutableName()
	var missing []MissingRequirement

	if _, err := qa.ValidateDeliverableArtifacts(target.current, proc.ProjectRoot()); err != nil {
		missing = append(missing, MissingRequirement{
			Field:  objects.FieldKeyArtifacts,
			Kind:   reqKindScalar,
			Reason: err.Error(),
			Fix:    fmt.Sprintf(`%s object update %s --field artifacts='["path/to/deliverable"]'`, exe, target.id),
		})
	}

	gate := qa.NewAuditorGateForProject(proc.Storage(), proc.ProjectRoot())
	if err := gate.VerifyQASuccess(ctx, target.id); err != nil {
		missing = append(missing, MissingRequirement{
			Field:  qa.KindQASuccess,
			Kind:   reqKindPrecondition,
			Reason: err.Error(),
			Fix:    fmt.Sprintf("%s system truth-sentinel --once --ids %s", exe, target.id),
		})
	}
	return missing
}

// findShortestTransitionPath finds the shortest transition path from start to dest using BFS.
func findShortestTransitionPath(lifecycle *objects.Lifecycle, start, dest string) []string {
	if lifecycle == nil || strings.EqualFold(start, dest) {
		return nil
	}
	type node struct {
		status string
		path   []string
	}
	visited := map[string]bool{strings.ToLower(start): true}
	queue := []node{{status: start, path: []string{start}}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		neighbors := transitionNeighbors(lifecycle, cur.status)
		for _, next := range neighbors {
			nextLower := strings.ToLower(next)
			if visited[nextLower] {
				continue
			}
			nextPath := append(slices.Clone(cur.path), next)
			if strings.EqualFold(next, dest) {
				return nextPath
			}
			// Never detour through non-progress/archive/system statuses (e.g. archived,
			// error, deferred, roadmap) as intermediate hops toward a progress target.
			if isNonProgressLifecycleProbeCandidate(next, lifecycleStatusByValue(lifecycle, next)) {
				continue
			}
			visited[nextLower] = true
			queue = append(queue, node{status: next, path: nextPath})
		}
	}
	return nil
}

// findStepwiseForwardPath finds the longest strictly-forward progression path through
// intermediate statuses whose percent_complete lies strictly between start and dest.
// This ensures fast-track shortcuts (e.g. exploring -> planned) do not skip intermediate
// grooming stages (e.g. exploring -> validated -> planned).
func findStepwiseForwardPath(lifecycle *objects.Lifecycle, start, dest string) []string {
	if lifecycle == nil {
		return nil
	}
	startPct := objects.LifecycleProgressPercent(start, lifecycle.PercentComplete)
	destPct := objects.LifecycleProgressPercent(dest, lifecycle.PercentComplete)
	if destPct <= startPct {
		return nil
	}

	var best []string
	visited := map[string]bool{strings.ToLower(start): true}

	var dfs func(cur string, curPct float64, path []string)
	dfs = func(cur string, curPct float64, path []string) {
		neighbors := transitionNeighbors(lifecycle, cur)
		sort.Slice(neighbors, func(i, j int) bool {
			return objects.LifecycleProgressPercent(neighbors[i], lifecycle.PercentComplete) <
				objects.LifecycleProgressPercent(neighbors[j], lifecycle.PercentComplete)
		})

		for _, next := range neighbors {
			// Skip direct jump from start to dest so we discover intermediate stages.
			if len(path) == 1 && strings.EqualFold(next, dest) {
				continue
			}
			if strings.EqualFold(next, dest) {
				cand := append(slices.Clone(path), next)
				if len(cand) > len(best) {
					best = cand
				}
				continue
			}
			nextPct := objects.LifecycleProgressPercent(next, lifecycle.PercentComplete)
			if nextPct <= curPct || nextPct >= destPct {
				continue
			}
			if isNonProgressLifecycleProbeCandidate(next, lifecycleStatusByValue(lifecycle, next)) {
				continue
			}
			nextLower := strings.ToLower(next)
			if visited[nextLower] {
				continue
			}
			visited[nextLower] = true
			dfs(next, nextPct, append(path, next))
			delete(visited, nextLower)
		}
	}

	dfs(start, startPct, []string{start})
	return best
}

func transitionNeighbors(lifecycle *objects.Lifecycle, from string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, tr := range lifecycle.Transitions {
		if tr.From != "*" && !strings.EqualFold(tr.From, from) {
			continue
		}
		if tr.To == "" || strings.EqualFold(tr.To, from) {
			continue
		}
		key := strings.ToLower(tr.To)
		if !seen[key] {
			seen[key] = true
			out = append(out, tr.To)
		}
	}
	return out
}

func buildCandidateForRequirements(
	secCtx *pkgctx.SecurityContext,
	target *loadedLifecycleTarget,
	fromStatus, destStatus string,
) map[string]any {
	candidateObj := maps.Clone(target.current)
	if candidateObj == nil {
		candidateObj = make(map[string]any)
	}
	koi.SetStatus(candidateObj, destStatus)
	if fromStatus != "" {
		for _, field := range objects.TransitionClearFields(target.lifecycle, fromStatus, destStatus) {
			delete(candidateObj, field)
		}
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

func buildValidationOptionsForRequirements(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	fromStatus string,
) *validation.ValidationOptions {
	valOptions := &validation.ValidationOptions{
		CurrentState:          fromStatus,
		ValidateLifecycle:     true,
		ValidateSemanticTypes: true,
		ProjectRoot:           proc.ProjectRoot(),
	}
	valOptions.ObjectLookup = func(targetID string) (map[string]any, error) {
		return proc.Storage().Read(ctx, secCtx, targetID)
	}
	bindObjectStatusLookup(valOptions)
	valOptions.DependentsLookup = func(targetID string) []string {
		return storage.DependentsForID(ctx, proc.Storage(), targetID)
	}
	bindQASuccessVerifier(valOptions, ctx, proc.Storage(), proc.ProjectRoot())
	return valOptions
}

func bindObjectStatusLookup(valOptions *validation.ValidationOptions) {
	valOptions.ObjectStatusLookup = func(targetID string) (string, error) {
		obj, err := valOptions.ObjectLookup(targetID)
		if err != nil {
			return "", err
		}
		return koi.Status(obj), nil
	}
}

func validateCandidateForTransition(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	target *loadedLifecycleTarget,
	spec *objects.Spec,
	fromStatus, destStatus string,
) []MissingRequirement {
	candidateObj := buildCandidateForRequirements(secCtx, target, fromStatus, destStatus)
	valOptions := buildValidationOptionsForRequirements(ctx, secCtx, proc, fromStatus)

	var allErrs []validation.ValidationError
	valResult, valErr := env.validator.Validate(ctx, candidateObj, target.kind, valOptions)
	if valErr != nil {
		allErrs = append(allErrs, validation.ValidationError{
			Field:   objects.FieldKeyStatus,
			Message: valErr.Error(),
			Rule:    "validation",
		})
	} else if valResult != nil {
		allErrs = append(allErrs, valResult.Errors...)
	}

	// Also invoke composed integrity overlay directly so transition guards are
	// always evaluated even under go test binaries where validateCustomRules skips.
	pipelineKind, intent := compose.KindUpdate, compose.IntentUpdateFields
	if fromStatus != "" && !strings.EqualFold(fromStatus, destStatus) {
		pipelineKind, intent = compose.KindTransition, compose.IntentTransition
	}
	composeLookup := func(id string) (map[string]any, error) {
		return proc.Storage().Read(ctx, secCtx, id)
	}
	for _, ce := range compose.ValidateObjectIntent(ctx, compose.Default(), target.kind, pipelineKind, intent, candidateObj, composeLookup) {
		allErrs = append(allErrs, validation.ValidationError{
			Field:   ce.Field,
			Message: ce.Message,
			Rule:    ce.Rule,
		})
	}

	return validationErrorsToMissing(env.specLoader, spec, target.id, candidateObj, allErrs)
}

func validateCandidatePreconditionsOnly(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	env *objectTransitionEnv,
	target *loadedLifecycleTarget,
	spec *objects.Spec,
	fromStatus, destStatus string,
) []MissingRequirement {
	candidateObj := buildCandidateForRequirements(secCtx, target, fromStatus, destStatus)
	valOptions := buildValidationOptionsForRequirements(ctx, secCtx, proc, fromStatus)
	errs, warnings := env.validator.ValidateLifecycleState(ctx, target.kind, destStatus, fromStatus, candidateObj, valOptions)
	_ = warnings

	// Also evaluate composed integrity guards for intermediate hops (e.g. originated -> planned
	// on the path to complete) so gates like goal_refs/requirement_refs, priority_plan_ref,
	// and milestone_refs that block `object promote --to complete` are surfaced upfront.
	composeLookup := func(id string) (map[string]any, error) {
		return proc.Storage().Read(ctx, secCtx, id)
	}
	for _, ce := range compose.ValidateObjectIntent(ctx, compose.Default(), target.kind, compose.KindTransition, compose.IntentTransition, candidateObj, composeLookup) {
		errs = append(errs, validation.ValidationError{
			Field:   ce.Field,
			Message: ce.Message,
			Rule:    ce.Rule,
		})
	}

	return validationErrorsToMissing(env.specLoader, spec, target.id, candidateObj, errs)
}

func validationErrorsToMissing(
	specLoader *objects.SpecLoader,
	spec *objects.Spec,
	id string,
	candidateObj map[string]any,
	errs []validation.ValidationError,
) []MissingRequirement {
	acc := newMissingAccumulator()
	exe := brand.ExecutableName()

	for _, e := range errs {
		msgLower := strings.ToLower(e.Message)

		// Expand compound "Problem statement and acceptance considerations defined" precondition
		// into individual field-level requirements.
		if strings.Contains(msgLower, strings.ToLower(validation.PrecondProblemStatementAndAcceptance)) {
			expandProblemAndAcceptance(acc, spec, exe, id, candidateObj)
			continue
		}

		// Expand CRI-SHOVEL-READY gate into individual unmet shovel-ready requirements.
		if e.Field == compose.FieldCRIShovelReady || strings.Contains(msgLower, strings.ToLower(shovelready.Precondition)) {
			sr := shovelready.Evaluate(candidateObj)
			for _, token := range sr.Missing {
				acc.add(shovelReadyTokenToMissing(exe, id, token))
			}
			continue
		}

		field := normalizeRequirementField(e.Field, spec)
		if field == "" {
			field = objects.FieldKeyStatus
		}

		req := buildMissingRequirement(specLoader, spec, exe, id, field, e.Rule, e.Message, candidateObj)
		acc.add(req)
	}

	return acc.items()
}

func expandProblemAndAcceptance(
	acc *missingAccumulator,
	spec *objects.Spec,
	exe, id string,
	candidateObj map[string]any,
) {
	if isFieldEmpty(candidateObj, objects.FieldKeyProblemStatement) {
		acc.add(MissingRequirement{
			Field:  objects.FieldKeyProblemStatement,
			Kind:   reqKindScalar,
			MinLen: fieldMinLen(spec, objects.FieldKeyProblemStatement, ""),
			Reason: "problem_statement must be defined before validation/planning",
			Fix:    fmt.Sprintf("%s object update %s --file patch.yaml", exe, id),
		})
	}
	if isFieldEmpty(candidateObj, objects.FieldKeyAcceptanceConsiderations) {
		acc.add(MissingRequirement{
			Field:  objects.FieldKeyAcceptanceConsiderations,
			Kind:   reqKindScalar,
			MinLen: fieldMinLen(spec, objects.FieldKeyAcceptanceConsiderations, ""),
			Reason: "acceptance_considerations must be defined before validation/planning",
			Fix:    fmt.Sprintf("%s object update %s --file patch.yaml", exe, id),
		})
	}
}

func shovelReadyTokenToMissing(exe, id, token string) MissingRequirement {
	switch token {
	case "requirement_refs|technical_spec_refs":
		return MissingRequirement{
			Field:   objects.FieldKeyRequirementRefs,
			Kind:    reqKindRef,
			Accepts: "REQ-*|SPEC-*",
			Reason:  "must link at least one requirement_refs or technical_spec_refs entry for shovel-ready",
			Fix:     fmt.Sprintf("%s object ref add %s REQ-...", exe, id),
		}
	case objects.FieldKeyCriteriaRefs:
		return MissingRequirement{
			Field:   objects.FieldKeyCriteriaRefs,
			Kind:    reqKindRef,
			Accepts: "CRIT-*",
			Reason:  "must link at least one criteria_refs entry for shovel-ready",
			Fix:     fmt.Sprintf("%s object ref add %s CRIT-...", exe, id),
		}
	case objects.FieldKeyEstimatedEffort + "|scope_signal", objects.FieldKeyEstimatedEffort:
		return MissingRequirement{
			Field:  objects.FieldKeyEstimatedEffort,
			Kind:   reqKindScalar,
			Reason: "estimated_effort (or priority/scope signal) must be set for shovel-ready",
			Fix:    fmt.Sprintf("%s object update %s --field estimated_effort=2h", exe, id),
		}
	case "persona|stakeholders":
		return MissingRequirement{
			Field:   objects.FieldKeyPersonaRef,
			Kind:    reqKindRef,
			Accepts: "PER-*|STK-*",
			Reason:  "lane assignment required: set persona_ref, persona_refs, or stakeholder_refs",
			Fix:     fmt.Sprintf("%s object ref add %s PER-...", exe, id),
		}
	case "unresolved_blocker":
		return MissingRequirement{
			Field:  objects.FieldKeyRiskBlockerRefs,
			Kind:   reqKindBlocker,
			Reason: "unresolved blocker present (status is blocked or risk_blocker_refs is non-empty)",
			Fix:    fmt.Sprintf("%s object update %s --unset-field risk_blocker_refs", exe, id),
		}
	default:
		return MissingRequirement{
			Field:  token,
			Kind:   reqKindPrecondition,
			Reason: fmt.Sprintf("unmet shovel-ready guard: %s", token),
			Fix:    fmt.Sprintf("%s object update %s --file patch.yaml", exe, id),
		}
	}
}

func normalizeRequirementField(field string, spec *objects.Spec) string {
	f := strings.TrimSpace(field)
	if f == objects.FieldKeyMilestoneRef {
		if spec == nil || spec.ResolvedFields == nil {
			return objects.FieldKeyMilestoneRefs
		}
		if _, hasPlural := spec.ResolvedFields[objects.FieldKeyMilestoneRefs]; hasPlural {
			return objects.FieldKeyMilestoneRefs
		}
	}
	return f
}

func buildMissingRequirement(
	specLoader *objects.SpecLoader,
	spec *objects.Spec,
	exe, id, field, rule, message string,
	candidateObj map[string]any,
) MissingRequirement {
	if field == objects.FieldKeyStatus {
		kind := reqKindPrecondition
		if strings.Contains(strings.ToLower(message), "invalid lifecycle transition") {
			kind = reqKindLifecycle
		}
		return MissingRequirement{
			Field:  field,
			Kind:   kind,
			Reason: message,
			Fix:    buildPreconditionFixCommand(exe, id, message, candidateObj),
		}
	}

	if isRefField(field, spec) {
		accepts := resolveAcceptedPrefixes(specLoader, field)
		fix := buildRefFixCommand(exe, id, field, accepts)
		return MissingRequirement{
			Field:   field,
			Kind:    reqKindRef,
			Accepts: accepts,
			Reason:  message,
			Fix:     fix,
		}
	}

	minLen := fieldMinLen(spec, field, message)
	return MissingRequirement{
		Field:  field,
		Kind:   reqKindScalar,
		MinLen: minLen,
		Reason: message,
		Fix:    buildScalarFixCommand(exe, id, field, rule),
	}
}

func buildPreconditionFixCommand(exe, id, message string, obj map[string]any) string {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "test_case_refs") || strings.Contains(lower, "tdd red phase"):
		if critIDs := extractStringSliceField(obj, objects.FieldKeyCriteriaRefs); len(critIDs) > 0 {
			return fmt.Sprintf("%s object ref add %s TC-...", exe, critIDs[0])
		}
		return fmt.Sprintf("%s object ref add CRIT-... TC-...", exe)
	case strings.Contains(lower, "criteria_refs"):
		if critIDs := extractStringSliceField(obj, objects.FieldKeyCriteriaRefs); len(critIDs) > 0 {
			return fmt.Sprintf("%s object promote %s", exe, strings.Join(critIDs, " "))
		}
		return fmt.Sprintf("%s object ref add %s CRIT-... && %s object promote CRIT-...", exe, id, exe)
	case strings.Contains(lower, "commit_hashes") || strings.Contains(lower, "git mutation evidence"):
		return fmt.Sprintf(`%s object update %s --field commit_hashes='["<commit-sha>"]'`, exe, id)
	case strings.Contains(lower, "priority_plan") && strings.Contains(lower, "archived"):
		if priRef := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPriorityPlanRef)); priRef != "" {
			return fmt.Sprintf("%s object promote %s --to archived", exe, priRef)
		}
		return fmt.Sprintf("%s object promote PRI-... --to archived", exe)
	case strings.Contains(lower, "invalid lifecycle transition"):
		return fmt.Sprintf("%s object promote %s", exe, id)
	default:
		return fmt.Sprintf("%s object promote %s", exe, id)
	}
}

func extractStringSliceField(obj map[string]any, key string) []string {
	if obj == nil {
		return nil
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return nil
	}
	var out []string
	switch items := v.(type) {
	case []string:
		for _, s := range items {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, item := range items {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
	case string:
		if t := strings.TrimSpace(items); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func isRefField(field string, spec *objects.Spec) bool {
	if strings.HasSuffix(field, "_ref") || strings.HasSuffix(field, "_refs") ||
		strings.Contains(field, "_ref/") || strings.Contains(field, "_refs/") ||
		strings.Contains(field, "_ref|") || strings.Contains(field, "_refs|") {
		return true
	}
	if spec != nil && spec.ResolvedFields != nil {
		if def, ok := spec.ResolvedFields[field].(map[string]any); ok {
			if t, _ := def["type"].(string); strings.EqualFold(t, "reference") {
				return true
			}
			if st, _ := def["semantic_type"].(string); strings.EqualFold(st, "reference") {
				return true
			}
		}
	}
	return false
}

var wellKnownRefAccepts = map[string]string{
	objects.FieldKeyOwnerRef:           "ACC-*",
	objects.FieldKeyMilestoneRef:       "MIL-*",
	objects.FieldKeyMilestoneRefs:      "MIL-*",
	objects.FieldKeyPriorityPlanRef:    "PRI-*",
	objects.FieldKeyRequirementRefs:    "REQ-*",
	objects.FieldKeyTechnicalSpecRefs:  "SPEC-*",
	objects.FieldKeyCriteriaRefs:       "CRIT-*",
	objects.FieldKeyGoalRefs:           "GOAL-*",
	objects.FieldKeyWorkstreamRefs:     "WS-*",
	objects.FieldKeyPersonaRef:         "PER-*",
	objects.FieldKeyPersonaRefs:        "PER-*",
	objects.FieldKeyAssigneePersonaRef: "PER-*",
	objects.FieldKeyStakeholderRefs:    "STK-*",
	objects.FieldKeyRiskBlockerRefs:    "RISK-*",
	"goal_refs/requirement_refs":       "GOAL-*|REQ-*",
	"epic_ref":                         "EPIC-*",
	"epic_refs":                        "EPIC-*",
	"test_case_ref":                    "TC-*",
	"test_case_refs":                   "TC-*",
	"workstream_ref":                   "WS-*",
	"goal_ref":                         "GOAL-*",
	"requirement_ref":                  "REQ-*",
}

func resolveAcceptedPrefixes(specLoader *objects.SpecLoader, field string) string {
	if acc, ok := wellKnownRefAccepts[field]; ok {
		return acc
	}
	// Handle compound fields like "foo_refs/bar_refs" or "foo_refs|bar_refs".
	if strings.ContainsAny(field, "/|") {
		sep := "/"
		if strings.Contains(field, "|") {
			sep = "|"
		}
		parts := strings.Split(field, sep)
		var out []string
		for _, p := range parts {
			if sub := resolveAcceptedPrefixes(specLoader, strings.TrimSpace(p)); sub != "" {
				out = append(out, sub)
			}
		}
		if len(out) > 0 {
			return strings.Join(out, "|")
		}
	}

	targetKind := strings.TrimSuffix(strings.TrimSuffix(field, "_refs"), "_ref")
	if specLoader != nil && targetKind != "" {
		if targetSpec, err := specLoader.LoadSpecWithInheritance(targetKind + ".yaml"); err == nil && targetSpec != nil && len(targetSpec.IDPrefixes) > 0 {
			prefixes := make([]string, 0, len(targetSpec.IDPrefixes))
			for _, p := range targetSpec.IDPrefixes {
				p = strings.TrimSpace(p)
				if p == "" {
					continue
				}
				if !strings.HasSuffix(p, "*") {
					p += "*"
				}
				prefixes = append(prefixes, p)
			}
			if len(prefixes) > 0 {
				return strings.Join(prefixes, "|")
			}
		}
	}
	return ""
}

func buildRefFixCommand(exe, id, field, accepts string) string {
	placeholder := "<REF-ID>"
	if accepts != "" {
		first := strings.Split(accepts, "|")[0]
		placeholder = strings.ReplaceAll(first, "*", "...")
	}
	// Scalar owner_ref / priority_plan_ref can be set via ref add or update;
	// ref add is the canonical graph-linking verb.
	if field == objects.FieldKeyOwnerRef {
		return fmt.Sprintf("%s object update %s --field %s=%s", exe, id, field, placeholder)
	}
	return fmt.Sprintf("%s object ref add %s %s", exe, id, placeholder)
}

func buildScalarFixCommand(exe, id, field, _ string) string {
	switch field {
	case objects.FieldKeyProblemStatement, objects.FieldKeyAcceptanceConsiderations, objects.FieldKeyDescription:
		return fmt.Sprintf("%s object update %s --file patch.yaml", exe, id)
	case objects.FieldKeyArtifacts:
		return fmt.Sprintf(`%s object update %s --field artifacts='["path/to/deliverable"]'`, exe, id)
	case objects.FieldKeyCommitHashes:
		return fmt.Sprintf(`%s object update %s --field commit_hashes='["<commit-sha>"]'`, exe, id)
	case objects.FieldKeyTargetDate, objects.FieldKeyDate, objects.FieldKeyDeadline:
		return fmt.Sprintf("%s object update %s --field %s=YYYY-MM-DD", exe, id, field)
	default:
		return fmt.Sprintf("%s object update %s --field %s=<value>", exe, id, field)
	}
}

func fieldMinLen(spec *objects.Spec, field, message string) int {
	if spec != nil && spec.ResolvedFields != nil {
		if def, ok := spec.ResolvedFields[field].(map[string]any); ok {
			if valMap, ok := def["validation"].(map[string]any); ok {
				switch v := valMap["min_length"].(type) {
				case int:
					if v > 0 {
						return v
					}
				case int64:
					if v > 0 {
						return int(v)
					}
				case float64:
					if v > 0 {
						return int(v)
					}
				}
			}
		}
	}
	if m := minLenMsgPattern.FindStringSubmatch(message); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func isFieldEmpty(obj map[string]any, key string) bool {
	v, ok := obj[key]
	if !ok || v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case []string:
		return len(t) == 0
	case []any:
		return len(t) == 0
	default:
		return false
	}
}

type missingAccumulator struct {
	seen  map[string]int
	order []MissingRequirement
}

func newMissingAccumulator() *missingAccumulator {
	return &missingAccumulator{
		seen:  make(map[string]int),
		order: []MissingRequirement{},
	}
}

func normalizePreconditionReasonKey(reason string) string {
	norm := strings.ToLower(strings.TrimSpace(reason))
	if m := preconditionReasonPrefixPattern.FindStringSubmatch(norm); len(m) == 2 {
		rest := strings.TrimSpace(norm[len(m[0]):])
		return "precondition|" + m[1] + "|" + rest
	}
	return norm
}

func (a *missingAccumulator) add(item MissingRequirement) {
	key := strings.ToLower(item.Field) + "|" + strings.ToLower(item.Kind)
	// For status preconditions, allow distinct reasons on the same field,
	// while deduplicating equivalent transition-to vs status-hold preconditions.
	if item.Field == objects.FieldKeyStatus {
		key += "|" + normalizePreconditionReasonKey(item.Reason)
	}
	if idx, exists := a.seen[key]; exists {
		// Enrich existing entry if the new one carries more metadata.
		if a.order[idx].Accepts == "" && item.Accepts != "" {
			a.order[idx].Accepts = item.Accepts
		}
		if a.order[idx].MinLen == 0 && item.MinLen > 0 {
			a.order[idx].MinLen = item.MinLen
		}
		return
	}
	a.seen[key] = len(a.order)
	a.order = append(a.order, item)
}

func (a *missingAccumulator) items() []MissingRequirement {
	if a.order == nil {
		return []MissingRequirement{}
	}
	return a.order
}

const requirementsTableRuleWidth = 96

var (
	requirementsTableHeaders = []string{"FIELD", "KIND", "ACCEPTS", "REASON"}
	requirementsTableWidths  = []int{28, 13, 14}
)

func outputRequirementsTable(cmd *cobra.Command, report *ObjectRequirementsReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Requirements for %s (%s): %s -> %s\n", report.ID, report.Kind, report.CurrentStatus, report.Target)
	if report.Ready {
		b.WriteString("Ready: YES (all guards satisfied)\n")
		writeRequirementsCompletionEvidence(&b, report.EvidenceForm, report.GitEvidence)
		return cli.WriteOutput(cmd, []byte(b.String()))
	}

	fmt.Fprintf(&b, "Ready: NO (%d missing)\n", len(report.Missing))
	writeRequirementsCompletionEvidence(&b, report.EvidenceForm, report.GitEvidence)
	b.WriteString("\n")
	b.WriteString(strutil.Table{
		Headers:         requirementsTableHeaders,
		HeaderRule:      "-",
		HeaderRuleWidth: requirementsTableRuleWidth,
		Widths:          requirementsTableWidths,
		Separator:       strutil.NarrowColumnSeparator,
	}.String())
	for _, m := range report.Missing {
		accepts := m.Accepts
		if accepts == "" && m.MinLen > 0 {
			accepts = fmt.Sprintf("min_len=%d", m.MinLen)
		}
		if accepts == "" {
			accepts = "-"
		}
		row := []string{m.Field, m.Kind, accepts, m.Reason}
		b.WriteString(strutil.Table{Rows: [][]string{row}, Widths: requirementsTableWidths, Separator: strutil.NarrowColumnSeparator}.String())
		if m.Fix != "" {
			fmt.Fprintf(&b, "  fix: %s\n", m.Fix)
		}
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}
