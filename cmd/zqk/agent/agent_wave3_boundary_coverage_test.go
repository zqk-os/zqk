package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/audit"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/federation/meshbroker"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryStubLLMClient struct {
	llm.Client
	resp string
	err  error
}

func (s *boundaryStubLLMClient) GenerateCompletion(_ context.Context, _, _ string) (string, error) {
	return s.resp, s.err
}

func TestBoundaryW3_SyncLoopHelpersAndHourglassPaths(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// stripGraphBloat & cloneWithoutGraphBloat across nested maps/slices and nil.
	assert.Nil(t, cloneWithoutGraphBloat(nil))
	stripGraphBloat(nil)
	sample := map[string]any{
		"keep":                        "yes",
		"resolved_x":                  "drop",
		objects.FieldKeyStatusHistory: []any{"h1"},
		"nested":                      map[string]any{"resolved_y": 1, "ok": 2},
		"items":                       []any{map[string]any{"resolved_z": true, "v": 3}, "plain"},
	}
	cloned := cloneWithoutGraphBloat(sample)
	assert.NotContains(t, cloned, "resolved_x")
	assert.NotContains(t, cloned["nested"], "resolved_y")
	stripGraphBloat(sample)
	assert.NotContains(t, sample, "resolved_x")
	assert.NotContains(t, sample["nested"], "resolved_y")

	// getSyncLoopHeartbeat env override + invalid fallback.
	t.Setenv("ZQK_SYNC_LOOP_HEARTBEAT", "125ms")
	assert.Equal(t, 125*time.Millisecond, getSyncLoopHeartbeat())
	t.Setenv("ZQK_SYNC_LOOP_HEARTBEAT", "invalid")
	assert.Greater(t, getSyncLoopHeartbeat(), time.Duration(0))

	// waitForSyncLoopTick: canceled ctx, canceled cmdCtx, wakerCh drain, and ticker.
	c1, cancel1 := context.WithCancel(context.Background())
	cancel1()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	require.Error(t, waitForSyncLoopTick(c1, context.Background(), nil, ticker))
	require.Error(t, waitForSyncLoopTick(context.Background(), c1, nil, ticker))
	waker := make(chan *lifecycle.LifecycleEvent, 2)
	waker <- &lifecycle.LifecycleEvent{}
	waker <- &lifecycle.LifecycleEvent{}
	require.NoError(t, waitForSyncLoopTick(context.Background(), context.Background(), waker, ticker))

	// applyVerificationOutcome all 3 branches.
	step := map[string]any{}
	applyVerificationOutcome(step, verification.VerificationResult{}, errors.New("boom"), 1, 3)
	assert.Equal(t, objects.ObjectStatusFailed, koi.Status(step))
	applyVerificationOutcome(step, verification.VerificationResult{Passed: false, Feedback: "no"}, nil, 1, 3)
	assert.Equal(t, objects.ObjectStatusRejected, koi.Status(step))
	applyVerificationOutcome(step, verification.VerificationResult{Passed: true, Feedback: "ok"}, nil, 1, 3)
	assert.Equal(t, objects.ObjectStatusVerified, koi.Status(step))

	// hourglassFilePath negatives + flipHourglass / removeHourglass.
	for _, bad := range []string{"", ".", "..", "a/b", "a..b"} {
		_, ok := hourglassFilePath(root, bad)
		assert.False(t, ok)
	}
	hp, ok := hourglassFilePath(root, "ATK-HG-1")
	require.True(t, ok)
	flipHourglass(context.Background(), pkgctx.NewSystemSecurityContext(), nil, "ATK-HG-1", root)
	assert.True(t, fileutil.Exists(hp))
	removeHourglass(context.Background(), pkgctx.NewSystemSecurityContext(), nil, "ATK-HG-1", root)
	assert.False(t, fileutil.Exists(hp))

	// publishSyncLoopTerminalEvent error & implemented paths.
	cc := scheduler.NewCoordinationChannel(root)
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, provider.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyID:                 "ATK-TERM-1",
		objects.FieldKeyTitle:              "Term",
		objects.FieldKeyDescription:        "Term task",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}))
	publishSyncLoopTerminalEvent(context.Background(), secCtx, provider, cc, "ATK-TERM-1", errors.New("fail"))
	publishSyncLoopTerminalEvent(context.Background(), secCtx, provider, cc, "ATK-TERM-1", nil)
}

func TestBoundaryW3_SyncLoopRunnerMutationAndVerification(t *testing.T) {
	root, provider, secCtx := newBoundaryAgentEnv(t)
	ctx := context.Background()
	taskID := "ATK-SYNC-W3-1"
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyTitle:              "Sync Loop W3",
		objects.FieldKeyDescription:        "Sync Loop W3 desc",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeyTaskSteps: []any{
			map[string]any{objects.FieldKeyName: "s1", objects.FieldKeyStatus: objects.ObjectStatusPendingImplementation},
			map[string]any{objects.FieldKeyName: "s2", objects.FieldKeyStatus: objects.ObjectStatusPending},
		},
		objects.FieldKeyInterjections: []any{
			map[string]any{"message": "steer", objects.FieldKeyStatus: objects.ObjectStatusUnread},
		},
	}))

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	stubLLM := &boundaryStubLLMClient{}
	runner := &syncLoopRunner{
		cmd: cmd, secCtx: secCtx, sp: provider, taskID: taskID,
		auditStream: audit.NewAuditStream(root), validator: mutation.NewValidator(nil),
		llmClient: stubLLM, tokenTracker: swarm.NewTokenTracker(8000, 0.9),
		guardCfg: LoopGuardConfig{MaxSyncLoops: 5, MaxStagnantProgressTicks: 2, MaxVerificationAttempts: 2},
	}

	task, err := provider.Read(ctx, secCtx, taskID)
	require.NoError(t, err)
	steps := runner.aggregateValidationSteps(ctx, task)
	require.Len(t, steps, 2)
	require.NoError(t, runner.advancePendingVerificationSteps(ctx, task, steps))
	assert.Equal(t, objects.ObjectStatusVerified, koi.Status(steps[0]))
	assert.Equal(t, objects.ObjectStatusPendingVerification, koi.Status(steps[1]))
	require.Error(t, runner.markInterjectionsRead(ctx, task))
	require.NoError(t, runner.markInterjectionsRead(ctx, task)) // second call is no-op

	// generateAndParseMutation: error, empty, invalid JSON, missing action, valid fenced JSON.
	stubLLM.err = errors.New("offline")
	_, err = runner.generateAndParseMutation(ctx, task, "p", "s")
	require.Error(t, err)
	stubLLM.err, stubLLM.resp = nil, "   "
	_, err = runner.generateAndParseMutation(ctx, task, "p", "s")
	require.Error(t, err)
	stubLLM.resp = "{not-json"
	_, err = runner.generateAndParseMutation(ctx, task, "p", "s")
	require.Error(t, err)
	stubLLM.resp = `{}`
	_, err = runner.generateAndParseMutation(ctx, task, "p", "s")
	require.Error(t, err)
	stubLLM.resp = "```json\n{\"action\":\"update_node\",\"target_id\":\"ATK-SYNC-W3-1\",\"target_kind\":\"agent_task\",\"fields\":{\"description\":\"Sync Loop W3 updated\"},\"safety_class\":\"write\"}\n```"
	mut, err := runner.generateAndParseMutation(ctx, task, "p", "s")
	require.NoError(t, err)
	assert.Equal(t, mutation.ActionUpdateNode, mut.Action)

	// commitSyncLoopMutation + idempotent duplicate skip + transitionToError.
	require.NoError(t, runner.commitSyncLoopMutation(ctx, task, &mut))
	require.NoError(t, runner.commitSyncLoopMutation(ctx, task, &mut))
	assert.Contains(t, out.String(), "already committed")
	transitionToError(ctx, secCtx, provider, taskID, task, runner.validator, runner.auditStream)
}

func TestBoundaryW3_CapWaitPayloadsPollingAndRender(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.EnsureDir(stateDir))
	hbBytes, err := json.Marshal(scheduler.CAPHeartbeatEvidence{Stage: "cap_stage_design", PlanID: "PLAN-W3", NextStep: "design"})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(stateDir, community.CAPHeartbeatLastFileName), hbBytes, 0o600))

	// isCAPDispatchChatEvent branches.
	assert.False(t, isCAPDispatchChatEvent(nil))
	assert.True(t, isCAPDispatchChatEvent(map[string]any{objects.FieldKeyEventType: "wake"}))
	assert.True(t, isCAPDispatchChatEvent(map[string]any{"event": "cap_heartbeat"}))
	assert.True(t, isCAPDispatchChatEvent(map[string]any{"sender": capWakeSenderOrchestrator}))
	assert.True(t, isCAPDispatchChatEvent(map[string]any{"task_id": scheduler.CapHeartbeatJobID}))
	assert.True(t, isCAPDispatchChatEvent(map[string]any{"message": capWakeMessagePrefix + " go"}))
	assert.False(t, isCAPDispatchChatEvent(map[string]any{"message": "plain chat"}))

	// parseCAPWakeMessage branches.
	p, n := parseCAPWakeMessage("")
	assert.Empty(t, p+n)
	p, n = parseCAPWakeMessage("CAP heartbeat wake: plan=PLAN-1 next=run tests")
	assert.Equal(t, "PLAN-1", p)
	assert.Equal(t, "run tests", n)

	// pollChatChannelSince (with malformed line, non-wake line, wake line, and cursor truncation reset).
	chatPath := resolveCAPWaitChatChannelPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(chatPath)))
	chatLines := "not-json\n{\"message\":\"ignore\"}\n{\"event_type\":\"wake\",\"message\":\"CAP heartbeat wake: plan=PLAN-9 next=ship\"}\n"
	require.NoError(t, fileutil.WriteFile(chatPath, []byte(chatLines), 0o600))
	cursor := 99
	payload, ok := pollChatChannelSince(root, chatPath, &cursor)
	require.True(t, ok)
	assert.Equal(t, capWaitEventDispatched, payload.Event)
	assert.Equal(t, "PLAN-9", payload.PlanID)

	// pollAdvanceJournalSince + buildGateDisabledPayload + buildTimeoutPayload + renderCAPWaitText.
	jPath := filepath.Join(stateDir, capAdvanceJournalFileName)
	jBytes := "bad-json\n{\"next_stage\":\"\"}\n{\"completed_stage\":\"cap_stage_planning\",\"next_stage\":\"cap_stage_design\"}\n"
	require.NoError(t, fileutil.WriteFile(jPath, []byte(jBytes), 0o600))
	jCursor := 0
	jp, ok := pollAdvanceJournalSince(root, jPath, &jCursor)
	require.True(t, ok)
	assert.Equal(t, capWaitEventStageAdvanced, jp.Event)
	assert.Equal(t, "PLAN-W3", jp.PlanID)

	var buf bytes.Buffer
	require.NoError(t, renderCAPWaitText(&buf, jp))
	assert.Contains(t, buf.String(), "cap_stage_design")
	assert.Equal(t, capWaitEventGateDisabled, buildGateDisabledPayload(root, community.CAPGateState{Reason: "paused"}).Event)
	assert.Equal(t, capWaitEventTimeout, buildTimeoutPayload(root).Event)

	// waitForCAPEvent empty root error + immediate since-seq dispatch.
	_, err = waitForCAPEvent(context.Background(), capWaitOptions{})
	require.Error(t, err)
	imm, err := waitForCAPEvent(context.Background(), capWaitOptions{ProjectRoot: root, SinceSeq: 1, Timeout: time.Second, PollInterval: 50 * time.Millisecond})
	require.NoError(t, err)
	assert.Equal(t, capWaitEventDispatched, imm.Event)
}

func TestBoundaryW3_NextVerificationEvidenceAndGuards(t *testing.T) {
	root := t.TempDir()

	// requirePriorityPlanRef.
	_, err := requirePriorityPlanRef(map[string]any{}, "ATK-1")
	require.Error(t, err)
	ref, err := requirePriorityPlanRef(map[string]any{objects.FieldKeyPriorityPlanRef: "PLAN-1"}, "ATK-1")
	require.NoError(t, err)
	assert.Equal(t, "PLAN-1", ref)

	// requireAtkWorktreeTornDown clean vs existing worktree dir.
	require.NoError(t, requireAtkWorktreeTornDown(root, "ATK-CLEAN-1"))
	wtDirs := paths.AgentWorktreeLookupDirs(root, "ATK-DIRTY-1")
	require.NotEmpty(t, wtDirs)
	require.NoError(t, fileutil.EnsureDir(wtDirs[0]))
	require.Error(t, requireAtkWorktreeTornDown(root, "ATK-DIRTY-1"))

	// verifyDocsEvalNextEvidence: no path, missing file, invalid/placeholder lines, valid finding_id.
	require.Error(t, verifyDocsEvalNextEvidence(root, "no findings path here"))
	require.Error(t, verifyDocsEvalNextEvidence(root, "see docs/eval/findings/run1.jsonl"))
	fPath := filepath.Join(root, "docs", "eval", "findings", "run1.jsonl")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(fPath)))
	require.NoError(t, fileutil.WriteFile(fPath, []byte("bad-json\n{\"finding_id\":\"REPLACE_ME\"}\n{\"finding_id\":\"\"}\n"), 0o600))
	require.Error(t, verifyDocsEvalNextEvidence(root, "see docs/eval/findings/run1.jsonl"))
	require.NoError(t, fileutil.WriteFile(fPath, []byte("{\"finding_id\":\"F-001\",\"summary\":\"verified\"}\n"), 0o600))
	require.NoError(t, verifyDocsEvalNextEvidence(root, "see docs/eval/findings/run1.jsonl"))

	// verifyAgentNextEvidence for docs_eval and coding paths.
	docsTask := map[string]any{
		objects.FieldKeyPriorityPlanRef: "PLAN-1",
		objects.FieldKeyDescription:     "output at docs/eval/findings/run1.jsonl",
	}
	require.NoError(t, verifyAgentNextEvidence(context.Background(), root, "ATK-DOC-1", docsTask, agentprompt.WorkClassDocsEval))
	require.Error(t, verifyAgentNextEvidence(context.Background(), root, "ATK-CODE-1", map[string]any{
		objects.FieldKeyPriorityPlanRef: "PLAN-1",
	}, agentprompt.WorkClassCoding))
}

func newBoundaryAgentLogEnv(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext, context.Context, logging.Logger) {
	t.Helper()
	root, provider, secCtx := newBoundaryAgentEnv(t)
	return root, provider, secCtx, context.Background(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func newBoundaryAgentGitEnv(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext, context.Context) {
	t.Helper()
	root, provider, secCtx := newBoundaryAgentEnv(t)
	initBoundaryGitRepo(t, root)
	return root, provider, secCtx, context.Background()
}

func TestBoundaryW3_SeatWorkerEmptyPassFailureAndDispatch(t *testing.T) {
	root, provider, secCtx, ctx, logger := newBoundaryAgentLogEnv(t)

	// runEmptyInboxPass writes alive marker and returns inbox=0.
	cfg := &seatWorkerRunConfig{
		root: root, agentID: "seat-w3", personaRef: objects.ConstPersonaDefaultOperator,
		workerSessionID: "SES-W3", sp: provider, secCtx: secCtx, logger: logger,
	}
	emptyRes, err := cfg.runEmptyInboxPass(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, emptyRes["inbox"])

	// handleNonCommsWithAgentX without ATK refuses via skip ack (missing feed event returns error).
	item := agentfeed.CorrespondenceItem{EventID: "EV-W3-1"}
	require.Error(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, root, "seat-w3", objects.ConstPersonaDefaultOperator, "SES-W3", item, "plain steer without task"))

	// handleAgentXRunFailure: attempt < max returns error, final attempt parks event with nil.
	attemptKey := agentfeed.SeatAttemptKey("EV-W3-FAIL", "ATK-W3-FAIL")
	for attempt := 1; attempt < seatWorkerMaxEventAttempts; attempt++ {
		err = handleAgentXRunFailure(ctx, logger, root, "seat-w3", objects.ConstPersonaDefaultOperator, "SES-W3", "eng-1", attemptKey, agentfeed.CorrespondenceItem{EventID: "EV-W3-FAIL"}, nil, errors.New("boom"))
		require.Error(t, err)
	}
	require.Error(t, handleAgentXRunFailure(ctx, logger, root, "seat-w3", objects.ConstPersonaDefaultOperator, "SES-W3", "eng-1", attemptKey, agentfeed.CorrespondenceItem{EventID: "EV-W3-FAIL"}, nil, errors.New("boom")))

	// buildSeatWorkerAgentXPrompts empty taskID + real task with steps & effort.
	_, err = buildSeatWorkerAgentXPrompts(ctx, logger, provider, secCtx, root, "seat-w3", objects.ConstPersonaDefaultOperator, "EV-1", "no task id")
	require.ErrorIs(t, err, errPreparedContextRequired)
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyID: "ATK-1001-abcd",
		objects.FieldKeyTitle: "Prompt Task", objects.FieldKeyDescription: "Implement prompt task",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeyEstimatedEffort:    "2d",
		objects.FieldKeyTaskSteps:          []any{map[string]any{"name": "s1"}, map[string]any{"name": "s2"}},
	}))
	bundle, err := buildSeatWorkerAgentXPrompts(ctx, logger, provider, secCtx, root, "seat-w3", objects.ConstPersonaDefaultOperator, "EV-2", "work on ATK-1001-abcd")
	require.NoError(t, err)
	assert.Equal(t, "ATK-1001-abcd", bundle.TaskID)
	assert.GreaterOrEqual(t, bundle.MaxSteps, 50)

	// dispatchLeadPlanFromWhatsNext nil storage + empty project + endSeatWorkerSession error + helpers.
	dNil, err := dispatchLeadPlanFromWhatsNext(ctx, logger, nil, root, "seat-w3", objects.ConstPersonaDefaultOperator)
	require.NoError(t, err)
	assert.Equal(t, "no_storage", dNil.Skipped)
	dEmpty, err := dispatchLeadPlanFromWhatsNext(ctx, logger, provider, root, "seat-w3", objects.ConstPersonaDefaultOperator)
	require.NoError(t, err)
	assert.NotEmpty(t, dEmpty.Skipped)
	require.Error(t, endSeatWorkerSession(ctx, root, "SES-NONEXISTENT", "completed", "", provider))
	assert.NotEmpty(t, seatWorkerMCPServePath(root))
	assert.NotEmpty(t, string(seatWorkerWorkClass("docs eval findings")))
}

func TestBoundaryW3_RosterUsageIngestBatchDAGAndStatusHeartbeat(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// formatParallelBatchPlanText with conflict domains & dependencies.
	plan := &batchdag.Plan{
		PlanID: "PLAN-DAG-1", PlanBranch: "integration/plan-dag-1", TotalTasks: 1, TotalWaves: 1,
		Waves: []batchdag.BatchWave{{
			Wave: 1,
			Tasks: []batchdag.BatchTask{{
				ID: "ITEM-1", Title: "Build DAG", Branch: "agent/item-1", WorktreePath: "/wt/1",
				ConflictDomains: []string{"pkg/a"}, DependsOn: []string{"ITEM-0"},
			}},
		}},
	}
	dagText := formatParallelBatchPlanText("Parallel Plan", plan)
	assert.Contains(t, dagText, "Parallel Batch DAG")
	assert.Contains(t, dagText, "domains  : pkg/a")
	assert.Contains(t, dagText, "depends  : ITEM-0")

	// HeartbeatComplianceFromCAPStatus + HeartbeatComplianceFromModTime + isStalePendingVerification.
	assert.Equal(t, "", HeartbeatComplianceFromCAPStatus(capStatusPayload{Enabled: false}))
	assert.Equal(t, policyHeartbeatStale, HeartbeatComplianceFromCAPStatus(capStatusPayload{Enabled: true, HeartbeatOverdue: true}))
	assert.Equal(t, policyHeartbeatOK, HeartbeatComplianceFromCAPStatus(capStatusPayload{Enabled: true, LastHeartbeat: map[string]any{"timestamp": time.Now().UTC().Format(time.RFC3339)}}))
	assert.Equal(t, policyHeartbeatStale, HeartbeatComplianceFromCAPStatus(capStatusPayload{Enabled: true, HeartbeatStale: true}))
	assert.Equal(t, policyNoActivity, HeartbeatComplianceFromCAPStatus(capStatusPayload{Enabled: true}))
	assert.Equal(t, policyNoActivity, HeartbeatComplianceFromModTime(time.Time{}))
	assert.Equal(t, policyHeartbeatOK, HeartbeatComplianceFromModTime(time.Now().UTC()))
	assert.Equal(t, policyHeartbeatStale, HeartbeatComplianceFromModTime(time.Now().UTC().Add(-2*time.Hour)))
	assert.False(t, isStalePendingVerification(objects.ObjectStatusInProgress, time.Time{}, time.Now()))
	assert.True(t, isStalePendingVerification(objects.ObjectStatusPendingVerification, time.Time{}, time.Now()))

	// renderUsageIngestTable with all optional sections + runAgentUsageIngest table & json.
	emptyDir := t.TempDir()
	tbl := renderUsageIngestTable(swarm.UsageIngestResult{
		Vendor: "claude_code", TranscriptDir: emptyDir, LedgerPath: filepath.Join(emptyDir, "ledger.jsonl"),
		AttributedRecords: 2, MalformedLines: 1, IngestedCostUSD: 0.12, UnpricedRecords: 1,
	})
	assert.Contains(t, tbl, "Kernel Attributed:")
	assert.Contains(t, tbl, "Unpriced Records:")
	outTbl, err := executeAgentCommand(t, root, provider, "usage", "ingest", "--vendor", "claude_code", "--dir", emptyDir)
	require.NoError(t, err)
	assert.Contains(t, outTbl, "Host LLM Usage Ingest")
	outJSON, err := executeAgentCommand(t, root, provider, "usage", "ingest", "--vendor", "claude_code", "--dir", emptyDir, "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, outJSON, "claude_code")

	// runRosterExport nil/empty processor guard + dry-run command execution.
	require.Error(t, runRosterExport(NewRosterExportCmd(), nil, &cli.Processor{}))
	outRoster, err := executeAgentCommand(t, root, provider, "roster", "export", "--vendor", "claude_code", "--dry-run", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, outRoster, "persona_count")
}

func TestBoundaryW3_SeatWorkerLanesRevertAndKernelFill(t *testing.T) {
	root := t.TempDir()

	// envMappedLane JSON & CSV pairs, plus loadConfiguredWorkerLane and dynamic derivations.
	t.Setenv(zqkenv.WorkerLane().Name(), "")
	t.Setenv(zqkenv.SeatWorkerLane().Name(), "")
	t.Setenv(zqkenv.WorkerLanes().Name(), `{"PER-TEST":"json-lane"}`)
	assert.Equal(t, "json-lane", seatWorkerLaneWithRoot(root, "PER-TEST", "seat-1"))
	t.Setenv(zqkenv.WorkerLanes().Name(), "seat-csv=csv-lane,other=x")
	assert.Equal(t, "csv-lane", seatWorkerLaneWithRoot(root, "PER-NONE", "seat-csv"))
	t.Setenv(zqkenv.WorkerLanes().Name(), "")

	laneCfgPath := paths.AgentRuntimeFile(root, "worker_lanes.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(laneCfgPath)))
	require.NoError(t, fileutil.WriteFile(laneCfgPath, []byte(`{"lanes":{"PER-CFG":"cfg-lane"}}`), 0o600))
	assert.Equal(t, "cfg-lane", seatWorkerLaneWithRoot(root, "PER-CFG", "seat-2"))
	assert.Equal(t, "alpha", seatWorkerLaneWithRoot(root, "PER-ORCH-ALPHA", ""))
	assert.Equal(t, "beta", seatWorkerLaneWithRoot(root, "ORCH-BETA", ""))
	assert.Len(t, seatWorkerLaneWithRoot(root, "", "seat-hash-only"), 8)
	assert.Equal(t, seatWorkerLaneUnknown, seatWorkerLaneWithRoot(root, "", ""))

	// revertSeatWrites: empty root error, traversal failure, kernel-data skip, untracked file removal.
	require.Error(t, revertSeatWrites(context.Background(), "", []string{"a.txt"}))
	untracked := filepath.Join(root, "temp-output.txt")
	require.NoError(t, fileutil.WriteFile(untracked, []byte("hello"), 0o600))
	err := revertSeatWrites(context.Background(), root, []string{"", ".zqk/process/keep.yaml", "temp-output.txt", "../escape.txt"})
	require.Error(t, err)
	assert.False(t, fileutil.Exists(untracked))

	// submitKernelFill: nil/disabled/blank/cooldown + successful fake CLI submission.
	ctx := context.Background()
	msg, err := submitKernelFill(ctx, root, nil)
	require.NoError(t, err)
	assert.Empty(t, msg)
	msg, err = submitKernelFill(ctx, root, &whatsnext.FillItem{AutoSubmit: true, SubmitArgs: "   "})
	require.NoError(t, err)
	assert.Empty(t, msg)
	fakeCLI := filepath.Join(root, "bin", "zqk")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(fakeCLI)))
	require.NoError(t, fileutil.WriteFile(fakeCLI, []byte("#!/bin/sh\necho submitted-fill-ok\n"), 0o755))
	res, err := submitKernelFill(ctx, root, &whatsnext.FillItem{Kind: "audit_fill", AutoSubmit: true, SubmitArgs: "workflow whats-next"})
	require.NoError(t, err)
	assert.Equal(t, "submitted-fill-ok", res)
	cooldownRes, err := submitKernelFill(ctx, root, &whatsnext.FillItem{Kind: "audit_fill", AutoSubmit: true, SubmitArgs: "workflow whats-next"})
	require.NoError(t, err)
	assert.Contains(t, cooldownRes, "already_submitted")
}

func initBoundaryGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "boundary@example.com"},
		{"config", "user.name", "Boundary Test"},
	} {
		c := execwrap.Command("git", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dir, "README.md"), []byte("boundary\n")))
	for _, args := range [][]string{{"add", "README.md"}, {"commit", "-m", "init"}} {
		c := execwrap.Command("git", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
}

func TestBoundaryW3_ExecuteNativeSwarmAndFinalizePaths(t *testing.T) {
	root, provider, secCtx := newBoundaryAgentEnv(t)
	initBoundaryGitRepo(t, root)
	proc := newBoundaryAgentProc(t, root)
	ctx := context.Background()

	var out bytes.Buffer
	cmd := NewOrchestrateCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &out))
	state := &orchestratorState{
		cmd: cmd, proc: proc, sp: provider, secCtx: secCtx,
		planID: "PLAN-SWARM-W3", title: "Swarm W3",
		opts: OrchestrateOptions{SessionID: "SES-SWARM-W3"},
	}

	swarmBin := filepath.Join(t.TempDir(), "zqk-swarm.test")
	require.NoError(t, fileutil.WriteFile(swarmBin, []byte("#!/bin/sh\ncase \"$*\" in\n*ATK-SW-FAIL-1*) echo fail; exit 1 ;;\n*) echo done; exit 0 ;;\nesac\n"), 0o755))

	require.NoError(t, storage.DrainChangeJournal(ctx))
	origArg0 := os.Args[0]
	os.Args[0] = swarmBin
	t.Cleanup(func() {
		assert.NoError(t, storage.DrainChangeJournal(context.Background()))
		os.Args[0] = origArg0
	})

	for _, id := range []string{"ATK-SW-DOC-1", "ATK-SW-FAIL-1", "ATK-SW-CODE-1"} {
		require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyID: id,
			objects.FieldKeyTitle: "Swarm " + id, objects.FieldKeyDescription: "Swarm task " + id,
			objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
			objects.FieldKeyEstimatedEffort: "1h",
		}))
	}

	// 1. docs_eval success path executes script and finalizes pending_verification.
	require.NoError(t, executeNativeSwarmProcess(ctx, state, "ATK-SW-DOC-1", "BLI-1", objects.ConstPersonaDefaultOperator, "docs_eval audit", "standard", "docs_eval findings", time.Minute))
	assert.Contains(t, out.String(), "completed docs_eval task")

	// 2. Failing script exercises recordOrchestrationExecutorFailure and returns error.
	require.Error(t, executeNativeSwarmProcess(ctx, state, "ATK-SW-FAIL-1", "BLI-2", objects.ConstPersonaDefaultOperator, "docs_eval fail", "standard", "docs_eval", time.Minute))

	// 3. Coding worktree path creates worktree, seeds runtime, executes script, and fails closed on empty commit manifest.
	err := executeNativeSwarmProcess(ctx, state, "ATK-SW-CODE-1", "BLI-3", objects.ConstPersonaDefaultOperator, "Implement codec", "standard", "Write Go code", time.Minute)
	require.Error(t, err)
}

func TestBoundaryW3_SeatWorkerNonCommsOrchestrateAndExecRoot(t *testing.T) {
	root, provider, secCtx, ctx := newBoundaryAgentGitEnv(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// 1. Append a real steering event so peer_ack succeeds on all handleNonCommsWithAgentX branches.
	ev1, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root, AgentID: "coord", ToAgentID: "seat-nc-1",
		Sender: agentfeed.FeedSenderHumanSteer, EventType: agentfeed.FeedEventTypeSteering,
		Message: "steer 1", SkipEnabledCheck: true,
	})
	require.NoError(t, err)
	item1 := agentfeed.CorrespondenceItem{EventID: ev1.EventID}

	// Orchestrate directive parse error parks cleanly.
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, root, "seat-nc-1", objects.ConstPersonaDefaultOperator, "SES-NC-1", item1, "ORCHESTRATE_PLAN: "))
	// No ATK ID refuses via skip ack.
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, root, "seat-nc-1", objects.ConstPersonaDefaultOperator, "SES-NC-1", item1, "plain text without task"))
	// Nonexistent ATK fails claim and parks via skip ack.
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, root, "seat-nc-1", objects.ConstPersonaDefaultOperator, "SES-NC-1", item1, "work on ATK-9999-beef"))

	// Seed real docs_eval ATK and exhaust attempts -> parked branch returns nil.
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyID: "ATK-2001-abcd",
		objects.FieldKeyTitle: "docs_eval audit", objects.FieldKeyDescription: "docs_eval markdown findings",
		objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}))
	aKey := agentfeed.SeatAttemptKey(ev1.EventID, "ATK-2001-abcd")
	for i := 0; i < seatWorkerMaxEventAttempts; i++ {
		_, rErr := agentfeed.RecordSeatEventAttempt(root, "seat-nc-1", aKey)
		require.NoError(t, rErr)
	}
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, root, "seat-nc-1", objects.ConstPersonaDefaultOperator, "SES-NC-1", item1, "docs_eval ATK-2001-abcd"))

	// resolveAgentXExecRoot coding worktree isolation in real git repo.
	wt, err := resolveAgentXExecRoot(ctx, logger, provider, secCtx, root, ev1.EventID, "ATK-3001-cafe", "implement go package")
	require.NoError(t, err)
	assert.NotEqual(t, root, wt)
}

func TestBoundaryW3_SyncLoopWorktreeMergeTeardownAndMutationTx(t *testing.T) {
	root, provider, secCtx, ctx := newBoundaryAgentGitEnv(t)

	// Create isolated agent worktree so mergeAgentWorktreeOnSuccess & teardownAgentWorktree run end to end.
	taskID := "ATK-SL-WT-1"
	wtPath, err := ensureOrchestrationWorktree(ctx, root, taskID)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(wtPath, "change.txt"), []byte("ok\n")))

	origCheck := worktreeBuildCheck
	t.Cleanup(func() { worktreeBuildCheck = origCheck })
	worktreeBuildCheck = func(context.Context, string) error { return nil }

	var out bytes.Buffer
	cmd := NewSyncLoopCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &out))
	wtProc := newBoundaryAgentProc(t, wtPath)
	runner := &syncLoopRunner{
		cmd: cmd, proc: wtProc, sp: provider, secCtx: secCtx, taskID: taskID,
		auditStream: audit.NewAuditStream(root), validator: mutation.NewValidator(nil),
	}
	assert.Equal(t, objects.ObjectStatusImplemented, runner.mergeAgentWorktreeOnSuccess(ctx))
	runner.teardownAgentWorktree(ctx)

	// Non-worktree teardown logs skip cleanly.
	runner.proc = newBoundaryAgentProc(t, root)
	runner.teardownAgentWorktree(ctx)

	// Policy overlay aggregation + prepareTaskInProgress + applyStateMutationWithFields + ActionCreateNode rollback.
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindPolicy, objects.FieldKeyID: "POL-CODE-SL-OV-1",
		objects.FieldKeyTitle: "Overlay Policy", objects.FieldKeyDescription: "Overlay desc",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyApplicability:      map[string]any{"object_types": []any{objects.KindAgentTask}},
		objects.FieldKeyValidationOverlays: []any{map[string]any{"name": "ov1", "status": "pending"}},
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyID: "ATK-PREP-1",
		objects.FieldKeyTitle: "Prep Task", objects.FieldKeyDescription: "Preparation task description for sync loop",
		objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeyTaskSteps: []any{map[string]any{"name": "s1", "status": objects.ObjectStatusPending}},
	}))
	runner.taskID = "ATK-PREP-1"
	taskObj, err := provider.Read(ctx, secCtx, "ATK-PREP-1")
	require.NoError(t, err)
	steps := runner.aggregateValidationSteps(ctx, taskObj)
	assert.GreaterOrEqual(t, len(steps), 2)
	require.NoError(t, runner.prepareTaskInProgress(ctx, taskObj, objects.ObjectStatusPendingVerification, steps))
	require.NoError(t, applyStateMutationWithFields(ctx, secCtx, provider, "ATK-PREP-1", objects.KindAgentTask, runner.validator, runner.auditStream, objects.ObjectStatusInProgress, map[string]any{"id": "ignored", "notes": "extra"}))

	tx, err := provider.BeginTransaction(ctx)
	require.NoError(t, err)
	badCreate := &mutation.Mutation{Action: mutation.ActionCreateNode, TargetID: "ATK-BAD", TargetKind: objects.KindAgentTask, Fields: map[string]any{}}
	require.Error(t, runner.applyTransactionMutation(ctx, tx, "ik-bad-create", badCreate))
}

func TestBoundaryW3_HooksSessionStartPreCommandPreEditAndContinuation(t *testing.T) {
	root, provider, secCtx := newBoundaryAgentEnv(t)
	ctx := pkgctx.WithPromoteOnCreate(context.Background())

	// Seed plans and backlogs across all 4 statuses for collectSessionStartBrief & loadBacklogStatusCounts.
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRIO-SS-1",
		objects.FieldKeyTitle: "Session Plan", objects.FieldKeyDescription: "Session start priority plan description",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}))
	for idx, st := range []string{"planned", "in_progress", "exploring", "validated"} {
		require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyID: "BLI-SS-" + string(rune('A'+idx)),
			objects.FieldKeyTitle: "BLI " + st, objects.FieldKeyDescription: "Backlog item description for " + st,
			objects.FieldKeyStatus: st,
		}))
	}
	pl, ip, ex, va := loadBacklogStatusCounts(ctx, secCtx, provider)
	assert.GreaterOrEqual(t, pl+ip+ex+va, 4)

	// newSessionStartHookCmd execution + renderPlainSessionStartBrief.
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	ssCmd := newSessionStartHookCmd()
	var ssOut bytes.Buffer
	ssCmd.SetIn(strings.NewReader(`{"conversation_id":"conv-ss-1"}`))
	ssCmd.SetOut(&ssOut)
	ssCmd.SetArgs([]string{"--vendor", "generic", "--project-root", root})
	require.NoError(t, ssCmd.Execute())
	assert.Contains(t, ssOut.String(), "PRIO-SS-1")

	// NewPreCommandHookCmd across antigravity, claude_code, and cursor vendors.
	for _, v := range []string{"antigravity", "claude_code", "cursor"} {
		pcCmd := NewPreCommandHookCmd()
		var pcOut, pcErr bytes.Buffer
		pcCmd.SetIn(strings.NewReader(`{"command":"echo ok"}`))
		pcCmd.SetOut(&pcOut)
		pcCmd.SetErr(&pcErr)
		pcCmd.SetArgs([]string{"--vendor", v, "--project-root", root, "--max-tokens", "1000", "--format", "json", "--enforce-outbound-guard"})
		require.NoError(t, pcCmd.Execute())
	}

	// resolveHookVendorAndProjectRoot + resolvePreEditBaseAndRoot + resolveContinuationSeatID + newContinuationHookCmd.
	rv, rp := resolveHookVendorAndProjectRoot(ssCmd, "fallback-v", "fallback-r")
	assert.Equal(t, "generic", rv)
	assert.Equal(t, root, rp)
	b1, r1 := resolvePreEditBaseAndRoot("", claudeCodeHookInput{WorkspaceRoots: []string{root}})
	assert.Equal(t, root, b1)
	assert.Equal(t, root, r1)
	b2, r2 := resolvePreEditBaseAndRoot("", claudeCodeHookInput{})
	assert.NotEmpty(t, b2+r2)

	t.Setenv("ZQK_AGENT_ID", "env-seat-1")
	assert.Equal(t, "env-seat-1", resolveContinuationSeatID(root, ""))
	t.Setenv("ZQK_AGENT_ID", "")
	assert.NotEmpty(t, resolveContinuationSeatID(root, ""))

	contCmd := newContinuationHookCmd()
	var contOut bytes.Buffer
	contCmd.SetIn(strings.NewReader(`{}`))
	contCmd.SetOut(&contOut)
	contCmd.SetArgs([]string{"--vendor", "generic", "--require-gate"})
	require.NoError(t, contCmd.Execute())
}

func newBoundaryAgentProcEnv(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext, *cli.Processor, context.Context) {
	t.Helper()
	root, provider, secCtx := newBoundaryAgentEnv(t)
	return root, provider, secCtx, newBoundaryAgentProc(t, root), context.Background()
}

func TestBoundaryW3_OrchestrateDeliveryMintTransitionStepsAndAgentNew(t *testing.T) {
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)

	// 1. resolveOrchestrateWorkerDelivery across runtime/subagent/gemini/coder_agent skill fallback.
	state := &orchestratorState{
		cmd: NewOrchestrateCmd(), proc: proc, sp: provider, secCtx: secCtx,
		planID: "PRIO-DELIV-W3", title: "Delivery W3",
		opts: OrchestrateOptions{SessionID: "SES-DELIV-W3"},
	}
	transport := meshbroker.NewMCPClientTransport(root)
	d1, s1 := resolveOrchestrateWorkerDelivery(ctx, state, koi.Wrap(map[string]any{"runtime": "subagent"}), "Task A", "gpu", "coder_agent", transport)
	assert.Empty(t, s1)
	assert.Nil(t, d1)
	d2, s2 := resolveOrchestrateWorkerDelivery(ctx, state, koi.Wrap(map[string]any{}), "Task B", "", "gemini-pro", transport)
	assert.Empty(t, s2)
	assert.Nil(t, d2)

	// 2. mintOrchestratedTaskEnvelope: fresh create, then reuse on second call.
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID: "PRIO-DELIV-W3", objects.FieldKeyKind: objects.KindPriorityPlan,
		objects.FieldKeyTitle: "Delivery W3", objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyDescription:   "Delivery W3 priority plan fixture",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	item := map[string]any{
		objects.FieldKeyID: "BLI-MINT-W3", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "Mint W3 Item", objects.FieldKeyDescription: "Implement deterministic mint workflow coverage",
		objects.FieldKeyStatus:             objects.ObjectStatusPlanned,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}
	require.NoError(t, provider.Create(ctx, secCtx, item))
	id1, err := mintOrchestratedTaskEnvelope(ctx, state, item)
	require.NoError(t, err)
	assert.NotEmpty(t, id1)
	id2, err := mintOrchestratedTaskEnvelope(ctx, state, item)
	require.NoError(t, err)
	assert.Equal(t, id1, id2)

	// 3. agentTaskTransitionSteps across all source and target statuses.
	assert.Nil(t, agentTaskTransitionSteps("in_progress", "in_progress"))
	assert.Equal(t, []string{objects.ObjectStatusError}, agentTaskTransitionSteps("approved", objects.ObjectStatusError))
	assert.Equal(t, []string{"custom"}, agentTaskTransitionSteps("approved", "custom"))
	for _, src := range []string{
		objects.ObjectStatusConceptual, objects.ObjectStatusOriginated, objects.ObjectStatusProposed,
		objects.ObjectStatusApproved, objects.ObjectStatusInProgress, "unknown_status",
	} {
		steps := agentTaskTransitionSteps(src, objects.ObjectStatusPendingVerification)
		assert.Contains(t, steps, objects.ObjectStatusPendingVerification)
	}

	// 4. executeAgentCommand("new", ...) exercises runAgentNew short description auto-fill & commit.
	newOut, err := executeAgentCommand(t, root, provider, "new", "BoundaryScout", "--description", "short")
	require.NoError(t, err)
	assert.NotEmpty(t, newOut)
}

func TestBoundaryW3_DispatchLeadPlanAndCompactRefsAndModelTier(t *testing.T) {
	root, provider, secCtx, ctx, logger := newBoundaryAgentLogEnv(t)

	// 1. Seed active priority_plan + planned BLI to exercise dispatchLeadPlanFromWhatsNext end-to-end.
	pCtx := pkgctx.WithPromoteOnCreate(ctx)
	require.NoError(t, provider.Create(pCtx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRIO-LEAD-W3",
		objects.FieldKeyTitle: "Lead Plan W3", objects.FieldKeyDescription: "Lead priority plan description for dispatch",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyPersonaRefs: []any{objects.ConstPersonaDefaultOperator},
	}))
	require.NoError(t, provider.Create(pCtx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyID: "BLI-LEAD-W3",
		objects.FieldKeyTitle: "Lead BLI", objects.FieldKeyDescription: "Lead backlog item description for dispatch",
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: "PRIO-LEAD-W3",
		objects.FieldKeyModelTier:       "heavy",
	}))
	disp, err := dispatchLeadPlanFromWhatsNext(ctx, logger, provider, root, "coord-w3", objects.ConstPersonaDefaultOperator)
	require.NoError(t, err)
	assert.NotEmpty(t, disp.EventID+disp.Skipped)

	// 2. extractTaskModelTier storage lookup fallback from related_object_refs + compactRefValues.
	tier, ok := extractTaskModelTier(ctx, secCtx, provider, map[string]any{
		objects.FieldKeyKind:              objects.KindAgentTask,
		objects.FieldKeyRelatedObjectRefs: []any{"NON-BLI-1", "BLI-LEAD-W3"},
	}, nil)
	assert.True(t, ok)
	assert.Equal(t, "heavy", string(tier))
	assert.Equal(t, []string{"A", "A", "B"}, compactRefValues([]any{"A", " ", "A", "B"}))
	assert.Equal(t, []string{"C"}, compactRefValues("C"))
	assert.Empty(t, compactRefValues(123))

	// 3. initSyncLoopLLM (with provider_profile) + runLLMPhase error handling.
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: "provider_profile", objects.FieldKeyID: "PPRV-SL-W3",
		objects.FieldKeyTitle: "SL Profile", objects.FieldKeyStatus: objects.ObjectStatusApproved,
		objects.FieldKeyBaseURL: "http://127.0.0.1:11434/v1", objects.FieldKeyModelID: "sl-model",
		objects.FieldKeyEndpointType: "openai_compatible", "context_window_limit": 32768, "max_tool_schema_bytes": 65536,
	}))
	llmCli, tt := initSyncLoopLLM(ctx, secCtx, provider)
	assert.NotNil(t, llmCli)
	assert.NotNil(t, tt)
	cmd := NewSyncLoopCmd()
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &buf))
	runner := &syncLoopRunner{
		cmd: cmd, sp: provider, secCtx: secCtx, taskID: "ATK-LLM-W3",
		auditStream: audit.NewAuditStream(root), validator: mutation.NewValidator(nil),
		llmClient: &boundaryStubLLMClient{err: errors.New("llm down")}, tokenTracker: tt,
	}
	require.Error(t, runner.runLLMPhase(ctx, map[string]any{objects.FieldKeyID: "ATK-LLM-W3"}, nil))
}

func TestBoundaryW3_SeatWorkerFailureRevertAndBootRankHelpers(t *testing.T) {
	root, provider, secCtx, ctx := newBoundaryAgentGitEnv(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// 1. handleAgentXRunFailure: first attempt returns error; exhausted attempts revert writes + park peer_ack.
	ev, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root, AgentID: "coord", ToAgentID: "seat-fail-1",
		Sender: agentfeed.FeedSenderHumanSteer, EventType: agentfeed.FeedEventTypeSteering,
		Message: "run task", SkipEnabledCheck: true,
	})
	require.NoError(t, err)
	item := agentfeed.CorrespondenceItem{EventID: ev.EventID}
	aKey := agentfeed.SeatAttemptKey(ev.EventID, "ATK-FAIL-W3")
	written := filepath.Join(root, "temp_reject.txt")
	require.NoError(t, fileutil.WriteSecureFile(written, []byte("reject\n")))

	require.Error(t, handleAgentXRunFailure(ctx, logger, root, "seat-fail-1", objects.ConstPersonaDefaultOperator, "SES-F1", "eng-1", aKey, item, []string{written}, errors.New("boom")))
	for i := 1; i < seatWorkerMaxEventAttempts-1; i++ {
		_, rErr := agentfeed.RecordSeatEventAttempt(root, "seat-fail-1", aKey)
		require.NoError(t, rErr)
	}
	require.NoError(t, handleAgentXRunFailure(ctx, logger, root, "seat-fail-1", objects.ConstPersonaDefaultOperator, "SES-F1", "eng-1", aKey, item, []string{written}, errors.New("boom-final")))

	// 2. handleOrchestratePlanDirective (non-executable plan status skip) + resolveAgentXExecRoot (docs_eval).
	pCtx := pkgctx.WithPromoteOnCreate(ctx)
	require.NoError(t, provider.Create(pCtx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRIO-ORCH-W3",
		objects.FieldKeyTitle: "Draft Plan", objects.FieldKeyDescription: "Non-executable priority plan description",
		objects.FieldKeyStatus: objects.ObjectStatusProposed,
	}))
	require.NoError(t, handleOrchestratePlanDirective(ctx, provider, secCtx, root, "seat-fail-1", objects.ConstPersonaDefaultOperator, "SES-F1", item, "PRIO-ORCH-W3", nil))

	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyID: "ATK-DOC-W3",
		objects.FieldKeyTitle: "docs_eval review", objects.FieldKeyDescription: "docs_eval markdown findings audit",
		objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}))
	gotRoot, err := resolveAgentXExecRoot(ctx, logger, provider, secCtx, root, ev.EventID, "ATK-DOC-W3", "review")
	require.NoError(t, err)
	assert.Equal(t, root, gotRoot)

	// 3. ensureOrchestrationWorktree: broken non-git dir replaced, then existing checkout reset cleanly.
	brokenDir := paths.AgentWorktreeDir(root, "ATK-WT-W3")
	require.NoError(t, fileutil.EnsureDir(brokenDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(brokenDir, "junk.txt"), []byte("x")))
	wt1, err := ensureOrchestrationWorktree(ctx, root, "ATK-WT-W3")
	require.NoError(t, err)
	wt2, err := ensureOrchestrationWorktree(ctx, root, "ATK-WT-W3")
	require.NoError(t, err)
	assert.Equal(t, wt1, wt2)

	// 4. bliStatusRank + firstStringRef + formatCompactTaskContext.
	for i, st := range []string{"in_progress", "planned", "validated", "originated", "blocked", "other"} {
		assert.Equal(t, i, bliStatusRank(st))
	}
	assert.Equal(t, "s1", firstStringRef([]string{" s1 "}))
	assert.Equal(t, "a1", firstStringRef([]any{" ", " a1 "}))
	assert.Equal(t, "str1", firstStringRef(" str1 "))
	assert.Empty(t, firstStringRef(42))
	assert.Empty(t, formatCompactTaskContext(nil, nil))
	assert.Contains(t, formatCompactTaskContext(map[string]any{
		objects.FieldKeyID: "ATK-1", objects.FieldKeyTitle: "T1", objects.FieldKeyDescription: "Compact summary text",
	}, nil), "Compact summary text")
}

func TestBoundaryW3_ExecuteCAPContinuationBudgetAndUsageHelpers(t *testing.T) {
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)

	// 1. validateExecuteMCPProfile, timeout stderr, persistExecuteLog, writeExecuteOutput, formatTaskStepsSection.
	require.NoError(t, validateExecuteMCPProfile(""))
	require.NoError(t, validateExecuteMCPProfile("full"))
	require.Error(t, validateExecuteMCPProfile("not-a-valid-profile"))
	require.Error(t, validateExecuteMCPProfile("read_only"))

	dCtx, dCancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer dCancel()
	assert.True(t, isExecuteTimeoutError(ctx, context.DeadlineExceeded))
	assert.True(t, isExecuteTimeoutError(dCtx, errors.New("other")))
	assert.False(t, isExecuteTimeoutError(ctx, errors.New("other")))

	errCmd := &cobra.Command{Use: "exec", SilenceErrors: true}
	var errOut, stdOut bytes.Buffer
	errCmd.SetErr(&errOut)
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &stdOut))
	writeExecuteTimeoutStderr(nil, errors.New("ignored"))
	writeExecuteTimeoutStderr(errCmd, errors.New("timed out"))
	assert.Contains(t, errOut.String(), "timed out")
	persistExecuteLog(proc, "EX-W3-1", "prompt body", "result body")
	writeExecuteOutput(errCmd, proc, "exec output\n")
	assert.Contains(t, stdOut.String(), "exec output")
	assert.NotEmpty(t, formatTaskStepsSection([]any{map[string]any{"title": "Step 1", "status": "pending"}}))
	assert.NotEmpty(t, resolveExecuteAssigneePersonaRef(ctx, secCtx, provider))

	// 2. renderCAPGateOutput (text/json/yaml/bad) + renderCAPGateText with all optional fields.
	state := community.CAPGateState{
		Enabled: true, OperatorEngaged: true, Vendor: "cursor", AgentID: "seat-1",
		SessionID: "SES-1", DispatchMode: "auto", PermissionMode: "default", AllowedTools: []string{"read_file"},
	}
	for _, fmtName := range []string{"text", "json", "yaml"} {
		c := &cobra.Command{Use: "cap"}
		var b bytes.Buffer
		c.SetOut(&b)
		require.NoError(t, renderCAPGateOutput(c, fmtName, state, func(w io.Writer) error {
			return renderCAPGateText(w, "CAP Gate", state)
		}))
		assert.NotEmpty(t, b.String())
	}
	require.Error(t, renderCAPGateOutput(&cobra.Command{}, "xml", state, nil))

	// 3. Continuation budget persistence (empty root, missing, bad JSON, round-trip) + policyExistsInStorage.
	assert.Zero(t, loadContinuationBudget("").ConsecutiveContinuations)
	saveContinuationBudget("", continuationBudgetState{ConsecutiveContinuations: 1})
	badPath := continuationBudgetPathForSeat(root, "seat-bad")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(badPath)))
	require.NoError(t, fileutil.WriteSecureFile(badPath, []byte("{bad")))
	assert.Zero(t, loadContinuationBudgetForSeat(root, "seat-bad").ConsecutiveContinuations)
	saveContinuationBudget(root, continuationBudgetState{ConsecutiveContinuations: 3})
	assert.Equal(t, 3, loadContinuationBudget(root).ConsecutiveContinuations)
	assert.False(t, policyExistsInStorage(ctx, secCtx, nil, "POL-1"))
	assert.False(t, policyExistsInStorage(ctx, secCtx, provider, " "))
	assert.False(t, policyExistsInStorage(ctx, secCtx, provider, "POL-CODE-MISSING"))

	// 4. parseUsageRunOptions negative limit & invalid since errors.
	uCmd := NewUsageCmd()
	require.NoError(t, uCmd.Flags().Set(usageFlagLimit, "-1"))
	_, err := parseUsageRunOptions(uCmd)
	require.Error(t, err)
	uCmd2 := NewUsageCmd()
	require.NoError(t, uCmd2.Flags().Set(usageFlagSince, "not-a-duration"))
	_, err = parseUsageRunOptions(uCmd2)
	require.Error(t, err)
}

func TestBoundaryW3_ChatResponderCursorsAndPreCommandHookEdges(t *testing.T) {
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)

	// 1. loadChatResponderCursors (missing, null, bad JSON, populated) + saveChatResponderCursor + runChatResponder.
	c0, err := loadChatResponderCursors(root)
	require.NoError(t, err)
	assert.Empty(t, c0)
	curPath := chatResponderStatePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(curPath)))
	require.NoError(t, fileutil.WriteSecureFile(curPath, []byte("null")))
	cNull, err := loadChatResponderCursors(root)
	require.NoError(t, err)
	assert.Empty(t, cNull)
	require.NoError(t, fileutil.WriteSecureFile(curPath, []byte("{bad")))
	_, err = loadChatResponderCursors(root)
	require.Error(t, err)
	require.NoError(t, saveChatResponderCursor(root, "conv-1", 42, time.Now().UTC()))
	cSaved, err := loadChatResponderCursors(root)
	require.NoError(t, err)
	assert.Equal(t, int64(42), cSaved["conv-1"].LastStep)
	chatCmd := NewChatResponderCmd()
	var chatOut bytes.Buffer
	chatCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &chatOut))
	require.NoError(t, runChatResponder(chatCmd, nil, proc))

	// 2. runPreCommandHookClaudeOrCursor: nil errOut/routeFn, empty stdin, invalid JSON, zgrep compliant, outbound block.
	require.NoError(t, runPreCommandHookClaudeOrCursor(ctx, "cursor", root, 1000, false, strings.NewReader(""), nil, nil))
	var hookErr bytes.Buffer
	require.NoError(t, runPreCommandHookClaudeOrCursor(ctx, "claude_code", root, 1000, false, strings.NewReader("{bad"), &hookErr, nil))
	assert.Contains(t, hookErr.String(), "invalid PreToolUse JSON")
	require.NoError(t, runPreCommandHookClaudeOrCursor(ctx, "cursor", root, 1000, false, strings.NewReader(`{"tool_input":{"command":"zqk grep foo"}}`), &hookErr, nil))
	require.Error(t, runPreCommandHookClaudeOrCursor(ctx, "cursor", root, 1000, true, strings.NewReader(`{"tool_input":{"command":"git push origin main"}}`), &hookErr, nil))

	// 3. mergeAgentWorktreeOnSuccess build-gate failure + non-worktree error.
	origCheck := worktreeBuildCheck
	t.Cleanup(func() { worktreeBuildCheck = origCheck })
	worktreeBuildCheck = func(context.Context, string) error { return errors.New("build fail") }
	var slOut bytes.Buffer
	slCmd := NewSyncLoopCmd()
	slCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &slOut))
	runner := &syncLoopRunner{cmd: slCmd, proc: proc, sp: provider, secCtx: secCtx, taskID: "ATK-MG-ERR"}
	assert.Equal(t, objects.ObjectStatusError, runner.mergeAgentWorktreeOnSuccess(ctx))
	worktreeBuildCheck = func(context.Context, string) error { return nil }
	assert.Equal(t, objects.ObjectStatusError, runner.mergeAgentWorktreeOnSuccess(ctx))
}

func TestBoundaryW3_CAPStrictSessionStartHealthAndUsageByPlan(t *testing.T) {
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)
	assert.NotNil(t, provider)
	assert.NotNil(t, secCtx)
	assert.NotNil(t, ctx)

	// 1. evaluateCAPStrictHealth matrix + runCAPStop & runCAPStatus.
	require.NoError(t, evaluateCAPStrictHealth(capStatusPayload{Enabled: false}))
	require.NoError(t, evaluateCAPStrictHealth(capStatusPayload{Enabled: true, SchedulerRunning: true}))
	errWarn := evaluateCAPStrictHealth(capStatusPayload{
		Enabled: true, SchedulerRunning: false, HeartbeatOverdue: true, Quarantined: true, HealthWarning: "overloaded",
	})
	require.Error(t, errWarn)
	assert.Contains(t, errWarn.Error(), "overloaded")
	errNoWarn := evaluateCAPStrictHealth(capStatusPayload{Enabled: true, SchedulerRunning: false})
	require.Error(t, errNoWarn)
	require.Error(t, runCAPStop(&cobra.Command{}, nil, nil))
	require.Error(t, runCAPStatus(&cobra.Command{}, nil, nil))

	capRoot := NewCAPCmd()
	stopCmd, _, err := capRoot.Find([]string{"stop"})
	require.NoError(t, err)
	var stopOut bytes.Buffer
	stopCmd.SetOut(&stopOut)
	require.NoError(t, runCAPStop(stopCmd, nil, proc))
	assert.Contains(t, stopOut.String(), "CAP gate stopped")

	stCmd, _, err := capRoot.Find([]string{"status"})
	require.NoError(t, err)
	var stOut bytes.Buffer
	stCmd.SetOut(&stOut)
	require.NoError(t, stCmd.Flags().Set(capFlagStrict, "true"))
	require.NoError(t, runCAPStatus(stCmd, nil, proc))

	// 2. loadCachedActiveVision + loadCachedSessionHealth + renderPlainSessionStartBrief branches.
	alignPath := filepath.Join(root, paths.ProjectDataDir, whatsnext.AlignLatestRelativePath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignPath)))
	require.NoError(t, fileutil.WriteSecureFile(alignPath, []byte(`{"active_vision":"Ship deterministic kernel"}`)))
	assert.Equal(t, "Ship deterministic kernel", loadCachedActiveVision(root))
	healthPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, sessionCheckCacheLogFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(`{"summary":{"total_objects":12,"blocking_issues":1,"warnings":2,"pending_autofix_batches":1}}`)))
	h := loadCachedSessionHealth(root)
	require.NotNil(t, h)
	assert.Equal(t, 12, h.TotalObjects)

	briefMany := sessionStartBrief{
		ActiveVision: "Ship v1",
		ActivePlans: []sessionPlanSummary{
			{ID: "PRIO-1", Title: "P1", Status: "in_progress"},
			{ID: "PRIO-2", Status: "active"},
			{ID: "PRIO-3", Title: "P3", Status: "active"},
			{ID: "PRIO-4", Title: "P4", Status: "active"},
			{ID: "PRIO-5", Title: "P5", Status: "active"},
			{ID: "PRIO-6", Title: "P6", Status: "active"},
		},
		BacklogTotal: 2, BacklogCounts: map[string]int{"planned": 2},
		Health: h, DraftCount: 1,
	}
	rendered := formatSessionStartBrief("other", briefMany)
	assert.Contains(t, rendered, "Ship v1")
	assert.Contains(t, rendered, "more)")
	assert.Contains(t, renderPlainSessionStartBrief(sessionStartBrief{PlannedPlans: 2}), "2 planned")

	// 3. computeUsageSummary with byPlan=true + applyOptionalEnvInt64 env override.
	t.Setenv(usageEnvMaxTokens, "5000")
	uCmd := NewUsageCmd()
	val, err := applyOptionalEnvInt64(uCmd, usageFlagMaxTokens, usageEnvMaxTokens, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(5000), val)
	recs, sum, err := computeUsageSummary(root, usageRunOptions{byPlan: true})
	require.NoError(t, err)
	assert.NotNil(t, sum.BurnRate)
	assert.Empty(t, recs)
}

func TestBoundaryW3_ExecuteEngineFailurePreEditCmdAndUsageBudgetExceeded(t *testing.T) {
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)

	// 1. handleExecuteEngineFailure (timeout branch + non-timeout branch).
	cmd := &cobra.Command{Use: "execute", SilenceErrors: true}
	var errOut, stdOut bytes.Buffer
	cmd.SetErr(&errOut)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &stdOut))
	cfg := llm.DefaultConfig(ctx)
	eng := swarm.NewEngine(&boundaryStubLLMClient{}, nil, swarm.PreserveToolSchemas, "eng-w3")
	require.Error(t, handleExecuteEngineFailure(ctx, ctx, cmd, proc, cfg, eng, "EX-TO", "SES-1", "", time.Now(), context.DeadlineExceeded))
	assert.Contains(t, errOut.String(), "timed out")
	require.Error(t, handleExecuteEngineFailure(ctx, ctx, cmd, proc, cfg, eng, "EX-ERR", "SES-1", "", time.Now(), errors.New("engine fail")))
	assert.Contains(t, stdOut.String(), "engine fail")

	// 2. newPreEditHookCmd execution via RunE wrapper.
	peCmd := newPreEditHookCmd()
	var peOut bytes.Buffer
	peCmd.SetIn(strings.NewReader(`{"tool_name":"Write","tool_input":{"file_path":"README.md"}}`))
	peCmd.SetOut(&peOut)
	peCmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", root})
	require.NoError(t, peCmd.Execute())

	// 3. NewUsageCmd budget exceeded (cost + tokens) on seeded usage ledger record.
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp: time.Now().UTC().Format(time.RFC3339), TaskID: "ATK-U1", Provider: "openai",
		Model: "gpt-4o", PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500, CostUSD: 0.25, Status: "success",
	}))
	for _, flagArgs := range [][]string{
		{"--max-cost-usd", "0.01"},
		{"--max-tokens", "10"},
	} {
		uCmd := NewUsageCmd()
		var uOut bytes.Buffer
		uCmd.SetOut(&uOut)
		uCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &uOut))
		uCmd.SetArgs(flagArgs)
		require.Error(t, uCmd.Execute())
	}

	// 4. syncLoopRunner.runLLMPhase token budget exceeded branch (!budgetOK).
	tt := &swarm.TokenTracker{ContextWindow: 5}
	slCmd := NewSyncLoopCmd()
	var slOut bytes.Buffer
	slCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &slOut))
	runner := &syncLoopRunner{
		cmd: slCmd, sp: provider, secCtx: secCtx, taskID: "ATK-BUD-W3",
		auditStream: audit.NewAuditStream(root), validator: mutation.NewValidator(nil),
		llmClient: &boundaryStubLLMClient{}, tokenTracker: tt,
	}
	require.Error(t, runner.runLLMPhase(ctx, map[string]any{objects.FieldKeyID: "ATK-BUD-W3", objects.FieldKeyDescription: strings.Repeat("word ", 50)}, nil))
}
