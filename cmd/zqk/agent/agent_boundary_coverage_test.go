package agent

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/audit"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryMockLLMClient struct {
	llm.Client
	resp string
	err  error
}

func (m *boundaryMockLLMClient) GenerateCompletion(_ context.Context, _, _ string) (string, error) {
	return m.resp, m.err
}

type boundaryMockDeliverer struct {
	res agentdelivery.Result
	err error
}

func (d *boundaryMockDeliverer) Name() string { return "boundary-mock" }
func (d *boundaryMockDeliverer) Deliver(_ context.Context, _ agentdelivery.Prompt) (agentdelivery.Result, error) {
	return d.res, d.err
}

func newBoundaryAgentEnv(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext) {
	t.Helper()
	root, provider, cleanup := setupAgentInProcessProject(t)
	t.Cleanup(cleanup)
	return root, provider, pkgctx.NewSystemSecurityContext()
}

func newBoundaryAgentProc(t *testing.T, root string) *cli.Processor {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	cmd := NewOrchestrateCmd()
	cmd.SetContext(pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext()))
	proc, err := newAgentProcessor(cmd)
	require.NoError(t, err)
	return proc
}

func TestBoundary_InstallSeatWorkersCommand(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// Empty project root fails cleanly.
	cmdEmpty := NewInstallSeatWorkersCmd()
	err := runAgentInstallSeatWorkers(cmdEmpty, nil, &cli.Processor{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// TempDir root triggers seatworker safety guard cleanly after parsing all flags.
	_, err = executeAgentCommand(t, root, provider,
		"install-seat-workers",
		"--seat", "worker-boundary-1",
		"--persona-ref", objects.ConstPersonaDefaultOperator,
		"--poll-seconds", "15",
		"--execute-non-comms",
		"--write-only",
		"--format", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TempDir")
}

func TestBoundary_CAPHealthAndOverdueMatrix(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// evaluateCAPHealth across disabled, stopped scheduler, non-map, empty ts, bad ts, stale, fresh.
	stale, warn := evaluateCAPHealth(false, false, nil, now)
	assert.False(t, stale)
	assert.Empty(t, warn)

	stale, warn = evaluateCAPHealth(true, false, nil, now)
	assert.True(t, stale)
	assert.Contains(t, warn, "scheduler daemon is not running")

	stale, warn = evaluateCAPHealth(true, true, "not-a-map", now)
	assert.False(t, stale)
	assert.Empty(t, warn)
	stale, warn = evaluateCAPHealth(true, true, map[string]any{"timestamp": ""}, now)
	assert.False(t, stale)
	assert.Empty(t, warn)
	stale, warn = evaluateCAPHealth(true, true, map[string]any{"timestamp": "not-rfc3339"}, now)
	assert.False(t, stale)
	assert.Empty(t, warn)

	stale, warn = evaluateCAPHealth(true, true, map[string]any{"timestamp": now.Add(-20 * time.Minute).Format(time.RFC3339)}, now)
	assert.True(t, stale)
	assert.Contains(t, warn, "stale")

	stale, warn = evaluateCAPHealth(true, true, map[string]any{"timestamp": now.Add(-2 * time.Minute).Format(time.RFC3339)}, now)
	assert.False(t, stale)
	assert.Empty(t, warn)

	// evaluateCAPHeartbeatOverdue disabled, overdue, and fresh.
	overdue, warn := evaluateCAPHeartbeatOverdue(false, scheduler.CAPHeartbeatJobInfo{}, nil, time.Time{}, false, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)

	hbJob := scheduler.CAPHeartbeatJobInfo{ScheduleExpr: "*/5 * * * *", LastRunAt: now.Add(-30 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob, map[string]any{"timestamp": now.Add(-25 * time.Minute).Format(time.RFC3339)}, now.Add(-40*time.Minute), true, now)
	assert.True(t, overdue)
	assert.Contains(t, warn, "overdue")

	hbFresh := scheduler.CAPHeartbeatJobInfo{ScheduleExpr: "*/5 * * * *", LastRunAt: now.Add(-1 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbFresh, nil, time.Time{}, false, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)
}

func TestBoundary_CAPWaitPayloadsAndFlagValidation(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// Payload builders.
	dispatched := buildDispatchedPayload(root, map[string]any{
		"message":   "CAP heartbeat wake: advance stage",
		"next_step": "verify-gate",
		"plan_id":   "PLAN-WAIT-1",
	}, 3)
	assert.Equal(t, capWaitEventDispatched, dispatched.Event)
	assert.Equal(t, "PLAN-WAIT-1", dispatched.PlanID)
	assert.Equal(t, "verify-gate", dispatched.NextStep)
	assert.Equal(t, 3, dispatched.Seq)

	adv := buildStageAdvancedPayload(root, whatsnext.CapAdvanceJournalEntry{
		CompletedStage: "planning",
		NextStage:      "design",
	}, 4)
	assert.Equal(t, capWaitEventStageAdvanced, adv.Event)
	assert.Equal(t, "design", adv.Stage)
	assert.Contains(t, adv.NextStep, "design")

	disabled := buildGateDisabledPayload(root, community.CAPGateState{Reason: "operator stop"})
	assert.Equal(t, capWaitEventGateDisabled, disabled.Event)
	assert.Equal(t, "operator stop", disabled.NextStep)

	timedOut := buildTimeoutPayload(root)
	assert.Equal(t, capWaitEventTimeout, timedOut.Event)

	// Negative flag validation on `agent cap wait`.
	for _, args := range [][]string{
		{"cap", "wait", "--timeout", "-1s"},
		{"cap", "wait", "--timeout", "10ms", "--since-seq", "-2"},
	} {
		_, err := executeAgentCommand(t, root, provider, args...)
		require.Error(t, err)
	}
	// Short timeout returns structured timeout payload cleanly.
	out, err := executeAgentCommand(t, root, provider, "cap", "wait", "--timeout", "10ms", "--poll-interval", "5ms", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, capWaitEventTimeout)
}

func TestBoundary_PreCommandExtractCwdAndHookExplain(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)

	// extractCwd precedence across top-level, slices, nested containers, projectRoot, and cwd fallback.
	assert.Equal(t, "/top/dir", extractCwd(map[string]any{"cwd": "/top/dir"}, root))
	assert.Equal(t, "/ws/path", extractCwd(map[string]any{"workspacePaths": []any{"/ws/path"}}, root))
	assert.Equal(t, "/ws/root", extractCwd(map[string]any{"workspace_roots": []any{"/ws/root"}}, root))
	assert.Equal(t, "/nested/in", extractCwd(map[string]any{"tool_input": map[string]any{"working_directory": "/nested/in"}}, root))
	assert.Equal(t, "/nested/args", extractCwd(map[string]any{"args": map[string]any{"workingDirectory": "/nested/args"}}, root))
	assert.Equal(t, root, extractCwd(map[string]any{}, root))
	assert.NotEmpty(t, extractCwd(map[string]any{}, ""))

	// extractMaxTokens for float64, int, and absent.
	assert.Equal(t, 1200, extractMaxTokens(map[string]any{"max_tokens": float64(1200)}))
	assert.Equal(t, 800, extractMaxTokens(map[string]any{"tokenBudget": 800}))
	assert.Equal(t, 0, extractMaxTokens(map[string]any{}))

	// runPreSubagentHookExplainWithOpts across Claude Code, Cursor, and Antigravity payloads.
	var out bytes.Buffer
	require.NoError(t, runPreSubagentHookExplainWithOpts(context.Background(), sec, provider, root, "claude_code", preSubagentHookOpts{}, strings.NewReader("{}"), &out))
	assert.Contains(t, out.String(), `"vendor"`)

	out.Reset()
	ccInput := `{"tool_name":"Agent","tool_input":{"Prompt":"Audit docs README","Role":"research"}}`
	require.NoError(t, runPreSubagentHookExplainWithOpts(context.Background(), sec, provider, root, "claude_code", preSubagentHookOpts{maxTokens: 2000}, strings.NewReader(ccInput), &out))
	assert.Contains(t, out.String(), `"claude_code"`)

	out.Reset()
	agInput := `{"tool_call":{"args":{"Prompt":"Review test coverage","Role":"coder"}}}`
	require.NoError(t, runPreSubagentHookExplainWithOpts(context.Background(), sec, provider, root, "antigravity", preSubagentHookOpts{}, strings.NewReader(agInput), &out))
	assert.Contains(t, out.String(), `"antigravity"`)

	out.Reset()
	require.NoError(t, runPreSubagentHookExplainWithOpts(context.Background(), sec, provider, root, "antigravity", preSubagentHookOpts{}, strings.NewReader("not-json"), &out))
	assert.Contains(t, out.String(), `"antigravity"`)
}

func TestBoundary_SessionStartCachesAndContinuationSanitize(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)

	// loadCachedActiveVision: missing -> invalid JSON -> valid active_vision.
	assert.Empty(t, loadCachedActiveVision(root))
	alignPath := filepath.Join(root, paths.ProjectDataDir, whatsnext.AlignLatestRelativePath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignPath)))
	require.NoError(t, fileutil.WriteSecureFile(alignPath, []byte("{bad")))
	assert.Empty(t, loadCachedActiveVision(root))
	require.NoError(t, fileutil.WriteSecureFile(alignPath, []byte(`{"active_vision":"Build verifiable kernel"}`)))
	assert.Equal(t, "Build verifiable kernel", loadCachedActiveVision(root))

	// loadCachedSessionHealth: missing -> zero-summary skipped -> valid populated summary.
	assert.Nil(t, loadCachedSessionHealth(root))
	logCheck := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, sessionCheckCacheLogFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(logCheck)))
	require.NoError(t, fileutil.WriteSecureFile(logCheck, []byte(`{"summary":{"total_objects":0}}`)))
	assert.Nil(t, loadCachedSessionHealth(root))
	require.NoError(t, fileutil.WriteSecureFile(logCheck, []byte(`{"summary":{"total_objects":12,"blocking_issues":1,"warnings":2,"pending_autofix_batches":1}}`)))
	health := loadCachedSessionHealth(root)
	require.NotNil(t, health)
	assert.Equal(t, 12, health.TotalObjects)
	assert.Equal(t, 1, health.BlockingIssues)

	// sanitizeContinuationReason strips unknown POL-* IDs and prepends planInfo.
	sanitized := sanitizeContinuationReason(context.Background(), sec, provider, "Enforce (POL-UNKNOWN-9999) now", "Active plan: Plan Alpha", "Check inbox", true, "zqk")
	assert.Contains(t, sanitized, "Active plan: Plan Alpha")
	assert.NotContains(t, sanitized, "POL-UNKNOWN-9999")

	// normalizeContinuationVendor aliases.
	assert.Equal(t, vendorGeneric, normalizeContinuationVendor(""))
	assert.Equal(t, vendorRoo, normalizeContinuationVendor("roo_code"))
	assert.Equal(t, vendorCursor, normalizeContinuationVendor("cursor"))
}

func TestBoundary_PreparedContextDeliverablesAndModelTier(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)
	ctx := pkgctx.WithPromoteOnCreate(context.Background())

	// formatPreparedUpstreamDeliverables: empty, no artifacts, slice & single-string artifacts.
	assert.Empty(t, formatPreparedUpstreamDeliverables(nil))
	assert.Empty(t, formatPreparedUpstreamDeliverables([]map[string]any{{objects.FieldKeyID: "ITEM-1"}}))
	out := formatPreparedUpstreamDeliverables([]map[string]any{
		{objects.FieldKeyID: "ITEM-A", objects.FieldKeyTitle: "Spec", objects.FieldKeyStatus: "complete", objects.FieldKeyArtifacts: []any{"docs/spec.md"}},
		{objects.FieldKeyID: "ITEM-B", objects.FieldKeyStatus: "complete", objects.FieldKeyArtifacts: "docs/notes.md"},
	})
	assert.Contains(t, out, "docs/spec.md")
	assert.Contains(t, out, "docs/notes.md")
	assert.Contains(t, out, "ITEM-B")

	// clipSeatWorkerPromptPart + truncation footer across all 4 work classes.
	assert.Equal(t, "short", clipSeatWorkerPromptPart("short", 20, "PROMPT", agentprompt.WorkClassCoding))
	for _, wc := range []agentprompt.WorkClass{
		agentprompt.WorkClassDocsEval,
		agentprompt.WorkClassProcessAdmin,
		agentprompt.WorkClassReadOnly,
		agentprompt.WorkClassCoding,
	} {
		clipped := clipSeatWorkerPromptPart(strings.Repeat("z", 40), 10, "CTX", wc)
		assert.Contains(t, clipped, "CTX TRUNCATED FOR WINDOW")
	}

	// HasSemanticContext branches.
	assert.False(t, (&PreparedContext{}).HasSemanticContext())
	assert.True(t, (&PreparedContext{Task: map[string]any{objects.FieldKeyDescription: "desc"}}).HasSemanticContext())
	assert.True(t, (&PreparedContext{Task: map[string]any{objects.FieldKeyAcceptanceCriteria: []any{"c1"}}}).HasSemanticContext())
	assert.True(t, (&PreparedContext{Deps: []map[string]any{{"problem_statement": "ps"}}}).HasSemanticContext())

	// extractTaskModelTier: nil, direct field, dep backlog_item, and storage lookup fallback.
	_, ok := extractTaskModelTier(ctx, sec, provider, nil, nil)
	assert.False(t, ok)
	tier, ok := extractTaskModelTier(ctx, sec, provider, map[string]any{objects.FieldKeyModelTier: "heavy"}, nil)
	assert.True(t, ok)
	assert.Equal(t, router.TierHeavy, tier)

	taskObj := map[string]any{objects.FieldKeyKind: objects.KindAgentTask}
	depItem := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyModelTier: "fast"}
	tier, ok = extractTaskModelTier(ctx, sec, provider, taskObj, []map[string]any{depItem})
	assert.True(t, ok)
	assert.Equal(t, router.TierFast, tier)
	assert.NotEmpty(t, root)
}

func TestBoundary_NextWorktreeMergeAndDocsEvalEvidence(t *testing.T) {
	// Create an isolated git repo with a main branch and one commit to verify requireCommitsMergedToIntegration.
	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(repo, "README.md"), []byte("hello\n")))
	runGit("add", "README.md")
	runGit("commit", "-m", "initial commit")
	headSHA := runGit("rev-parse", "HEAD")

	// Missing commit_hashes -> error.
	require.Error(t, requireCommitsMergedToIntegration(context.Background(), repo, "ATK-1", "PLAN-1", map[string]any{}))
	// Unknown commit hash -> error.
	require.Error(t, requireCommitsMergedToIntegration(context.Background(), repo, "ATK-1", "PLAN-1", map[string]any{
		objects.FieldKeyCommitHashes: []any{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	}))
	// Real commit on main -> nil.
	require.NoError(t, requireCommitsMergedToIntegration(context.Background(), repo, "ATK-1", "PLAN-1", map[string]any{
		objects.FieldKeyCommitHashes: []any{headSHA},
	}))

	// requireAtkWorktreeTornDown clean vs existing.
	require.NoError(t, requireAtkWorktreeTornDown(repo, "ATK-CLEAN-1"))

	// verifyDocsEvalNextEvidence: no path -> missing file -> placeholder only -> valid finding.
	require.Error(t, verifyDocsEvalNextEvidence(repo, "no findings path here"))
	require.Error(t, verifyDocsEvalNextEvidence(repo, "See docs/findings/eval.jsonl"))
	findingsPath := filepath.Join(repo, "docs", "findings", "eval.jsonl")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(findingsPath)))
	require.NoError(t, fileutil.WriteSecureFile(findingsPath, []byte(`{"finding_id":"REPLACE_ME"}`+"\n")))
	require.Error(t, verifyDocsEvalNextEvidence(repo, "See docs/findings/eval.jsonl"))
	require.NoError(t, fileutil.WriteSecureFile(findingsPath, []byte(`{"finding_id":"F-001","summary":"verified"}`+"\n")))
	require.NoError(t, verifyDocsEvalNextEvidence(repo, "See docs/findings/eval.jsonl"))
}

func TestBoundary_SeatWorkerPollPassAndFailureHandling(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	sec := pkgctx.NewSystemSecurityContext()

	// resolveSeatWorkerPriority: zero inbox, nil probe, valid probe.
	p, err := resolveSeatWorkerPriority(context.Background(), 0, func(context.Context) (string, error) { return "P1", nil })
	require.NoError(t, err)
	assert.Empty(t, p)
	p, err = resolveSeatWorkerPriority(context.Background(), 2, nil)
	require.NoError(t, err)
	assert.Empty(t, p)
	p, err = resolveSeatWorkerPriority(context.Background(), 2, func(context.Context) (string, error) { return "PLAN-1", nil })
	require.NoError(t, err)
	assert.Equal(t, "PLAN-1", p)

	// runPollLoop exits cleanly when context is already canceled.
	cfg := &seatWorkerRunConfig{
		root:            root,
		agentID:         "worker-poll-1",
		personaRef:      objects.ConstPersonaDefaultOperator,
		pollSec:         1,
		workerSessionID: "SES-POLL-1",
		logger:          logger,
		sp:              provider,
		secCtx:          sec,
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, cfg.runPollLoop(canceledCtx))

	// runEmptyInboxPass & runPopulatedInboxPass.
	emptyOut, err := cfg.runEmptyInboxPass(context.Background())
	require.NoError(t, err)
	assert.Equal(t, seatWorkerOutputStatusOK, emptyOut[seatWorkerOutputFieldStatus])

	popOut, err := cfg.runPopulatedInboxPass(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, seatWorkerOutputStatusOK, popOut[seatWorkerOutputFieldStatus])

	// resolveAgentXExecRoot docs_eval returns project root directly.
	execRoot, err := resolveAgentXExecRoot(context.Background(), logger, provider, sec, root, "EVT-1", "ATK-DOC-1", "docs_eval: audit documentation markdown")
	require.NoError(t, err)
	assert.Equal(t, root, execRoot)

	// handleAgentXRunFailure records attempts up to exhaustion.
	item := agentfeed.CorrespondenceItem{EventID: "EVT-FAIL-1"}
	for attempt := 1; attempt < seatWorkerMaxEventAttempts; attempt++ {
		ferr := handleAgentXRunFailure(context.Background(), logger, root, "worker-poll-1", objects.ConstPersonaDefaultOperator, "SES-1", "eng-1", "key-1", item, nil, errors.New("boom"))
		require.Error(t, ferr)
		assert.Contains(t, ferr.Error(), "attempt")
	}
}

func TestBoundary_OrchestrateRunDelivererAndMonitorHelpers(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	proc := newBoundaryAgentProc(t, root)
	sec := pkgctx.NewSystemSecurityContext()

	// resolveNativeSwarmBinary returns non-empty path.
	assert.NotEmpty(t, resolveNativeSwarmBinary(root))

	// prepareNativeSwarmWorktree docs_eval path returns project root.
	state := &orchestratorState{
		proc:   proc,
		secCtx: sec,
		sp:     provider,
		planID: "PLAN-ORCH-BND",
		opts:   OrchestrateOptions{SessionID: "SES-ORCH-BND"},
	}
	wtPath, _, err := prepareNativeSwarmWorktree(context.Background(), state, "ATK-DOC-2", agentprompt.WorkClassDocsEval)
	require.NoError(t, err)
	assert.Equal(t, root, wtPath)

	// startNativeSwarmOutputMonitor starts and stops cleanly.
	logPath := filepath.Join(t.TempDir(), "monitor.log")
	f, err := fileutil.OpenFile(logPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	require.NoError(t, err)
	stopMon := startNativeSwarmOutputMonitor(context.Background(), "ATK-MON-1", f)
	stopMon()
	require.NoError(t, f.Close())

	// dispatchExternalDelivererTask success and error paths.
	okDeliv := &boundaryMockDeliverer{res: agentdelivery.Result{DeliveredTo: "mock-target"}}
	require.NoError(t, dispatchExternalDelivererTask(context.Background(), state, okDeliv, "ITEM-1", objects.ConstPersonaDefaultOperator, "coder", "", "Build feature", "", ""))

	errDeliv := &boundaryMockDeliverer{err: errors.New("delivery unavailable")}
	require.Error(t, dispatchExternalDelivererTask(context.Background(), state, errDeliv, "ITEM-2", objects.ConstPersonaDefaultOperator, "coder", "", "Build feature", "", ""))
}

func TestBoundary_SyncLoopMutationGraphBloatAndWorktreeMerge(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)
	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	proc := newBoundaryAgentProc(t, root)

	// cloneWithoutGraphBloat & stripGraphBloat remove resolved_* / change_log / status_history.
	assert.Nil(t, cloneWithoutGraphBloat(nil))
	stripGraphBloat(nil)
	sample := map[string]any{
		"id":                          "OBJ-1",
		objects.FieldKeyStatusHistory: []any{"h1"},
		objects.FieldKeyChangeLog:     []any{"c1"},
		"resolved_owner":              "drop-me",
		"nested":                      map[string]any{"keep": "yes", "resolved_nested": "drop"},
		"list":                        []any{map[string]any{"resolved_item": "drop", "v": 1}},
	}
	cloned := cloneWithoutGraphBloat(sample)
	assert.NotContains(t, cloned, "resolved_owner")
	assert.NotContains(t, cloned["nested"], "resolved_nested")
	stripGraphBloat(sample)
	assert.NotContains(t, sample, "resolved_owner")

	// generateAndParseMutation: mock fallback, empty, bad JSON, missing action, fenced valid JSON.
	cmd := NewSyncLoopCmd()
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	task := map[string]any{objects.FieldKeyID: "ATK-SL-1", objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: objects.ObjectStatusInProgress}
	runner := &syncLoopRunner{
		cmd:         cmd,
		proc:        proc,
		sp:          provider,
		secCtx:      sec,
		taskID:      "ATK-SL-1",
		auditStream: audit.NewAuditStream(root),
	}

	runner.llmClient = &boundaryMockLLMClient{resp: ""}
	_, err := runner.generateAndParseMutation(ctx, task, "p", "sp")
	require.Error(t, err)

	runner.llmClient = &boundaryMockLLMClient{resp: "{invalid"}
	_, err = runner.generateAndParseMutation(ctx, task, "p", "sp")
	require.Error(t, err)

	runner.llmClient = &boundaryMockLLMClient{resp: `{}`}
	_, err = runner.generateAndParseMutation(ctx, task, "p", "sp")
	require.Error(t, err)

	runner.llmClient = &boundaryMockLLMClient{resp: "```json\n{\"action\":\"update_status\",\"target\":\"ATK-SL-1\"}\n```"}
	mut, err := runner.generateAndParseMutation(ctx, task, "p", "sp")
	require.NoError(t, err)
	assert.Equal(t, "update_status", string(mut.Action))

	// mergeAgentWorktreeOnSuccess returns ObjectStatusError when worktreeBuildCheck fails.
	origCheck := worktreeBuildCheck
	t.Cleanup(func() { worktreeBuildCheck = origCheck })
	worktreeBuildCheck = func(context.Context, string) error { return errors.New("build failed") }
	assert.Equal(t, objects.ObjectStatusError, runner.mergeAgentWorktreeOnSuccess(ctx))
}

func TestBoundary_SynthesizeSkillAndUsageTableHelpers(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// validateAndBuildSkillSlug error & valid cases.
	for _, bad := range []string{"", " ", "..", "a/b", "-leading", "bad@char"} {
		_, err := validateAndBuildSkillSlug(bad)
		require.Error(t, err)
	}
	slug, err := validateAndBuildSkillSlug("Codebase Indexing")
	require.NoError(t, err)
	assert.Equal(t, "codebase-indexing", slug)

	// synthesizeSkillCommitContext handles nil and non-nil contexts.
	var nilCtx context.Context
	assert.NotNil(t, synthesizeSkillCommitContext(nilCtx))
	assert.NotNil(t, synthesizeSkillCommitContext(context.Background()))

	// renderUsageIngestTable exercises all optional conditional sections.
	table := renderUsageIngestTable(swarm.UsageIngestResult{
		Vendor:                   "claude_code",
		TranscriptDir:            root,
		LedgerPath:               filepath.Join(root, "ledger.jsonl"),
		FilesScanned:             3,
		MainFilesScanned:         1,
		SubagentFilesScanned:     2,
		RecordsParsed:            10,
		RecordsIngested:          8,
		SkippedDuplicates:        2,
		AttributedRecords:        5,
		MalformedLines:           1,
		IngestedTotalTokens:      1500,
		IngestedPromptTokens:     1000,
		IngestedCompletionTokens: 500,
		IngestedCostUSD:          0.012345,
		UnpricedRecords:          1,
	})
	assert.Contains(t, table, "Kernel Attributed:  5")
	assert.Contains(t, table, "Malformed Lines:    1")
	assert.Contains(t, table, "Ingested Cost:")
	assert.Contains(t, table, "Unpriced Records:   1")

	// parseUsageRunOptions env var & negative validation checks.
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(usageEnvMaxTokens, "5000")
	t.Setenv(usageEnvTokenBudgetWarn, "3000")
	usageCmd := NewUsageCmd()
	opts, err := parseUsageRunOptions(usageCmd)
	require.NoError(t, err)
	assert.Equal(t, int64(5000), opts.maxTokens)
	assert.Equal(t, int64(3000), opts.tokenBudgetWarn)

	require.NoError(t, usageCmd.Flags().Set(usageFlagLimit, "-1"))
	_, err = parseUsageRunOptions(usageCmd)
	require.Error(t, err)
	assert.NotNil(t, provider)
}
