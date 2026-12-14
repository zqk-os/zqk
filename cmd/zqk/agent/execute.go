package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

type ExecuteOptions struct {
	Prompt       string
	SystemPrompt string
	McpPath      string
	TaskID       string
}

// resolveExecuteLLMConfig builds the LLM config for `agent execute` enforcing
// strict timeout precedence: explicit --timeout > ZQK_LLM_TIMEOUT > LLM_TIMEOUT > llm.timeout > provider default.
func resolveExecuteLLMConfig(ctx context.Context, cmd *cobra.Command) *llm.Config {
	cfg := llm.DefaultConfig(ctx)
	if cmd != nil && cmd.Flags().Changed(cli.FlagTimeout) {
		if flagTimeout, err := cmd.Flags().GetDuration(cli.FlagTimeout); err == nil && flagTimeout > 0 {
			cfg.ApplyTimeoutOverride(flagTimeout, llm.TimeoutSourceFlag)
		}
	}
	if llm.IsCodeDraftModel(cfg.ChatModel) && cfg.Temperature == nil {
		zero := 0.0
		cfg.Temperature = &zero
	}
	return cfg
}

func resolveExecuteSystemPrompt(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" || trimmed == "You are a helpful assistant." {
		return "You are an autonomous software engineering agent in ZQK. You MUST use the provided tools (such as write_code, write_file, execute_bash) to implement the required code changes directly in the workspace. Never output conversational pleasantries, theoretical explanations, or markdown instructions instead of calling tools to make the code changes."
	}
	return prompt
}

func executeRequiredMutationTools() []string {
	return append(swarm.MutationEvidenceTools(), "zqk_execute_bash", "execute_bash")
}

// validateExecuteMCPProfile fails fast with an actionable error when the caller
// explicitly sets ZQK_MCP_PROFILE to a profile (e.g. minimal or kernel) that excludes
// all mutation tools required by agent execute's evidence gate. When unset, the spawned
// internal MCP server defaults to ZQK_MCP_PROFILE=full.
func validateExecuteMCPProfile(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	profile, err := mcp.NormalizeToolProfile(trimmed)
	if err != nil {
		return errfmt.Newf("invalid %s=%q", zqkenv.MCPProfile().Name(), trimmed).Wrap(err)
	}
	for _, tool := range executeRequiredMutationTools() {
		if mcp.IsToolAllowedInProfile(tool, profile) {
			return nil
		}
	}
	envName := zqkenv.MCPProfile().Name()
	return errfmt.Errorf(
		"%s=%q excludes mutation tools (write_code, write_file, execute_bash) required by agent execute; unset %s or set %s=%s",
		envName, profile, envName, envName, mcp.ToolProfileFull,
	)
}

func isExecuteTimeoutError(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func writeExecuteTimeoutStderr(cmd *cobra.Command, err error) {
	if cmd == nil || err == nil {
		return
	}
	if cmd.SilenceErrors {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
	}
}

// newExecuteMCPExecutor constructs the MCP tool executor for agent execute.
// Tests may override this seam to supply an in-process executor.
var newExecuteMCPExecutor = func(ctx context.Context, mcpPath, workDir string) (swarm.Executor, error) {
	return swarm.NewMCPExecutorAt(ctx, mcpPath, workDir)
}

func resolveExecuteAssigneePersonaRef(ctx context.Context, secCtx *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) string {
	candidates := []string{
		objects.ConstPersonaDefaultAgent,
		objects.ConstPersonaDefaultOperator,
		objects.ConstPersonaOrchestratorAlpha,
	}
	for _, id := range candidates {
		if _, err := sp.Read(ctx, secCtx, id); err == nil {
			return id
		}
	}
	if res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindPersona}); err == nil && res != nil {
		for _, obj := range res.Objects {
			if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
				return id
			}
		}
	}
	return objects.ConstPersonaDefaultAgent
}

func agentTaskTransitionSteps(currentStatus, targetStatus string) []string {
	if currentStatus == targetStatus || targetStatus == "" {
		return nil
	}
	if targetStatus == objects.ObjectStatusError {
		return []string{objects.ObjectStatusError}
	}
	if targetStatus == objects.ObjectStatusInProgress || targetStatus == objects.ObjectStatusPendingVerification {
		var steps []string
		switch currentStatus {
		case objects.ObjectStatusConceptual:
			steps = append(steps,
				objects.ObjectStatusOriginated,
				objects.ObjectStatusProposed,
				objects.ObjectStatusApproved,
				objects.ObjectStatusInProgress,
			)
		case objects.ObjectStatusOriginated:
			steps = append(steps,
				objects.ObjectStatusProposed,
				objects.ObjectStatusApproved,
				objects.ObjectStatusInProgress,
			)
		case objects.ObjectStatusProposed:
			steps = append(steps,
				objects.ObjectStatusApproved,
				objects.ObjectStatusInProgress,
			)
		case objects.ObjectStatusApproved, objects.ObjectStatusError, objects.ObjectStatusImplemented:
			steps = append(steps, objects.ObjectStatusInProgress)
		case objects.ObjectStatusInProgress:
			// Already in_progress.
		default:
			steps = append(steps, objects.ObjectStatusInProgress)
		}
		if targetStatus == objects.ObjectStatusPendingVerification {
			steps = append(steps, objects.ObjectStatusPendingVerification)
		}
		return steps
	}
	return []string{targetStatus}
}

func transitionExecuteAgentTask(ctx context.Context, cmd *cobra.Command, proc *cli.Processor, taskID, newStatus string) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || proc == nil || proc.Storage() == nil {
		return
	}
	writeCtx := context.WithoutCancel(ctx)
	secCtx := procSecurity(proc)
	task, err := proc.Storage().Read(writeCtx, secCtx, taskID)
	if err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to read task for execute status transition").
			String("task_id", taskID).
			String(objects.FieldKeyStatus, newStatus).
			WithError(err).
			Log()
		return
	}
	kind, _ := task[objects.FieldKeyKind].(string)
	if kind != objects.KindAgentTask {
		return
	}
	currentStatus := objects.GetString(task, objects.FieldKeyStatus)
	steps := agentTaskTransitionSteps(currentStatus, newStatus)
	if len(steps) == 0 {
		return
	}

	assigneePersona := objects.GetString(task, objects.FieldKeyAssigneePersonaRef)
	needAssignee := assigneePersona == ""
	if needAssignee {
		assigneePersona = resolveExecuteAssigneePersonaRef(writeCtx, secCtx, proc.Storage())
	}
	claimedBy := objects.GetString(task, objects.FieldKeyClaimedBy)
	needClaim := claimedBy == ""
	if needClaim {
		claimedBy = resolveClaimantIdentity(cmd, proc)
	}

	for _, step := range steps {
		updates := map[string]any{
			objects.FieldKeyStatus: step,
		}
		if needAssignee && assigneePersona != "" {
			updates[objects.FieldKeyAssigneePersonaRef] = assigneePersona
		}
		if step == objects.ObjectStatusInProgress && needClaim && claimedBy != "" {
			updates[objects.FieldKeyClaimedBy] = claimedBy
		}
		stepCtx := writeCtx
		if step == objects.ObjectStatusError {
			stepCtx = pkgctx.WithLifecycleBreakGlass(writeCtx, fmt.Sprintf("agent execute transition to %s", step))
		}
		if err := proc.Storage().Update(stepCtx, secCtx, taskID, updates); err != nil {
			logging.FluentEvent(proc.Logger()).Warn("Failed to transition agent_task status").
				String("task_id", taskID).
				String(objects.FieldKeyStatus, step).
				String("target_status", newStatus).
				WithError(err).
				Log()
			return
		}
		if needAssignee && assigneePersona != "" {
			needAssignee = false
		}
		if step == objects.ObjectStatusInProgress && needClaim && claimedBy != "" {
			needClaim = false
		}
	}
}

func recordExecuteUsage(proc *cli.Processor, cfg *llm.Config, eID, sessionID, taskID string, usage llm.TokenUsage, status string, runErr error, latencyMS float64) {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return
	}
	rec := swarm.UsageRecord{
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
		ExecutionID:      eID,
		SessionID:        sessionID,
		TaskID:           taskID,
		LatencyMS:        latencyMS,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
		CostUSD:          0,
		Status:           status,
	}
	if cfg != nil {
		rec.Provider = cfg.Provider
		rec.Model = cfg.ChatModel
		rec.BaseURL = cfg.BaseURL
	}
	if strings.TrimSpace(taskID) != "" && proc.Storage() != nil {
		if task, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), taskID); err == nil && task != nil {
			rec.ModelTier = strings.TrimSpace(objects.GetString(task, objects.FieldKeyModelTier))
			rec.ResolvedModelRouting = strings.TrimSpace(objects.GetString(task, objects.FieldKeyResolvedModelRouting))
		}
	}
	if runErr != nil {
		rec.Error = runErr.Error()
	}
	if err := swarm.AppendUsageRecord(proc.ProjectRoot(), rec); err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to persist agent execute usage record").
			String("task_id", taskID).
			WithError(err).
			Log()
	}
}

func NewExecuteCmd() *cobra.Command {
	opts := &ExecuteOptions{}

	cmd := bldr_cli_cmd_v1.NewAgentExecuteCommandBuilder()
	cmd.Use = "execute"
	cmd.RunE = cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()

		taskID := opts.TaskID
		if taskID == "" && len(args) > 0 {
			taskID = args[0]
		}

		prompt := opts.Prompt
		if prompt == "" && taskID == "" {
			return errfmt.Errorf("requires --prompt, --task-id, or a task ID argument")
		}

		// If a task ID is provided and prompt is empty, read the task and construct the prompt
		if taskID != "" && prompt == "" {
			task, err := proc.Storage().Read(ctx, proc.SecurityContext(), taskID)
			if err != nil {
				return errfmt.Newf("failed to read task %s", taskID).Wrap(err)
			}

			// migrate this subgraph+prompt
			// assembly to AssemblePreparedContext so execute cannot drift from prepare-context.
			// Resolve Bounded Context via QuerySubgraph for full knowledge awareness
			deps, err := QuerySubgraph(ctx, proc.SecurityContext(), proc.Storage(), taskID, 1)
			if err != nil {
				return errfmt.Newf("subgraph resolution failed for task %s", taskID).Wrap(err)
			}

			sanitizedTask := cloneWithoutGraphBloat(task)
			if desc, ok := sanitizedTask[objects.FieldKeyDescription].(string); ok && len(desc) > 1000 {
				sanitizedTask[objects.FieldKeyDescription] = desc[:1000] + "... (truncated)"
			}

			bundle := ContextBundle{
				Task:         sanitizedTask,
				Dependencies: deps,
			}
			bundleBytes, _ := json.MarshalIndent(bundle, "", "  ")

			var taskTitle string
			if titleObj, ok := task[objects.FieldKeyTitle].(string); ok {
				taskTitle = titleObj
			} else {
				taskTitle = taskID
			}

			kind, _ := sanitizedTask[objects.FieldKeyKind].(string)
			if kind == objects.KindAgentTask {
				taskPrompt, _ := task[objects.FieldKeyDescription].(string)
				if taskPrompt == "" {
					return errfmt.Errorf("agent task %s has no execution prompt", taskID)
				}
				if err := claimTaskForExecute(cmd, proc, taskID, task); err != nil {
					return err
				}
				if agentprompt.IsTaskEnvelope(taskPrompt) {
					planID := taskID
					if pipelineRef, ok := task[objects.FieldKeyPipelineRef].(string); ok && pipelineRef != "" {
						planID = pipelineRef
					}
					targetAgent := "Worker"
					if assignee, ok := task[objects.FieldKeyAssigneePersonaRef].(string); ok && assignee != "" {
						targetAgent = assignee
					}
					promptOpts := agentprompt.TaskPromptOptions{
						TaskTitle:       taskTitle,
						PlanID:          planID,
						TargetAgent:     targetAgent,
						PersonaID:       targetAgent,
						IncludeTDD:      true,
						IncludeObserver: true,
						InlineBodies:    true,
						TaskContext:     string(bundleBytes),
					}
					prompt, err = agentprompt.BuildTaskPrompt(ctx, proc.Storage(), proc.SecurityContext(), proc.ProjectRoot(), promptOpts)
					if err != nil {
						return errfmt.Newf("failed to expand task envelope").Wrap(err)
					}
				} else {
					// Historic ATKs stored a pasted prompt catalog in description.
					prompt = taskPrompt
				}
				for _, dep := range deps {
					if dep[objects.FieldKeyKind] == objects.KindBacklogItem {
						if desc, ok := dep[objects.FieldKeyDescription].(string); ok && desc != "" && !agentprompt.IsTaskEnvelope(desc) {
							prompt += "\n\n## Backlog Item Instructions & Deliverables\n" + desc
						}
					}
				}
				prompt += "\n\n## Bounded Kernel Context\n" + string(bundleBytes)
				if stepsSection := formatTaskStepsSection(task[objects.FieldKeyTaskSteps]); stepsSection != "" {
					prompt += "\n\n" + stepsSection
				}
				prompt += "\n\nCRITICAL EXECUTION CONTRACT: Work only in the current isolated worktree. Implement the requested repository change, run narrowly scoped verification, and commit the result. Do not transition kernel state or call agent_next; the CAP coordinator owns durable task transitions after it validates your commit artifact."
			} else {
				planID := taskID
				if pipelineRef, ok := task[objects.FieldKeyPipelineRef].(string); ok && pipelineRef != "" {
					planID = pipelineRef
				}
				targetAgent := "Worker"
				if assignee, ok := task[objects.FieldKeyAssigneePersonaRef].(string); ok && assignee != "" {
					targetAgent = assignee
				}
				promptOpts := agentprompt.TaskPromptOptions{
					TaskTitle:       taskTitle,
					PlanID:          planID,
					TargetAgent:     targetAgent,
					IncludeTDD:      true,
					IncludeObserver: true,
					InlineBodies:    true,
					TaskContext:     string(bundleBytes),
				}
				prompt, err = agentprompt.BuildTaskPrompt(ctx, proc.Storage(), proc.SecurityContext(), proc.ProjectRoot(), promptOpts)
				if err != nil {
					return errfmt.Newf("failed to build unified agent prompt").Wrap(err)
				}
				prompt += "\n\nCRITICAL INSTRUCTION: When the work is fully done, just output text saying you are done. DO NOT use the agent_next tool, as you are executing an ad-hoc item."
			}
		}

		// Fail fast if the caller explicitly selected an MCP profile that strips required mutation tools.
		if err := validateExecuteMCPProfile(zqkenv.MCPProfile().Get()); err != nil {
			return err
		}

		// Initialize LLM Client
		config := resolveExecuteLLMConfig(ctx, cmd)
		client := llm.NewClient(ctx, config)
		if rc, ok := client.(*llm.ResilientClient); ok {
			rc.SetAllowMockFallback(false)
		}
		execCtx := ctx
		if cmd.Flags().Changed(cli.FlagTimeout) {
			if flagTimeout, flagErr := cmd.Flags().GetDuration(cli.FlagTimeout); flagErr == nil && flagTimeout > 0 {
				if _, hasDeadline := execCtx.Deadline(); !hasDeadline {
					var cancel context.CancelFunc
					execCtx, cancel = context.WithTimeout(execCtx, flagTimeout)
					defer cancel()
				}
			}
		}

		// Initialize MCP Executor
		mcpPath := opts.McpPath
		if mcpPath == "" {
			mcpPath = paths.MCPServeCommandLine("", proc.ProjectRoot())
		}

		workDir := zqkenv.AgentWorktreeRoot().Get()
		if workDir == "" {
			if wd, err := os.Getwd(); err == nil {
				workDir = wd
			}
		}

		eID := fmt.Sprintf("exec-%d", time.Now().Unix())
		sessionID := zqksession.GetIDFromContext(execCtx)
		execStart := time.Now()

		executor, err := newExecuteMCPExecutor(execCtx, mcpPath, workDir)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Warn("MCP executor initialization failed").
				Path(mcpPath).
				WithError(err).
				Log()
			transitionExecuteAgentTask(ctx, cmd, proc, taskID, objects.ObjectStatusError)
			recordExecuteUsage(proc, config, eID, sessionID, taskID, llm.TokenUsage{}, objects.ObjectStatusFailed, err, float64(time.Since(execStart).Microseconds())/1000.0)
			if isExecuteTimeoutError(execCtx, err) {
				timeoutErr := errfmt.Newf("agent execute timed out while initializing MCP executor after %s", config.Timeout).Wrap(err)
				writeExecuteTimeoutStderr(cmd, timeoutErr)
				return timeoutErr
			}
			_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("⚠️  MCP executor initialization failed (mcp_path=%s): %v\n", mcpPath, err)))
			return errfmt.Newf("failed to initialize MCP executor").Wrap(err)
		}
		defer executor.Close()

		transitionExecuteAgentTask(ctx, cmd, proc, taskID, objects.ObjectStatusInProgress)

		engine := swarm.NewEngine(client, executor, swarm.PreserveToolSchemas, eID).
			WithRunIdentity(sessionID, taskID).
			RequireSuccessfulToolCalls(1).
			RequireAnySuccessfulTools(executeRequiredMutationTools()...)

		if swarm.ApplyCodeDraftHarness(engine, config.ChatModel) {
			logging.FluentEvent(proc.Logger()).Info("execute using code-draft harness (write-only tools)").
				String(objects.FieldKeyModelID, config.ChatModel).
				Log()
		}

		systemPrompt := resolveExecuteSystemPrompt(opts.SystemPrompt)

		result, err := engine.Run(execCtx, systemPrompt, prompt)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Warn("Swarm engine execution failed").
				SessionID(eID).
				WithError(err).
				Log()
			transitionExecuteAgentTask(ctx, cmd, proc, taskID, objects.ObjectStatusError)
			recordExecuteUsage(proc, config, eID, sessionID, taskID, engine.LastRunUsage(), objects.ObjectStatusFailed, err, float64(time.Since(execStart).Microseconds())/1000.0)
			if isExecuteTimeoutError(execCtx, err) {
				timeoutErr := errfmt.Newf("agent execute timed out after %s (execution_id=%s)", config.Timeout, eID).Wrap(err)
				writeExecuteTimeoutStderr(cmd, timeoutErr)
				return timeoutErr
			}
			_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("⚠️  Swarm engine execution failed (execution_id=%s): %v\n", eID, err)))
			return errfmt.Newf("swarm engine execution failed").Wrap(err)
		}

		recordExecuteUsage(proc, config, eID, sessionID, taskID, engine.LastRunUsage(), "success", nil, float64(time.Since(execStart).Microseconds())/1000.0)
		transitionExecuteAgentTask(ctx, cmd, proc, taskID, objects.ObjectStatusPendingVerification)

		logDir := filepath.Join(proc.ProjectRoot(), paths.ProjectDataDir, paths.LogsDir, "agent-execute")
		_ = fileutil.EnsureDir(logDir)
		logPath := filepath.Join(logDir, fmt.Sprintf("%s.log", eID))
		logPayload := fmt.Sprintf("=== Execution Log (%s) ===\nPrompt:\n%s\n\nResult:\n%s\n", eID, prompt, result)
		_ = fileutil.WriteSecureFile(logPath, []byte(logPayload))

		_ = cli.WriteOutput(cmd, []byte(result+"\n"))
		return nil
	})

	cmd.Flags().StringVar(&opts.TaskID, "task-id", "", "Associated task ID (optional)")
	cmd.Flags().StringVar(&opts.Prompt, "prompt", "", "Prompt to execute (optional if task ID provided)")
	cmd.Flags().StringVar(&opts.SystemPrompt, "system-prompt", "", "System prompt (defaults to autonomous coding prompt)")
	cmd.Flags().StringVar(&opts.McpPath, "mcp-path", "", "Path to the MCP server command (product CLI plus mcp serve)")
	if cmd.Flags().Lookup(cli.FlagTimeout) == nil {
		cmd.Flags().Duration(cli.FlagTimeout, 0, "Timeout for LLM generation and execution (0 uses env/config/default)")
	}

	return cmd
}

func formatTaskStepsSection(stepsRaw any) string {
	return agentprompt.FormatTaskStepsPromptSection(stepsRaw, agentprompt.WorkClassDocsEval)
}
