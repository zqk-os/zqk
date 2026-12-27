package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

// launchLLMTimeout bounds one chat turn; local models on modest hardware are slow.
const launchLLMTimeout = 10 * time.Minute

// newLaunchMCPExecutor starts the seat's `zqk mcp serve` tool server. Tests replace it.
var newLaunchMCPExecutor = func(ctx context.Context, mcpPath, workDir string) (swarm.Executor, error) {
	return swarm.NewMCPExecutorAt(ctx, mcpPath, workDir)
}

type launchRunReport struct {
	ExecutionID      string `json:"execution_id"`
	Result           string `json:"result,omitempty"`
	Error            string `json:"error,omitempty"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	HookDenials      int64  `json:"hook_denials"`
	DurationMs       int64  `json:"duration_ms"`
}

func (r launchRunReport) render() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Run %s: %dms, %d prompt + %d completion tokens, %d hook denial(s)\n",
		r.ExecutionID, r.DurationMs, r.PromptTokens, r.CompletionTokens, r.HookDenials)
	if r.Error != "" {
		fmt.Fprintf(&sb, "Error: %s\n", r.Error)
	}
	if r.Result != "" {
		sb.WriteString(r.Result + "\n")
	}
	return sb.String()
}

func launchLLMConfig(cmd *cobra.Command, target ossharness.Target) *llm.Config {
	cfg := &llm.Config{
		Provider:      string(target.Provider),
		BaseURL:       target.APIBaseURL,
		APIKey:        target.APIKey,
		ChatModel:     target.Model,
		Timeout:       launchLLMTimeout,
		TimeoutSource: "agent launch",
	}
	if cmd.Flags().Changed(cli.FlagTimeout) {
		if d, err := cmd.Flags().GetDuration(cli.FlagTimeout); err == nil {
			cfg.ApplyTimeoutOverride(d, llm.TimeoutSourceFlag)
		}
	}
	return cfg
}

func launchSystemPrompt(seat launchSeat) string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`You are the %[1]s seat: an open-source model launched by "%[2]s agent launch" and seated in the %[2]s knowledge kernel as persona %[3]s (account %[4]s).
Work only through the provided tools. The kernel screens every shell command and file write with the same pre-command and pre-edit hooks the other agent hosts use. A tool error that starts with "ALLOWLIST DENY" is a kernel refusal: do not retry the same call; take a compliant path instead.
Never edit files under %[5]s; change kernel objects with the object tools. Do not mark backlog items complete, close issues, push, or merge.
When you finish or hand off, reply with a short status: what changed and what is next.`,
		seat.SeatID, exe, seat.PersonaRef, seat.AccountID, paths.ProcessDir)
}

// setLaunchAgentIdentity exports the seat as the agent id so the spawned MCP server
// acts as the seat account; the returned func restores the previous value.
func setLaunchAgentIdentity(seatID string) (func(), error) {
	env := zqkenv.AgentID()
	prev := env.Get()
	if err := env.Set(seatID); err != nil {
		return func() {}, err
	}
	return func() {
		restore := env.Unset
		if prev != "" {
			restore = func() error { return env.Set(prev) }
		}
		if err := restore(); err != nil {
			logging.LogSwallowedError(err)
		}
	}, nil
}

// resolveLaunchWorkDir keeps the seat's tools and hooks inside the project: the
// agent worktree or current directory when they are within it, else the root.
func resolveLaunchWorkDir(projectRoot string) string {
	if wd := resolveExecuteWorkDir(); wd != "" && fileutil.IsPathWithinDir(wd, projectRoot) {
		return wd
	}
	return projectRoot
}

func runLaunchedModel(
	ctx context.Context,
	cmd *cobra.Command,
	proc *cli.Processor,
	target ossharness.Target,
	seat launchSeat,
	brief ossharness.ResumeBrief,
	handoff string,
	opts launchOptions,
) (launchRunReport, error) {
	root := proc.ProjectRoot()
	eID := fmt.Sprintf("launch-%s-%d", seat.SeatID, time.Now().Unix())
	report := launchRunReport{ExecutionID: eID}
	cfg := launchLLMConfig(cmd, target)
	client := llm.NewClient(ctx, cfg)
	if rc, ok := client.(*llm.ResilientClient); ok {
		rc.SetAllowMockFallback(false)
	}

	restore, err := setLaunchAgentIdentity(seat.SeatID)
	defer restore()
	if err != nil {
		return report, errfmt.Newf("set %s for seat %s", zqkenv.AgentID().Name(), seat.SeatID).Wrap(err)
	}
	workDir := resolveLaunchWorkDir(root)
	mcpPath := paths.MCPServeCommandLine("", root)
	executor, err := newLaunchMCPExecutor(ctx, mcpPath, workDir)
	if err != nil {
		return report, errfmt.Newf("start the seat tool server (%s)", mcpPath).Wrap(err)
	}
	defer func() {
		if closeErr := executor.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	sessionID := zqksession.GetIDFromContext(ctx)
	if sessionID == "" {
		sessionID = eID
	}
	hooks := &launchHooks{
		sec:              procSecurity(proc),
		sp:               proc.Storage(),
		projectRoot:      root,
		workDir:          workDir,
		sessionID:        sessionID,
		seatID:           seat.SeatID,
		personaRef:       seat.PersonaRef,
		maxContinuations: opts.maxContinuations,
	}
	guarded := &launchGuardedExecutor{inner: executor, hooks: hooks}
	engine := swarm.NewEngine(client, guarded, swarm.PreserveToolSchemas, eID).
		WithRunIdentity(sessionID, brief.TaskID).
		RequireSuccessfulToolCalls(1).
		WithExtraSystem(hooks.sessionStartContext(ctx))
	if opts.maxContinuations > 0 {
		engine.VerifyCompletionWith(hooks.continuationVerifier(), opts.maxContinuations)
	}

	emitLaunchStatus(proc, seat, launchStartMessage(seat, target, brief))
	start := time.Now()
	result, runErr := engine.Run(ctx, launchSystemPrompt(seat), handoff)
	usage := engine.LastRunUsage()
	report.Result = strings.TrimSpace(result)
	report.PromptTokens, report.CompletionTokens = usage.PromptTokens, usage.CompletionTokens
	report.HookDenials = guarded.denials.Load()
	report.DurationMs = time.Since(start).Milliseconds()

	status := "success"
	if runErr != nil {
		status = objects.ObjectStatusFailed
		report.Error = runErr.Error()
	}
	recordExecuteUsage(proc, cfg, eID, sessionID, brief.TaskID, usage, status, runErr, float64(time.Since(start).Microseconds())/1000.0)
	emitLaunchStatus(proc, seat, launchEndMessage(seat, report))
	if runErr != nil {
		return report, errfmt.Newf("seat %s run %s failed", seat.SeatID, eID).Wrap(runErr)
	}
	return report, nil
}

func launchStartMessage(seat launchSeat, target ossharness.Target, brief ossharness.ResumeBrief) string {
	msg := fmt.Sprintf("agent launch: %s started on %s via %s (%s)", seat.SeatID, target.Model, target.Provider, target.Endpoint)
	if brief.TaskID != "" {
		msg += "; resuming " + brief.TaskID
	} else if brief.LeadPlanID != "" {
		msg += "; resuming plan " + brief.LeadPlanID
	}
	if brief.ResumeFrom != "" {
		msg += " from " + brief.ResumeFrom
	}
	return msg
}

func launchEndMessage(seat launchSeat, r launchRunReport) string {
	outcome := "finished"
	if r.Error != "" {
		outcome = "failed: " + r.Error
	}
	msg := fmt.Sprintf("agent launch: %s run %s %s (%d tokens, %d hook denials)",
		seat.SeatID, r.ExecutionID, outcome, r.PromptTokens+r.CompletionTokens, r.HookDenials)
	if r.Result != "" {
		msg += "\n" + r.Result
	}
	return msg
}

// emitLaunchStatus posts a mesh_status for the seat; a disabled or missing feed is
// logged, never fatal.
func emitLaunchStatus(proc *cli.Processor, seat launchSeat, message string) {
	_, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: proc.ProjectRoot(),
		Message:     message,
		AgentID:     seat.SeatID,
		PersonaRef:  seat.PersonaRef,
		Sender:      agentfeed.FeedSenderMeshStatus,
		EventType:   agentfeed.FeedEventTypeMeshStatus,
		SelfACK:     true,
	})
	if err != nil {
		logging.FluentEvent(proc.Logger()).Warn("agent launch could not emit feed status").
			String("seat", seat.SeatID).
			WithError(err).
			Log()
	}
}
