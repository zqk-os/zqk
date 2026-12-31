package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type p372G01StubStore struct {
	storage.ObjectStorageProvider
	readObj    map[string]any
	readErr    error
	createErr  error
	beginTxErr error
	tx         storage.ObjectTransaction
}

func (s *p372G01StubStore) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	return s.readObj, s.readErr
}

func (s *p372G01StubStore) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return s.createErr
}

func (s *p372G01StubStore) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	return nil
}

func (s *p372G01StubStore) BeginTransaction(context.Context) (storage.ObjectTransaction, error) {
	if s.beginTxErr != nil {
		return nil, s.beginTxErr
	}
	return s.tx, nil
}

type p372G01StubTx struct {
	storage.ObjectTransaction
	createErrs  []error
	createCalls int
	commitErr   error
	rollbackErr error
}

func (tx *p372G01StubTx) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	idx := tx.createCalls
	tx.createCalls++
	if idx < len(tx.createErrs) {
		return tx.createErrs[idx]
	}
	return nil
}

func (tx *p372G01StubTx) Commit(context.Context) error {
	return tx.commitErr
}

func (tx *p372G01StubTx) Rollback(context.Context) error {
	return tx.rollbackErr
}

type p372G01ErrReader struct{ err error }

func (r p372G01ErrReader) Read([]byte) (int, error) { return 0, r.err }

func newP372G01Project(t *testing.T) (string, storage.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	t.Cleanup(cleanup)
	return tempDir, provider, t.Context(), pkgctx.NewSystemSecurityContext()
}

func TestPlan372Group01_SysprocUnix(t *testing.T) {
	t.Parallel()

	cmd := &exec.Cmd{}
	setAgentProcessGroup(cmd)
	require.NotNil(t, cmd.SysProcAttr)
	assert.True(t, cmd.SysProcAttr.Setpgid)
	require.NoError(t, killAgentProcessGroup(&exec.Cmd{}))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	child := execwrap.CommandContext(ctx, "/bin/sleep", "30")
	setAgentProcessGroup(child)
	require.NoError(t, child.Start())
	require.NoError(t, killAgentProcessGroup(child))
	assert.Error(t, child.Wait())
}

func TestPlan372Group01_HookIO_SafeDrainInput(t *testing.T) {
	t.Parallel()

	devNull, err := fileutil.Open(os.DevNull)
	require.NoError(t, err)
	defer func() { assert.NoError(t, devNull.Close()) }()
	got, err := safeDrainInput(devNull)
	require.NoError(t, err)
	assert.Nil(t, got)

	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { assert.NoError(t, r.Close()) }()
	_, writeErr := w.WriteString("hook-payload")
	require.NoError(t, writeErr)
	require.NoError(t, w.Close())
	got, err = safeDrainInput(r)
	require.NoError(t, err)
	assert.Equal(t, []byte("hook-payload"), got)

	gotErr, err := safeDrainInput(p372G01ErrReader{err: errors.New("read boom")})
	require.ErrorContains(t, err, "read boom")
	assert.Empty(t, gotErr)
}

func TestPlan372Group01_HookIO_PipeTimeout(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, w.Close())
		assert.NoError(t, r.Close())
	}()

	got, err := safeDrainInput(r)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestPlan372Group01_EvaluateCmd_Boundaries(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	seedEvaluateTestSession(t, provider, "CVS-YAML-001")

	out, err := executeAgentCommand(t, tempDir, provider, "evaluate-run", "--session-id", "CVS-YAML-001", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, out, "session_id: CVS-YAML-001")

	cases := []struct {
		name    string
		sp      storage.ObjectStorageProvider
		wantErr string
	}{
		{name: "nil session obj", sp: &p372G01StubStore{}, wantErr: "not found"},
		{name: "create audit err", sp: &p372G01StubStore{readObj: map[string]any{"id": "CVS-1"}, createErr: errors.New("disk full")}, wantErr: "failed to create evaluation audit event"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewEvaluateCmd()
			var buf bytes.Buffer
			ctx := pkgctx.WithCommandOutputWriter(cli.WithStorageProvider(t.Context(), tc.sp), &buf)
			cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
			cmd.SetContext(ctx)
			cmd.SetArgs([]string{"--session-id", "CVS-1"})
			err := cmd.ExecuteContext(ctx)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestPlan372Group01_AgentNew_Paths(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	cmd := NewAgentNewCmd()
	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(cli.WithStorageProvider(t.Context(), provider), &buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"DetailedAgent", "--description", "A sufficiently long persona description for validation."})
	require.NoError(t, cmd.ExecuteContext(ctx))
	assert.Contains(t, buf.String(), "DetailedAgent")

	errCases := []struct {
		name    string
		store   storage.ObjectStorageProvider
		wantErr string
	}{
		{name: "begin tx err", store: &p372G01StubStore{beginTxErr: errors.New("tx fail")}, wantErr: "failed to begin transaction"},
		{name: "skill create err", store: &p372G01StubStore{tx: &p372G01StubTx{createErrs: []error{errors.New("skill fail")}, rollbackErr: errors.New("rb fail")}}, wantErr: "failed to create agent_skill"},
		{name: "persona create err", store: &p372G01StubStore{tx: &p372G01StubTx{createErrs: []error{nil, errors.New("persona fail")}}}, wantErr: "failed to create persona"},
		{name: "commit err", store: &p372G01StubStore{tx: &p372G01StubTx{commitErr: errors.New("commit fail")}}, wantErr: "failed to commit transaction"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewAgentNewCmd()
			cli.SetContext(c, cli.ContextForProjectRoot(tempDir))
			c.SetContext(cli.WithStorageProvider(t.Context(), tc.store))
			c.SetArgs([]string{"FailAgent"})
			err := c.Execute()
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestPlan372Group01_SeatWorker_PriorityAndStartupRoot(t *testing.T) {
	got, err := resolveSeatWorkerPriority(t.Context(), 0, func(context.Context) (string, error) {
		return "PRI-SHOULD-NOT-RUN", nil
	})
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = resolveSeatWorkerPriority(t.Context(), 2, nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = resolveSeatWorkerPriority(t.Context(), 2, func(context.Context) (string, error) {
		return "PRI-123", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "PRI-123", got)

	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Chdir(t.TempDir())
	err = validateSeatWorkerStartupRoot()
	require.ErrorContains(t, err, "project root not found")

	wtDir := filepath.Join(t.TempDir(), ".zqk-worktrees", "ATK-1")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(wtDir, paths.ProjectDataDir), paths.DirPerm755))
	t.Chdir(wtDir)
	err = validateSeatWorkerStartupRoot()
	require.ErrorContains(t, err, "inside agent worktree")
}

func TestPlan372Group01_SeatWorker_ParseConfigAndPollLoop(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	cmd := NewSeatWorkerCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	_, _, err = parseSeatWorkerRunConfig(cmd, proc)
	require.ErrorContains(t, err, "--agent-id is required")

	wtDir := filepath.Join(t.TempDir(), ".zqk-worktrees", "ATK-2")
	cli.SetContext(cmd, cli.ContextForProjectRoot(wtDir))
	proc, err = cli.NewProcessor(cmd)
	require.NoError(t, err)
	_, _, err = parseSeatWorkerRunConfig(cmd, proc)
	require.ErrorContains(t, err, "inside agent worktree")

	cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
	require.NoError(t, cmd.Flags().Set("agent-id", "seat-1"))
	require.NoError(t, cmd.Flags().Set("poll-seconds", "0"))
	proc, err = cli.NewProcessor(cmd)
	require.NoError(t, err)
	cfg, accountID, err := parseSeatWorkerRunConfig(cmd, proc)
	require.NoError(t, err)
	assert.Equal(t, objects.ConstPersonaDefaultOperator, cfg.personaRef)
	assert.Equal(t, 5, cfg.pollSec)
	assert.NotEmpty(t, accountID)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg.sp = provider
	require.NoError(t, cfg.runPollLoop(ctx))
}

func TestPlan372Group01_SeatWorker_PopulatedInboxAndErrorRoots(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	_, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: tempDir,
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeChat,
		AgentID:     "coord",
		ToAgentID:   "seat-pop",
		Message:     "hello comms",
	})
	require.NoError(t, err)

	cfg := &seatWorkerRunConfig{
		root:            tempDir,
		agentID:         "seat-pop",
		personaRef:      objects.ConstPersonaDefaultOperator,
		executeNonComms: true,
		logger:          logging.GetLoggerFromProfile("test"),
		sp:              provider,
		secCtx:          pkgctx.NewSystemSecurityContext(),
	}
	payload, err := cfg.runOnce(t.Context())
	require.NoError(t, err)
	assert.Equal(t, seatWorkerOutputStatusOK, payload[seatWorkerOutputFieldStatus])
	assert.Equal(t, 1, payload["inbox"])

	cfg.sp = nil
	_, err = cfg.runPopulatedInboxPass(t.Context(), 1)
	require.NoError(t, err)

	badRoot := filepath.Join(tempDir, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm600))
	badCfg := &seatWorkerRunConfig{root: badRoot, agentID: "s", personaRef: "p", logger: cfg.logger}
	_, err = badCfg.runOnce(t.Context())
	require.Error(t, err)
	_, err = badCfg.runEmptyInboxPass(t.Context())
	require.Error(t, err)
}

func TestPlan372Group01_SeatWorker_AgentXHelpers(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")
	item := agentfeed.CorrespondenceItem{EventID: "EVT-AX-1"}

	_, err := resolveAgentXExecRoot(ctx, logger, provider, secCtx, tempDir, item.EventID, "ATK-NONEXIST", "implement go code")
	require.ErrorContains(t, err, "isolate ATK worktree")

	_, err = buildSeatWorkerAgentXPrompts(ctx, logger, provider, secCtx, tempDir, "agent-1", "operator", item.EventID, "no task id")
	require.ErrorIs(t, err, errPreparedContextRequired)

	err = handleAgentXRunFailure(ctx, logger, tempDir, "agent-1", "operator", "ses-1", "eng-1", "k1", item, nil, errors.New("run boom"))
	require.ErrorContains(t, err, "attempt 1/3")
	seedFeedParentEventsForTest(t, tempDir, item.EventID)
	_, recErr := agentfeed.RecordSeatEventAttempt(tempDir, "agent-1", "k1")
	require.NoError(t, recErr)
	err = handleAgentXRunFailure(ctx, logger, tempDir, "agent-1", "operator", "ses-1", "eng-1", "k1", item, []string{"nonexistent.go"}, errors.New("run boom"))
	require.NoError(t, err)

	badRoot := filepath.Join(tempDir, "file-root")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm600))
	err = handleAgentXRunFailure(ctx, logger, badRoot, "agent-1", "operator", "ses-1", "eng-1", "k1", item, nil, errors.New("run boom"))
	require.ErrorContains(t, err, "non-comms AgentX run")
	writeSeatWorkerResult(badRoot, "eng-1", "res")
	require.Error(t, writePlanOrchSubmitMark(badRoot, "PRI-1", "detail"))
	_, err = triggerPlanOrchestration(ctx, nil, nil, badRoot, "PRI-1")
	require.ErrorContains(t, err, "orchestrate callback dir")
}

func TestPlan372Group01_SeatWorker_DispatchAndEnv(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	plan := map[string]any{
		objects.FieldKeyID:            "PRI-G01-NOPLANNED",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "No Planned Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan, objects.ObjectStatusInProgress)
	res, err := dispatchLeadPlanFromWhatsNext(ctx, nil, provider, tempDir, "agent-1", "operator")
	require.NoError(t, err)
	assert.Equal(t, "no_planned", res.Skipped)

	t.Setenv(zqkenv.LLMProvider().Name(), "openai")
	t.Setenv(zqkenv.LLMBaseURL().Name(), "http://localhost:11434/v1")
	t.Setenv(zqkenv.LLMChatModel().Name(), "qwen")
	t.Setenv(zqkenv.LLMTimeout().Name(), "30s")
	t.Setenv(zqkenv.LLMAPIKey().Name(), "test-key")
	env := withLocalLLMEnv([]string{"PATH=/usr/bin", zqkenv.LLMProvider().Name() + "=old"})
	assert.Contains(t, env, zqkenv.LLMProvider().Name()+"=openai")
	assert.Contains(t, env, "LLM_TIMEOUT=30s")
	assert.Equal(t, []string{"A=1"}, withEnvValue([]string{"A=1"}, "B", "   "))
}

func TestPlan372Group01_SeatWorker_PromptsAndMCP(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")

	assert.Contains(t, seatWorkerMCPServePath(tempDir), "mcp serve")

	steps := make([]any, 0, 10)
	for i := 0; i < 10; i++ {
		steps = append(steps, map[string]any{objects.FieldKeyTitle: "step", objects.FieldKeyStatus: objects.ObjectStatusPending})
	}
	taskID := "ATK-1001-abcdef12"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "CEF AGENT_AD Prompt Task",
		objects.FieldKeyDescription:        "CEF AGENT_AD docs/quality/cef-runs",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		"task_steps":                       steps,
		"estimated_effort":                 "2d",
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, task))

	bundle, err := buildSeatWorkerAgentXPrompts(ctx, logger, provider, secCtx, tempDir, "agent-1", objects.ConstPersonaDefaultOperator, "EVT-P1", "ATTN claim "+taskID)
	require.NoError(t, err)
	assert.Equal(t, 150, bundle.MaxSteps)
	assert.Equal(t, taskID, bundle.TaskID)
	assert.Contains(t, bundle.User, "EVT-P1")

	badRoot := filepath.Join(tempDir, "bad-ack-root")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm600))
	require.ErrorContains(t, ackSeatWorkerSkip(badRoot, "agent-1", "operator", "ses-1", "EVT-1", "reason"), "seat-worker skip ack")
}

func TestPlan372Group01_SeatWorker_NonCommsAndEngine(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")

	taskID := "ATK-1002-abcdef12"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "CEF AGENT_AD Engine Task",
		objects.FieldKeyDescription:        "CEF AGENT_AD docs/quality/cef-runs",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, task))

	item := agentfeed.CorrespondenceItem{EventID: "EVT-ENG-1"}
	seedFeedParentEventsForTest(t, tempDir, item.EventID)
	t.Setenv("ZQK_BIN", "/nonexistent/zqk")
	err := handleNonCommsWithAgentX(ctx, logger, provider, secCtx, tempDir, "agent-eng", objects.ConstPersonaDefaultOperator, "ses-eng", item, "ATTN agent-eng claim "+taskID+"\nCEF AGENT_AD")
	require.ErrorContains(t, err, "attempt 1/3")

	plan := map[string]any{
		objects.FieldKeyID:            "PRI-ENG-ORCH-1",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Active Plan",
		objects.FieldKeyDescription:   "Active plan description for orchestration",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, plan))
	require.NoError(t, fileutil.WriteFile(filepath.Join(tempDir, "bin", "zqk"), []byte("#!/bin/sh\nexit 1\n"), paths.DirPerm755))
	err = handleOrchestratePlanDirective(ctx, provider, secCtx, tempDir, "agent-eng", "operator", "ses-eng", item, "PRI-ENG-ORCH-1", nil)
	require.ErrorContains(t, err, "submit agent orchestrate")

	badTS := filepath.Join(tempDir, "bad-ts.json")
	require.NoError(t, fileutil.WriteFile(badTS, []byte(`{"dispatched_at":"not-a-time"}`), paths.FilePerm600))
	assert.False(t, isMarkDispatchedRecently(badTS, time.Hour))
}

func seedP372G01PlanAndBLI(t *testing.T, provider storage.ObjectStorageProvider, ctx context.Context, secCtx *pkgctx.SecurityContext, planID, bliID string, personaRefs []any) {
	t.Helper()
	plan := map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Plan " + planID,
		objects.FieldKeyDescription:   "Description for " + planID,
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if len(personaRefs) > 0 {
		plan[objects.FieldKeyPersonaRefs] = personaRefs
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, plan))
	bli := map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "BLI " + bliID,
		objects.FieldKeyDescription:     "Description for " + bliID,
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, bli))
}

func assertEmptyInboxOK(t *testing.T, cfg *seatWorkerRunConfig, ctx context.Context) {
	t.Helper()
	out, err := cfg.runEmptyInboxPass(ctx)
	require.NoError(t, err)
	assert.Equal(t, seatWorkerOutputStatusOK, out[seatWorkerOutputFieldStatus])
}

func TestPlan372Group01_SeatWorker_CoordinatorEmptyInboxAndLoop(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")
	seedP372G01PlanAndBLI(t, provider, ctx, secCtx, "PRI-COORD-LEAD", "BLI-COORD-1", []any{objects.ConstPersonaDefaultOperator})
	require.NoError(t, agentfeed.SavePeerSeats(tempDir, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"coord-seat":  {Wake: agentfeed.WakeMembraneAgentAPI, PersonaRef: "PER-ORCH-SWARM-COORDINATOR", Duty: agentfeed.SeatKindCoordinator},
			"worker-seat": {Wake: agentfeed.WakeMembraneAgentAPI, PersonaRef: objects.ConstPersonaDefaultOperator},
		},
	}))

	cfg := &seatWorkerRunConfig{root: tempDir, agentID: "coord-seat", personaRef: "PER-ORCH-SWARM-COORDINATOR", executeNonComms: true, logger: logger, sp: provider, secCtx: secCtx}
	assertEmptyInboxOK(t, cfg, ctx)
}

func TestPlan372Group01_SeatWorker_FillAndCoordinator(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")
	seedP372G01PlanAndBLI(t, provider, ctx, secCtx, "PRI-G01-FILL", "BLI-G01-FILL", nil)
	atk := map[string]any{
		objects.FieldKeyID:              "ATK-1004-abcdef12",
		objects.FieldKeyKind:            objects.KindAgentTask,
		objects.FieldKeyTitle:           "Dead ATK",
		objects.FieldKeyDescription:     "Dead ATK description for fill test",
		objects.FieldKeyStatus:          objects.ObjectStatusError,
		objects.FieldKeyPriorityPlanRef: "PRI-G01-FILL",
		objects.FieldKeyBacklogItemRef:  "BLI-G01-FILL",
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, atk))

	res, err := dispatchLeadPlanFromWhatsNext(ctx, logger, provider, tempDir, "PER-ORCH-SWARM-COORDINATOR", "PER-ORCH-SWARM-COORDINATOR")
	require.NoError(t, err)
	assert.Equal(t, "no_live_atk", res.Skipped)

	require.NoError(t, agentfeed.SavePeerSeats(tempDir, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"coord-fill": {Wake: agentfeed.WakeMembraneAgentAPI, PersonaRef: "PER-ORCH-SWARM-COORDINATOR", Duty: agentfeed.SeatKindCoordinator},
		},
	}))
	cfg := &seatWorkerRunConfig{
		root: tempDir, agentID: "coord-fill", personaRef: "PER-ORCH-SWARM-COORDINATOR",
		executeNonComms: true, logger: logger, sp: provider, secCtx: secCtx,
	}
	assertEmptyInboxOK(t, cfg, ctx)

	_, err = executeAgentCommand(t, tempDir, provider, "seat-worker", "--agent-id", "seat-bad", "--persona-ref", "PER-NONEXISTENT", "--once")
	require.ErrorContains(t, err, "start worker session")
}

func TestPlan372Group01_SeatWorker_RunLoopAndErrorOnce(t *testing.T) {
	tempDir, provider, baseCtx, secCtx := newP372G01Project(t)
	require.NotNil(t, secCtx)

	cmd := NewSeatWorkerCmd()
	ctx, cancel := context.WithTimeout(baseCtx, 150*time.Millisecond)
	defer cancel()
	var buf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(cli.WithStorageProvider(ctx, &p372G01StubStore{}), &buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"--agent-id", "seat-loop"})
	require.NoError(t, cmd.ExecuteContext(ctx))

	writeSeatWorkerResult(tempDir, "bad/engine/id", "res")

	cfgPath := filepath.Join(tempDir, paths.ProjectDataDir, paths.LogsDir, "ide-hooks", "agent_chat_channel.jsonl")
	require.NoError(t, fileutil.RemoveAll(cfgPath))
	require.NoError(t, fileutil.MkdirAll(cfgPath, paths.DirPerm755))
	_, err := executeAgentCommand(t, tempDir, provider, "seat-worker", "--agent-id", "seat-err", "--once")
	require.Error(t, err)
}

func TestPlan372Group01_SeatWorker_AttemptsAndPopulatedATK(t *testing.T) {
	tempDir, provider, ctx, secCtx := newP372G01Project(t)
	logger := logging.GetLoggerFromProfile("test")
	seedP372G01PlanAndBLI(t, provider, ctx, secCtx, "PRI-G01-POP", "BLI-G01-POP", nil)

	taskID := "ATK-1005-abcdef12"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Attempts Task",
		objects.FieldKeyDescription:        "CEF AGENT_AD docs/quality/cef-runs",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, task))
	item := agentfeed.CorrespondenceItem{EventID: "EVT-ATT-1"}
	seedFeedParentEventsForTest(t, tempDir, item.EventID)
	key := agentfeed.SeatAttemptKey(item.EventID, taskID)
	for i := 0; i < seatWorkerMaxEventAttempts; i++ {
		_, recErr := agentfeed.RecordSeatEventAttempt(tempDir, "seat-att", key)
		require.NoError(t, recErr)
	}
	t.Setenv("ZQK_BIN", "/nonexistent/zqk")
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, provider, secCtx, tempDir, "seat-att", objects.ConstPersonaDefaultOperator, "ses-att", item, "ATTN seat-att claim "+taskID))
	require.NoError(t, handleNonCommsWithAgentX(ctx, logger, nil, secCtx, tempDir, "seat-nil", objects.ConstPersonaDefaultOperator, "ses-att", item, "ATTN claim "+taskID+"\nCEF AGENT_AD docs/quality/cef-runs FORBID: source edits"))

	_, appErr := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: tempDir, Sender: agentfeed.FeedSenderHumanSteer, EventType: agentfeed.FeedEventTypeSteering,
		AgentID: "coord", ToAgentID: "seat-atk", Message: "ATTN seat-atk claim " + taskID + "\nCEF AGENT_AD",
	})
	require.NoError(t, appErr)
	cfg := &seatWorkerRunConfig{root: tempDir, agentID: "seat-atk", personaRef: objects.ConstPersonaDefaultOperator, logger: logger, sp: provider, secCtx: secCtx}
	payload, err := cfg.runPopulatedInboxPass(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, "PRI-G01-POP", payload["priority_id"])
}
