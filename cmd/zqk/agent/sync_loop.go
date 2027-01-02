package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/agentidle"
	"github.com/zqk-os/zqk/pkg/audit"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/maintenance"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewSyncLoopCmd creates the agent sync-loop command
func NewSyncLoopCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentSyncLoopCommandBuilder()
	// regenerate from CLI spec; builder currently emits empty Use.
	cmd.Use = "sync-loop"
	cmd.Hidden = false
	cmd.Args = cobra.ExactArgs(1)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		taskID := ""
		if len(args) > 0 {
			taskID = strings.TrimSpace(args[0])
		}
		if taskID == "" {
			return errfmt.Errorf("task ID is required. Usage: %s <task-id>", paths.CLIUsage("agent", "sync-loop"))
		}
		return runSyncLoop(cmd, taskID)
	}
	return cmd
}

// ContextBundle represents the resolved state graph for the agent task
type ContextBundle struct {
	Task         map[string]any
	Dependencies []map[string]any
}

// QuerySubgraph resolves the bounded context graph around a task
func QuerySubgraph(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, depth int) ([]map[string]any, error) {
	if depth <= 0 {
		depth = 5 // enforce semantic traversal depth
	}

	hasSemanticPayload := func(obj map[string]any) bool {
		if strings.TrimSpace(koi.GetString(obj, objects.FieldKeyDescription)) != "" {
			return true
		}
		if len(koi.GetSlice(obj, objects.FieldKeyAcceptanceCriteria)) > 0 {
			return true
		}
		if strings.TrimSpace(koi.GetString(obj, "problem_statement")) != "" {
			return true
		}
		return false
	}

	visited := make(map[string]bool)
	deps := make([]map[string]any, 0)

	var traverse func(currentID string, currentDepth int)
	traverse = func(currentID string, currentDepth int) {
		if currentDepth > depth {
			return
		}
		if visited[currentID] {
			return
		}
		visited[currentID] = true

		obj, err := sp.Read(ctx, secCtx, currentID)
		if err != nil || obj == nil {
			return
		}

		if currentID != taskID {
			deps = append(deps, cloneWithoutGraphBloat(obj))
		}

		// Stop traversing upward if we found a concrete semantic payload, unless we're on the starting task.
		if currentID != taskID && hasSemanticPayload(obj) {
			return
		}

		var refsToExplore []string
		extractRefs := func(key string) {
			refsToExplore = append(refsToExplore, koi.GetStringSlice(obj, key)...)
		}

		// Follow pointers upward
		extractRefs("context_refs")
		extractRefs(objects.FieldKeyRelatedObjectRefs)
		extractRefs(objects.FieldKeyRequirementRefs)
		extractRefs("criteria_refs")

		for _, ref := range refsToExplore {
			traverse(ref, currentDepth+1)
		}
	}

	traverse(taskID, 0)

	return deps, nil
}

func isGraphBloatKey(k string) bool {
	return k == objects.FieldKeyResolvedRelatedObjectRefs ||
		k == objects.FieldKeyStatusHistory ||
		k == objects.FieldKeyChangeLog ||
		strings.HasPrefix(k, "resolved_")
}

// cloneWithoutGraphBloat returns a deep copy of obj with graph-bloat keys omitted,
// without mutating obj or any nested maps/slices (safe for cached storage maps shared
// across concurrent orchestrator workers).
func cloneWithoutGraphBloat(obj map[string]any) map[string]any {
	if obj == nil {
		return nil
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		if isGraphBloatKey(k) {
			continue
		}
		out[k] = cloneValueWithoutGraphBloat(v)
	}
	return out
}

func cloneValueWithoutGraphBloat(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneWithoutGraphBloat(typed)
	case []any:
		cp := make([]any, len(typed))
		for i, item := range typed {
			cp[i] = cloneValueWithoutGraphBloat(item)
		}
		return cp
	default:
		return v
	}
}

func stripGraphBloat(obj map[string]any) {
	if obj == nil {
		return
	}
	delete(obj, objects.FieldKeyResolvedRelatedObjectRefs)
	delete(obj, objects.FieldKeyStatusHistory)
	delete(obj, objects.FieldKeyChangeLog)

	for k, v := range obj {
		if strings.HasPrefix(k, "resolved_") {
			delete(obj, k)
			continue
		}
		switch tv := v.(type) {
		case map[string]any:
			stripGraphBloat(tv)
		case []any:
			for _, item := range tv {
				if m2, ok2 := item.(map[string]any); ok2 {
					stripGraphBloat(m2)
				}
			}
		}
	}
}

func buildContextBundle(task map[string]any, deps []map[string]any) ContextBundle {
	clonedDeps := make([]map[string]any, len(deps))
	for i, dep := range deps {
		clonedDeps[i] = cloneWithoutGraphBloat(dep)
	}
	return ContextBundle{
		Task:         cloneWithoutGraphBloat(task),
		Dependencies: clonedDeps,
	}
}

var syncLoopHeartbeat = 5 * time.Second

func getSyncLoopHeartbeat() time.Duration {
	if val := os.Getenv("ZQK_SYNC_LOOP_HEARTBEAT"); val != "" {
		if d, err := time.ParseDuration(val); err == nil && d > 0 {
			return d
		}
	}
	// Tests need a shorter tick than prod (5s) but still long enough that
	// reactive/cancellation suites can observe the loop blocked in select
	// (they sleep ~300ms before cancel/wake). 10ms made the loop finish
	// the task before those probes ran.
	if zqkenv.IsInTest() {
		return 500 * time.Millisecond
	}
	return syncLoopHeartbeat
}

type syncLoopRunner struct {
	cmd               *cobra.Command
	proc              *cli.Processor
	secCtx            *storage.SecurityContext
	sp                storage.ObjectStorageProvider
	taskID            string
	auditStream       *audit.AuditStream
	validator         *mutation.Validator
	llmClient         llm.Client
	tokenTracker      *swarm.TokenTracker
	guardCfg          LoopGuardConfig
	fallbackHeartbeat time.Duration
}

func runSyncLoop(cmd *cobra.Command, taskID string) (runErr error) {
	proc, err := newAgentProcessor(cmd)
	if err != nil {
		return err
	}

	// Create an execution context with an extended timeout to account for slow local CPU inference
	// Must detach from proc.OperationContext() to avoid inheriting the 30s default CLI timeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(proc.OperationContext()), 4*time.Hour)
	defer cancel()

	secCtx := proc.SecurityContext()
	sp := proc.Storage()

	// Verify taskID is an agent_task
	initTask, err := sp.Read(ctx, secCtx, taskID)
	if err != nil {
		return errfmt.Newf("failed to read task %s", taskID).Wrap(err)
	}
	if !koi.IsKind(initTask, objects.KindAgentTask) {
		return errfmt.Errorf("agent sync-loop can only execute agent_task objects, received: %s", koi.Kind(initTask))
	}

	// Initialize hourglass via Graph
	flipHourglass(ctx, secCtx, sp, taskID, proc.ProjectRoot())

	// Create coordination channel and publish process_started event
	cc := scheduler.NewCoordinationChannel(proc.ProjectRoot())
	publishSyncLoopEvent(cc, "process_started", taskID, nil)
	defer func() {
		removeHourglass(ctx, secCtx, sp, taskID, proc.ProjectRoot())
		publishSyncLoopTerminalEvent(ctx, secCtx, sp, cc, taskID, runErr)
	}()

	stopHourglass := startSyncLoopHourglassRefresher(ctx, secCtx, sp, taskID, proc.ProjectRoot())
	defer stopHourglass()

	fallbackHeartbeat := getSyncLoopHeartbeat()
	poller := time.NewTicker(fallbackHeartbeat)
	defer poller.Stop()

	wakerCh, unregisterWaker := lifecycle.GlobalJobWakerRegistry.Register(taskID)
	defer unregisterWaker()
	defer lifecycle.GlobalJobWakerRegistry.Unregister(taskID, wakerCh)

	llmClient, tokenTracker := initSyncLoopLLM(ctx, secCtx, sp)
	runner := &syncLoopRunner{
		cmd:               cmd,
		proc:              proc,
		secCtx:            secCtx,
		sp:                sp,
		taskID:            taskID,
		auditStream:       audit.NewAuditStream(proc.ProjectRoot()),
		validator:         mutation.NewValidator(nil),
		llmClient:         llmClient,
		tokenTracker:      tokenTracker,
		guardCfg:          LoadLoopGuardConfig(),
		fallbackHeartbeat: fallbackHeartbeat,
	}

	writeSyncLoopOutput(cmd, fmt.Sprintf("Starting Graph-State Sync Loop for task: %s\n", taskID))
	return runner.loop(ctx, wakerCh, poller)
}

func writeSyncLoopOutput(cmd *cobra.Command, msg string) {
	if wErr := cli.WriteOutput(cmd, []byte(msg)); wErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("WriteOutput failed", wErr).Log()
	}
}

func publishSyncLoopEvent(cc scheduler.CoordinationChannelInterface, eventType, taskID string, meta map[string]any) {
	if err := cc.PublishEvent(scheduler.Event{
		Type:      eventType,
		JobID:     taskID,
		Timestamp: time.Now().UTC(),
		Metadata:  meta,
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("Failed to publish "+eventType+" event").
			WithError(err).
			String("job_id", taskID).
			Log()
	}
}

func publishSyncLoopTerminalEvent(
	ctx context.Context,
	secCtx *storage.SecurityContext,
	sp storage.ObjectStorageProvider,
	cc scheduler.CoordinationChannelInterface,
	taskID string,
	runErr error,
) {
	if runErr != nil {
		publishSyncLoopEvent(cc, "process_errored", taskID, map[string]any{"error": runErr.Error()})
		return
	}
	currentTask, readErr := sp.Read(ctx, secCtx, taskID)
	if readErr == nil && koi.IsStatus(currentTask, objects.ObjectStatusImplemented) {
		publishSyncLoopEvent(cc, "process_completed", taskID, nil)
	}
}

func startSyncLoopHourglassRefresher(
	ctx context.Context,
	secCtx *storage.SecurityContext,
	sp storage.ObjectStorageProvider,
	taskID, projectRoot string,
) func() {
	ctxHourglass, cancelHourglass := context.WithCancel(ctx)
	var hourglassWg sync.WaitGroup
	hourglassWg.Add(1)
	goroutinelabels.NewGoroutine("agent_sync_hourglass", "refresh agent_task hourglass while sync-loop runs").StartSimple(func() {
		defer hourglassWg.Done()
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctxHourglass.Done():
				return
			case <-ticker.C:
				flipHourglass(ctxHourglass, secCtx, sp, taskID, projectRoot)
				// A live sync-loop is the strongest available liveness signal: the ticker
				// stops when the agent's process does, so renewing here means a missed
				// check-in reflects a dead or wedged seat rather than a quiet one.
				if err := agentclaim.RenewCheckin(projectRoot, taskID); err != nil {
					logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("checkin_renew_failed", err).
						String("object_id", taskID).Log()
				}
			}
		}
	})
	return func() {
		cancelHourglass()
		hourglassWg.Wait()
	}
}

func initSyncLoopLLM(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider) (llm.Client, *swarm.TokenTracker) {
	var activeProfile map[string]any
	profileFilter := storage.ListFilter{Kind: objects.KindProviderProfile}
	if profiles, err := sp.List(ctx, secCtx, &storage.StorageContext{}, profileFilter); err == nil && len(profiles.Objects) > 0 {
		activeProfile = profiles.Objects[0]
	}

	llmCfg := llm.DefaultConfig(ctx)
	if activeProfile != nil {
		if baseURL := koi.GetString(activeProfile, objects.FieldKeyBaseURL); baseURL != "" {
			llmCfg.BaseURL = baseURL
		}
		if modelID := koi.GetString(activeProfile, objects.FieldKeyModelID); modelID != "" {
			llmCfg.ChatModel = modelID
		}
		if endpointType := koi.GetString(activeProfile, objects.FieldKeyEndpointType); endpointType != "" {
			llmCfg.Provider = endpointType
		}
	}
	llmClient := llm.NewClient(ctx, llmCfg)
	if rc, ok := llmClient.(*llm.ResilientClient); ok {
		rc.SetAllowMockFallback(false)
	}
	return llmClient, swarm.NewTokenTracker(llmCfg.ContextWindowSize, 0.9)
}

func (r *syncLoopRunner) loop(ctx context.Context, wakerCh <-chan *lifecycle.LifecycleEvent, poller *time.Ticker) error {
	stagnation := newStagnationGuard(r.guardCfg.MaxStagnantProgressTicks)
	loopCount := 0

	for {
		if err := waitForSyncLoopTick(ctx, r.cmd.Context(), wakerCh, poller); err != nil {
			return err
		}

		loopCount++
		if loopCount > r.guardCfg.MaxSyncLoops {
			r.markTaskFailedOnLoopLimit(ctx)
			return fmt.Errorf("max sync loop limit reached (%d), aborting to prevent infinite cycle", r.guardCfg.MaxSyncLoops)
		}

		done, err := r.executeTick(ctx, stagnation)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

func waitForSyncLoopTick(ctx, cmdCtx context.Context, wakerCh <-chan *lifecycle.LifecycleEvent, poller *time.Ticker) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("orchestrator timeout")
	case <-cmdCtx.Done():
		return fmt.Errorf("orchestrator timeout: %w", cmdCtx.Err())
	case <-wakerCh:
		// Reactive instant wake upon scheduler job completion or mutation event
		for {
			select {
			case <-wakerCh:
			default:
				return nil
			}
		}
	case <-poller.C:
		// Fallback heartbeat ticker to protect against dropped events
		return nil
	}
}

func (r *syncLoopRunner) markTaskFailed(ctx context.Context, kind, logReason string) {
	if mErr := applyStateMutation(ctx, r.secCtx, r.sp, r.taskID, kind, r.validator, r.auditStream, objects.ObjectStatusFailed); mErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Error("Failed to apply failure state mutation on "+logReason, mErr).
			String("task_id", r.taskID).
			Log()
	}
}

func (r *syncLoopRunner) markTaskFailedOnLoopLimit(ctx context.Context) {
	currentTask, rErr := r.sp.Read(ctx, r.secCtx, r.taskID)
	if rErr == nil {
		r.markTaskFailed(ctx, koi.Kind(currentTask), "loop limit")
	}
}

func (r *syncLoopRunner) executeTick(ctx context.Context, stagnation *stagnationGuard) (bool, error) {
	// 1. FRESH STATE READ EVERY TICK
	bypassCtx := pkgctx.WithBypassCache(ctx)
	currentTask, err := r.sp.Read(bypassCtx, r.secCtx, r.taskID)
	if err != nil {
		return false, errfmt.Newf("failed to read agent task: %s", r.taskID).Wrap(err)
	}

	if err := r.checkStagnation(ctx, currentTask, stagnation); err != nil {
		return false, err
	}

	// EXIT CONDITION
	status := koi.Status(currentTask)
	if status == objects.ObjectStatusImplemented || status == objects.ObjectStatusFailed || status == objects.ObjectStatusError {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("Task complete, status: %s\n", status))
		return true, nil
	}

	// Resolve Bounded Context via QuerySubgraph (depth 1 prevents 2nd-degree context bloat).
	deps, err := QuerySubgraph(bypassCtx, r.secCtx, r.sp, r.taskID, 1)
	if err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("ERROR at QuerySubgraph", err).Log()
		return false, errfmt.Newf("subgraph resolution failed").Wrap(err)
	}

	aggregatedValidationSteps := r.aggregateValidationSteps(ctx, currentTask)
	if err := r.prepareTaskInProgress(ctx, currentTask, status, aggregatedValidationSteps); err != nil {
		return false, err
	}

	// ---> SYSTEM VERIFICATION LAYER (BLIND, OBJECTIVE, PROGRAMMATIC) <---
	handled, err := r.runSystemVerificationLayer(ctx, currentTask, aggregatedValidationSteps)
	if err != nil || handled {
		return false, err
	}

	// Phase 2: Construct prompt, invoke LLM, validate & commit mutation.
	return false, r.runLLMPhase(ctx, currentTask, deps)
}

func (r *syncLoopRunner) checkStagnation(ctx context.Context, currentTask map[string]any, stagnation *stagnationGuard) error {
	fp := taskProgressFingerprint(currentTask)
	if stagnation.lastFP != "" && fp == stagnation.lastFP {
		storePath := datacell.AgentIdleStorePath(r.proc.ProjectRoot())
		if store, err := agentidle.NewFileStore(storePath); err == nil {
			if accErr := store.Accumulate("sync-loop-agent", r.taskID, r.fallbackHeartbeat); accErr != nil {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Failed to accumulate agent idle time").
					WithError(accErr).String("task_id", r.taskID).Log()
			}
		}
	}
	if stagnation.Observe(fp) {
		r.markTaskFailed(ctx, koi.Kind(currentTask), "stagnation")
		return fmt.Errorf("sync-loop stagnation: no progress for %d ticks (fingerprint unchanged), aborting", r.guardCfg.MaxStagnantProgressTicks)
	}
	return nil
}

func (r *syncLoopRunner) aggregateValidationSteps(ctx context.Context, currentTask map[string]any) []map[string]any {
	var aggregated []map[string]any
	cvList := koi.GetSlice(currentTask, objects.FieldKeyCompletenessValidation)
	if cvList == nil {
		// Fallback to task_steps if completeness_validation is absent, preserving existing behavior
		cvList = koi.GetSlice(currentTask, objects.FieldKeyTaskSteps)
	}
	for _, stepRaw := range cvList {
		if stepMap, ok := stepRaw.(map[string]any); ok {
			aggregated = append(aggregated, stepMap)
		}
	}

	policyFilter := storage.ListFilter{Kind: objects.KindPolicy}
	policies, pErr := r.sp.List(ctx, r.secCtx, &storage.StorageContext{}, policyFilter)
	if pErr != nil || policies == nil {
		return aggregated
	}
	currentKind := koi.Kind(currentTask)
	for _, pol := range policies.Objects {
		applicability := koi.GetMap(pol, objects.FieldKeyApplicability)
		if applicability == nil {
			continue
		}
		if !containsString(koi.GetStringSlice(applicability, "object_types"), currentKind) {
			continue
		}
		for _, overlayRaw := range koi.GetSlice(pol, objects.FieldKeyValidationOverlays) {
			if overlayMap, ok := overlayRaw.(map[string]any); ok {
				aggregated = append(aggregated, overlayMap)
			}
		}
	}
	return aggregated
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func (r *syncLoopRunner) prepareTaskInProgress(
	ctx context.Context,
	currentTask map[string]any,
	status string,
	steps []map[string]any,
) error {
	if status == objects.ObjectStatusPendingVerification {
		if err := r.advancePendingVerificationSteps(ctx, currentTask, steps); err != nil {
			return err
		}
		if err := applyStateMutation(ctx, r.secCtx, r.sp, r.taskID, koi.Kind(currentTask), r.validator, r.auditStream, objects.ObjectStatusInProgress); err != nil {
			if !strings.Contains(err.Error(), "already exists") {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to transition task to in_progress from pending_verification", err).Log()
				return errfmt.Newf("failed to transition task %s to in_progress", r.taskID).Wrap(err)
			}
		}
		status = objects.ObjectStatusInProgress
	}

	if status != objects.ObjectStatusInProgress {
		koi.SetStatus(currentTask, objects.ObjectStatusInProgress)
		if err := applyStateMutation(ctx, r.secCtx, r.sp, r.taskID, koi.Kind(currentTask), r.validator, r.auditStream, objects.ObjectStatusInProgress); err != nil {
			if strings.Contains(err.Error(), "already exists") {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Audit event for state mutation already exists, skipping")
			} else {
				return errfmt.Newf("failed to transition task %s to in_progress", r.taskID).Wrap(err)
			}
		}
	}
	return nil
}

func stepHasVerificationCheck(stepMap map[string]any) bool {
	if strings.TrimSpace(objects.GetString(stepMap, "verification_strategy")) != "" {
		return true
	}
	if strings.TrimSpace(objects.GetString(stepMap, "type")) != "" {
		return true
	}
	return strings.TrimSpace(objects.GetString(stepMap, objects.FieldKeyCommand)) != ""
}

func (r *syncLoopRunner) advancePendingVerificationSteps(ctx context.Context, currentTask map[string]any, steps []map[string]any) error {
	// The Doer completed its implementation via zqk_agent_next and wants verification.
	// 1. Transition 'pending_implementation' steps with a check to 'pending_verification';
	//    steps without a check are marked 'unverified' (never falsely 'verified').
	// 2. Transition the first 'pending' validation step to 'pending_verification'.
	updated := false
	for i, stepMap := range steps {
		st := koi.Status(stepMap)
		if st == objects.ObjectStatusPendingImplementation {
			if stepHasVerificationCheck(stepMap) {
				koi.SetStatus(stepMap, objects.ObjectStatusPendingVerification)
			} else {
				koi.SetStatus(stepMap, "unverified")
				koi.Set(stepMap, objects.FieldKeyVerificationFeedback, "No verification check attached; marked unverified.")
			}
			steps[i] = stepMap
			updated = true
		} else if st == objects.ObjectStatusPending || st == objects.ObjectStatusRejected || st == "" {
			koi.SetStatus(stepMap, objects.ObjectStatusPendingVerification)
			steps[i] = stepMap
			updated = true
			break
		}
	}
	if !updated {
		return nil
	}
	updates := stepFieldUpdateMap(currentTask, steps)
	if uErr := r.sp.Update(ctx, r.secCtx, r.taskID, updates); uErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to update validation steps", uErr).
			String("task_id", r.taskID).Log()
		return errfmt.Newf("failed to update validation steps for task %s", r.taskID).Wrap(uErr)
	}
	return nil
}

func stepFieldUpdateMap(currentTask map[string]any, steps any) map[string]any {
	if _, ok := currentTask[objects.FieldKeyCompletenessValidation]; ok {
		return map[string]any{objects.FieldKeyCompletenessValidation: steps}
	}
	return map[string]any{objects.FieldKeyTaskSteps: steps}
}

func (r *syncLoopRunner) runSystemVerificationLayer(
	ctx context.Context,
	currentTask map[string]any,
	steps []map[string]any,
) (bool, error) {
	verificationTriggered := false
	hasFailedSteps := false
	allStepsCompleted := true
	var updatedSteps []any

	for i, stepMap := range steps {
		stepStatus := koi.Status(stepMap)
		if stepStatus == objects.ObjectStatusPending || stepStatus == objects.ObjectStatusPendingImplementation || stepStatus == objects.ObjectStatusPendingVerification || stepStatus == "" {
			if stepStatus == objects.ObjectStatusPendingImplementation {
				continue
			}
			allStepsCompleted = false
		}

		if stepStatus == objects.ObjectStatusPendingVerification {
			verificationTriggered = true
			if r.evaluatePendingVerificationStep(ctx, currentTask, steps, i, stepMap) {
				hasFailedSteps = true
			}
			updatedSteps = append(updatedSteps, stepMap)
			continue
		}

		if stepStatus == objects.ObjectStatusFailed || stepStatus == objects.ObjectStatusRejected {
			hasFailedSteps = true
		}
		updatedSteps = append(updatedSteps, stepMap)
	}

	if verificationTriggered {
		updates := stepFieldUpdateMap(currentTask, updatedSteps)
		if uErr := r.sp.Update(ctx, r.secCtx, r.taskID, updates); uErr != nil {
			writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" System verification layer failed to persist update: %v\n", uErr))
		}
		return true, nil
	}

	// Only auto-complete from the verification layer when at least one declared validation
	// step actually existed and reached a terminal verified/failed state. Tasks with zero
	// validation steps have no verification evidence and must proceed to Phase 2 (LLM).
	if len(steps) > 0 && allStepsCompleted {
		return true, r.completeVerifiedTask(ctx, currentTask, hasFailedSteps)
	}
	return false, nil
}

func (r *syncLoopRunner) evaluatePendingVerificationStep(
	ctx context.Context,
	currentTask map[string]any,
	steps []map[string]any,
	idx int,
	stepMap map[string]any,
) bool {
	attempts := koi.GetIntOr(stepMap, objects.FieldKeyVerificationAttempts, 0) + 1
	koi.Set(stepMap, objects.FieldKeyVerificationAttempts, attempts)
	maxAttempts := r.guardCfg.MaxVerificationAttempts

	if attempts > maxAttempts {
		koi.SetStatus(stepMap, objects.ObjectStatusFailed)
		koi.Set(stepMap, objects.FieldKeyVerificationFeedback, fmt.Sprintf("Max verification loop limit reached (%d/%d attempts). Aborting task.", attempts, maxAttempts))
		steps[idx] = stepMap

		// Persist steps + status in one mutation so a status-only write cannot
		// race and leave steps stuck at pending_verification.
		stepFieldUpdates := stepFieldUpdateMap(currentTask, steps)
		if errMut := applyStateMutationWithFields(ctx, r.secCtx, r.sp, r.taskID, koi.Kind(currentTask), r.validator, r.auditStream, objects.ObjectStatusError, stepFieldUpdates); errMut != nil {
			writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Failed to apply state mutation: %v\n", errMut))
		}
		writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Max verification loop limit reached (%d/%d attempts). Transitioning task %s to error.\n", attempts, maxAttempts, r.taskID))
		return true
	}

	// Inject task context into stepMap for verification engine
	stepMap["task_id"] = r.taskID
	if arts := koi.GetSlice(currentTask, objects.FieldKeyArtifacts); arts != nil {
		stepMap[objects.FieldKeyArtifacts] = arts
	}

	// The system is blind to implementation details. Execute the Universal Verification DSL.
	result, err := verification.RunVerification(ctx, r.secCtx, r.sp, stepMap)
	applyVerificationOutcome(stepMap, result, err, attempts, maxAttempts)

	stepName := koi.GetString(stepMap, objects.FieldKeyName)
	newStepStatus := koi.Status(stepMap)
	r.auditStream.Publish(ctx, audit.AuditRecord{
		ID:        fmt.Sprintf("overlay-update-%s-%s", r.taskID, stepName),
		Action:    "validation_overlay",
		Target:    r.taskID,
		Timestamp: zqktime.NowRFC3339UTC(),
		Status:    newStepStatus,
		Overlay:   stepName,
	})

	writeSyncLoopOutput(r.cmd, fmt.Sprintf("⚙️ System Verification Result: %v (Feedback: %s)\n", result.Passed, result.Feedback))
	return newStepStatus == objects.ObjectStatusFailed || newStepStatus == objects.ObjectStatusRejected
}

func applyVerificationOutcome(stepMap map[string]any, result verification.VerificationResult, err error, attempts, maxAttempts int) {
	switch {
	case err != nil:
		koi.SetStatus(stepMap, objects.ObjectStatusFailed)
		koi.Set(stepMap, objects.FieldKeyVerificationFeedback, fmt.Sprintf("Internal Verification Engine Error: %v", err))
	case !result.Passed:
		koi.SetStatus(stepMap, objects.ObjectStatusRejected)
		koi.Set(stepMap, objects.FieldKeyVerificationFeedback, fmt.Sprintf("Attempt %d/%d: %s", attempts, maxAttempts, result.Feedback))
	default:
		koi.SetStatus(stepMap, objects.ObjectStatusVerified)
		koi.Set(stepMap, objects.FieldKeyVerificationFeedback, result.Feedback)
	}
}

func (r *syncLoopRunner) completeVerifiedTask(ctx context.Context, currentTask map[string]any, hasFailedSteps bool) error {
	finalStatus := objects.ObjectStatusImplemented
	if hasFailedSteps {
		finalStatus = objects.ObjectStatusError
	} else if isAgentWorktree(r.proc.ProjectRoot()) {
		finalStatus = r.mergeAgentWorktreeOnSuccess(ctx)
	}

	// Always tear down agent worktrees on terminal (success or fail).
	// previously only cleaned on success → orphan pile.
	if isAgentWorktree(r.proc.ProjectRoot()) {
		r.teardownAgentWorktree(ctx)
	}

	currentKind := koi.Kind(currentTask)
	if err := applyStateMutation(ctx, r.secCtx, r.sp, r.taskID, currentKind, r.validator, r.auditStream, finalStatus); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Audit event for state mutation already exists, skipping")
		} else {
			return errfmt.Newf("failed to apply state mutation for %s", r.taskID).Wrap(err)
		}
	}
	return nil
}

func (r *syncLoopRunner) mergeAgentWorktreeOnSuccess(ctx context.Context) string {
	// Swarm sync-loop: build-gate then commit worktree branch before teardown.
	wtRoot := r.proc.ProjectRoot()
	if bErr := worktreeBuildCheck(ctx, wtRoot); bErr != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Worktree build gate failed for %s: %v\n", r.taskID, bErr))
		return objects.ObjectStatusError
	}
	branchName := "agent/" + r.taskID
	addCmd := execwrap.Command("git", "add", "-A")
	addCmd.Dir = wtRoot
	if addErr := addCmd.Run(); addErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("git add failed in worktree").WithError(addErr).Log()
	}
	commitCmd := execwrap.Command("git", "commit", "-m", "Agent implementation for "+r.taskID)
	commitCmd.Dir = wtRoot
	if commitErr := commitCmd.Run(); commitErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("git commit failed in worktree").WithError(commitErr).Log()
	}

	mainRepo, rErr := agentWorktreeMainRepo(wtRoot)
	if rErr != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Worktree studio checkout unresolved for %s: %v\n", r.taskID, rErr))
		return objects.ObjectStatusError
	}
	mergeCmd := execwrap.Command("git", "merge", branchName)
	mergeCmd.Dir = mainRepo
	if out, mErr := mergeCmd.CombinedOutput(); mErr != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Worktree merge failed for %s: %v\n%s\n", r.taskID, mErr, string(out)))
		return objects.ObjectStatusError
	}
	return objects.ObjectStatusImplemented
}

func (r *syncLoopRunner) teardownAgentWorktree(ctx context.Context) {
	mainRepo, rErr := agentWorktreeMainRepo(r.proc.ProjectRoot())
	if rErr != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf(strutil.GlyphFailureEmoji+" Worktree teardown skipped for %s: %v\n", r.taskID, rErr))
		return
	}
	maintenanceService := maintenance.NewGitMaintenanceService(mainRepo)
	if cErr := maintenanceService.CleanupWorktreeAndBranchForID(ctx, r.taskID); cErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Worktree cleanup failed").WithError(cErr).Log()
	}
}

func (r *syncLoopRunner) runLLMPhase(ctx context.Context, currentTask map[string]any, deps []map[string]any) error {
	bundle := buildContextBundle(currentTask, deps)
	bundleBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return errfmt.Newf("marshal sync-loop context bundle for %s", r.taskID).Wrap(err)
	}

	if err := r.markInterjectionsRead(ctx, currentTask); err != nil {
		return err
	}

	// 1. Construct Stateless Prompt
	prompt := fmt.Sprintf("Task ID: %s\n\nTask Graph Bundle:\n```json\n%s\n```\n\nAnalyze the context and provide a single mutation to advance the state.", r.taskID, string(bundleBytes))
	systemPrompt := "You are the ZQK Graph-State Sync Loop LLM node. Your goal is to consume the Task Graph Bundle and produce a single state transition mutation. You must strictly output ONLY valid JSON matching the schema.\nSchema:\n" + mutation.OutputSchema()

	fittedPrompt, estTokens, budgetOK := r.tokenTracker.FitUserPrompt(systemPrompt, prompt)
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info("Sync-loop token budget check").
		WithFields(
			logging.Int("estimatedTokens", estTokens),
			logging.Int("budgetLimit", r.tokenTracker.BudgetLimit()),
			logging.Int("contextWindow", r.tokenTracker.ContextWindow),
			logging.Bool("fitted", budgetOK),
			logging.Bool("truncated", fittedPrompt != prompt),
		).
		Log()
	if !budgetOK {
		budgetErr := fmt.Errorf("sync-loop prompt exceeds token budget after truncation: %d tokens (limit %d)", estTokens, r.tokenTracker.BudgetLimit())
		writeSyncLoopOutput(r.cmd, budgetErr.Error()+"\n")
		r.markTaskFailed(ctx, koi.Kind(currentTask), "token budget exceeded")
		return budgetErr
	}

	mut, err := r.generateAndParseMutation(ctx, currentTask, fittedPrompt, systemPrompt)
	if err != nil {
		return err
	}
	return r.commitSyncLoopMutation(ctx, currentTask, &mut)
}

func (r *syncLoopRunner) markInterjectionsRead(ctx context.Context, currentTask map[string]any) error {
	interjections := koi.GetSlice(currentTask, objects.FieldKeyInterjections)
	if interjections == nil {
		return nil
	}
	var hasNewInterjections bool
	for i, rawInj := range interjections {
		if inj, isMap := rawInj.(map[string]any); isMap && koi.IsStatus(inj, objects.ObjectStatusUnread) {
			hasNewInterjections = true
			koi.SetStatus(inj, objects.ObjectStatusRead)
			interjections[i] = inj
		}
	}
	if !hasNewInterjections {
		return nil
	}
	currentTask[objects.FieldKeyInterjections] = interjections
	if uErr := r.sp.Update(ctx, r.secCtx, r.taskID, currentTask); uErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to update task interjections", uErr).
			String("task_id", r.taskID).Log()
		return errfmt.Newf("failed to persist interjections for task %s", r.taskID).Wrap(uErr)
	}
	return nil
}

func (r *syncLoopRunner) generateAndParseMutation(ctx context.Context, currentTask map[string]any, prompt, systemPrompt string) (mutation.Mutation, error) {
	resp, err := r.llmClient.GenerateCompletion(ctx, prompt, systemPrompt)
	if err == nil && llm.IsMockFallback(resp) {
		err = errfmt.Errorf("LLM endpoint unavailable (mock fallback returned): %s", strings.TrimSpace(resp))
	}
	if err == nil && strings.TrimSpace(resp) == "" {
		err = errfmt.Errorf("LLM returned empty completion response")
	}
	if err != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("LLM error: %v\n", err))
		r.markTaskFailed(ctx, koi.Kind(currentTask), "LLM error")
		return mutation.Mutation{}, errfmt.Newf("sync-loop LLM execution failed for task %s", r.taskID).Wrap(err)
	}

	var mut mutation.Mutation
	cleanResp := strings.TrimPrefix(strings.TrimSpace(resp), "```json")
	cleanResp = strings.TrimPrefix(cleanResp, "```")
	cleanResp = strings.TrimSuffix(cleanResp, "```")
	cleanResp = strings.TrimSpace(cleanResp)

	if uErr := json.Unmarshal([]byte(cleanResp), &mut); uErr != nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("Failed to parse mutation: %v\nRAW:\n%s\n", uErr, cleanResp))
		r.markTaskFailed(ctx, koi.Kind(currentTask), "unmarshal error")
		return mutation.Mutation{}, errfmt.Newf("sync-loop failed to parse LLM mutation for task %s", r.taskID).Wrap(uErr)
	}
	if mut.Action == "" {
		emptyErr := errfmt.Errorf("LLM mutation missing required action field")
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("Invalid mutation: %v\n", emptyErr))
		r.markTaskFailed(ctx, koi.Kind(currentTask), "invalid mutation")
		return mutation.Mutation{}, errfmt.Newf("sync-loop received invalid LLM mutation for task %s", r.taskID).Wrap(emptyErr)
	}
	return mut, nil
}

func (r *syncLoopRunner) commitSyncLoopMutation(ctx context.Context, currentTask map[string]any, mut *mutation.Mutation) error {
	ik := mutation.BuildIDKey(r.taskID, mut)
	safeIdempotencyKey := "AUD-" + strings.ReplaceAll(ik, "::", "-")
	if _, rErr := r.sp.Read(ctx, r.secCtx, safeIdempotencyKey); rErr == nil {
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("Mutation %s already committed, skipping.\n", ik))
		return nil
	}

	r.auditStream.Publish(ctx, audit.AuditRecord{
		ID:        ik,
		Action:    "pre_flight",
		Target:    r.taskID,
		Timestamp: zqktime.NowRFC3339UTC(),
	})

	if vErr := r.validator.ValidateAndRoute(ctx, r.taskID, mut); vErr != nil {
		if bErr := r.sp.Update(ctx, r.secCtx, r.taskID, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusBlocked}); bErr != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to set task status to blocked", bErr).Log()
		}
		writeSyncLoopOutput(r.cmd, fmt.Sprintf("Mutation blocked by safety gate: %v\n", vErr))
		return nil
	}

	tx, txErr := r.sp.BeginTransaction(ctx)
	if txErr != nil {
		return errfmt.Newf("failed to begin tx").Wrap(txErr)
	}
	if err := r.applyTransactionMutation(ctx, tx, ik, mut); err != nil {
		return err
	}
	if cErr := tx.Commit(ctx); cErr != nil {
		return errfmt.Newf("failed to commit mutation").Wrap(cErr)
	}

	r.auditStream.Publish(ctx, audit.AuditRecord{
		ID:        ik,
		Action:    "applied",
		Target:    r.taskID,
		Timestamp: zqktime.NowRFC3339UTC(),
		Status:    objects.ObjectStatusSuccess,
	})

	if mut.StatusTransition != "" && !koi.IsStatus(currentTask, mut.StatusTransition) {
		if sErr := r.sp.Update(ctx, r.secCtx, r.taskID, map[string]any{objects.FieldKeyStatus: mut.StatusTransition}); sErr != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to transition task status", sErr).Log()
			return errfmt.Newf("failed to transition task status to %s", mut.StatusTransition).Wrap(sErr)
		}
	}

	writeSyncLoopOutput(r.cmd, fmt.Sprintf("Committed mutation %s\n", ik))
	return nil
}

func (r *syncLoopRunner) applyTransactionMutation(ctx context.Context, tx storage.ObjectTransaction, ik string, mut *mutation.Mutation) error {
	rollbackWrap := func(msg string, err error) error {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return errfmt.Newf("%s", msg).Wrap(errors.Join(err, rbErr))
		}
		return errfmt.Newf("%s", msg).Wrap(err)
	}

	if auditErr := createIdempotencyAuditStamp(ctx, r.secCtx, tx, ik, r.taskID, mut); auditErr != nil {
		return rollbackWrap("failed to create idempotency stamp", auditErr)
	}

	switch mut.Action {
	case mutation.ActionUpdateNode:
		if len(mut.Fields) > 0 {
			if uErr := tx.Update(ctx, r.secCtx, mut.TargetID, mut.Fields); uErr != nil {
				return rollbackWrap(fmt.Sprintf("failed to update node %s", mut.TargetID), uErr)
			}
		}
	case mutation.ActionCreateNode:
		if cErr := tx.Create(ctx, r.secCtx, mut.Fields); cErr != nil {
			return rollbackWrap("failed to create node", cErr)
		}
	}
	return nil
}

func applyStateMutation(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, kind string, validator *mutation.Validator, auditStream *audit.AuditStream, newStatus string) error {
	return applyStateMutationWithFields(ctx, secCtx, sp, taskID, kind, validator, auditStream, newStatus, nil)
}

// applyStateMutationWithFields transitions status and optionally merges extra fields in the same Update
// so callers do not lose nested writes (e.g. task_steps) to a status-only CAS race.
func applyStateMutationWithFields(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, kind string, validator *mutation.Validator, auditStream *audit.AuditStream, newStatus string, extraFields map[string]any) error {
	mut := mutation.Mutation{
		Action:           mutation.ActionUpdateNode,
		TargetID:         taskID,
		TargetKind:       kind,
		StatusTransition: newStatus,
		Fields: map[string]any{
			objects.FieldKeyStatus: newStatus,
		},
		SafetyClass: mutation.SafetyWrite,
	}
	for k, v := range extraFields {
		if k == objects.FieldKeyStatus || k == objects.FieldKeyID || k == objects.FieldKeyKind {
			continue
		}
		mut.Fields[k] = v
	}

	// Auto-inject missing required assignee_persona_ref to avoid validation errors blocking transition
	taskObj, err := sp.Read(ctx, secCtx, taskID)
	if err == nil {
		if koi.GetString(taskObj, objects.FieldKeyAssigneePersonaRef) == "" {
			mut.Fields[objects.FieldKeyAssigneePersonaRef] = objects.ConstPersonaOrchestratorAlpha
		}
	}

	if err := validator.ValidateAndRoute(ctx, taskID, &mut); err != nil {
		return err
	}

	tx, err := sp.BeginTransaction(ctx)
	if err != nil {
		return err
	}

	ik := mutation.BuildIDKey(taskID, &mut)
	auditStream.Publish(ctx, audit.AuditRecord{
		ID:        ik,
		Action:    string(mut.Action),
		Target:    taskID,
		Timestamp: zqktime.NowRFC3339UTC(),
	})

	if auditErr := createIdempotencyAuditStamp(ctx, secCtx, tx, ik, taskID, &mut); auditErr != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return errors.Join(auditErr, rbErr)
		}
		return auditErr
	}

	mut.Fields[objects.FieldKeyID] = taskID
	mut.Fields[objects.FieldKeyKind] = kind
	if err := tx.Update(ctx, secCtx, taskID, mut.Fields); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return errors.Join(err, rbErr)
		}
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	auditStream.Publish(ctx, audit.AuditRecord{
		ID:        fmt.Sprintf("status-update-%s", taskID),
		Action:    "status_transition",
		Target:    taskID,
		Timestamp: zqktime.NowRFC3339UTC(),
		Status:    newStatus,
	})

	return nil
}

func createIdempotencyAuditStamp(ctx context.Context, secCtx *storage.SecurityContext, tx storage.ObjectTransaction, ik string, taskID string, mut *mutation.Mutation) error {
	safeIdempotencyKey := "AUD-" + strings.ReplaceAll(ik, "::", "-")
	return tx.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:          objects.KindAuditEvent,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyID:            safeIdempotencyKey,
		objects.FieldKeyTitle:         fmt.Sprintf("Mutation Stamp: %s", string(mut.Action)),
		objects.FieldKeyEventType:     "integrity_recovery",
		objects.FieldKeyMetadata: map[string]any{
			"task_id":              taskID,
			"action":               string(mut.Action),
			"safety_class":         string(mut.SafetyClass),
			objects.FieldKeyStatus: objects.ObjectStatusApplied,
			"timestamp":            zqktime.NowRFC3339UTC(),
		},
	})
}

func transitionToError(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, currentTask map[string]any, validator *mutation.Validator, auditStream *audit.AuditStream) {
	if err := applyStateMutation(ctx, secCtx, sp, taskID, koi.Kind(currentTask), validator, auditStream, objects.ObjectStatusError); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error("Failed to transition to error", err).Log()
	}
}

func hourglassFilePath(projectRoot, taskID string) (string, bool) {
	root := strings.TrimSpace(projectRoot)
	id := strings.TrimSpace(taskID)
	if root == "" || id == "" || id == "." || id == ".." {
		return "", false
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || filepath.Base(id) != id {
		return "", false
	}
	schedulerRoot := paths.ResolvePathFromCacheOrConstant(root, "scheduler", filepath.Join(paths.ProjectDataDir, paths.SchedulerDir))
	hourglassDir := filepath.Join(schedulerRoot, "hourglass")
	return filepath.Join(hourglassDir, id+".json"), true
}

func flipHourglass(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, projectRoot string) {
	if sp != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := sp.Update(ctx, secCtx, taskID, map[string]any{
			"agent_heartbeat": zqktime.NowRFC3339UTC(),
			"agent_pid":       os.Getpid(),
		}); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("flipHourglass update failed").WithError(err).
				String("task_id", taskID).Log()
		}
	}

	if filePath, ok := hourglassFilePath(projectRoot, taskID); ok {
		expiresAt := time.Now().UTC().Add(5 * time.Minute)
		if err := fileutil.EnsureDir(filepath.Dir(filePath)); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("flipHourglass ensure dir failed").WithError(err).Log()
			return
		}
		data := map[string]any{
			"task_id":                 strings.TrimSpace(taskID),
			"pid":                     os.Getpid(),
			objects.FieldKeyExpiresAt: zqktime.FormatRFC3339UTC(expiresAt),
		}
		if b, err := json.Marshal(data); err == nil {
			if wErr := fileutil.WriteFileAtomic(filePath, b, paths.FilePerm644); wErr != nil {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("flipHourglass write file failed").WithError(wErr).Log()
			}
		}
	}
}

func removeHourglass(ctx context.Context, secCtx *storage.SecurityContext, sp storage.ObjectStorageProvider, taskID string, projectRoot string) {
	if sp != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		// If sync-loop context is canceled (timeout or interrupt), sp.Update will fail. Use a detached context.
		cleanupCtx := context.WithoutCancel(ctx)
		if err := sp.Update(cleanupCtx, secCtx, taskID, map[string]any{
			"agent_pid": nil,
		}); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("removeHourglass update failed").WithError(err).
				String("task_id", taskID).Log()
		}
	}
	if filePath, ok := hourglassFilePath(projectRoot, taskID); ok {
		if err := fileutil.Remove(filePath); err != nil && !fileutil.IsNotExist(err) {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("removeHourglass remove file failed").WithError(err).Log()
		}
	}
}
