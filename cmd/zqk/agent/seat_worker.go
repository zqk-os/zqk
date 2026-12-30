package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqksession"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	seatWorkerOutputFieldStatus = "status"
	seatWorkerOutputStatusOK    = "ok"
	orchestratePlanDirective    = agentfeed.OrchestratePlanPrefix
	// seatWorkerMaxEventAttempts caps AgentX retries for one ATK (or one feed
	// event when the steer has no ATK). A reminted AFE for the same ATK must
	// not reset the budget.
	seatWorkerMaxEventAttempts = 3
	// seatWorkerAgentXRunTimeout bounds one cognitive run independently of the
	// 24-hour daemon lifetime. Without it, maxSteps × per-request LLM timeout
	// can let one event monopolize a seat for hours and starve its inbox.
	seatWorkerAgentXRunTimeout = 10 * time.Minute
	// planOrchSubmitCooldown avoids stacking agent-orchestrate jobs when the
	// coordinator remints ORCHESTRATE_PLAN on an empty inbox.
	planOrchSubmitCooldown = 45 * time.Minute
)

// Night-duty / CAP steers name the ATK to claim; AgentX must load that object
// rather than improvising from the short wake text alone.
var seatWorkerATKIDPattern = regexp.MustCompile(`\bATK-[0-9]+-[0-9a-fA-F]+\b`)

type seatWorkerPromptBundle struct {
	System           string
	User             string
	CognitionPersona string
	TaskID           string
	MaxSteps         int
	WorkClass        agentprompt.WorkClass
	ExecRoot         string
}

type seatWorkerPriorityProbe func(context.Context) (string, error)

func resolveSeatWorkerPriority(ctx context.Context, inboxCount int, probe seatWorkerPriorityProbe) (string, error) {
	if inboxCount == 0 || probe == nil {
		return "", nil
	}
	return probe(ctx)
}

// NewSeatWorkerCmd creates zqk agent seat-worker.
func NewSeatWorkerCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentSeatWorkerCommandBuilder()
	cmd.RunE = runAgentSeatWorker
	return cmd
}

type seatWorkerRunConfig struct {
	root            string
	agentID         string
	personaRef      string
	replyTo         string
	pollSec         int
	once            bool
	executeNonComms bool
	workerSessionID string
	logger          logging.Logger
	sp              storage.ObjectStorageProvider
	secCtx          *pkgctx.SecurityContext
}

func validateSeatWorkerStartupRoot() error {
	if envRoot := zqkenv.ProjectRoot().Get(); envRoot != "" && paths.IsManagedAgentWorktreePath(envRoot) {
		return errfmt.Errorf("seat-worker cannot run with ZQK_PROJECT_ROOT set to agent worktree %s without seated kernel configuration", envRoot)
	}
	resolvedRoot := paths.ResolveProjectRoot(".")
	if resolvedRoot == "" {
		return errfmt.Errorf("project root not found")
	}
	if paths.IsManagedAgentWorktreePath(resolvedRoot) {
		return errfmt.Errorf("seat-worker cannot run with project root inside agent worktree %s", resolvedRoot)
	}
	return nil
}

func parseSeatWorkerRunConfig(cmd *cobra.Command, proc *cli.Processor) (*seatWorkerRunConfig, string, error) {
	root := proc.ProjectRoot()
	if root == "" {
		return nil, "", errfmt.Errorf("project root not found")
	}
	if paths.IsManagedAgentWorktreePath(root) {
		return nil, "", errfmt.Errorf("seat-worker cannot run with project root inside agent worktree %s", root)
	}
	var flags clipkg.FlagBag
	agentID := strings.TrimSpace(flags.String(cmd, "agent-id"))
	personaRef := strings.TrimSpace(flags.String(cmd, "persona-ref"))
	replyTo := strings.TrimSpace(flags.String(cmd, "reply-to-agent-id"))
	pollSec := flags.Int(cmd, "poll-seconds")
	once := flags.Bool(cmd, "once")
	executeNonComms := flags.Bool(cmd, "execute-non-comms")
	if err := flags.Err(); err != nil {
		return nil, "", err
	}
	if agentID == "" {
		return nil, "", errfmt.Errorf("--agent-id is required")
	}
	if personaRef == "" {
		personaRef = objects.ConstPersonaDefaultOperator
	}
	if pollSec <= 0 {
		pollSec = 5
	}

	secCtx := proc.SecurityContext()
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	accountID := strings.TrimSpace(secCtx.AccountID)
	if accountID == "" {
		accountID = pkgctx.SystemAccountID
	}

	return &seatWorkerRunConfig{
		root:            root,
		agentID:         agentID,
		personaRef:      personaRef,
		replyTo:         replyTo,
		pollSec:         pollSec,
		once:            once,
		executeNonComms: executeNonComms,
		logger:          logging.GetLoggerFromProfile(proc.Context().Profile),
		sp:              proc.Storage(),
		secCtx:          secCtx,
	}, accountID, nil
}

func runAgentSeatWorker(cmd *cobra.Command, _ []string) error {
	if err := validateSeatWorkerStartupRoot(); err != nil {
		return err
	}
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) (runErr error) {
		cfg, accountID, err := parseSeatWorkerRunConfig(cmd, proc)
		if err != nil {
			return err
		}

		// One fresh zqk_session per worker process.
		llmCfg := llm.DefaultConfig(cmd.Context())
		parentSessionID := zqksession.GetIDFromContext(cmd.Context())
		sessionEnded := false
		var sessionEndErr error
		endWorkerSession := func(status string) {
			if sessionEnded || cfg.workerSessionID == "" || cfg.sp == nil {
				return
			}
			sessionEnded = true
			if endErr := endSeatWorkerSession(cmd.Context(), cfg.root, cfg.workerSessionID, status, accountID, cfg.sp); endErr != nil {
				sessionEndErr = endErr
				logging.Fluent(cfg.logger).Error("seat-worker session end failed", sessionEndErr).
					String(objects.FieldKeySessionID, cfg.workerSessionID).
					Log()
			}
		}
		defer func() {
			if sessionEndErr != nil {
				runErr = errors.Join(runErr, sessionEndErr)
			}
		}()
		if cfg.sp != nil {
			sid, sessErr := zqksession.StartWorkerSession(cmd.Context(), zqksession.WorkerSessionInput{
				ProjectRoot:     cfg.root,
				AccountID:       accountID,
				Title:           "seat-worker " + seatWorkerLane(cfg.personaRef, cfg.agentID),
				ParentSessionID: parentSessionID,
				AgentID:         cfg.agentID,
				PersonaRef:      cfg.personaRef,
				ExecutorType:    zqksession.ExecutorTypeAgentX,
				Provider:        llmCfg.Provider,
				ModelID:         llmCfg.ChatModel,
			}, cfg.sp)
			if sessErr != nil {
				return errfmt.Errorf("start worker session: %w", sessErr)
			}
			cfg.workerSessionID = sid
		}
		defer endWorkerSession(zqksession.StatusCompleted)

		logging.Fluent(cfg.logger).Info("seat-worker starting").
			String("agent_id", cfg.agentID).
			String("persona_ref", cfg.personaRef).
			String(objects.FieldKeySessionID, cfg.workerSessionID).
			String(objects.FieldKeyProvider, llmCfg.Provider).
			String(objects.FieldKeyModelID, llmCfg.ChatModel).
			Bool("once", cfg.once).
			Bool("execute_non_comms", cfg.executeNonComms).
			Log()

		// CAP seat hourglass: register liveness; clear on exit (miss → mesh wake).
		if armErr := agentclaim.ArmSeatHeartbeat(cfg.root, cfg.agentID, agentclaim.DefaultSeatHeartbeatCadence); armErr != nil {
			logging.Fluent(cfg.logger).Warn("seat-worker seat heartbeat arm failed").
				WithError(errfmt.Newf("arm seat heartbeat").Wrap(armErr)).
				Log()
		}
		defer func() {
			if clearErr := agentclaim.ClearSeatHeartbeat(cfg.root, cfg.agentID); clearErr != nil {
				logging.Fluent(cfg.logger).Warn("seat-worker seat heartbeat clear failed").
					WithError(errfmt.Newf("clear seat heartbeat").Wrap(clearErr)).
					Log()
			}
		}()

		if cfg.once {
			payload, passErr := cfg.runOnce(cmd.Context())
			if passErr != nil {
				endWorkerSession(zqksession.StatusError)
				return passErr
			}
			return cli.FormatOutput(cmd, payload)
		}

		return cfg.runPollLoop(cmd.Context())
	})(cmd, nil)
}

func (c *seatWorkerRunConfig) runPollLoop(ctx context.Context) error {
	pollInterval := time.Duration(c.pollSec) * time.Second
	pollTimer := time.NewTimer(pollInterval)
	defer pollTimer.Stop()
	for {
		if _, err := c.runOnce(ctx); err != nil {
			logging.Fluent(c.logger).Warn("seat-worker pass failed").WithError(errfmt.Newf("pass").Wrap(err)).Log()
		}
		if !pollTimer.Stop() {
			select {
			case <-pollTimer.C:
			default:
			}
		}
		pollTimer.Reset(pollInterval)
		select {
		case <-ctx.Done():
			return nil
		case <-pollTimer.C:
		}
	}
}

func (c *seatWorkerRunConfig) runOnce(ctx context.Context) (map[string]any, error) {
	if renewErr := agentclaim.RenewSeatHeartbeat(c.root, c.agentID); renewErr != nil {
		logging.Fluent(c.logger).Warn("seat-worker seat heartbeat renew failed").
			WithError(errfmt.Newf("renew seat heartbeat").Wrap(renewErr)).
			Log()
	}
	snap, err := agentfeed.LoadCorrespondence(c.root, agentfeed.Seat{
		AgentID:    c.agentID,
		PersonaRef: c.personaRef,
	}, 100)
	if err != nil {
		return nil, errfmt.Errorf("load correspondence: %w", err)
	}
	inboxCount := len(snap.InboxUnacked)
	if inboxCount == 0 {
		return c.runEmptyInboxPass(ctx)
	}
	return c.runPopulatedInboxPass(ctx, inboxCount)
}

func (c *seatWorkerRunConfig) runEmptyInboxPass(ctx context.Context) (map[string]any, error) {
	dispatch := map[string]any{}
	if c.executeNonComms && agentfeed.IsCoordinatorDutySeat(c.root, c.agentID, c.personaRef) {
		if d, dErr := dispatchLeadPlanFromWhatsNext(ctx, c.logger, c.sp, c.root, c.agentID, c.personaRef); dErr != nil {
			logging.Fluent(c.logger).Warn("seat-worker lead-plan dispatch failed").
				WithError(errfmt.Newf("dispatch").Wrap(dErr)).
				Log()
		} else if d.EventID != "" || d.Skipped != "" || d.FillKind != "" {
			dispatch["lead_plan_event_id"] = d.EventID
			dispatch["lead_plan_skipped"] = d.Skipped
			dispatch["fill_kind"] = d.FillKind
			dispatch["fill_command"] = d.FillHint
			dispatch["fill_submitted"] = d.FillSubmitted
		}
	}
	alivePath, writeErr := agentfeed.WriteSeatWorkerAlive(c.root, c.agentID, c.workerSessionID, time.Time{})
	if writeErr != nil {
		return nil, writeErr
	}
	out := map[string]any{
		seatWorkerOutputFieldStatus: seatWorkerOutputStatusOK,
		objects.FieldKeyAgentID:     c.agentID,
		objects.FieldKeySessionID:   c.workerSessionID,
		"alive_path":                alivePath,
		"inbox":                     0,
	}
	for k, v := range dispatch {
		if s, ok := v.(string); ok && s != "" {
			out[k] = v
		}
	}
	return out, nil
}

func (c *seatWorkerRunConfig) runPopulatedInboxPass(ctx context.Context, inboxCount int) (map[string]any, error) {
	priorityID, probeErr := resolveSeatWorkerPriority(ctx, inboxCount, func(ctx context.Context) (string, error) {
		if c.sp == nil {
			return "", nil
		}
		out, err := whatsnext.Execute(ctx, c.sp, c.root, &whatsnext.QueryRequest{
			SkipMeasure: true,
			PersonaID:   c.personaRef,
			AgentID:     c.agentID,
		})
		if err != nil {
			return "", err
		}
		if out == nil || out.PriorityPlan == nil {
			return "", nil
		}
		return out.PriorityPlan.ID, nil
	})
	if probeErr != nil {
		logging.Fluent(c.logger).Warn("whats-next probe failed").
			WithError(errfmt.Newf("whats-next").Wrap(probeErr)).
			Log()
	}

	opts := agentfeed.SeatWorkerOptions{
		ProjectRoot:    c.root,
		AgentID:        c.agentID,
		PersonaRef:     c.personaRef,
		ReplyToAgentID: c.replyTo,
		SessionID:      c.workerSessionID,
		PriorityID:     priorityID,
		InboxCount:     inboxCount,
	}
	// Named-ATK hourglasses run even when --execute-non-comms is off.
	opts.OnNamedATK = func(ctx context.Context, item agentfeed.CorrespondenceItem, body string) error {
		return handleNonCommsWithAgentX(ctx, c.logger, c.sp, c.secCtx, c.root, c.agentID, c.personaRef, c.workerSessionID, item, body)
	}
	if c.executeNonComms {
		opts.OnNonComms = func(ctx context.Context, item agentfeed.CorrespondenceItem, body string) error {
			return handleNonCommsWithAgentX(ctx, c.logger, c.sp, c.secCtx, c.root, c.agentID, c.personaRef, c.workerSessionID, item, body)
		}
	}

	res, err := agentfeed.ProcessSeatInbox(ctx, opts)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		seatWorkerOutputFieldStatus: seatWorkerOutputStatusOK,
		objects.FieldKeyAgentID:     c.agentID,
		objects.FieldKeySessionID:   c.workerSessionID,
		"processed_comms":           res.ProcessedCOMMS,
		objects.FieldKeySkipped:     res.Skipped,
		"non_comms_event_ids":       res.NonComms,
		"event_ids":                 res.EventIDs,
		"alive_path":                res.AlivePath,
		"priority_id":               priorityID,
		"inbox":                     inboxCount,
	}
	if len(res.Errors) > 0 {
		payload["errors"] = res.Errors
	}
	logging.Fluent(c.logger).Info("seat-worker pass").
		Int("processed_comms", res.ProcessedCOMMS).
		Int("skipped", res.Skipped).
		Int("non_comms", len(res.NonComms)).
		Int("inbox", inboxCount).
		Log()
	return payload, nil
}

// endSeatWorkerSession ends a seat-worker session and returns the update error
// when the stored session could not be moved to status.
func endSeatWorkerSession(ctx context.Context, root, sessionID, status, accountID string, sp storage.ObjectStorageProvider) error {
	if err := zqksession.End(ctx, root, sessionID, status, accountID, sp); err != nil {
		return errfmt.Errorf("end seat-worker session: %w", err)
	}
	return nil
}

// seatWorkerMCPServePath resolves the branded product CLI plus `mcp serve`.
// Running-binary preference lives in paths.ResolveProductCLI so tool prefixes
// stay on the same executable without assuming bin/zqk or a zqk-mcp sidecar.
func seatWorkerMCPServePath(root string) string {
	return paths.MCPServeCommandLine("", root)
}

// handleNonCommsWithAgentX peer-acks the steer then runs a bounded swarm.Engine pass
// on the feed body (non-COMMS path).
//
// Cognition uses the ATK assignee persona when the steer names an ATK; mesh ack
// permanently keeps the seat persona so feed identity and task expertise remain
// distinct when night-duty assigns coder work to PER-ORCH-* seats.
func handleNonCommsWithAgentX(
	ctx context.Context,
	logger logging.Logger,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	root, agentID, personaRef, sessionID string,
	item agentfeed.CorrespondenceItem,
	body string,
) error {
	if planID, ok, err := parseOrchestratePlanDirective(body); ok {
		return handleOrchestratePlanDirective(ctx, sp, secCtx, root, agentID, personaRef, sessionID, item, planID, err)
	}

	taskID := extractATKIDFromSteer(body)
	if taskID == "" {
		return ackSeatWorkerSkip(root, agentID, personaRef, sessionID, item.EventID,
			"refuse cold AgentX: steer has no ATK")
	}

	// Occupancy before cognition — in_progress without claimed_by is not exclusive work.
	if sp != nil && strings.TrimSpace(agentID) != "" {
		claimRes, claimErr := agentclaim.TryClaim(ctx, sp, secCtx, taskID, agentID, agentclaim.ClaimOptions{
			ProjectRoot:    root,
			HourglassOn:    true,
			CheckinCadence: agentclaim.DefaultCheckinCadence,
		})
		if claimErr != nil {
			return ackSeatWorkerSkip(root, agentID, personaRef, sessionID, item.EventID,
				fmt.Sprintf("refuse AgentX: claim %s failed (%s): %v", taskID, claimRes.Reason, claimErr))
		}
		logging.Fluent(logger).Info("seat-worker claimed ATK").
			String("task_id", taskID).
			String(objects.FieldKeyClaimedBy, claimRes.ClaimedBy).
			String("reason", claimRes.Reason).
			Log()
	}

	attemptKey := agentfeed.SeatAttemptKey(item.EventID, taskID)
	if n := agentfeed.SeatEventAttemptCount(root, agentID, attemptKey); n >= seatWorkerMaxEventAttempts {
		parked := fmt.Sprintf("SEAT_WORKER_FAILED %s — already at %d attempts for %s; not re-run", item.EventID, n, attemptKey)
		if _, err := agentfeed.AppendPeerAckWithSession(root, agentID, personaRef, sessionID, item.EventID, parked); err != nil {
			return errfmt.Errorf("non-comms exhausted ack: %w", err)
		}
		logging.Fluent(logger).Warn("seat-worker AgentX event parked").
			String("event_id", item.EventID).
			Int("attempts", n).
			Log()
		return nil
	}

	execRoot, err := resolveAgentXExecRoot(ctx, logger, sp, secCtx, root, item.EventID, taskID, body)
	if err != nil {
		return err
	}

	runCtx, cancelRun := context.WithTimeout(ctx, seatWorkerAgentXRunTimeout)
	defer cancelRun()

	prompts, err := buildSeatWorkerAgentXPrompts(runCtx, logger, sp, secCtx, execRoot, agentID, personaRef, item.EventID, body)
	if err != nil {
		if isPreparedContextRefusal(err) {
			return ackSeatWorkerSkip(root, agentID, personaRef, sessionID, item.EventID,
				"refuse cold AgentX: "+err.Error())
		}
		return errfmt.Errorf("non-comms AgentX prompt: %w", err)
	}

	engineID := seatWorkerEngineIDWithRoot(root, personaRef, agentID)
	writtenFiles, runErr := executeAgentXEngine(runCtx, logger, root, execRoot, sessionID, engineID, item, prompts)
	if runErr != nil {
		return handleAgentXRunFailure(ctx, logger, root, agentID, personaRef, sessionID, engineID, attemptKey, item, writtenFiles, runErr)
	}

	if err := agentfeed.ClearSeatEventAttempts(root, agentID, attemptKey); err != nil {
		logging.Fluent(logger).Warn("seat-worker attempt ledger clear failed").
			String("event_id", item.EventID).
			WithError(errfmt.Newf("ledger").Wrap(err)).
			Log()
	}
	summary := fmt.Sprintf("SEAT_WORKER_RECEIVED %s — AgentX", item.EventID)
	if _, err := agentfeed.AppendPeerAckWithSession(root, agentID, personaRef, sessionID, item.EventID, summary); err != nil {
		return errfmt.Errorf("non-comms ack: %w", err)
	}
	logging.Fluent(logger).Info("seat-worker AgentX finished").
		String("event_id", item.EventID).
		String("engine_id", engineID).
		String("task_id", prompts.TaskID).
		Log()
	return nil
}

func handleOrchestratePlanDirective(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	root, agentID, personaRef, sessionID string,
	item agentfeed.CorrespondenceItem,
	planID string,
	parseErr error,
) error {
	if parseErr != nil {
		// Permanent parse failure must peer_ack+park or CAP ATTNs stay
		// skipped forever behind inboxHasOrch (ProcessSeatInbox).
		return ackSeatWorkerSkip(root, agentID, personaRef, sessionID, item.EventID, parseErr.Error())
	}
	result, submitErr := triggerPlanOrchestration(ctx, sp, secCtx, root, planID)
	writeSeatWorkerResult(root, seatWorkerEngineIDWithRoot(root, personaRef, agentID), result)
	if submitErr != nil {
		if strings.Contains(submitErr.Error(), "orchestrator can only operate on active or in_progress priority plans") {
			return ackSeatWorkerSkip(root, agentID, personaRef, sessionID, item.EventID, submitErr.Error())
		}
		return submitErr
	}
	kind := "SEAT_WORKER_ORCHESTRATE_SUBMITTED"
	if strings.HasPrefix(result, "no_live_atk") || strings.HasPrefix(result, "already_submitted") {
		kind = "SEAT_WORKER_ORCHESTRATE_SKIPPED"
	}
	summary := fmt.Sprintf("%s %s — %s", kind, item.EventID, planID)
	if _, err := agentfeed.AppendPeerAckWithSession(root, agentID, personaRef, sessionID, item.EventID, summary); err != nil {
		return errfmt.Errorf("orchestration ack: %w", err)
	}
	return nil
}

func resolveAgentXExecRoot(
	ctx context.Context,
	logger logging.Logger,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	root, eventID, taskID, body string,
) (string, error) {
	// Coding ATKs isolate into a git worktree. Docs-eval ATKs run on the main
	// project root so documentation and evaluation artifacts remain accessible.
	workClass := agentprompt.ClassifyWorkClass(body)
	if sp != nil {
		if task, readErr := sp.Read(ctx, secCtx, taskID); readErr == nil {
			desc := objects.GetString(task, objects.FieldKeyDescription)
			title := objects.GetString(task, objects.FieldKeyTitle)
			workClass = agentprompt.ClassifyWorkClass(body, desc, title)
		}
	}
	if workClass.IsDocsEval() {
		logging.Fluent(logger).Info("seat-worker AgentX using project root").
			String("event_id", eventID).
			String("task_id", taskID).
			String("work_class", string(workClass)).
			Log()
		return root, nil
	}
	wt, wtErr := ensureOrchestrationWorktree(ctx, root, taskID)
	if wtErr != nil {
		return "", errfmt.Errorf("isolate ATK worktree: %w", wtErr)
	}
	if seedErr := seedAgentWorktreeRuntime(root, wt); seedErr != nil {
		return "", errfmt.Errorf("seed ATK worktree: %w", seedErr)
	}
	return wt, nil
}

func executeAgentXEngine(
	runCtx context.Context,
	logger logging.Logger,
	root, execRoot, sessionID, engineID string,
	item agentfeed.CorrespondenceItem,
	prompts seatWorkerPromptBundle,
) ([]string, error) {
	mcpPath := seatWorkerMCPServePath(root)
	executor, err := swarm.NewMCPExecutorAt(runCtx, mcpPath, execRoot)
	if err != nil {
		return nil, errfmt.Errorf("non-comms AgentX mcp: %w", err)
	}
	defer executor.Close()

	config := llm.DefaultConfig(runCtx)
	if llm.IsCodeDraftModel(config.ChatModel) && config.Temperature == nil {
		zero := 0.0
		config.Temperature = &zero
	}
	client := llm.NewClient(runCtx, config)
	// Count alone is too weak: live seats "completed" after system_status /
	// object_list. Coding ATKs require a successful write_code or write_file,
	// and the toolchain adapter must accept those writes (Go: vet + test).
	var writtenFiles []string
	engine := swarm.NewEngine(client, executor, swarm.PreserveToolSchemas, engineID).
		WithRunIdentity(sessionID, prompts.TaskID).
		WithMaxSteps(prompts.MaxSteps).
		RequireSuccessfulToolCalls(1).
		RequireAnySuccessfulTools(swarm.MutationEvidenceTools()...).
		VerifyCompletionWith(func(ctx context.Context, history []swarm.ToolCallRecord) (string, error) {
			if prompts.WorkClass.IsDocsEval() {
				// Docs-eval tasks write evaluation JSONL or markdown documents, not source code.
				return "", nil
			}
			writtenFiles = seatWorkerCompletionGate.WrittenFiles(history, execRoot)
			return verifyWorkAsCompletion(ctx, execRoot, history)
		}, seatWorkerMaxRepairs)
	if swarm.ApplyCodeDraftHarness(engine, config.ChatModel) {
		logging.Fluent(logger).Warn("seat-worker using code-draft harness (write-only tools)").
			String(objects.FieldKeyModelID, config.ChatModel).
			Log()
	}

	logging.Fluent(logger).Info("seat-worker AgentX starting").
		String("event_id", item.EventID).
		String("engine_id", engineID).
		String(objects.FieldKeySessionID, sessionID).
		String("task_id", prompts.TaskID).
		String("cognition_persona", prompts.CognitionPersona).
		String(objects.FieldKeyModelID, config.ChatModel).
		Log()

	result, runErr := engine.Run(runCtx, prompts.System, prompts.User)
	writeSeatWorkerResult(root, engineID, result)
	if runErr == nil && llm.IsMockFallback(result) {
		runErr = errfmt.Errorf("AgentX unavailable: %s", result)
	}
	return writtenFiles, runErr
}

func handleAgentXRunFailure(
	ctx context.Context,
	logger logging.Logger,
	root, agentID, personaRef, sessionID, engineID, attemptKey string,
	item agentfeed.CorrespondenceItem,
	writtenFiles []string,
	runErr error,
) error {
	attempts, ledgerErr := agentfeed.RecordSeatEventAttempt(root, agentID, attemptKey)
	if ledgerErr != nil {
		logging.Fluent(logger).Warn("seat-worker attempt ledger failed").
			String("event_id", item.EventID).
			WithError(errfmt.Newf("ledger").Wrap(ledgerErr)).
			Log()
		return errfmt.Errorf("non-comms AgentX run: %w", runErr)
	}
	if attempts < seatWorkerMaxEventAttempts {
		return errfmt.Errorf("non-comms AgentX run (attempt %d/%d): %w", attempts, seatWorkerMaxEventAttempts, runErr)
	}
	// The run is being abandoned, so its half-finished code must not stay in
	// the tree for the next agent or human to trip over.
	if len(writtenFiles) > 0 {
		if revertErr := revertSeatWrites(ctx, root, writtenFiles); revertErr != nil {
			logging.Fluent(logger).Warn("seat-worker revert failed").
				String("event_id", item.EventID).
				WithError(errfmt.Newf("revert").Wrap(revertErr)).
				Log()
		} else {
			logging.Fluent(logger).Info("seat-worker reverted rejected writes").
				String("event_id", item.EventID).
				Int("files", len(writtenFiles)).
				Log()
		}
	}
	parked := fmt.Sprintf("SEAT_WORKER_FAILED %s — AgentX gave up after %d attempts: %v", item.EventID, attempts, runErr)
	if _, err := agentfeed.AppendPeerAckWithSession(root, agentID, personaRef, sessionID, item.EventID, parked); err != nil {
		return errfmt.Errorf("non-comms failure ack: %w", err)
	}
	logging.Fluent(logger).Warn("seat-worker AgentX event parked").
		String("event_id", item.EventID).
		String("engine_id", engineID).
		Int("attempts", attempts).
		WithError(errfmt.Newf("run").Wrap(runErr)).
		Log()
	return nil
}

func extractATKIDFromSteer(body string) string {
	if id := agentfeed.NamedATKID(body); id != "" {
		return id
	}
	return seatWorkerATKIDPattern.FindString(body)
}

func ackSeatWorkerSkip(root, agentID, personaRef, sessionID, eventID, reason string) error {
	summary := fmt.Sprintf("SEAT_WORKER_SKIPPED %s — %s", eventID, reason)
	if _, err := agentfeed.AppendPeerAckWithSession(root, agentID, personaRef, sessionID, eventID, summary); err != nil {
		return errfmt.Errorf("seat-worker skip ack: %w", err)
	}
	return nil
}

// seatWorkerWorkClass classifies AgentX cognition/exec-root from steer + ATK text.
func seatWorkerWorkClass(steerBody string) agentprompt.WorkClass {
	return agentprompt.ClassifyWorkClass(steerBody)
}

func buildSeatWorkerAgentXPrompts(
	ctx context.Context,
	logger logging.Logger,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	root, agentID, seatPersona, eventID, body string,
) (seatWorkerPromptBundle, error) {
	out := seatWorkerPromptBundle{CognitionPersona: strings.TrimSpace(seatPersona)}
	steer := strings.TrimSpace(body)
	taskID := extractATKIDFromSteer(steer)
	out.TaskID = taskID
	if taskID == "" {
		return out, errPreparedContextRequired
	}

	prepared, err := AssemblePreparedContext(ctx, secCtx, sp, PreparedContextInput{
		TaskID:      taskID,
		Persona:     out.CognitionPersona,
		ProjectRoot: root,
		Depth:       1,
		IncludeTDD:  true, // AssemblePreparedContext clears TDD for docs_eval
	})
	if err != nil {
		return out, err
	}
	if prepared.Persona != "" {
		out.CognitionPersona = prepared.Persona
	}
	if out.CognitionPersona == "" {
		out.CognitionPersona = strings.TrimSpace(seatPersona)
	}

	workClass := agentprompt.ClassifyWorkClass(steer, prepared.Title, prepared.Prompt)
	out.WorkClass = workClass
	out.ExecRoot = root
	systemPrompt, err := swarm.RenderSystemPromptWithStorage(ctx, sp, secCtx, swarm.SwarmWorkerSystemData{
		WorkerID:     agentID,
		Capabilities: workClass.PromptCapabilities(),
		WorkClass:    string(workClass),
	})
	if err != nil {
		return out, err
	}
	out.System = systemPrompt
	clippedSteer := clipSeatWorkerPromptPart(steer, seatWorkerSteerCap, "STEER", workClass)
	clippedPrepared := clipSeatWorkerPromptPart(prepared.Prompt, seatWorkerPreparedPromptCap, "PREPARED CONTEXT", workClass)
	out.User = fmt.Sprintf(
		"Seat %s / feed event %s\nwork_class=%s\nSteer:\n%s\n\n## Prepared kernel context\n%s\n\nRequired: work this ATK from the prepared context; do not invent tools absent from Available Tools; when finished, summarize with NO further tool calls.",
		agentID, eventID, workClass, clippedSteer, clippedPrepared,
	)
	if logger != nil {
		logging.Fluent(logger).Info("seat-worker prepared context").
			String("task_id", taskID).
			String("cognition_persona", out.CognitionPersona).
			Int("dependency_count", prepared.DependencyCount).
			Int("steer_bytes", len(steer)).
			Int("prepared_bytes", len(prepared.Prompt)).
			Int("user_prompt_bytes", len(out.User)).
			Log()
	}
	out.MaxSteps = 30
	if stepsRaw, ok := prepared.Task["task_steps"].([]any); ok && len(stepsRaw) > 0 {
		out.MaxSteps = 20 + (len(stepsRaw) * 15)
	}
	if effort, ok := prepared.Task["estimated_effort"].(string); ok {
		if strings.Contains(effort, "d") {
			out.MaxSteps += 20
		}
	}
	if out.MaxSteps > 150 {
		out.MaxSteps = 150
	}

	return out, nil
}

func dispatchLeadPlanFromWhatsNext(ctx context.Context, logger logging.Logger, sp storage.ObjectStorageProvider, root, agentID, _ string) (leadPlanDispatch, error) {
	if sp == nil {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "no_storage"}}, nil
	}
	// Unfiltered Gantt lead — OPERATOR columns must not hide plan primaries,
	// and core must not enumerate PER-ORCH-* IDs.
	out, err := whatsnext.Execute(ctx, sp, root, &whatsnext.QueryRequest{
		SkipMeasure:       true,
		SkipPersonaFilter: true,
		AgentID:           agentID,
	})
	if err != nil {
		return leadPlanDispatch{}, err
	}
	if out == nil || out.PriorityPlan == nil || strings.TrimSpace(out.PriorityPlan.ID) == "" {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "no_lead_plan"}}, nil
	}
	if out.PriorityPlan.Status != objects.ObjectStatusActive && out.PriorityPlan.Status != objects.ObjectStatusInProgress {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "plan_status_not_executable"}}, nil
	}
	planned := 0
	if out.BacklogCountsByStatus != nil {
		planned = out.BacklogCountsByStatus["planned"]
	}
	if planned <= 0 {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "no_planned"}}, nil
	}
	sec := pkgctx.GetSecurityContext(ctx)
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}
	if tasks, listErr := listOrchestrationTasksForPlan(ctx, sp, sec, out.PriorityPlan.ID); listErr == nil {
		if reason := orchDispatchSkipReason(tasks); reason != "" {
			d := leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: reason}}
			if reason == "no_live_atk" {
				fill := out.FillItem
				if fill == nil {
					fill = whatsnext.CompileFillItem(out.KernelAmbience)
				}
				if fill != nil {
					d.FillKind = fill.Kind
					d.FillHint = fill.CommandHint
					submitted, subErr := submitKernelFill(ctx, root, fill)
					if subErr != nil {
						if logger != nil {
							logging.Fluent(logger).Warn("seat-worker kernel fill submit failed").
								WithError(errfmt.Newf("fill").Wrap(subErr)).
								Log()
						}
					} else {
						d.FillSubmitted = submitted
					}
				}
			}
			return d, nil
		}
	}
	planObj, readErr := sp.Read(ctx, sec, out.PriorityPlan.ID)
	if readErr != nil {
		return leadPlanDispatch{}, readErr
	}
	if kind, _ := planObj[objects.FieldKeyKind].(string); kind == objects.KindPriorityPlan {
		st, _ := planObj[objects.FieldKeyStatus].(string)
		if st != objects.ObjectStatusActive && st != objects.ObjectStatusInProgress {
			return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "plan_status_not_executable"}}, nil
		}
	}
	persona := agentfeed.FirstPersonaRef(planObj)
	if persona == "" {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "no_plan_persona"}}, nil
	}
	seat := agentfeed.WorkerSeatForPersona(root, persona)
	if seat == "" {
		return leadPlanDispatch{DispatchOrchestratePlanResult: agentfeed.DispatchOrchestratePlanResult{Skipped: "no_worker_seat"}}, nil
	}
	res, dispErr := agentfeed.DispatchOrchestratePlan(agentfeed.DispatchOrchestratePlanInput{
		ProjectRoot: root,
		FromAgentID: agentID,
		ToAgentID:   seat,
		PlanID:      out.PriorityPlan.ID,
		Extra:       "self-serve whats-next; do not remint",
	})
	if dispErr != nil {
		return leadPlanDispatch{DispatchOrchestratePlanResult: res}, dispErr
	}
	if logger != nil && res.EventID != "" {
		logging.Fluent(logger).Info("seat-worker dispatched ORCHESTRATE_PLAN").
			String("plan_id", out.PriorityPlan.ID).
			String("to_agent_id", seat).
			String("event_id", res.EventID).
			Log()
	}
	return leadPlanDispatch{DispatchOrchestratePlanResult: res}, nil
}

func parseOrchestratePlanDirective(body string) (string, bool, error) {
	firstLine := strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
	if !strings.HasPrefix(firstLine, orchestratePlanDirective) {
		return "", false, nil
	}
	// CAP steers put prose on the same line ("ORCHESTRATE_PLAN PRI-… CAP …").
	// Taking the whole remainder made validPlanDirectiveID fail, OnNonComms
	// returned without peer_ack, and inboxHasOrch starved every later ATTN
	// (hourglass peer_ack timeouts). First whitespace field is the plan id.
	// Orchestrate plan directive: CAP same-line suffix starvation prevention
	rest := strings.TrimSpace(strings.TrimPrefix(firstLine, orchestratePlanDirective))
	planID := rest
	if field, _, ok := strings.Cut(rest, " "); ok {
		planID = strings.TrimSpace(field)
	}
	planID = strings.TrimRight(planID, ":,;")
	if !validPlanDirectiveID(planID) {
		return "", true, errfmt.Errorf("invalid ORCHESTRATE_PLAN id %q", planID)
	}
	return planID, true, nil
}

func validPlanDirectiveID(planID string) bool {
	if !strings.HasPrefix(planID, "PRI-") {
		return false
	}
	for _, char := range planID {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '-' {
			return false
		}
	}
	return true
}

func triggerPlanOrchestration(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, root, planID string) (string, error) {
	if sp == nil && root != "" {
		if cached, cErr := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, root); cErr == nil && cached != nil {
			sp = cached
		}
	}
	if sp != nil {
		if secCtx == nil {
			secCtx = pkgctx.NewSystemSecurityContext()
		}
		if planObj, err := sp.Read(ctx, secCtx, planID); err == nil && planObj != nil {
			kind, _ := planObj[objects.FieldKeyKind].(string)
			if kind == objects.KindPriorityPlan {
				st, _ := planObj[objects.FieldKeyStatus].(string)
				if st != objects.ObjectStatusActive && st != objects.ObjectStatusInProgress {
					return "", errfmt.Errorf("orchestrator can only operate on active or in_progress priority plans (got '%s')", st)
				}
			}
		}
	}
	if skip, msg := recentPlanOrchSubmit(root, planID); skip {
		return msg, nil
	}
	// Explicit ORCHESTRATE_PLAN must run even when the plan surface is
	// terminal-only. Per-item orch skips implemented ATKs and mints
	// replacements for error debris instead of reusing dead IDs.
	// Idle auto-dispatch is gated separately in dispatchLeadPlanFromWhatsNext.
	cli := paths.ResolveProductCLI(root)
	// Do not pass --persona-id: that filter drops BLIs assigned to coder/reviewer
	// seats and the job exits routed with dispatched_items=0.
	orchCmd := cli + " agent orchestrate " + planID
	logDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "agent-ops")
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		return "", errfmt.Errorf("orchestrate callback dir: %w", err)
	}
	cb := filepath.Join(logDir, "orch-"+safePlanFileName(planID)+".callback.json")
	hourglass := schedulerCallbackNotify(cli, cb)
	output, err := execwrap.RunCombinedOutputWithRetry(ctx, func() *exec.Cmd {
		c := execwrap.CommandContext(ctx, cli,
			"scheduler", "submit", orchCmd,
			"--title", "ORCHESTRATE "+planID,
			"--max-runtime", "7200",
			"--workdir", root,
			"--callback-completion", hourglass,
			"--callback-failure", hourglass,
		)
		c.Dir = root
		return c
	}, 5, 10*time.Millisecond)
	if err != nil {
		return string(output), errfmt.Errorf("submit agent orchestrate for %s: %w", planID, err)
	}
	if markErr := writePlanOrchSubmitMark(root, planID, strings.TrimSpace(string(output))); markErr != nil {
		return string(output), markErr
	}
	return string(output), nil
}

func planOrchSubmitMarkPath(root, planID string) string {
	return filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "mesh", "seat_workers",
		"plan-orch-"+safePlanFileName(planID)+".json")
}

func safePlanFileName(planID string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '_'
	}, planID)
}

func isMarkDispatchedRecently(markPath string, cooldown time.Duration) bool {
	raw, err := fileutil.ReadFile(markPath)
	if err != nil {
		return false
	}
	var mark struct {
		DispatchedAt string `json:"dispatched_at"`
	}
	if json.Unmarshal(raw, &mark) != nil {
		return false
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(mark.DispatchedAt))
	if err != nil {
		return false
	}
	return time.Since(ts) < cooldown
}

func recentPlanOrchSubmit(root, planID string) (bool, string) {
	if isMarkDispatchedRecently(planOrchSubmitMarkPath(root, planID), planOrchSubmitCooldown) {
		return true, "already_submitted " + planID
	}
	return false, ""
}

func writePlanOrchSubmitMark(root, planID, detail string) error {
	path := planOrchSubmitMarkPath(root, planID)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return errfmt.Errorf("plan orch mark dir: %w", err)
	}
	payload, err := json.Marshal(map[string]string{
		"schema":        "zqk_plan_orch_submit_v1",
		"plan_id":       planID,
		"dispatched_at": zqktime.NowRFC3339UTC(),
		"detail":        detail,
	})
	if err != nil {
		return err
	}
	return fileutil.WriteFile(path, append(payload, '\n'), paths.FilePerm600)
}

// withLocalLLMEnv copies configured LLM settings into a child env block.
// Vendor defaults (models, ports, dummy keys) belong in pkg/adapters, not here.
func withLocalLLMEnv(environ []string) []string {
	out := append([]string(nil), environ...)
	out = withEnvValue(out, zqkenv.LLMProvider().Name(), zqkenv.LLMProvider().Get())
	out = withEnvValue(out, zqkenv.LLMBaseURL().Name(), firstNonEmptyEnv(zqkenv.LLMBaseURL().Get(), zqkenv.Get("LLM_BASE_URL").OrDefault("")))
	out = withEnvValue(out, zqkenv.LLMChatModel().Name(), firstNonEmptyEnv(zqkenv.LLMChatModel().Get(), zqkenv.Get("LLM_CHAT_MODEL").OrDefault("")))
	timeout := firstNonEmptyEnv(zqkenv.Get("LLM_TIMEOUT").OrDefault(""), zqkenv.LLMTimeout().Get())
	out = withEnvValue(out, "LLM_TIMEOUT", timeout)
	out = withEnvValue(out, zqkenv.LLMTimeout().Name(), timeout)
	out = withEnvValue(out, zqkenv.LLMAPIKey().Name(), zqkenv.LLMAPIKey().Get())
	return out
}

func firstNonEmptyEnv(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func withEnvValue(environ []string, key, value string) []string {
	if strings.TrimSpace(value) == "" {
		return environ
	}
	out := append([]string(nil), environ...)
	prefix := key + "="
	for i, entry := range out {
		if strings.HasPrefix(entry, prefix) {
			out[i] = prefix + value
			return out
		}
	}
	return append(out, prefix+value)
}

func writeSeatWorkerResult(root, engineID, result string) {
	logDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "agent-seat-worker")
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("seat-worker result dir mkdir failed").
			WithError(err).
			String("log_dir", logDir).
			Log()
		return
	}
	logPath := filepath.Join(logDir, engineID+".log")
	if err := fileutil.WriteFile(logPath, []byte(result), paths.FilePerm644); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("seat-worker result write failed").
			WithError(err).
			String("log_path", logPath).
			Log()
	}
}
