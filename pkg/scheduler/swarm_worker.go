package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	goroutinelabels "github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/swarm"
)

// swarmSchedulerClaimant is used when an ATK has no assignee persona / peer seat.
// Occupancy must never be status-only (WFL-MULTI-AGENT-WORK-CLAIM).
const swarmSchedulerClaimant = "swarm-scheduler"

var swarmWorkerPool *goroutinelabels.Pool
var swarmWorkerPoolMu sync.Mutex

func newSwarmWorkerPool() *goroutinelabels.Pool {
	return goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "swarm_pool", "Bounded worker pool for swarm tasks to prevent DDOS", 10, 10)
}

func getSwarmWorkerPool() *goroutinelabels.Pool {
	swarmWorkerPoolMu.Lock()
	defer swarmWorkerPoolMu.Unlock()
	if swarmWorkerPool == nil {
		swarmWorkerPool = newSwarmWorkerPool()
	}
	return swarmWorkerPool
}

// startSwarmWorkerPool starts the shared pool, replacing it when a previous
// scheduler run stopped it. A stopped pool ignores later Start calls.
func startSwarmWorkerPool(ctx context.Context) *goroutinelabels.Pool {
	swarmWorkerPoolMu.Lock()
	defer swarmWorkerPoolMu.Unlock()
	if swarmWorkerPool == nil || swarmWorkerPool.IsStopped() {
		swarmWorkerPool = newSwarmWorkerPool()
	}
	swarmWorkerPool.Start(ctx)
	return swarmWorkerPool
}

var TestSwarmWorkerHook func(context.Context)
var SwarmNewLLMClient = func(ctx context.Context, c *llm.Config) llm.Client {
	return llm.NewClient(ctx, c)
}
var SwarmNewMCPExecutor = func(ctx context.Context, path string) (swarm.Executor, error) { return swarm.NewMCPExecutor(ctx, path) }

func resolveSwarmMCPPath(projectRoot string) string {
	return paths.MCPServeCommandLine("", projectRoot)
}

func (s *Scheduler) watchSwarmTasks(ctx context.Context) {
	pool := startSwarmWorkerPool(ctx)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// Initial poll
	s.pollAndSpawnSwarmTasks(ctx)

	for {
		select {
		case <-ctx.Done():
			pool.Stop()
			return
		case <-ticker.C:
			s.pollAndSpawnSwarmTasks(ctx)
		}
	}
}

func (s *Scheduler) pollAndSpawnSwarmTasks(ctx context.Context) {
	if s.storage == nil {
		return
	}

	// Push status into the list filter — do not scan every ATK then discard in Go.
	filter := storage.ListFilter{
		Kind: objects.KindAgentTask,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusApproved,
		},
		Fields: []string{
			objects.FieldKeyID,
			objects.FieldKeyStatus,
			objects.FieldKeyUpdatedAt,
			objects.FieldKeyAssigneePersonaRef,
			objects.FieldKeyTitle,
			objects.FieldKeyDescription,
		},
	}

	res, err := s.storage.List(ctx, s.secCtx, nil, filter)
	if err != nil {
		s.logger.Error("SWARM WORKER LIST ERROR", err)
		return
	}
	if res == nil {
		return
	}

	s.logger.Info(fmt.Sprintf("SWARM WORKER FOUND %d APPROVED TASKS", len(res.Objects)))

	for _, task := range res.Objects {
		s.dispatchApprovedSwarmTask(ctx, task)
	}
}

func (s *Scheduler) dispatchApprovedSwarmTask(ctx context.Context, task map[string]any) {
	taskID := objects.GetString(task, objects.FieldKeyID)
	s.logger.Info("SWARM WORKER ATTEMPTING TO LEASE TASK: " + taskID)

	claimant := resolveSwarmClaimant(s.getProjectRoot(), task)
	if claimant == "" {
		// Persona-assigned but no peer seat yet — leave approved for seat-worker claim.
		// TRACK: WFL-MULTI-AGENT-WORK-CLAIM
		s.logger.Info("SWARM WORKER SKIP LEASE (assignee persona has no peer seat): " + taskID)
		return
	}
	// Lease via TryClaim so approved→in_progress always stamps claimed_by/claimed_at.
	// Raw status Update left in_progress unoccupied — unreliable mesh orchestration.
	claimRes, claimErr := agentclaim.TryClaim(ctx, s.storage, s.secCtx, taskID, claimant)
	if claimErr != nil {
		if claimRes.Reason == "already_claimed" {
			s.logger.Info("SWARM WORKER LEASE CONFLICT (task already claimed): " + logging.SanitizeLogValue(taskID))
			return
		}
		s.logger.Error("SWARM WORKER CLAIM/LEASE FAILED", logging.SanitizeLogError(claimErr))
		return
	}

	s.logger.Info(fmt.Sprintf("SWARM WORKER SUCCESSFULLY LEASED TASK: %s claimed_by=%s", logging.SanitizeLogValue(taskID), logging.SanitizeLogValue(claimant)))

	// Spawn worker via bounded pool to prevent DDOS
	err := getSwarmWorkerPool().Submit(ctx, func(workerCtx context.Context) error {
		return s.executeSwarmWorkerTask(ctx, workerCtx, taskID, task)
	})
	if err != nil {
		s.logger.Error("SWARM WORKER SUBMIT FAILED", err)
		s.updateSwarmTaskStatus(ctx, taskID, objects.ObjectStatusFailed)
	}
}

func (s *Scheduler) executeSwarmWorkerTask(ctx, workerCtx context.Context, taskID string, task map[string]any) error {
	secCtx := pkgctx.NewSecurityContext(authcred.DefaultSwarmWorkerAccount, []string{"swarm_worker"}, authcred.DefaultSwarmWorkerPermissions())
	workerCtx = pkgctx.WithSecurityContext(workerCtx, secCtx)
	workerCtx, cancel := context.WithCancel(workerCtx)
	defer cancel()

	resetTimeout := s.startSwarmInactivityWatchdog(workerCtx, cancel)
	failTask := func(err error) {
		s.logger.Error("SWARM WORKER FAILED", err)
		s.updateSwarmTaskStatus(ctx, taskID, objects.ObjectStatusError)
	}

	if TestSwarmWorkerHook != nil {
		TestSwarmWorkerHook(workerCtx)
	}
	// Initiate swarm worker via pkg/llm
	s.logger.Info("SWARM WORKER STARTED FOR TASK: " + taskID)
	client, chatModel, err := s.resolveLLMClientForTask(workerCtx, task)
	if err != nil {
		failTask(err)
		return nil
	}
	if client == nil {
		failTask(fmt.Errorf("LLM CLIENT INIT FAILED"))
		return nil
	}

	executor, err := SwarmNewMCPExecutor(workerCtx, resolveSwarmMCPPath(s.projectRoot))
	if err != nil {
		failTask(fmt.Errorf("MCP EXECUTOR INIT FAILED: %w", err))
		return nil
	}
	defer executor.Close()

	systemPrompt, userPrompt, err := s.renderSwarmTaskPrompts(workerCtx, secCtx, taskID, task)
	if err != nil {
		failTask(err)
		return nil
	}

	engine := swarm.NewEngine(client, executor, swarm.PreserveToolSchemas, taskID).
		WithRunIdentity("", taskID).
		RequireSuccessfulToolCalls(1)
	if swarm.ApplyCodeDraftHarness(engine, chatModel) {
		s.logger.Info("SWARM WORKER using code-draft harness for model " + chatModel)
	}
	engine.OnStep = func(ctx context.Context, stepLog string) error {
		resetTimeout()
		return nil
	}

	respContent, err := engine.Run(workerCtx, systemPrompt, userPrompt)
	if err != nil {
		if strings.Contains(err.Error(), "prompt size exceeds context budget limit") {
			s.logger.Error("SWARM WORKER ABORTED: token budget exceeded. Triggering cleanup.", err)
			s.updateSwarmTaskStatus(ctx, taskID, objects.ObjectStatusFailed)
			return nil
		}
		failTask(fmt.Errorf("SWARM ENGINE RUN FAILED: %w", err))
		return nil
	}

	s.logger.Info("Swarm Worker Task completed", logging.TaskIDField(taskID), logging.String("response", respContent))
	// Mark as implemented
	s.updateSwarmTaskStatus(ctx, taskID, objects.ObjectStatusImplemented)
	return nil
}

func (s *Scheduler) startSwarmInactivityWatchdog(workerCtx context.Context, cancel context.CancelFunc) func() {
	activityCh := make(chan struct{}, 1)
	goroutinelabels.NewGoroutine("refactored_worker", "Refactored raw goroutine").
		StartSimple(func() {
			timer := time.NewTimer(30 * time.Minute) // 30m inactivity timeout
			defer timer.Stop()
			for {
				select {
				case <-workerCtx.Done():
					return
				case <-activityCh:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(30 * time.Minute)
				case <-timer.C:
					s.logger.Error("SWARM WORKER TIMED OUT DUE TO INACTIVITY", nil)
					cancel() // timeout exceeded
					return
				}
			}
		})
	return func() {
		select {
		case activityCh <- struct{}{}:
		default:
		}
	}
}

func (s *Scheduler) renderSwarmTaskPrompts(
	workerCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	taskID string,
	task map[string]any,
) (string, string, error) {
	taskTitle := objects.GetString(task, objects.FieldKeyTitle)
	taskDesc := objects.GetString(task, objects.FieldKeyDescription)

	taskInstr := ""
	if steps, ok := task[objects.FieldKeyTaskSteps].([]any); ok {
		if stepsBytes, err := json.MarshalIndent(steps, "", "  "); err == nil {
			taskInstr = string(stepsBytes)
		}
	} else if instrStr := objects.GetString(task, objects.FieldKeyInstruction); instrStr != "" {
		taskInstr = instrStr
	}

	workClass := agentprompt.ClassifyWorkClass(taskTitle, taskDesc, taskInstr)
	systemPrompt, err := swarm.RenderSystemPromptWithStorage(workerCtx, s.storage, secCtx, swarm.SwarmWorkerSystemData{
		WorkerID:     taskID,
		Capabilities: workClass.PromptCapabilities(),
		WorkClass:    string(workClass),
	})
	if err != nil {
		return "", "", fmt.Errorf("FAILED TO RENDER SYSTEM PROMPT: %w", err)
	}

	userPrompt, err := swarm.RenderTaskPromptWithStorage(workerCtx, s.storage, secCtx, swarm.SwarmWorkerTaskData{
		TaskName:        taskTitle,
		TaskDescription: taskDesc,
		Context:         taskInstr,
	})
	if err != nil {
		return "", "", fmt.Errorf("FAILED TO RENDER TASK PROMPT: %w", err)
	}
	return systemPrompt, userPrompt, nil
}

func (s *Scheduler) updateSwarmTaskStatus(ctx context.Context, taskID, status string) {
	logging.LogSwallowedError(s.storage.Update(ctx, s.secCtx, taskID, map[string]any{
		objects.FieldKeyStatus: status,
	}))
}

func (s *Scheduler) resolveLLMClientForTask(ctx context.Context, task map[string]any) (llm.Client, string, error) {
	if s.storage == nil {
		return nil, "", fmt.Errorf("swarm execution failed closed: storage unavailable to resolve provider_profile")
	}
	// 1. Get required model tier from task
	tier := "standard"
	if tVal := objects.GetString(task, objects.FieldKeyModelTier); tVal != "" {
		tier = tVal
	}

	s.logger.Info(fmt.Sprintf("Resolving LLM client for task tier: %s", tier))

	// 2. Fetch all provider profiles
	filter := storage.ListFilter{
		Kind: "provider_profile",
	}
	res, err := s.storage.List(ctx, s.secCtx, nil, filter)
	if err != nil {
		s.logger.Error("Failed to list provider profiles", err)
		return nil, "", fmt.Errorf("swarm execution failed closed: failed to list provider_profile objects for model_tier %q: %w", tier, err)
	}

	var matchedProfile map[string]any
	if res != nil {
		for _, profile := range res.Objects {
			pTier, _ := profile[objects.FieldKeyModelTier].(string)
			if pTier == tier {
				matchedProfile = profile
				break
			}
		}
	}

	if matchedProfile == nil {
		return nil, "", fmt.Errorf(
			"swarm execution failed closed: no provider_profile configured for model_tier %q; create one with '%s provider_profile' or '%s provider_profile'",
			tier, paths.CLIUsage("new"), paths.CLIUsage("object", "create"),
		)
	}

	// 3. Construct llm.Config from profile
	baseURL, _ := matchedProfile[objects.FieldKeyBaseURL].(string)
	modelID, _ := matchedProfile[objects.FieldKeyModelID].(string)
	endpointType, _ := matchedProfile[objects.FieldKeyEndpointType].(string)
	title, _ := matchedProfile[objects.FieldKeyTitle].(string)
	profileID := objects.GetString(matchedProfile, objects.FieldKeyID)

	if err := strutil.ErrorOnBlank(modelID, "swarm execution failed closed: provider_profile %q (%s) is missing model_id", title, profileID); err != nil {
		return nil, "", err
	}

	s.logger.Info(fmt.Sprintf("Found provider profile: %s (model: %s, endpoint: %s)", title, modelID, endpointType))

	provider := llm.ProviderIDFor(endpointType, modelID)
	if provider == "" {
		provider = strings.TrimSpace(zqkenv.LLMProvider().Get())
	}

	// Resolve API key
	apiKey := zqkenv.LLMAPIKey().Get()

	cfg := &llm.Config{
		Provider:   provider,
		BaseURL:    baseURL,
		APIKey:     apiKey,
		ChatModel:  modelID,
		EmbedModel: config.LLMEmbedModel().OrDefault(""),
	}
	applyCodeDraftSampling(cfg)

	return SwarmNewLLMClient(ctx, cfg), modelID, nil
}

func fallbackChatModel() string {
	return strings.TrimSpace(zqkenv.LLMChatModel().Get())
}

func applyCodeDraftSampling(cfg *llm.Config) {
	if cfg == nil || !llm.IsCodeDraftModel(cfg.ChatModel) || cfg.Temperature != nil {
		return
	}
	zero := 0.0
	cfg.Temperature = &zero
}

// recoverOrphanedTasks resets interrupted executors to the CAS-visible approved state.
// Pending-verification tasks are durable continuation records and must survive restarts.
func (s *Scheduler) recoverOrphanedTasks(ctx context.Context) {
	if s.storage == nil {
		return
	}

	filter := storage.ListFilter{
		Kind: objects.KindAgentTask,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		},
	}

	res, err := s.storage.List(ctx, s.secCtx, nil, filter)
	if err != nil {
		s.logger.Error("RECOVER ORPHANED TASKS LIST ERROR", err)
		return
	}
	if res == nil {
		return
	}

	for _, task := range res.Objects {
		taskID, _ := task[objects.FieldKeyID].(string)
		s.logger.Info(fmt.Sprintf("RECOVER ORPHANED TASK: resetting task %s from status %s to %s", logging.SanitizeLogValue(taskID), objects.ObjectStatusInProgress, objects.ObjectStatusApproved))
		err := s.storage.Update(ctx, s.secCtx, taskID, map[string]any{
			objects.FieldKeyStatus:    objects.ObjectStatusApproved,
			objects.FieldKeyClaimedBy: storage.FieldUnset,
			objects.FieldKeyClaimedAt: storage.FieldUnset,
		})
		if err != nil {
			s.logger.Error(fmt.Sprintf("Failed to reset orphaned task %s", logging.SanitizeLogValue(taskID)), logging.SanitizeLogError(err))
		}
	}
}

func orphanRecoveryStatus(status string) (string, bool) {
	if status == objects.ObjectStatusInProgress {
		return objects.ObjectStatusApproved, true
	}
	return "", false
}

// resolveSwarmClaimant picks the occupancy holder for a swarm lease.
// Persona-assigned ATKs bind to the peer seat that declared that persona_ref.
// Unassigned ATKs fall back to swarm-scheduler. Empty return = skip lease.
// TRACK: WFL-MULTI-AGENT-WORK-CLAIM
func resolveSwarmClaimant(projectRoot string, task map[string]any) string {
	persona, _ := task[objects.FieldKeyAssigneePersonaRef].(string)
	persona = strings.TrimSpace(persona)
	if persona != "" {
		if seat := agentfeed.WorkerSeatForPersona(projectRoot, persona); seat != "" {
			return seat
		}
		return ""
	}
	return swarmSchedulerClaimant
}
