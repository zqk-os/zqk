package object

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	zqklifecycle "github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/verification"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewPromoteCmd creates a new promote command
func NewPromoteCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectPromoteCommandBuilder()
	cmd.Flags().String("to", "", "Target lifecycle status to advance through valid intermediate hops")
	cmd.Flags().Bool("cascade", false, "Cascade promotion to all referenced draft-plane objects")
	cmd.Flags().Bool("family", false, "Alias for --cascade: promote connected draft family in topological order")
	cmd.Flags().Bool("dry-run", false, "Preview topological promotion plan, blast radius, and unsatisfied preconditions without mutating storage")
	cli.BindAsyncProgress(cmd, runPromote)
	return cmd
}

func runPromote(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		return promoteObjectIDs(cmd, proc, args)
	})(cmd, args)
}

// promoteObjectIDs advances each id one lifecycle hop when preconditions pass.
// When --to <status> is specified, it advances across valid intermediate hops until reaching target status.
// Shared by `object promote` and `object draft promote`.
func promoteObjectIDs(cmd *cobra.Command, proc *cli.Processor, args []string) error {
	toStatus := strings.TrimSpace(strings.ToLower(wave2OptionalStringFlag(cmd, "to")))

	sortedArgs, err := preparePromoteTargetObjectIDs(cmd, proc, args)
	if err != nil {
		return formatAbortedTransitionTimeoutError(cmd, proc, args, "promotion", toStatus, err)
	}
	args = sortedArgs
	if wave2OptionalBoolFlag(cmd, "dry-run") {
		return runPromoteDryRun(cmd, proc, args, toStatus)
	}
	if toStatus == "" {
		return executeLifecycleTransitionsWithTarget(cmd, proc, args, "promote", "promotion", "", promoteTarget)
	}

	return executeLifecycleTransitionsWithTarget(cmd, proc, args, "promote", "promotion", toStatus, func(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
		return promoteTargetToStatus(cmd, proc, tc, target, toStatus)
	})
}

type atomicPromoteHop struct {
	from        string
	to          string
	clearFields []string
	isRecovery  bool
}

type atomicPromoteSnapshot struct {
	status      string
	fieldValues map[string]any
	fieldExists map[string]bool
}

// checkPromoteParkOnlyOrNonTerminalArchive fails fast when --to targets a lateral park
// status (deferred/roadmap) or requests archived from a non-terminal status, guiding to park.
func checkPromoteParkOnlyOrNonTerminalArchive(target *loadedLifecycleTarget, toStatus string) error {
	if toStatus == objects.ObjectStatusDeferred || toStatus == objects.ObjectStatusRoadmap {
		return fmt.Errorf("%s (%s): '%s' is a lateral park status, not a forward promote target; %s",
			target.id, target.kind, toStatus,
			paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("use: zqk object park %s --to %s", target.id, toStatus)))
	}
	if toStatus == objects.ObjectStatusArchived {
		currentMeta := lifecycleStatusByValue(target.lifecycle, target.currentStatus)
		if !isSuccessLifecycleTerminalStatus(target.currentStatus, currentMeta) {
			return fmt.Errorf("%s (%s): cannot promote directly to '%s' from non-terminal status '%s'; %s",
				target.id, target.kind, objects.ObjectStatusArchived, target.currentStatus,
				paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("use 'zqk object park %s --to archived' to archive without completing, or promote to 'complete' first", target.id)))
		}
	}
	return nil
}

// PlanPromoteHopsForZQL plans multi-hop lifecycle promotion for ZQL PROMOTE using the
// exact same hop-planning and precondition checks as `zqk object promote --to <status>`.
func PlanPromoteHopsForZQL(ctx context.Context, proc *cli.Processor, id, toStatus string) ([]mutation.PromoteHop, error) {
	if proc == nil || proc.Storage() == nil {
		return nil, fmt.Errorf("storage processor unavailable for PROMOTE")
	}
	targetStatus := strings.TrimSpace(strings.ToLower(toStatus))
	if targetStatus == "" {
		return nil, fmt.Errorf("target status is required for PROMOTE")
	}
	opCtx := ctx
	if pCtx := proc.OperationContext(); pCtx != nil {
		opCtx = pCtx
	} else if opCtx == nil {
		opCtx = context.Background()
	}
	secCtx := proc.SecurityContext()
	env, err := initObjectTransitionEnv(opCtx, proc.ProjectRoot())
	if err != nil {
		return nil, err
	}
	target, err := resolveAndLoadLifecycleTarget(opCtx, secCtx, proc, env.lifecycleLoader, id)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(target.currentStatus, targetStatus) {
		return nil, nil
	}
	if err := checkPromoteParkOnlyOrNonTerminalArchive(target, targetStatus); err != nil {
		return nil, err
	}
	tc := &transitionContext{
		args:         []string{id},
		ctx:          opCtx,
		secCtx:       secCtx,
		env:          env,
		flushTracker: newFlushKindTracker(1),
	}
	planned, err := planAtomicPromoteHops(tc, proc, target, targetStatus)
	if err != nil {
		return nil, err
	}
	hops := make([]mutation.PromoteHop, 0, len(planned))
	for _, h := range planned {
		hops = append(hops, mutation.PromoteHop{
			From:        h.from,
			To:          h.to,
			ClearFields: h.clearFields,
		})
	}
	return hops, nil
}

// promoteTargetToStatus atomically advances target across valid intermediate hops to toStatus.
// It pre-validates every hop in memory before mutating storage and rolls back on mid-flight failure.
func promoteTargetToStatus(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget, toStatus string) error {
	if strings.EqualFold(target.currentStatus, toStatus) {
		return nil
	}
	if err := checkPromoteParkOnlyOrNonTerminalArchive(target, toStatus); err != nil {
		return err
	}

	plannedHops, err := planAtomicPromoteHops(tc, proc, target, toStatus)
	if err != nil {
		if handled, catchUpErr := tryGroomingPlanCatchUpPromote(cmd, proc, tc, target, toStatus); handled {
			return catchUpErr
		}
		return err
	}
	if len(plannedHops) == 0 {
		return nil
	}

	snapshot := captureAtomicPromoteSnapshot(target.current, target.currentStatus, plannedHops)
	return applyAtomicPromoteHops(cmd, proc, tc, target, toStatus, plannedHops, snapshot)
}

func planAtomicPromoteHops(tc *transitionContext, proc *cli.Processor, target *loadedLifecycleTarget, toStatus string) ([]atomicPromoteHop, error) {
	const maxHops = 8
	explicitArchiveTarget := toStatus == objects.ObjectStatusArchived

	workingObj := cloneLifecycleObjectMap(target.current)
	workingStatus := target.currentStatus
	workingIdx := target.currentIdx
	planned := make([]atomicPromoteHop, 0, maxHops)

	if workingIdx == -1 {
		recovered, err := findUndefinedPromoteRecoveryStatus(tc, proc, target)
		if err != nil {
			return nil, err
		}
		planned = append(planned, atomicPromoteHop{
			from:       workingStatus,
			to:         recovered,
			isRecovery: true,
		})
		koi.SetStatus(workingObj, recovered)
		stampProvisionalMembraneTimestamps(workingObj, tc.secCtx)
		workingStatus = recovered
		workingIdx = slices.Index(target.statuses, recovered)
	}

	for hop := 0; hop < maxHops; hop++ {
		if strings.EqualFold(workingStatus, toStatus) {
			return planned, nil
		}
		workingTarget := *target
		workingTarget.current = workingObj
		workingTarget.currentStatus = workingStatus
		workingTarget.currentIdx = workingIdx

		probeOrder, diag, err := buildPromoteProbeOrder(&workingTarget, toStatus, explicitArchiveTarget)
		if err != nil {
			return nil, err
		}
		probe := probeNextPromoteStatusWithOverlay(tc, proc, &workingTarget, probeOrder, toStatus, explicitArchiveTarget, &diag, workingObj)
		if probe.bestStatus == workingStatus {
			if !strings.EqualFold(workingStatus, target.currentStatus) {
				diag.StoredStatus = target.currentStatus
			}
			if path, remaining := probeRemainingPathBlockers(tc, proc, &workingTarget, toStatus, probe.rejectionByStatus); len(remaining) > 0 {
				diag.TargetStatus = toStatus
				diag.TargetPath = path
				diag.RemainingPathFailures = remaining
			}
			return nil, fmt.Errorf("%s", formatStuckPromote(target.id, diag, probe.rejectedOrder, probe.rejectionByStatus))
		}
		bestStatus := probe.bestStatus

		if err := verifyCompleteGateIfNeeded(tc.ctx, proc, target.kind, target.id, bestStatus); err != nil {
			return nil, err
		}

		clearFields := objects.TransitionClearFields(target.lifecycle, workingStatus, bestStatus)
		planned = append(planned, atomicPromoteHop{
			from:        workingStatus,
			to:          bestStatus,
			clearFields: clearFields,
		})

		koi.SetStatus(workingObj, bestStatus)
		for _, field := range clearFields {
			delete(workingObj, field)
		}
		stampProvisionalMembraneTimestamps(workingObj, tc.secCtx)
		workingStatus = bestStatus
		workingIdx = slices.Index(target.statuses, bestStatus)
	}

	if !strings.EqualFold(workingStatus, toStatus) {
		return nil, fmt.Errorf("%s: could not reach target status '%s' within %d hops (stopped at '%s')",
			target.id, toStatus, maxHops, workingStatus)
	}
	return planned, nil
}

func applyAtomicPromoteHops(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	toStatus string,
	plannedHops []atomicPromoteHop,
	snapshot atomicPromoteSnapshot,
) error {
	workingObj := cloneLifecycleObjectMap(target.current)
	workingStatus := target.currentStatus
	appliedCount := 0

	for _, hop := range plannedHops {
		hopTarget := *target
		hopTarget.current = workingObj
		hopTarget.currentStatus = workingStatus

		var hopErr error
		if hop.isRecovery {
			hopErr = applyUndefinedPromoteRecovery(cmd, proc, tc, &hopTarget, hop.to)
		} else {
			promoteCtx := pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, "")
			promoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(promoteCtx))
			if hop.to == objects.ObjectStatusArchived {
				hopErr = applyArchivePromoteHop(cmd, proc, tc, &hopTarget, promoteCtx, hop.to)
			} else {
				hopErr = applyStandardPromoteHop(cmd, proc, tc, &hopTarget, promoteCtx, hop.to)
			}
		}
		if hopErr != nil {
			if appliedCount > 0 {
				if rbErr := rollbackAtomicPromote(tc, proc, target, snapshot, toStatus); rbErr != nil {
					return fmt.Errorf("%s: promote --to %s failed on hop '%s' -> '%s' (rollback to '%s' also failed: %v): %w",
						target.id, toStatus, hop.from, hop.to, snapshot.status, rbErr, hopErr)
				}
				return fmt.Errorf("%s: promote --to %s failed on hop '%s' -> '%s' (rolled back to '%s'): %w",
					target.id, toStatus, hop.from, hop.to, snapshot.status, hopErr)
			}
			return hopErr
		}
		appliedCount++
		koi.SetStatus(workingObj, hop.to)
		for _, field := range hop.clearFields {
			delete(workingObj, field)
		}
		workingStatus = hop.to
	}
	return nil
}

func cloneLifecycleObjectMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func captureAtomicPromoteSnapshot(current map[string]any, status string, hops []atomicPromoteHop) atomicPromoteSnapshot {
	snap := atomicPromoteSnapshot{
		status:      status,
		fieldValues: make(map[string]any),
		fieldExists: make(map[string]bool),
	}
	for _, hop := range hops {
		for _, field := range hop.clearFields {
			if _, seen := snap.fieldExists[field]; seen {
				continue
			}
			val, ok := current[field]
			snap.fieldExists[field] = ok
			if ok {
				snap.fieldValues[field] = val
			}
		}
	}
	return snap
}

func rollbackAtomicPromote(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	snapshot atomicPromoteSnapshot,
	toStatus string,
) error {
	baseCtx := context.WithoutCancel(tc.ctx)
	rbCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
	defer cancel()

	auditReason := fmt.Sprintf("atomic promote --to %s rollback to '%s'", toStatus, snapshot.status)
	rbCtx = pkgctx.WithAllowCoreObjectDelete(
		pkgctx.WithLifecycleBreakGlassWindow(
			pkgctx.WithCacheUpdate(rbCtx, target.id, target.kind, ""),
			auditReason,
			5*time.Minute,
		),
	)
	rbCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(rbCtx))

	updateMap := map[string]any{
		objects.FieldKeyStatus: snapshot.status,
	}
	for field, existed := range snapshot.fieldExists {
		if existed {
			updateMap[field] = snapshot.fieldValues[field]
		}
	}
	if err := proc.Storage().Update(rbCtx, tc.secCtx, target.id, updateMap); err != nil {
		return err
	}
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}

func verifyCompleteGateIfNeeded(ctx context.Context, proc *cli.Processor, kind, id, bestStatus string) error {
	if (kind == objects.KindBacklogItem || kind == objects.KindAgentTask) && objects.GetGlobalStatusChecker().IsWorkDone(kind, bestStatus) {
		gate := qa.NewAuditorGateForProject(proc.Storage(), proc.ProjectRoot())
		if err := gate.VerifyComplete(ctx, id); err != nil {
			return fmt.Errorf("%s", formatCompleteGateFailure(id, id+" complete hop", err))
		}
	}
	return nil
}

func promoteTarget(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
	if target.currentIdx == -1 {
		return recoverUndefinedPromoteStatus(cmd, proc, tc, target)
	}

	toStatus := strings.TrimSpace(strings.ToLower(wave2OptionalStringFlag(cmd, "to")))
	explicitArchiveTarget := toStatus == objects.ObjectStatusArchived

	probeOrder, diag, err := buildPromoteProbeOrder(target, toStatus, explicitArchiveTarget)
	if err != nil {
		return err
	}

	probe := probeNextPromoteStatus(tc, proc, target, probeOrder, toStatus, explicitArchiveTarget, &diag)
	if probe.bestStatus == target.currentStatus {
		if handled, catchUpErr := tryGroomingPlanCatchUpPromote(cmd, proc, tc, target, toStatus); handled {
			return catchUpErr
		}
		if toStatus != "" {
			if path, remaining := probeRemainingPathBlockers(tc, proc, target, toStatus, probe.rejectionByStatus); len(remaining) > 0 {
				diag.TargetStatus = toStatus
				diag.TargetPath = path
				diag.RemainingPathFailures = remaining
			}
		}
		return fmt.Errorf("%s", formatStuckPromote(target.id, diag, probe.rejectedOrder, probe.rejectionByStatus))
	}
	bestStatus := probe.bestStatus

	// Complete hop invokes AuditorGate.VerifyComplete for execution work units
	if err := verifyCompleteGateIfNeeded(tc.ctx, proc, target.kind, target.id, bestStatus); err != nil {
		return err
	}

	promoteCtx := pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, "")
	promoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(promoteCtx))

	if bestStatus == objects.ObjectStatusArchived {
		return applyArchivePromoteHop(cmd, proc, tc, target, promoteCtx, bestStatus)
	}
	return applyStandardPromoteHop(cmd, proc, tc, target, promoteCtx, bestStatus)
}

func stampProvisionalMembraneTimestamps(candidateObj map[string]any, secCtx *pkgctx.SecurityContext) {
	if _, ok := candidateObj[objects.FieldKeyCreatedAt]; ok && candidateObj[objects.FieldKeyCreatedAt] != nil && candidateObj[objects.FieldKeyCreatedAt] != "" {
		return
	}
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

func newPromoteValidationOptions(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	currentState string,
) *validation.ValidationOptions {
	return newPromoteValidationOptionsWithOverlay(ctx, secCtx, sp, projectRoot, currentState, "", nil)
}

func newPromoteValidationOptionsWithOverlay(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	currentState string,
	overlayID string,
	overlayObj map[string]any,
) *validation.ValidationOptions {
	valOptions := &validation.ValidationOptions{
		CurrentState:          currentState,
		ValidateLifecycle:     true,
		ValidateSemanticTypes: true,
		ProjectRoot:           projectRoot,
	}
	valOptions.ObjectLookup = func(targetID string) (map[string]any, error) {
		if overlayObj != nil && overlayID != "" && targetID == overlayID {
			return cloneLifecycleObjectMap(overlayObj), nil
		}
		return sp.Read(ctx, secCtx, targetID)
	}
	bindObjectStatusLookup(valOptions)
	valOptions.DependentsLookup = func(targetID string) []string {
		return storage.DependentsForID(ctx, sp, targetID)
	}
	if projectRoot != "" {
		valOptions.IsDraftPlaneOnly = func(targetID string) bool {
			if overlayObj != nil && overlayID != "" && targetID == overlayID {
				checker := objects.GetGlobalStatusChecker()
				if checker != nil && !checker.IsPreliminary(koi.Kind(overlayObj), koi.Status(overlayObj)) {
					return false
				}
			}
			return storage.IsDraftPlaneOnly(projectRoot, "", targetID)
		}
	}
	bindQASuccessVerifier(valOptions, ctx, sp, projectRoot)
	return valOptions
}

func findUndefinedPromoteRecoveryStatus(tc *transitionContext, proc *cli.Processor, target *loadedLifecycleTarget) (string, error) {
	// Kernel repair: illegal/undefined status (e.g. legacy "proposed") cannot walk
	// the graph. Recover onto an initial lifecycle status when validation allows.
	var recoverOrder []string
	for _, st := range target.lifecycle.Statuses {
		if st.Origin || st.Preliminary {
			recoverOrder = append(recoverOrder, st.Value)
		}
	}
	if len(recoverOrder) == 0 && len(target.sortedStatuses) > 0 {
		recoverOrder = append(recoverOrder, target.sortedStatuses[0].value)
	}

	recovered := ""
	var recoverRejects []string
	for _, candidate := range recoverOrder {
		candidateObj := cloneLifecycleObjectMap(target.current)
		koi.SetStatus(candidateObj, candidate)
		stampProvisionalMembraneTimestamps(candidateObj, tc.secCtx)

		valOptions := newPromoteValidationOptions(tc.ctx, tc.secCtx, proc.Storage(), proc.ProjectRoot(), candidate)
		valResult, valErr := tc.env.validator.Validate(tc.ctx, candidateObj, target.kind, valOptions)
		if valErr == nil && valResult != nil && valResult.IsValid {
			blockingConfig := storage.GetGlobalBlockingCheckConfig()
			blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
			if len(blockingErrors) == 0 {
				recovered = candidate
				break
			}
			recoverRejects = append(recoverRejects, fmt.Sprintf("%s: %s", candidate, formatValidationErrorList(blockingErrors)))
			continue
		}
		recoverRejects = append(recoverRejects, fmt.Sprintf("%s: %s", candidate, formatCandidateValidationFailure(valErr, valResult)))
	}
	if recovered == "" {
		return "", fmt.Errorf("%s (%s): current status '%s' is not defined in the lifecycle; recovery to initial failed (%s)",
			target.id, target.kind, target.currentStatus, strings.Join(recoverRejects, "; "))
	}
	return recovered, nil
}

func applyUndefinedPromoteRecovery(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget, recovered string) error {
	updateMap := map[string]any{objects.FieldKeyStatus: recovered}
	promoteCtx := pkgctx.WithLifecycleBreakGlass(
		pkgctx.WithCacheUpdate(tc.ctx, target.id, target.kind, ""),
		"promote recover undefined status to lifecycle initial",
	)
	promoteCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(promoteCtx))
	if err := proc.Storage().Update(promoteCtx, tc.secCtx, target.id, updateMap); err != nil {
		return fmt.Errorf("%s: failed to recover status '%s' → '%s': %v", target.id, target.currentStatus, recovered, err)
	}
	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Recovered %s from undefined '%s' to initial '%s'\n",
		color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(recovered))
	tc.flushTracker.add(target.kind)
	return nil
}

func recoverUndefinedPromoteStatus(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
	recovered, err := findUndefinedPromoteRecoveryStatus(tc, proc, target)
	if err != nil {
		return err
	}
	return applyUndefinedPromoteRecovery(cmd, proc, tc, target, recovered)
}

func buildPromoteProbeOrder(target *loadedLifecycleTarget, toStatus string, explicitArchiveTarget bool) ([]string, promoteStuckDiag, error) {
	neighborSet := promoteTransitionTargets(target.lifecycle, target.currentStatus)
	currentPercent := objects.LifecycleProgressPercent(target.currentStatus, target.lifecycle.PercentComplete)
	diag := promoteStuckDiag{
		Kind:                   target.kind,
		CurrentStatus:          target.currentStatus,
		CurrentPercent:         currentPercent,
		MissingPercentDefaults: len(target.lifecycle.PercentComplete.DefaultByStatus) == 0,
	}
	for _, swp := range target.sortedStatuses {
		if _, ok := neighborSet[swp.value]; ok {
			diag.GraphNeighbors = append(diag.GraphNeighbors, swp.value)
		}
	}

	var probeOrder []string
	if len(neighborSet) > 0 {
		diag.UsedTransitionGraph = true
		for _, swp := range target.sortedStatuses {
			if _, ok := neighborSet[swp.value]; !ok {
				continue
			}
			meta := lifecycleStatusByValue(target.lifecycle, swp.value)
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(target.currentStatus, lifecycleStatusByValue(target.lifecycle, target.currentStatus), swp.value)
			haltedHop := isExplicitHaltedPromoteCandidate(toStatus, swp.value, meta)
			if isNonProgressLifecycleProbeCandidate(swp.value, meta) && !archiveHop && !haltedHop {
				diag.SkippedNonProgress = append(diag.SkippedNonProgress, swp.value)
				continue
			}
			if swp.percent <= currentPercent && !isSuccessLifecycleTerminalStatus(swp.value, meta) && !archiveHop && !(haltedHop && swp.percent >= currentPercent) {
				diag.SkippedByPercent = append(diag.SkippedByPercent, fmt.Sprintf(
					"%s (percent_complete %.0f <= current %.0f)", swp.value, swp.percent, currentPercent))
				continue
			}
			probeOrder = append(probeOrder, swp.value)
		}
	} else {
		for i := target.currentIdx + 1; i < len(target.statuses); i++ {
			cand := target.statuses[i]
			archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(target.currentStatus, lifecycleStatusByValue(target.lifecycle, target.currentStatus), cand)
			if isNonProgressLifecycleProbeCandidate(cand, lifecycleStatusByValue(target.lifecycle, cand)) && !archiveHop {
				diag.SkippedNonProgress = append(diag.SkippedNonProgress, cand)
				continue
			}
			probeOrder = append(probeOrder, cand)
		}
	}

	probeOrder = promoteForwardProbeOrder(target.currentStatus, probeOrder)
	if toStatus != "" {
		if err := checkPromoteExplicitTargetDirection(target.id, target.kind, target.lifecycle, target.currentStatus, currentPercent, toStatus); err != nil {
			return nil, diag, err
		}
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
	diag.ProbeOrder = append([]string(nil), probeOrder...)
	return probeOrder, diag, nil
}

func probeNextPromoteStatus(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	probeOrder []string,
	toStatus string,
	explicitArchiveTarget bool,
	diag *promoteStuckDiag,
) *candidateProbeState {
	return probeNextPromoteStatusWithOverlay(tc, proc, target, probeOrder, toStatus, explicitArchiveTarget, diag, nil)
}

func probeNextPromoteStatusWithOverlay(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	probeOrder []string,
	toStatus string,
	explicitArchiveTarget bool,
	diag *promoteStuckDiag,
	overlayObj map[string]any,
) *candidateProbeState {
	probe := newCandidateProbeState(target.currentStatus)
	for _, candidate := range probeOrder {
		if candidate == target.currentStatus {
			continue
		}
		meta := lifecycleStatusByValue(target.lifecycle, candidate)
		archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(target.currentStatus, lifecycleStatusByValue(target.lifecycle, target.currentStatus), candidate)
		haltedHop := isExplicitHaltedPromoteCandidate(toStatus, candidate, meta)
		if isNonProgressLifecycleProbeCandidate(candidate, meta) && !archiveHop && !haltedHop {
			diag.SkippedNonProgress = append(diag.SkippedNonProgress, candidate)
			continue
		}

		candidateObj := cloneLifecycleObjectMap(target.current)
		koi.SetStatus(candidateObj, candidate)
		for _, field := range objects.TransitionClearFields(target.lifecycle, target.currentStatus, candidate) {
			delete(candidateObj, field)
		}
		stampProvisionalMembraneTimestamps(candidateObj, tc.secCtx)

		valOptions := newPromoteValidationOptionsWithOverlay(tc.ctx, tc.secCtx, proc.Storage(), proc.ProjectRoot(), target.currentStatus, target.id, overlayObj)
		valResult, valErr := tc.env.validator.Validate(tc.ctx, candidateObj, target.kind, valOptions)
		if valErr == nil && valResult != nil && valResult.IsValid {
			blockingConfig := storage.GetGlobalBlockingCheckConfig()
			blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
			if len(blockingErrors) == 0 {
				if policyFailures := filterBlockingPolicyOverlayFailures(
					verification.EvaluateAutomatedPolicyOverlays(tc.ctx, tc.secCtx, proc.Storage(), candidateObj, target.kind),
				); len(policyFailures) > 0 {
					probe.recordRejection(candidate, verification.FormatPolicyOverlayFailures(policyFailures))
					continue
				}
				probe.bestStatus = candidate
				break
			}
			probe.recordRejection(candidate, formatValidationErrorList(blockingErrors))
			continue
		}
		probe.recordRejection(candidate, formatCandidateValidationFailure(valErr, valResult))
	}
	return probe
}

func filterBlockingPolicyOverlayFailures(failures []verification.PolicyOverlayFailure) []verification.PolicyOverlayFailure {
	var blocking []verification.PolicyOverlayFailure
	for _, f := range failures {
		if verification.IsBlockingSeverity(f.Severity) {
			blocking = append(blocking, f)
		}
	}
	return blocking
}

func applyArchivePromoteHop(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	promoteCtx context.Context,
	bestStatus string,
) error {
	dependents := func(seed string) []string {
		return storage.DependentsForID(promoteCtx, proc.Storage(), seed)
	}
	hop, hopErr := zqklifecycle.PlanStageMembraneHop(promoteCtx, tc.secCtx, proc.Storage(), tc.env.lifecycleLoader, dependents, []string{target.id}, bestStatus)
	if hopErr != nil {
		return fmt.Errorf("%s: failed to plan archive promote: %v", target.id, hopErr)
	}
	if err := zqklifecycle.ApplyStageMembraneHop(promoteCtx, tc.secCtx, proc.Storage(), dependents, hop); err != nil {
		for _, m := range hop.Members {
			tc.flushTracker.add(m.Kind)
		}
		if isTransitionTimeoutOrCancel(promoteCtx, err) || len(hop.ClusterIDs()) > 1 {
			states := formatFinalTransitionStates(promoteCtx, tc.secCtx, proc, hop.ClusterIDs(), bestStatus)
			return fmt.Errorf("%s: failed to apply archive promote burrito: %w\n%s", target.id, err, states)
		}
		return fmt.Errorf("%s: failed to apply archive promote burrito: %w", target.id, err)
	}
	for _, m := range hop.Members {
		tc.flushTracker.add(m.Kind)
	}
	applied := hop.AppliedMembers()
	cascaded := len(applied) - 1
	if cascaded < 0 {
		cascaded = 0
	}
	if cascaded > 0 {
		fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Promoted %s from '%s' to '%s' (cascade archived %d descendant(s), %d total: %s)\n",
			color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(bestStatus),
			cascaded, len(applied), hop.FormatBlastRadiusSummary())
	} else {
		fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Promoted %s from '%s' to '%s' (membrane %d members)\n",
			color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(bestStatus), len(applied))
	}
	emitPromoteCue(cmd, tc.ctx, proc.Storage(), tc.secCtx, target.kind, target.id, target.current, bestStatus)
	return nil
}

func applyStandardPromoteHop(
	cmd *cobra.Command,
	proc *cli.Processor,
	tc *transitionContext,
	target *loadedLifecycleTarget,
	promoteCtx context.Context,
	bestStatus string,
) error {
	updateMap := map[string]any{objects.FieldKeyStatus: bestStatus}
	for _, field := range objects.TransitionClearFields(target.lifecycle, target.currentStatus, bestStatus) {
		updateMap[field] = storage.FieldUnset
	}

	if err := proc.Storage().Update(promoteCtx, tc.secCtx, target.id, updateMap); err != nil {
		if isTransitionTimeoutOrCancel(promoteCtx, err) {
			_, persistedStatus := readBackTransitionFinalStatus(promoteCtx, tc.secCtx, proc, target.id)
			return fmt.Errorf("%s: failed to apply promotion to '%s' (final persisted status: '%s'): %w",
				target.id, bestStatus, persistedStatus, err)
		}
		return fmt.Errorf("%s: failed to apply promotion to '%s': %v", target.id, bestStatus, err)
	}

	finalStatus := bestStatus
	readBackCtx := promoteCtx
	var cancelReadBack context.CancelFunc
	if readBackCtx.Err() != nil {
		readBackCtx, cancelReadBack = context.WithTimeout(context.WithoutCancel(promoteCtx), 2*time.Second)
	}
	if updatedObj, readErr := proc.Storage().Read(readBackCtx, tc.secCtx, target.id); readErr == nil && updatedObj != nil {
		if st := koi.Status(updatedObj); st != "" {
			finalStatus = st
		}
	}
	if cancelReadBack != nil {
		cancelReadBack()
	}
	if err := validatePromoteReadbackStatus(target.id, target.currentStatus, bestStatus, finalStatus); err != nil {
		return err
	}

	isPrelim, prelimErr := objects.GetGlobalLifecycleLoader().IsPreliminaryStatusForKind(target.kind, finalStatus)
	wave2LogBestEffortErr(prelimErr)
	if !isPrelim || storage.CasBackedObjectID(proc.ProjectRoot(), target.kind, target.id) {
		wave2LogBestEffortErr(storage.DeleteObjectDraftFile(proc.ProjectRoot(), target.kind, target.id))
	}
	fmt.Fprintf(promoteProgressWriter(cmd), strutil.GlyphSuccess+" Promoted %s from '%s' to '%s'\n", color.CyanString(target.id), color.YellowString(target.currentStatus), color.GreenString(finalStatus))
	writePromoteCompletionEvidence(promoteProgressWriter(cmd), describeCompletionEvidenceForCandidate(target.lifecycle, target.current, finalStatus,
		newPromoteValidationOptions(tc.ctx, tc.secCtx, proc.Storage(), proc.ProjectRoot(), target.currentStatus)))
	emitPromoteCue(cmd, tc.ctx, proc.Storage(), tc.secCtx, target.kind, target.id, target.current, finalStatus)
	tc.flushTracker.addWithBacklogCascade(target.kind)
	return nil
}

func emitPromoteCue(
	cmd *cobra.Command,
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	kind, id string,
	current map[string]any,
	finalStatus string,
) {
	if hook, ok := promoteCueHooks[kind]; ok {
		if cue := hook(ctx, sp, secCtx, id, current, finalStatus); cue != "" {
			fmt.Fprintln(promoteProgressWriter(cmd), cue)
		}
	}
}

// validatePromoteReadbackStatus fails closed when storage reads back an unchanged status
// after attempting a promotion hop, preventing silent no-op "from X to X" reports (#1506).
func validatePromoteReadbackStatus(id, currentStatus, targetStatus, finalStatus string) error {
	if strings.EqualFold(strings.TrimSpace(finalStatus), strings.TrimSpace(currentStatus)) {
		return fmt.Errorf("%s: promotion to '%s' did not persist (storage read back unchanged status '%s')",
			id, targetStatus, finalStatus)
	}
	return nil
}

// checkPromoteExplicitTargetDirection fails fast with actionable recovery guidance when
// `promote --to <status>` targets a backward status (especially out of a terminal state).
func checkPromoteExplicitTargetDirection(id, kind string, lifecycle *objects.Lifecycle, currentStatus string, currentPercent float64, toStatus string) error {
	if toStatus == "" || strings.EqualFold(currentStatus, toStatus) || toStatus == objects.ObjectStatusArchived {
		return nil
	}
	targetMeta := lifecycleStatusByValue(lifecycle, toStatus)
	if targetMeta.Value == "" {
		return nil
	}
	if isTerminalDemoteSource(lifecycle, kind, currentStatus) {
		validTargets := objects.ValidTerminalDemoteTargets(lifecycle, currentStatus)
		if slices.Contains(validTargets, toStatus) {
			return fmt.Errorf("%s (%s): cannot promote backwards from terminal status '%s' to '%s'; %s",
				id, kind, currentStatus, toStatus,
				paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("use audited terminal demote instead: zqk object demote %s --to %s --reason \"<why>\"", id, toStatus)))
		}
		return nil
	}
	targetPercent := objects.LifecycleProgressPercent(toStatus, lifecycle.PercentComplete)
	if targetPercent < currentPercent {
		return fmt.Errorf("%s (%s): cannot promote backwards from '%s' to '%s'; %s",
			id, kind, currentStatus, toStatus,
			paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("use demote instead: zqk object demote %s --to %s", id, toStatus)))
	}
	return nil
}

// promoteProgressWriter routes human-readable promote progress lines to stderr when a
// structured output format (json/yaml/json-rpc/stream) is active so stdout stays pure (#1348).
func promoteProgressWriter(cmd *cobra.Command) io.Writer {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatYAML, cli.FormatJSONRPC, cli.FormatStream:
		return cmd.ErrOrStderr()
	default:
		return cmd.OutOrStdout()
	}
}

// promoteStuckDiag captures why promote built an empty or failing probe list.
type promoteStuckDiag struct {
	Kind                   string
	CurrentStatus          string
	StoredStatus           string
	CurrentPercent         float64
	MissingPercentDefaults bool
	UsedTransitionGraph    bool
	GraphNeighbors         []string
	SkippedByPercent       []string
	SkippedNonProgress     []string
	ProbeOrder             []string
	TargetStatus           string
	TargetPath             []string
	RemainingPathFailures  []promotePathHopFailure
}

// formatStuckPromote explains why promote could not move, including graph/percent filters.
func formatStuckPromote(id string, diag promoteStuckDiag, rejectedOrder []string, rejectionByStatus map[string]string) string {
	var b strings.Builder
	if diag.StoredStatus != "" && !strings.EqualFold(diag.StoredStatus, diag.CurrentStatus) {
		fmt.Fprintf(&b, "%s (stored status '%s') cannot promote past simulated '%s'", id, diag.StoredStatus, diag.CurrentStatus)
	} else {
		fmt.Fprintf(&b, "%s cannot promote past '%s'", id, diag.CurrentStatus)
	}
	if diag.Kind != "" {
		fmt.Fprintf(&b, " (kind %s)", diag.Kind)
	}
	fmt.Fprintf(&b, " — current percent_complete=%.0f", diag.CurrentPercent)

	if diag.UsedTransitionGraph {
		if len(diag.GraphNeighbors) == 0 {
			b.WriteString("\n  Lifecycle: no one-hop promote edges from this status (manual/auto edges; auto-only excluded).")
		} else {
			fmt.Fprintf(&b, "\n  Lifecycle one-hop edges from '%s': %s", diag.CurrentStatus, strings.Join(diag.GraphNeighbors, ", "))
		}
	} else {
		b.WriteString("\n  Lifecycle: no graph neighbors; using forward percent-order fallback.")
	}
	if len(diag.SkippedByPercent) > 0 {
		b.WriteString("\n  Skipped (not strictly forward by percent_complete):")
		for _, line := range diag.SkippedByPercent {
			fmt.Fprintf(&b, "\n    - %s", line)
		}
		if diag.MissingPercentDefaults {
			b.WriteString("\n  Cause: lifecycle percent_complete.default_by_status is empty/missing, so every status scores 0.")
			fmt.Fprintf(&b, "\n  Fix: set increasing defaults in .zqk/specs/lifecycles/%s_lifecycle.yaml (see doc_entry for pattern).", diag.Kind)
		} else if diag.CurrentPercent < 100 {
			b.WriteString("\n  Fix: raise percent_complete.default_by_status for the next status above the current value, or demote if you need a lateral/recovery move.")
		}
	}
	if len(diag.SkippedNonProgress) > 0 {
		fmt.Fprintf(&b, "\n  Skipped (archive/system/non-progress statuses): %s", strings.Join(diag.SkippedNonProgress, ", "))
	}
	if len(diag.ProbeOrder) > 0 {
		fmt.Fprintf(&b, "\n  Probed candidates: %s", strings.Join(diag.ProbeOrder, ", "))
	} else if len(diag.SkippedByPercent) == 0 && len(diag.GraphNeighbors) == 0 {
		b.WriteString("\n  No further lifecycle statuses to try from here.")
	}

	// complete → archived is a promote hop (membrane burrito). If archive was
	// skipped or rejected, tip promote — not park.
	hasArchiveNeighbor := false
	for _, neighbor := range diag.GraphNeighbors {
		if neighbor == objects.ObjectStatusArchived {
			hasArchiveNeighbor = true
			break
		}
	}
	for _, skipped := range diag.SkippedNonProgress {
		if skipped == objects.ObjectStatusArchived {
			hasArchiveNeighbor = true
			break
		}
	}
	if diag.CurrentPercent >= 100 || isSuccessLifecycleTerminal(diag.CurrentStatus) {
		if hasArchiveNeighbor {
			fmt.Fprintf(&b, "%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("\n  Note: '%s' is terminal completion. Bare 'zqk object promote' never auto-archives. To archive explicitly, run: zqk object promote %s --to archived (children ride the prune shockwave)", diag.CurrentStatus, id)))
		}
		fmt.Fprintf(&b, "%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("\n  Recovery: to move backwards out of terminal '%s', run: zqk object demote %s --to <status> --reason \"<why>\"", diag.CurrentStatus, id)))
	}

	if len(rejectedOrder) == 0 {
		if len(diag.ProbeOrder) > 0 && len(diag.SkippedNonProgress) == len(diag.ProbeOrder) {
			b.WriteString("\n  All probe candidates were non-progress (error/deferred/…); use object park --to deferred|roadmap for lateral exits, or demote if that is intended.")
		}
		return b.String()
	}
	b.WriteString("\n  Rejected candidates (nearest first):")
	for i := len(rejectedOrder) - 1; i >= 0; i-- {
		status := rejectedOrder[i]
		fmt.Fprintf(&b, "\n    - %s: %s", status, rejectionByStatus[status])
	}
	appendRemainingPathFailures(&b, diag)
	b.WriteString(paths.RewriteCanonicalCLIInvocations("\n  Tip: satisfy the validation/preconditions above, then re-run: zqk object promote ") + id)
	return b.String()
}

// formatStuckLifecycleTransition explains why demote could not move (nearest-first rejections).
func formatStuckLifecycleTransition(id, currentStatus, extreme, verb string, rejectedOrder []string, rejectionByStatus map[string]string, nearestFirst bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s cannot %s past '%s' (already at %s reachable status)", id, verb, currentStatus, extreme)
	if len(rejectedOrder) == 0 {
		b.WriteString(": no further non-terminal lifecycle statuses to try")
		return b.String()
	}
	b.WriteString(". Rejected candidates (nearest first):")
	if nearestFirst {
		for _, status := range rejectedOrder {
			fmt.Fprintf(&b, "\n  %s: %s", status, rejectionByStatus[status])
		}
		return b.String()
	}
	for i := len(rejectedOrder) - 1; i >= 0; i-- {
		status := rejectedOrder[i]
		fmt.Fprintf(&b, "\n  %s: %s", status, rejectionByStatus[status])
	}
	return b.String()
}

func formatCandidateValidationFailure(valErr error, valResult *validation.ValidationResult) string {
	if valErr != nil {
		return valErr.Error()
	}
	if valResult == nil {
		return "validation returned nil result"
	}
	if len(valResult.Errors) == 0 {
		return "validation failed with no error details"
	}
	return formatValidationErrorList(valResult.Errors)
}

func formatValidationErrorList(errs []validation.ValidationError) string {
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		switch {
		case e.Field != "" && e.Rule != "":
			parts = append(parts, fmt.Sprintf("%s [%s]: %s", e.Field, e.Rule, e.Message))
		case e.Field != "":
			parts = append(parts, fmt.Sprintf("%s: %s", e.Field, e.Message))
		case e.Rule != "":
			parts = append(parts, fmt.Sprintf("[%s]: %s", e.Rule, e.Message))
		default:
			parts = append(parts, e.Message)
		}
	}
	return strings.Join(parts, "; ")
}

// promoteForwardProbeOrder drops success-terminal candidates when a nearer
// **execution** hop exists. Otherwise `zqk object promote` on a planned BLI
// falls through to complete after in_progress fails (plan still grooming).
// Keep complete after a seal hop (grooming→active) so a column with no planned
// children can take the grooming→complete escape instead of failing closed.
// When the only remaining hop is complete (already in_progress), keep it.
func promoteForwardProbeOrder(currentStatus string, probeOrder []string) []string {
	if len(probeOrder) < 2 {
		return probeOrder
	}
	// From testing or in_progress, complete is a valid primary target (not an unearned bypass).
	if strings.EqualFold(strings.TrimSpace(currentStatus), "testing") || strings.EqualFold(strings.TrimSpace(currentStatus), objects.ObjectStatusInProgress) {
		return probeOrder
	}
	work := make([]string, 0, len(probeOrder))
	terminals := make([]string, 0, len(probeOrder))
	for _, candidate := range probeOrder {
		if isSuccessLifecycleTerminal(candidate) {
			terminals = append(terminals, candidate)
			continue
		}
		work = append(work, candidate)
	}
	if len(work) == 0 {
		return probeOrder
	}
	if probeHasExecutionHop(work) {
		return work
	}
	// From proposed (e.g. goal/requirement), never silently fall through to complete
	// when active is a nearer candidate; report active validation failures instead.
	if strings.EqualFold(strings.TrimSpace(currentStatus), objects.ObjectStatusProposed) && probeHasActiveHop(work) {
		return work
	}
	return append(work, terminals...)
}

func probeHasExecutionHop(candidates []string) bool {
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidate), objects.ObjectStatusInProgress) {
			return true
		}
	}
	return false
}

func probeHasActiveHop(candidates []string) bool {
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidate), objects.ObjectStatusActive) {
			return true
		}
	}
	return false
}

// promoteTransitionTargets returns statuses reachable in one hop from current via lifecycle
// transitions that promote may take (from == current or from == "*").
// Auto-only edges (shockwave / "all children done") are excluded so promote cannot overshoot
// shovel-ready active → complete.
func promoteTransitionTargets(lifecycle *objects.Lifecycle, current string) map[string]struct{} {
	// Shared with pkg/objects contract tests ( ).
	return objects.PromoteTransitionTargets(lifecycle, current)
}

// priorityPlanPromotePackagingCue surfaces PRI≈PR packaging when promoting a wrap-ready plan.
func priorityPlanPromotePackagingCue(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, planID string, current map[string]any, newStatus string) string {
	title := koi.Title(current)
	counts := map[string]int{}
	listRes, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: map[string]any{objects.FieldKeyPriorityPlanRef: planID},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyStatus},
	})
	if err == nil {
		for _, o := range listRes.Objects {
			if koi.GetString(o, objects.FieldKeyPriorityPlanRef) != planID {
				continue
			}
			st := koi.Status(o)
			if st == "" {
				st = "unknown"
			}
			counts[st]++
		}
	}
	return whatsnext.PriorityPlanPackagingCue(planID, title, newStatus, counts)
}

// PromoteCueHook produces user-facing CLI cues when an object of a given kind is promoted.
type PromoteCueHook func(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string, current map[string]any, finalStatus string) string

var promoteCueHooks = map[string]PromoteCueHook{
	objects.KindPriorityPlan: priorityPlanPromotePackagingCue,
}

// RegisterPromoteCueHook allows extension kinds to register post-promote messaging cues.
func RegisterPromoteCueHook(kind string, hook PromoteCueHook) {
	promoteCueHooks[kind] = hook
}
