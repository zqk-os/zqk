// TRACK: orchestrate pipeline decomposition
package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/federation/meshbroker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/policy"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	audit_event "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	orchestrateDeliveryTimeout   = 30 * time.Second
	orchestrateMonitorPollPeriod = 10 * time.Second
	orchestrateTDEMaxRuntimeSecs = 300
	orchestrateTDEConfidence     = 0.95
)

func runOrchestrate(cmd *cobra.Command, planArg string, opts OrchestrateOptions) error {
	proc, err := newAgentProcessor(cmd)
	if err != nil {
		return err
	}

	// Doers cannot orchestrate peers.
	if err := authcred.DenyOrchestrateIfDoer(proc.SecurityContext()); err != nil {
		return err
	}

	// Wrap OperationContext with OS signal cancellation (SIGINT/SIGTERM)
	// so terminal closes or cancellations immediately kill child worker process groups.
	sigCtx, sigCancel := signal.NotifyContext(proc.OperationContext(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	// Use a bounded orchestration context
	effectiveTimeout := resolveOrchestrationTimeout(opts.Timeout, cmd)
	ctx, ctxCancel := context.WithTimeout(sigCtx, effectiveTimeout)
	defer ctxCancel()

	b := pipeline.NewInstrumentedBuilder("cap_orchestrator", nil)
	b.AddStage("resolve_semantic_routing", orchestrateStageResolveRouting)
	b.AddStage("acquire_orchestrator_guard", orchestrateStageAcquireGuard)
	b.AddStage("load_plan", orchestrateStageLoadPlan)
	b.AddStage("fetch_backlog_items", orchestrateStageFetchBacklogItems)
	b.AddStage("filter_persona", orchestrateStageFilterPersona)
	b.AddStage("filter_shovel_ready", orchestrateStageFilterShovelReady)
	b.AddStage("gate_shockwave_dependencies", orchestrateStageGateShockwave)
	b.AddStage("load_contexts", orchestrateStageLoadContexts)
	b.AddStage("dispatch_parallel", func(pctx *pipeline.Context, payload any) (any, error) {
		return runOrchestrateDispatchParallel(pctx, payload, effectiveTimeout)
	})
	b.AddStage("emit_plan", orchestrateStageEmitPlan)

	pl := b.Build()
	pctx := &pipeline.Context{Ctx: ctx}
	initialState := &orchestratorState{
		cmd:       cmd,
		proc:      proc,
		secCtx:    proc.SecurityContext(),
		sp:        proc.Storage(),
		opts:      opts,
		planArg:   planArg,
		testCases: &orchestrationTestCaseIndex{},
	}
	defer func() {
		if initialState.releaseGuard != nil {
			initialState.releaseGuard()
		}
	}()

	_, err = pl.Run(pctx, initialState)
	if err != nil {
		var alreadyRunning *singleton.ErrDaemonAlreadyRunning
		if errors.As(err, &alreadyRunning) {
			return nil
		}
		return err
	}
	return nil
}

func orchestrateStageResolveRouting(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	if state.planArg == "" {
		// Query workflow whats-next logic to find active priority plan and mission
		req := &whatsnext.QueryRequest{
			PersonaID:   state.opts.PersonaID,
			SkipMeasure: true,
		}
		out, err := whatsnext.Execute(pctx.Ctx, state.sp, state.proc.ProjectRoot(), req)
		if err != nil {
			return nil, errfmt.Newf("failed to execute whats-next").Wrap(err)
		}
		if out.PriorityPlan == nil {
			return nil, errfmt.Errorf("no active priority plan or strategic plan found to orchestrate (via whats-next)")
		}
		if out.PriorityPlan.Status != objects.ObjectStatusActive && out.PriorityPlan.Status != objects.ObjectStatusInProgress {
			return nil, errfmt.Errorf("orchestrator can only operate on active or in_progress priority plans (got '%s')", out.PriorityPlan.Status)
		}
		state.planID = out.PriorityPlan.ID
		return state, nil
	}

	planID, err := state.proc.ResolveSemanticArgument(pctx.Ctx, objects.KindPriorityPlan, state.planArg)
	if err == nil {
		state.planID = planID
		return state, nil
	}
	pipelineID, pErr := state.proc.ResolveSemanticArgument(pctx.Ctx, objects.KindPipeline, state.planArg)
	if pErr == nil {
		state.planID = pipelineID
		state.isPipeline = true
		return state, nil
	}
	stratID, sErr := state.proc.ResolveSemanticArgument(pctx.Ctx, objects.KindStrategicPlan, state.planArg)
	if sErr != nil {
		return nil, errfmt.Newf("semantic routing failed for priority_plan, pipeline, and strategic_plan").Wrap(err)
	}
	state.planID = stratID
	return state, nil
}

func orchestrateStageAcquireGuard(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	guardName := "orchestrator-" + strings.ToLower(state.planID)
	release, err := singleton.Guard(state.proc.ProjectRoot(), guardName)
	if err != nil {
		var alreadyRunning *singleton.ErrDaemonAlreadyRunning
		if errors.As(err, &alreadyRunning) {
			writeOrchestrateStatusMessage(pctx.Ctx, state, fmt.Sprintf(strutil.GlyphInfo+"  Orchestrator for %s is already running (PID: %d). Existing instance retained.\n", state.planID, alreadyRunning.PID))
			return nil, err
		}
		return nil, err
	}
	state.releaseGuard = release
	return state, nil
}

func orchestrateStageLoadPlan(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	planRaw, err := state.sp.Read(pctx.Ctx, state.secCtx, state.planID)
	if err != nil {
		return nil, errfmt.Newf("failed to load plan %s", state.planID).Wrap(err)
	}
	state.title = koi.GetString(planRaw, objects.FieldKeyTitle)
	planKind := koi.GetString(planRaw, objects.FieldKeyKind)
	switch planKind {
	case objects.KindPipeline:
		state.isPipeline = true
	case objects.KindStrategicPlan:
		state.isStrategicPlan = true
	case objects.KindPriorityPlan:
		st := koi.GetString(planRaw, objects.FieldKeyStatus)
		if st != objects.ObjectStatusActive && st != objects.ObjectStatusInProgress {
			return nil, errfmt.Errorf("orchestrator can only operate on active or in_progress priority plans (got '%s')", st)
		}
	}
	return state, nil
}

func orchestrateStageFetchBacklogItems(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	switch {
	case state.isPipeline:
		state.items = fetchOrchestratePipelineTasks(pctx.Ctx, state)
		return state, nil
	case state.isStrategicPlan:
		state.items = buildOrchestrateStrategicItems(pctx.Ctx, state)
		return state, nil
	default:
		active, err := fetchOrchestratePriorityPlanItems(pctx.Ctx, state)
		if err != nil {
			return nil, err
		}
		state.items = active
		return state, nil
	}
}

func fetchOrchestratePipelineTasks(ctx context.Context, state *orchestratorState) []map[string]any {
	planRaw, err := state.sp.Read(ctx, state.secCtx, state.planID)
	if err != nil || planRaw == nil {
		return nil
	}
	refs, ok := planRaw[objects.FieldKeyAgentTaskRefs].([]any)
	if !ok {
		return nil
	}
	var items []map[string]any
	for _, rAny := range refs {
		if r, okStr := rAny.(string); okStr {
			if task, readErr := state.sp.Read(ctx, state.secCtx, r); readErr == nil {
				items = append(items, task)
			}
		}
	}
	return items
}

func buildOrchestrateStrategicItems(ctx context.Context, state *orchestratorState) []map[string]any {
	planRaw, err := state.sp.Read(ctx, state.secCtx, state.planID)
	var planPersonas []string
	if err == nil && planRaw != nil {
		if pRefs, ok := planRaw[objects.FieldKeyPersonaRefs].([]any); ok {
			for _, p := range pRefs {
				if ps, okStr := p.(string); okStr && ps != "" {
					planPersonas = append(planPersonas, ps)
				}
			}
		}
	}
	if len(planPersonas) == 0 {
		planPersonas = []string{objects.ConstPersonaDefaultAgent}
	}
	return []map[string]any{
		{
			objects.FieldKeyID:          fmt.Sprintf("STRAT-REV-%s-CEO", state.planID),
			objects.FieldKeyTitle:       fmt.Sprintf("CEO Strategic Review: %s", state.title),
			objects.FieldKeyDescription: "Evaluate competitor gaps, market readiness, and overall system performance.",
			"sub_agent":                 "chief-executive-officer",
			objects.FieldKeyPersonaRefs: planPersonas,
		},
		{
			objects.FieldKeyID:          fmt.Sprintf("STRAT-REV-%s-ARCH", state.planID),
			objects.FieldKeyTitle:       fmt.Sprintf("Architectural Health Review: %s", state.title),
			objects.FieldKeyDescription: "Audit code organization, pattern compliance, and performance/spaghettification concerns.",
			"sub_agent":                 "system-architect",
			objects.FieldKeyPersonaRefs: planPersonas,
		},
		{
			objects.FieldKeyID:          fmt.Sprintf("STRAT-REV-%s-SEC", state.planID),
			objects.FieldKeyTitle:       fmt.Sprintf("Security & Provenance Review: %s", state.title),
			objects.FieldKeyDescription: "Verify IP provenance, sandboxing, and zero-trust/keystore compliance.",
			"sub_agent":                 "security-reviewer",
			objects.FieldKeyPersonaRefs: planPersonas,
		},
		{
			objects.FieldKeyID:          fmt.Sprintf("STRAT-REV-%s-QA", state.planID),
			objects.FieldKeyTitle:       fmt.Sprintf("Quality & Testing Audit: %s", state.title),
			objects.FieldKeyDescription: "Audit test runner status, package test coverage, and TDD compliance.",
			"sub_agent":                 "qa-auditor",
			objects.FieldKeyPersonaRefs: planPersonas,
		},
		{
			objects.FieldKeyID:          fmt.Sprintf("STRAT-REV-%s-HATER", state.planID),
			objects.FieldKeyTitle:       fmt.Sprintf("Hater Critical Review: %s", state.title),
			objects.FieldKeyDescription: "Expose overly optimistic assumptions, call out hidden technical debt, and challenge assertions.",
			"sub_agent":                 "hater-persona",
			objects.FieldKeyPersonaRefs: planPersonas,
		},
	}
}

func fetchOrchestratePriorityPlanItems(ctx context.Context, state *orchestratorState) ([]map[string]any, error) {
	items, err := state.sp.List(ctx, state.secCtx, nil, storage.ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: map[string]any{objects.FieldKeyPriorityPlanRef: state.planID},
	})
	if err != nil {
		return nil, errfmt.Newf("failed to load backlog items for plan: %s", state.planID).Wrap(err)
	}
	var active []map[string]any
	seenIDs := make(map[string]bool)
	for _, obj := range items.Objects {
		k := koi.Wrap(obj)
		st := k.Status()
		planRef := k.GetString(objects.FieldKeyPriorityPlanRef)
		id := k.ID()
		if planRef == state.planID && backlogItemEligibleForOrchestration(st) {
			if !seenIDs[id] {
				seenIDs[id] = true
				active = append(active, obj)
			}
		}
	}
	return active, nil
}

func orchestrateStageFilterPersona(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	state.personaRole = "coder-agent"
	if state.opts.PersonaID == "" {
		return state, nil
	}
	pObj, err := state.sp.Read(pctx.Ctx, state.secCtx, state.opts.PersonaID)
	if err == nil {
		if r := koi.GetString(pObj, objects.FieldKeyRole); r != "" {
			state.personaRole = r
		}
	}
	before := len(state.items)
	var filtered []map[string]any
	for _, item := range state.items {
		// Soft match: unassigned items stay; only explicit other-persona assignments drop.
		if hasPersonaMatch(item, []string{state.opts.PersonaID}) {
			filtered = append(filtered, item)
		}
	}
	state.items = filtered
	if before > 0 && len(filtered) == 0 {
		logging.FluentEvent(state.proc.Logger()).Warn("Persona filter excluded all items (explicit non-matching persona_refs)").
			PersonaRef(state.opts.PersonaID).
			Count(before).
			Log()
		writeOrchestrateStatusMessage(pctx.Ctx, state, fmt.Sprintf(
			strutil.GlyphWarning+"  Persona filter %s excluded all %d item(s); each had non-matching persona assignment.\n",
			state.opts.PersonaID, before,
		))
	} else if dropped := before - len(filtered); dropped > 0 {
		writeOrchestrateStatusMessage(pctx.Ctx, state, fmt.Sprintf(
			strutil.GlyphInfo+"  Persona filter %s kept %d/%d (unassigned kept; %d excluded by explicit assignment).\n",
			state.opts.PersonaID, len(filtered), before, dropped,
		))
	}
	return state, nil
}

// Skip non-actionable backlog items on dispatch.
func orchestrateStageFilterShovelReady(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	if state.isStrategicPlan {
		return state, nil
	}
	before := len(state.items)
	var kept []map[string]any
	var skipped int
	var skippedDetails []string
	for _, item := range state.items {
		res := validation.EvaluateShovelReady(item)
		if res.Ready {
			kept = append(kept, item)
			continue
		}
		skipped++
		id := koi.ID(item)
		missingList := strings.Join(res.Missing, ", ")
		skippedDetails = append(skippedDetails, fmt.Sprintf("%s lacking [%s]", id, missingList))
		logging.FluentEvent(state.proc.Logger()).Info("orchestrate skipped non-shovel-ready BLI").
			ObjectID(id).
			String("missing", strings.Join(res.Missing, ",")).
			String("criteria_ref", validation.CriteriaIDShovelReady).
			Log()
	}
	state.items = kept
	if skipped > 0 {
		detailStr := ""
		if len(skippedDetails) > 0 {
			detailStr = fmt.Sprintf(": %s", strings.Join(skippedDetails, "; "))
		}
		writeOrchestrateStatusMessage(pctx.Ctx, state, fmt.Sprintf(
			strutil.GlyphInfo+"  Shovel-ready gate (%s) kept %d/%d (skipped %d lacking CRI-SHOVEL-READY fields%s).\n",
			validation.CriteriaIDShovelReady, len(kept), before, skipped, detailStr,
		))
	}
	return state, nil
}

// Withhold downstream dependent tasks until upstream deliverables are verified (CRIT-QA-SHOCKWAVE-EVENT-DISPATCH).
func orchestrateStageGateShockwave(pctx *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	if state.isStrategicPlan {
		return state, nil
	}
	var kept []map[string]any
	var withheldCount int
	for _, item := range state.items {
		if isBlockedByUnverifiedUpstream(pctx.Ctx, state.sp, state.proc.SecurityContext(), item) {
			withheldCount++
			logging.FluentEvent(state.proc.Logger()).Info("orchestrate withheld downstream dependent task awaiting upstream shockwave delivery").
				ObjectID(koi.ID(item)).
				String("criteria_ref", "CRIT-QA-SHOCKWAVE-EVENT-DISPATCH").
				Log()
			continue
		}
		if upstreamSec := resolveVerifiedUpstreamDeliverables(pctx.Ctx, state.sp, state.proc.SecurityContext(), item); upstreamSec != "" {
			item["upstream_deliverables_section"] = upstreamSec
		}
		kept = append(kept, item)
	}
	if withheldCount > 0 {
		writeOrchestrateStatusMessage(pctx.Ctx, state, fmt.Sprintf(
			strutil.GlyphInfo+"  Shockwave dependency gate (CRIT-QA-SHOCKWAVE-EVENT-DISPATCH): withheld %d dependent task(s) awaiting verified upstream artifacts.\n",
			withheldCount,
		))
	}
	state.items = kept
	return state, nil
}

func orchestrateStageLoadContexts(_ *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	if state.opts.AmbientContext != "" {
		if content, readErr := fileutil.ReadFile(state.opts.AmbientContext); readErr == nil {
			state.ambientSection = fmt.Sprintf("\n## Ambient IDE/CLI Context\n%s\n", string(content))
		} else {
			state.ambientSection = fmt.Sprintf("\n## Ambient IDE/CLI Context\n%s\n", state.opts.AmbientContext)
		}
	}
	return state, nil
}

func runOrchestrateDispatchParallel(pctx *pipeline.Context, payload any, effectiveTimeout time.Duration) (any, error) {
	state := payload.(*orchestratorState)
	numItems := len(state.items)

	if state.opts.BatchPlan {
		state.routingPlan = buildOrchestrateBatchPlanRouting(state)
		return state, nil
	}

	if state.opts.NoExecute {
		routingPlan, err := dispatchOrchestrateNoExecute(pctx.Ctx, state)
		if err != nil {
			return nil, err
		}
		state.routingPlan = routingPlan
		return state, nil
	}

	errs := make([]error, numItems)
	pool := goroutinelabels.NewPool(
		goroutinelabels.DefaultBudget(),
		"orchestrator",
		"dispatching concurrent tasks",
		min(numItems, nativeSwarmConcurrency),
		numItems,
	)
	pool.Start(pctx.Ctx)

	sharedMCPTransport := meshbroker.NewMCPClientTransport("")
	defer sharedMCPTransport.Close()

	for i, item := range state.items {
		i, item := i, item
		kItem := koi.Wrap(item)
		state.processedItems = append(state.processedItems, kItem.Title())

		if submitErr := pool.Submit(pctx.Ctx, func(workerCtx context.Context) error {
			runErr := dispatchOrchestratedWorkerItem(workerCtx, state, item, effectiveTimeout, sharedMCPTransport)
			errs[i] = runErr
			return runErr
		}); submitErr != nil {
			errs[i] = submitErr
		}
	}
	pool.Stop()

	for _, err := range errs {
		if err != nil {
			return nil, errfmt.Newf("failed to deliver agent prompt to one or more sub-agents").Wrap(err)
		}
	}

	state.routingPlan = map[string]any{
		objects.KindPriorityPlan:  state.planID,
		objects.FieldKeyStatus:    "routed",
		"items":                   state.processedItems,
		objects.FieldKeySessionID: state.opts.SessionID,
		"dispatched_items":        len(state.processedItems),
		"candidate_items":         len(state.items),
		"delivery_result":         "success",
	}
	return state, nil
}

func buildOrchestrateBatchPlanRouting(state *orchestratorState) map[string]any {
	batchPlan := buildParallelBatchPlan(state.proc.ProjectRoot(), state.planID, state.items, nil)
	itemIDs := make([]string, 0, len(state.items))
	for _, item := range state.items {
		kItem := koi.Wrap(item)
		state.processedItems = append(state.processedItems, kItem.Title())
		itemIDs = append(itemIDs, kItem.ID())
	}
	return map[string]any{
		objects.KindPriorityPlan:  state.planID,
		objects.FieldKeyStatus:    "planned",
		"plan_branch":             batchPlan.PlanBranch,
		"items":                   itemIDs,
		objects.FieldKeySessionID: state.opts.SessionID,
		"dispatched_items":        0,
		"candidate_items":         len(state.items),
		"delivery_result":         "batch_plan_emitted",
		"envelopes_minted":        false,
		"worktrees_created":       false,
		"parallel_batch_plan":     batchPlan,
	}
}

func dispatchOrchestrateNoExecute(ctx context.Context, state *orchestratorState) (map[string]any, error) {
	numItems := len(state.items)
	taskIDs := make([]string, 0, numItems)
	agentTaskByBLI := make(map[string]string, numItems)
	for _, item := range state.items {
		kItem := koi.Wrap(item)
		title := kItem.Title()
		state.processedItems = append(state.processedItems, title)

		taskID, err := mintOrchestratedTaskEnvelope(ctx, state, item)
		if err != nil {
			return nil, errfmt.Newf("failed to mint task envelope for %s", title).Wrap(err)
		}
		if taskID != "" {
			taskIDs = append(taskIDs, taskID)
			agentTaskByBLI[kItem.ID()] = taskID
		}
	}

	batchPlan := buildParallelBatchPlan(state.proc.ProjectRoot(), state.planID, state.items, agentTaskByBLI)
	return map[string]any{
		objects.KindPriorityPlan:  state.planID,
		objects.FieldKeyStatus:    "routed",
		"plan_branch":             batchPlan.PlanBranch,
		"items":                   taskIDs,
		objects.FieldKeySessionID: state.opts.SessionID,
		"dispatched_items":        len(taskIDs),
		"candidate_items":         len(state.items),
		"delivery_result":         "envelopes_minted",
		"envelopes_minted":        true,
		"worktrees_created":       false,
		"note":                    "task envelopes minted; worktrees were not created",
		"parallel_batch_plan":     batchPlan,
	}, nil
}

func dispatchOrchestratedWorkerItem(
	workerCtx context.Context,
	state *orchestratorState,
	item map[string]any,
	effectiveTimeout time.Duration,
	sharedMCPTransport *meshbroker.MCPClientTransport,
) error {
	clipkg.ResetTimeout()
	meta := extractOrchestratedItemMeta(state, item)
	kItem, title, capability, subAgent := meta.kItem, meta.title, meta.capability, meta.subAgent

	agentDeliverer, meshSkillSection := resolveOrchestrateWorkerDelivery(workerCtx, state, kItem, title, capability, subAgent, sharedMCPTransport)

	itemID, personaID, upstreamDeliverables, err := resolveOrchestratedItemPreflightAndDeliverables(workerCtx, state, kItem, title)
	if err != nil {
		return err
	}

	if agentDeliverer == nil {
		return dispatchOrchestratedGraphTask(workerCtx, state, kItem, item, itemID, personaID, subAgent, capability, title, meshSkillSection, upstreamDeliverables, effectiveTimeout)
	}
	return dispatchExternalDelivererTask(workerCtx, state, agentDeliverer, itemID, personaID, subAgent, capability, title, meshSkillSection, upstreamDeliverables)
}

func resolveOrchestrateWorkerDelivery(
	workerCtx context.Context,
	state *orchestratorState,
	kItem koi.Inspector,
	title, capability, subAgent string,
	sharedMCPTransport *meshbroker.MCPClientTransport,
) (agentdelivery.Deliverer, string) {
	agentDeliverer := TestDelivererOverride

	if capability != "" {
		computeBroker := meshbroker.NewComputeBroker(state.sp)
		if pod, err := computeBroker.FindCapabilityPod(workerCtx, capability); err == nil {
			endpoint := koi.GetString(pod, objects.FieldKeyEndpoint)
			agentDeliverer = &agentdelivery.TDEEnforcer{Next: agentdelivery.NewMCPDeliverer(sharedMCPTransport, endpoint, "zqk_compute_dispatch")}
		}
	}

	skillEnforcement, skillErr := agentprompt.LoadRelevantSkills(workerCtx, state.sp, state.secCtx, fmt.Sprintf("Process task: %s on plan %s", title, title))
	var meshSkillSection string
	if skillErr != nil || skillEnforcement == nil || len(skillEnforcement.RelevantSkills) == 0 {
		broker := meshbroker.NewSkillBroker(state.sp, nil, state.proc.ProjectRoot())
		if subAgent == "coder_agent" {
			if skillID := localSkillIDByTitle(workerCtx, state.sp, state.secCtx, "Go AST Expert"); skillID != "" {
				if remoteSkill, err := broker.EnsureSkill(workerCtx, skillID); err == nil {
					meshSkillSection = fmt.Sprintf("\n## Leased Mesh Capability\n- Skill: %s\n- Provider: %s\n- Token: %s\n- Status: %s\n",
						"Go AST Expert", remoteSkill.Provider, remoteSkill.Token, "Authenticated")
					if remoteSkill.Endpoint != "" {
						agentDeliverer = &agentdelivery.TDEEnforcer{Next: agentdelivery.NewMCPDeliverer(sharedMCPTransport, remoteSkill.Endpoint, "zqk_agent_process_prompt")}
					}
				}
			}
		}
	}

	executionTarget := strings.ToLower(strings.TrimSpace(kItem.GetString("execution_target")))
	if executionTarget == "" {
		executionTarget = strings.ToLower(strings.TrimSpace(kItem.GetString("runtime")))
	}
	if executionTarget == "" && (strings.HasPrefix(strings.ToLower(subAgent), "gemini") || subAgent == "subagent") {
		executionTarget = "subagent"
	}

	if agentDeliverer == nil && executionTarget == "subagent" && agentdelivery.DefaultSubagentDeliverer != nil {
		agentDeliverer = agentdelivery.DefaultSubagentDeliverer
	}

	return agentDeliverer, meshSkillSection
}

func dispatchOrchestratedGraphTask(
	workerCtx context.Context,
	state *orchestratorState,
	kItem koi.Inspector,
	item map[string]any,
	itemID, personaID, subAgent, capability, title, meshSkillSection, upstreamDeliverables string,
	effectiveTimeout time.Duration,
) error {
	titleStr := fmt.Sprintf("Execute Task: %s", title)
	envelope := buildOrchestrationTaskEnvelope(workerCtx, state, subAgent, personaID, capability, title, meshSkillSection, upstreamDeliverables)
	promptMarkdown := buildOrchestrationTaskPrompt(workerCtx, state, subAgent, personaID, capability, title, meshSkillSection, upstreamDeliverables)

	existingID, existingStatus, existingDisp, findErr := findExistingOrchestrationTask(workerCtx, state, title, itemID)
	if findErr != nil {
		return findErr
	}
	if existingDisp == orchDispositionSkipDone {
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphInfo+"  Skipping '%s': existing ATK %s is %s.\n", titleStr, existingID, existingStatus))
		return nil
	}
	if existingDisp == orchDispositionReplace && existingID != "" {
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphInfo+"  Replacing '%s': existing ATK %s is %s (not reused).\n", titleStr, existingID, existingStatus))
	}

	reuse := existingID != "" && existingDisp == orchDispositionReuse
	agentTask, err := buildValidatedOrchestratedAgentTask(workerCtx, state, kItem, itemID, personaID, title, envelope, reuse)
	if err != nil {
		return err
	}
	modelTier := koi.GetString(agentTask, objects.FieldKeyModelTier)

	var taskID string
	if reuse {
		taskID = existingID
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf("♻️  Reusing ATK %s (status=%s) for '%s'\n", taskID, existingStatus, titleStr))
	} else {
		recordOrchestratedAuditEvent(workerCtx, state, string(audit_event.EventTypePromptRunStart), fmt.Sprintf("Prompt Run Start: %s", title), map[string]any{
			"run_id": state.opts.SessionID,
			"item":   title,
		})
		if createErr := state.sp.Create(pkgctx.WithPromoteOnCreate(workerCtx), state.secCtx, agentTask); createErr != nil {
			recordOrchestratedAuditEvent(workerCtx, state, string(audit_event.EventTypePromptRunError), fmt.Sprintf("Prompt Run Error: %s", title), map[string]any{
				"run_id": state.opts.SessionID,
				"item":   title,
				"error":  createErr.Error(),
			})
			return createErr
		}
		createdID := koi.ID(agentTask)
		if createdID == "" {
			return errfmt.Errorf("created agent task has no id")
		}
		taskID = createdID
	}

	if taskID == "" {
		return nil
	}
	if err := finalizeMintedOrchestratedTask(workerCtx, state, kItem, item, itemID, taskID, title); err != nil {
		return err
	}
	return dispatchPrimaryOrNativeSwarmTask(workerCtx, state, taskID, itemID, personaID, title, titleStr, modelTier, promptMarkdown, effectiveTimeout)
}

func dispatchPrimaryOrNativeSwarmTask(
	workerCtx context.Context,
	state *orchestratorState,
	taskID, itemID, personaID, title, titleStr, modelTier, promptMarkdown string,
	effectiveTimeout time.Duration,
) error {
	// Local/native swarm executor for simple/routine/light tiers.
	// Complex tiers wake primary (IDE/AGY) instead of starving on a
	// vendor queue labeled "Gemini". Default BLI/ATK tier is tier_2_simple.
	// align model_tier enum (tier_1_complex vs tier_1_routine) in specs.
	if !nativeSwarmEligible(modelTier) {
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphInfo+"  Queued %q for primary claim (skipped native swarm for %s)\n", taskID, modelTier))
		// Wake host/project primary orchestrator so work is not stranded.
		msg := fmt.Sprintf("Orchestrate queued ATK %s (%s): consider agent execute or claim. title=%s", taskID, modelTier, titleStr)
		if _, werr := primaryorch.WakePrimary(workerCtx, state.proc.ProjectRoot(), primaryorch.WakeRequest{
			TaskID:  taskID,
			Persona: personaID,
			Message: msg,
		}); werr != nil {
			writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphWarning+" primaryorch wake failed for %s: %v\n", taskID, werr))
		}
		appendOrchestrateFeedEvent(workerCtx, agentfeed.AppendEventInput{
			ProjectRoot:      state.proc.ProjectRoot(),
			Message:          fmt.Sprintf("Complex task %s dispatched to primary/hosted seat (%s, tier: %s)", taskID, titleStr, modelTier),
			AgentID:          "orchestration_engine",
			ToAgentID:        personaID,
			Sender:           agentfeed.FeedSenderHumanSteer,
			EventType:        agentfeed.FeedEventTypeSteering,
			SkipEnabledCheck: true,
		})
		return nil
	}

	appendOrchestrateFeedEvent(workerCtx, agentfeed.AppendEventInput{
		ProjectRoot:      state.proc.ProjectRoot(),
		Message:          fmt.Sprintf("Routine task %s dispatched to native/local swarm worker (%s, tier: %s)", taskID, titleStr, modelTier),
		AgentID:          "orchestration_engine",
		Sender:           agentfeed.FeedSenderHumanSteer,
		EventType:        agentfeed.FeedEventTypeMeshStatus,
		SkipEnabledCheck: true,
	})
	if zqkenv.IsInTest() {
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf("🚀 Prepared native executor task: %s (skipped execution in test)\n", taskID))
		return nil
	}
	return executeNativeSwarmProcess(workerCtx, state, taskID, itemID, personaID, title, modelTier, promptMarkdown, effectiveTimeout)
}

func executeNativeSwarmProcess(
	workerCtx context.Context,
	state *orchestratorState,
	taskID, itemID, personaID, title, modelTier, promptMarkdown string,
	effectiveTimeout time.Duration,
) error {
	workClass := agentprompt.ClassifyWorkClass(title, promptMarkdown)
	worktreePath, baseSHA, err := prepareNativeSwarmWorktree(workerCtx, state, taskID, workClass)
	if err != nil {
		return err
	}

	zqkBin := resolveNativeSwarmBinary(state.proc.ProjectRoot())
	spawnArgs := buildOrchestrationExecutorArgs(taskID, promptMarkdown, effectiveTimeout)
	spawnCmd := execwrap.CommandContext(workerCtx, zqkBin, spawnArgs...)
	configureOrchestrationExecutorProcess(spawnCmd)

	// Inject seat credential; do not inherit parent/human key.
	seatAccount := authcred.ResolveSeatAccount(state.proc.ProjectRoot(), personaID)
	seatKey := authcred.APIKeyForSeat(state.proc.ProjectRoot(), seatAccount)
	spawnCmd.Env = orchestrationExecutorChildEnv(os.Environ(), state.proc.ProjectRoot(), seatKey, zqkBin)
	spawnCmd.Dir = worktreePath

	logDir := filepath.Join(state.proc.ProjectRoot(), paths.ProjectDataDir, paths.LogsDir, "agent")
	if ensureErr := fileutil.EnsureDir(logDir); ensureErr != nil {
		logging.FluentEvent(state.proc.Logger()).Warn("Failed to ensure native executor log directory").
			Path(logDir).
			WithError(ensureErr).
			Log()
	}
	logFile, logErr := fileutil.OpenFile(filepath.Join(logDir, taskID+".log"), fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm644)
	if logErr != nil {
		executorErr := errfmt.Newf("open executor log for %s", taskID).Wrap(logErr)
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, executorErr)
		return executorErr
	}
	defer closeOrchestrationLogFile(workerCtx, taskID, logFile)

	spawnCmd.Stdout = logFile
	spawnCmd.Stderr = logFile

	if startErr := persistOrchestratedTaskOutcome(workerCtx, state, taskID, objects.ObjectStatusInProgress, nil); startErr != nil {
		return startErr
	}

	cli.TouchMeaningfulActivity()
	stopMonitor := startNativeSwarmOutputMonitor(workerCtx, taskID, logFile)
	spawnErr := spawnCmd.Run()
	stopMonitor()
	cli.TouchMeaningfulActivity()

	if spawnErr != nil {
		executorErr := errfmt.Newf("native executor failed for %s", taskID).Wrap(spawnErr)
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, executorErr)
		return executorErr
	}
	return finalizeNativeSwarmRun(workerCtx, state, taskID, itemID, modelTier, worktreePath, baseSHA, workClass)
}

func prepareNativeSwarmWorktree(
	workerCtx context.Context,
	state *orchestratorState,
	taskID string,
	workClass agentprompt.WorkClass,
) (worktreePath, baseSHA string, err error) {
	if workClass.IsDocsEval() {
		logging.FluentEvent(state.proc.Logger()).Info("native executor using studio project root for docs_eval ATK").
			String("task_id", taskID).
			String("work_class", string(workClass)).
			Log()
		sha, gitErr := gitWorktreeOutput(workerCtx, state.proc.ProjectRoot(), "rev-parse", "HEAD")
		if gitErr != nil {
			sha = ""
		}
		return state.proc.ProjectRoot(), sha, nil
	}

	// Isolated git worktree for the subagent. Reuse a leftover
	// checkout/branch from a prior error cycle; do not remint.
	worktreePath, wtErr := ensureOrchestrationWorktree(workerCtx, state.proc.ProjectRoot(), taskID)
	if wtErr != nil {
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, wtErr)
		return "", "", wtErr
	}
	if seedErr := seedAgentWorktreeRuntime(state.proc.ProjectRoot(), worktreePath); seedErr != nil {
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, seedErr)
		return "", "", seedErr
	}
	baseSHA, gitErr := gitWorktreeOutput(workerCtx, worktreePath, "rev-parse", "HEAD")
	if gitErr != nil {
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, gitErr)
		return "", "", gitErr
	}
	return worktreePath, baseSHA, nil
}

func resolveNativeSwarmBinary(projectRoot string) string {
	// Must be absolute: sync-loop Dir is the worktree, so "./bin/zqk" breaks.
	zqkBin, absErr := filepath.Abs(os.Args[0])
	if absErr != nil || zqkBin == "" {
		zqkBin = filepath.Join(projectRoot, "bin", brand.ExecutableName())
	}
	if _, stErr := fileutil.Stat(zqkBin); stErr != nil {
		stable := paths.StableBinaryPath(projectRoot)
		if _, sErr := fileutil.Stat(stable); sErr == nil {
			zqkBin = stable
		}
	}
	return zqkBin
}

func startNativeSwarmOutputMonitor(workerCtx context.Context, taskID string, logFile *os.File) func() {
	// Monitor subagent log file growth: touch meaningful activity ONLY when the child process is actively producing output.
	stopMonitor := make(chan struct{})
	goroutinelabels.NewGoroutine("subagent_exec_monitor", fmt.Sprintf("output monitor for task %s", taskID)).
		StartSimple(func() {
			ticker := time.NewTicker(orchestrateMonitorPollPeriod)
			defer ticker.Stop()
			var lastSize int64 = -1
			for {
				select {
				case <-stopMonitor:
					return
				case <-workerCtx.Done():
					return
				case <-ticker.C:
					if fi, err := logFile.Stat(); err == nil {
						if sz := fi.Size(); sz > lastSize {
							lastSize = sz
							cli.TouchMeaningfulActivity()
						}
					}
				}
			}
		})
	return func() { close(stopMonitor) }
}

func finalizeNativeSwarmRun(
	workerCtx context.Context,
	state *orchestratorState,
	taskID, itemID, modelTier, worktreePath, baseSHA string,
	workClass agentprompt.WorkClass,
) error {
	if workClass.IsDocsEval() {
		if persistErr := persistOrchestratedTaskOutcome(
			workerCtx,
			state,
			taskID,
			objects.ObjectStatusPendingVerification,
			map[string]any{
				objects.FieldKeyType: "docs_eval_outcome",
				"task_id":            taskID,
				"work_class":         string(workClass),
				"exec_root":          state.proc.ProjectRoot(),
			},
		); persistErr != nil {
			return persistErr
		}
		writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphSuccessEmoji+" Native executor completed docs_eval task: %s (tier=%s)\n", taskID, modelTier))
		return nil
	}

	if autoCommitErr := autoCommitWorktreeChanges(workerCtx, worktreePath, taskID, itemID); autoCommitErr != nil {
		logging.FluentEvent(state.proc.Logger()).Warn("Worktree auto-commit failed").
			String("task_id", taskID).
			WithError(autoCommitErr).
			Log()
	}
	manifest, evidenceErr := collectOrchestrationCommitManifest(workerCtx, worktreePath, taskID, baseSHA)
	if evidenceErr != nil {
		recordOrchestrationExecutorFailure(workerCtx, state, taskID, evidenceErr)
		return evidenceErr
	}
	if persistErr := persistOrchestratedTaskOutcome(workerCtx, state, taskID, objects.ObjectStatusPendingVerification, manifest); persistErr != nil {
		return persistErr
	}
	writeOrchestrateStatusMessage(workerCtx, state, fmt.Sprintf(strutil.GlyphSuccessEmoji+" Native executor produced commit evidence for task: %s (tier=%s)\n", taskID, modelTier))
	return nil
}

func dispatchExternalDelivererTask(
	workerCtx context.Context,
	state *orchestratorState,
	agentDeliverer agentdelivery.Deliverer,
	itemID, personaID, subAgent, capability, title, meshSkillSection, upstreamDeliverables string,
) error {
	recordOrchestratedAuditEvent(workerCtx, state, string(audit_event.EventTypePromptRunStart), fmt.Sprintf("Prompt Run Start: %s", title), map[string]any{
		"run_id": state.opts.SessionID,
		"item":   title,
	})

	promptMarkdown := buildOrchestrationTaskPrompt(workerCtx, state, subAgent, personaID, capability, title, meshSkillSection, upstreamDeliverables)
	tdeEnvelope := buildSignedOrchestrationTDE(workerCtx, title)

	prompt := agentdelivery.Prompt{
		Markdown:  []byte(promptMarkdown),
		SessionID: state.opts.SessionID,
		Format:    "agent-prompt",
		DestPath:  filepath.Join(state.proc.ProjectRoot(), paths.ProjectDataDir, paths.InboxSubdir, subAgent, fmt.Sprintf("%s.md", itemID)),
		TDE:       tdeEnvelope,
	}

	deliveryCtx, cancel := context.WithTimeout(workerCtx, orchestrateDeliveryTimeout)
	defer cancel()
	res, err := agentDeliverer.Deliver(deliveryCtx, prompt)
	if err != nil {
		recordOrchestratedAuditEvent(workerCtx, state, string(audit_event.EventTypePromptRunError), fmt.Sprintf("Prompt Run Error: %s", title), map[string]any{
			"run_id": state.opts.SessionID,
			"item":   title,
			"error":  err.Error(),
		})
		return err
	}

	recordOrchestratedAuditEvent(workerCtx, state, string(audit_event.EventTypePromptRunComplete), fmt.Sprintf("Prompt Run Complete: %s", title), map[string]any{
		"run_id":      state.opts.SessionID,
		"item":        title,
		"delivery_to": res.DeliveredTo,
	})
	appendOrchestrateFeedEvent(workerCtx, agentfeed.AppendEventInput{
		ProjectRoot:      state.proc.ProjectRoot(),
		Message:          fmt.Sprintf("ATTN %s: task delegated via orchestrate: %s (plan %s)", subAgent, title, state.planID),
		AgentID:          "orchestration_engine",
		ToAgentID:        subAgent,
		Sender:           agentfeed.FeedSenderHumanSteer,
		EventType:        agentfeed.FeedEventTypeSteering,
		SkipEnabledCheck: true,
	})
	return nil
}

func buildSignedOrchestrationTDE(ctx context.Context, title string) *policy.TrustDomainEnvelope {
	tdeEnvelope := &policy.TrustDomainEnvelope{
		ID:                fmt.Sprintf("TDE-%d", time.Now().UnixNano()),
		Scope:             "agent_orchestration",
		AllowedNamespaces: []string{"*"},
		MaxRuntimeSeconds: orchestrateTDEMaxRuntimeSecs,
		Payload:           map[string]any{objects.FieldKeyIntent: title},
		MCPPermissions:    []string{"agent:orchestrate"},
		Neurological: &policy.NeurologicalGovernance{
			Confidence:     orchestrateTDEConfidence,
			IsStreaming:    true,
			DecisionBranch: "main_orchestration",
		},
	}
	signer, genErr := crypto.GenerateKeypair()
	if genErr != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to generate TDE signing keypair").
			WithError(genErr).
			Log()
		return tdeEnvelope
	}
	if signErr := tdeEnvelope.Sign(signer); signErr != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to sign orchestration TDE envelope").
			WithError(signErr).
			Log()
	}
	return tdeEnvelope
}

func appendOrchestrateFeedEvent(ctx context.Context, input agentfeed.AppendEventInput) {
	if _, err := agentfeed.AppendEvent(input); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to append orchestration feed event").
			String("agent_id", input.AgentID).
			WithError(err).
			Log()
	}
}

func recordOrchestrationExecutorFailure(ctx context.Context, state *orchestratorState, taskID string, failureErr error) {
	if persistErr := persistOrchestratedTaskOutcome(
		ctx,
		state,
		taskID,
		objects.ObjectStatusError,
		map[string]any{objects.FieldKeyType: "executor_failure", "error": failureErr.Error()},
	); persistErr != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to persist orchestration executor failure").
			String("task_id", taskID).
			WithError(persistErr).
			Log()
	}
}

func closeOrchestrationLogFile(ctx context.Context, taskID string, logFile *os.File) {
	if err := logFile.Close(); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to close orchestration executor log file").
			String("task_id", taskID).
			WithError(err).
			Log()
	}
}

func orchestrateStageEmitPlan(_ *pipeline.Context, payload any) (any, error) {
	state := payload.(*orchestratorState)
	format := cli.GetFormat(state.cmd)
	if format != "" {
		state.validationNotices.attachTo(state.routingPlan)
		return nil, cli.FormatOutput(state.cmd, state.routingPlan)
	}
	if state.opts.BatchPlan {
		if batchPlan, ok := state.routingPlan["parallel_batch_plan"].(*batchdag.Plan); ok && batchPlan != nil {
			return nil, cli.WriteOutput(state.cmd, []byte(formatParallelBatchPlanText(state.title, batchPlan)))
		}
	}
	return nil, cli.WriteOutput(state.cmd, []byte(fmt.Sprintf(
		"\n🚀 Initiating Orchestration for Priority Plan: %s\n   ID: %s\n   Delegating tasks: %v\n   "+strutil.GlyphSuccess+" Delivery status: %s\n\n",
		state.title, state.planID, state.routingPlan["items"], state.routingPlan["delivery_result"],
	)))
}
