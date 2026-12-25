package swarm

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingToolExecutor struct {
	err error
}

func (f *failingToolExecutor) GetTools(context.Context) ([]llm.ToolDefinition, error) {
	return nil, f.err
}

func (f *failingToolExecutor) ExecuteToolCall(context.Context, llm.ToolCall) (string, error) {
	return "", f.err
}

func (f *failingToolExecutor) Close() error {
	return nil
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

type hookErrStub struct {
	preErr  error
	postErr error
}

func (h *hookErrStub) PreTool(context.Context, llm.ToolCall) error {
	return h.preErr
}

func (h *hookErrStub) PostTool(context.Context, llm.ToolCall, string, error) (string, error) {
	return "", h.postErr
}

func (h *hookErrStub) OnSuccess(context.Context, llm.ToolCall, string) {}

func TestCoverageElevation_HooksAndLLMTraceBoundaries(t *testing.T) {
	ctx := context.Background()

	// ToolDenialGuard & HallucinationCircuitBreaker OnSuccess + PostTool branches.
	tdg := NewToolDenialGuard()
	tdg.OnSuccess(ctx, llm.ToolCall{Name: "read_file"}, "ok")
	msg, err := tdg.PostTool(ctx, llm.ToolCall{Name: "write_file"}, "permission denied", nil)
	require.NoError(t, err)
	assert.NotEmpty(t, msg)

	hcb := NewHallucinationCircuitBreaker()
	hcb.OnSuccess(ctx, llm.ToolCall{Name: "read_file"}, "ok")
	for i := 0; i < 2; i++ {
		msg, err = hcb.PostTool(ctx, llm.ToolCall{Name: "read_file"}, "no such file or directory", nil)
		require.NoError(t, err)
		assert.Empty(t, msg)
	}
	msg, err = hcb.PostTool(ctx, llm.ToolCall{Name: "read_file"}, "no such file or directory", nil)
	require.NoError(t, err)
	assert.Contains(t, msg, "zqk_observer_search")
	_, err = hcb.PostTool(ctx, llm.ToolCall{Name: "read_file"}, "no such file or directory", nil)
	require.Error(t, err)

	// ProactiveWorkspaceSeeder OnSuccess branches.
	seeder := &ProactiveWorkspaceSeeder{}
	require.NoError(t, seeder.PreTool(ctx, llm.ToolCall{Name: "write_code"}))
	msg, err = seeder.PostTool(ctx, llm.ToolCall{Name: "write_code"}, "ok", nil)
	require.NoError(t, err)
	assert.Empty(t, msg)
	seeder.OnSuccess(ctx, llm.ToolCall{Name: "zqk_write_code"}, "written")
	seeder.OnSuccess(ctx, llm.ToolCall{Name: "read_file"}, "ok")

	// CatastrophicErrorGuard: PreTool, OnSuccess, fatal auth, repeated identical failures (>200 chars), reset.
	ceg := NewCatastrophicErrorGuard()
	require.NoError(t, ceg.PreTool(ctx, llm.ToolCall{Name: "run"}))
	_, err = ceg.PostTool(ctx, llm.ToolCall{Name: "run"}, "POL-AGENT-ACCOUNT-LOGIN denied", nil)
	require.Error(t, err)

	longErr := "error: " + strings.Repeat("x", 240)
	for i := 0; i < 2; i++ {
		_, err = ceg.PostTool(ctx, llm.ToolCall{Name: "run"}, longErr, nil)
		require.NoError(t, err)
	}
	_, err = ceg.PostTool(ctx, llm.ToolCall{Name: "run"}, longErr, nil)
	require.Error(t, err)
	ceg.OnSuccess(ctx, llm.ToolCall{Name: "run"}, "ok")
	_, err = ceg.PostTool(ctx, llm.ToolCall{Name: "run"}, "clean output", nil)
	require.NoError(t, err)

	// LLM trace enabled & dir resolution & writeLLMTrace.
	traceDir := t.TempDir()
	t.Setenv(zqkenv.LLMTrace().Name(), "1")
	t.Setenv(zqkenv.LLMTraceDir().Name(), traceDir)
	assert.True(t, llmTraceEnabled())
	assert.Equal(t, traceDir, llmTraceDir())

	writeLLMTrace(llmTraceRecord{
		EngineID:          "eng/1:alpha",
		Step:              1,
		ToolChoice:        "auto",
		ToolNames:         []string{"read_file", "write_code"},
		Prompt:            []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "usr"}},
		RawContent:        "thinking...",
		NativeToolCalls:   []llm.ToolCall{{Name: "read_file", Arguments: `{}`}},
		ExecutedToolCalls: []llm.ToolCall{{Name: "read_file", Arguments: `{}`}},
		DroppedToolNames:  []string{"dropped_tool"},
	})
	assert.True(t, fileutil.Exists(filepath.Join(traceDir, "llm-trace-eng_1_alpha.log")))

	t.Setenv(zqkenv.LLMTraceDir().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), traceDir)
	assert.Contains(t, llmTraceDir(), filepath.Join(paths.LLMLogsSubdir))
	assert.Equal(t, "unknown", sanitizeTraceID("   "))
}

func TestCoverageElevation_EngineRunAndBudget(t *testing.T) {
	ctx := context.Background()
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())

	var nilEng *Engine
	assert.Equal(t, llm.TokenUsage{}, nilEng.LastRunUsage())

	engErr := NewEngine(&mockClient{}, &failingToolExecutor{err: errors.New("tools down")}, 0, "eng-err")
	_, err := engErr.Run(ctx, "sys", "usr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get tools initially")

	engMaxFail := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{
			{ToolCalls: []llm.ToolCall{{Name: "test_tool", Arguments: `{}`}}},
		},
	}, &mockExecutor{}, 10, "eng-max-fail").
		WithExtraSystem("extra instructions").
		RequireSuccessfulToolCalls(1).
		RequireAnySuccessfulTools("zqk_write_code")
	engMaxFail.maxSteps = 1
	_, err = engMaxFail.Run(ctx, "sys", "usr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeded max steps")

	engMaxOK := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{
			{ToolCalls: []llm.ToolCall{{Name: "test_tool", Arguments: `{}`}}},
		},
	}, &mockExecutor{}, PreserveToolSchemas, "eng-max-ok").
		RequireSuccessfulToolCalls(1)
	engMaxOK.maxSteps = 1
	out, err := engMaxOK.Run(ctx, "sys", "usr")
	require.NoError(t, err)
	assert.Contains(t, out, "required mutation evidence satisfied")
	assert.Equal(t, llm.TokenUsage{}, engMaxOK.LastRunUsage())

	t.Setenv("ZQK_LLM_CONTEXT_WINDOW_SIZE", "200")
	tools := []llm.ToolDefinition{{Name: "t", Description: "short"}}
	stateCompact := &engineRunState{
		messages: []llm.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "usr"},
			{Role: "assistant", Content: strings.Repeat("history ", 40)},
			{Role: "tool", Content: strings.Repeat("result ", 40)},
			{Role: "assistant", Content: "recent"},
		},
	}
	require.NoError(t, engMaxOK.enforceTokenBudget(ctx, logger, 1, stateCompact, tools))

	stateTooBig := &engineRunState{
		messages: []llm.Message{
			{Role: "system", Content: strings.Repeat("huge ", 250)},
			{Role: "user", Content: strings.Repeat("prompt ", 250)},
		},
	}
	err = engMaxOK.enforceTokenBudget(ctx, logger, 1, stateTooBig, tools)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds context budget limit")
}

func setupEngineLoggerTest(t *testing.T, id string) (context.Context, *logging.EventLogger, *Engine) {
	t.Helper()
	t.Parallel()
	return context.Background(), logging.NewEventLogger(pkgctx.NewSystemContext()), NewEngine(&mockClient{}, &mockExecutor{}, PreserveToolSchemas, id)
}

func TestCoverageElevation_EnginePreBlockAndPrompts(t *testing.T) {
	ctx, logger, eng := setupEngineLoggerTest(t, "eng-pre")

	dupState := &engineRunState{
		toolCallHistory: []ToolCallRecord{
			{Name: "read_file", Arguments: `{"path":"a.go"}`},
			{Name: "read_file", Arguments: `{"path":"a.go"}`},
		},
	}
	msg, blocked := checkPreExecutionBlock(ctx, logger, eng, dupState, llm.ToolCall{Name: "read_file", Arguments: `{"path":"a.go"}`}, false, false, 0)
	assert.True(t, blocked)
	assert.NotEmpty(t, msg)

	loopHistory := make([]ToolCallRecord, 0, 12)
	for i := 0; i < 12; i++ {
		loopHistory = append(loopHistory, ToolCallRecord{Turn: i, Name: "zqk_read_code", Arguments: `{"i":1}`})
	}
	msg, blocked = checkPreExecutionBlock(ctx, logger, eng, &engineRunState{toolCallHistory: loopHistory}, llm.ToolCall{Name: "zqk_read_code", Arguments: `{"i":2}`}, false, false, 0)
	assert.True(t, blocked)
	assert.Contains(t, msg, "STOP")

	forceHistory := make([]ToolCallRecord, 0, 10)
	for i := 0; i < 10; i++ {
		forceHistory = append(forceHistory, ToolCallRecord{Turn: i, Name: "zqk_read_code", Arguments: `{"p":"x"}`})
	}
	msg, blocked = checkPreExecutionBlock(ctx, logger, eng, &engineRunState{toolCallHistory: forceHistory}, llm.ToolCall{Name: "other_tool", Arguments: `{}`}, true, false, 0)
	assert.True(t, blocked)
	assert.NotEmpty(t, msg)

	msg, blocked = checkPreExecutionBlock(ctx, logger, eng, &engineRunState{}, llm.ToolCall{Name: "other_tool", Arguments: `{}`}, false, true, 2)
	assert.True(t, blocked)
	assert.NotEmpty(t, msg)

	sec := pkgctx.NewSystemSecurityContext()
	tmplStore := newMockStorage()
	require.NoError(t, tmplStore.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:         PromptTemplateSwarmWorkerSystemDocsEval,
		objects.FieldKeyKind:       objects.KindPromptTemplate,
		objects.FieldKeyPromptBody: "Custom DocsEval {{.ToolPrefix}}",
	}))
	sysDocs, err := RenderSystemPromptWithStorage(ctx, tmplStore, sec, SwarmWorkerSystemData{WorkClass: "docs_eval"})
	require.NoError(t, err)
	assert.Contains(t, sysDocs, "Custom DocsEval")
	assert.Equal(t, "fallback", ResolvePromptTemplate(ctx, nil, nil, "PTM-1", "fallback"))

	names := mutationEvidenceNames("", "zqk", "zqk_", "custom")
	assert.Contains(t, names, "zqk_write_code")
	assert.Contains(t, names, "custom_write_file")
	assert.Equal(t, `{"k":"v"}`, marshalToolArguments(map[string]any{"k": "v"}))
	assert.Equal(t, "", marshalToolArguments(map[string]any{"bad": func() {}}))
}

func setupHeartbeatStoreTest(t *testing.T) (context.Context, *pkgctx.SecurityContext, string, *mockStorage) {
	t.Helper()
	t.Parallel()
	return context.Background(), pkgctx.NewSystemSecurityContext(), t.TempDir(), newMockStorage()
}

func TestCoverageElevation_HeartbeatBoundaries(t *testing.T) {
	ctx, sec, root, store := setupHeartbeatStoreTest(t)

	_, err := RunHygieneSweep(ctx, "", nil, nil, 0, false)
	require.Error(t, err)

	lockDir := filepath.Join(root, paths.ProjectDataDir, paths.LockDir)
	require.NoError(t, fileutil.MkdirAll(lockDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(lockDir, "dry.lock"), []byte("{}"), paths.FilePerm644))
	metricsDir := filepath.Join(root, paths.ProjectDataDir, "metrics")
	require.NoError(t, fileutil.MkdirAll(metricsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(metricsDir, "x.tmp"), []byte("tmp"), paths.FilePerm644))

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "BLI-ORPHAN",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "CRIT-ORPHAN",
		objects.FieldKeyKind:   objects.KindCriteria,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}))
	hygieneRep, err := RunHygieneSweep(ctx, root, store, nil, 0, true)
	require.NoError(t, err)
	assert.Equal(t, 1, hygieneRep.StaleLocksCleared)
	assert.Equal(t, 1, hygieneRep.TempFilesCleaned)
	assert.False(t, hygieneRep.MembraneHealthy)

	_, err = RunAlignmentPulse(ctx, "", nil, nil, false)
	require.Error(t, err)
	nilPulse, err := RunAlignmentPulse(ctx, root, nil, nil, true)
	require.NoError(t, err)
	assert.Equal(t, 100.0, nilPulse.AlignmentScore)

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "VIS-1",
		objects.FieldKeyKind:   objects.KindVision,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:        "GOL-1",
		objects.FieldKeyKind:      objects.KindGoal,
		objects.FieldKeyStatus:    objects.ObjectStatusActive,
		objects.FieldKeyVisionRef: "VIS-1",
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:       "REQ-1",
		objects.FieldKeyKind:     objects.KindRequirement,
		objects.FieldKeyStatus:   objects.ObjectStatusActive,
		objects.FieldKeyGoalRefs: []string{"GOL-1"},
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "BLI-VIA-REQ",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		"requirement_ref":      "REQ-1",
	}))
	alignRep, err := RunAlignmentPulse(ctx, root, store, nil, false)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, alignRep.ItemsWithGoals, 1)

	_, err = RunWakeupBus(ctx, "", nil, nil, true)
	require.Error(t, err)
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "TDE-PEND",
		objects.FieldKeyKind:   objects.KindTechnicalDebt,
		objects.FieldKeyStatus: "pending_approval",
	}))
	wakeDry, err := RunWakeupBus(ctx, root, store, nil, true)
	require.NoError(t, err)
	assert.True(t, wakeDry.WakeupDispatched)
	assert.GreaterOrEqual(t, wakeDry.PendingApprovalCount, 1)
}

func TestCoverageElevation_HeartbeatLoopAndSpawnBoundaries(t *testing.T) {
	ctx, sec, root, store := setupHeartbeatStoreTest(t)

	var pulses int
	err := RunHeartbeatLoop(ctx, HeartbeatOptions{
		ProjectRoot: root,
		Storage:     store,
		DryRun:      true,
		Once:        true,
	}, func(*HeartbeatReport) { pulses++ })
	require.NoError(t, err)
	assert.Equal(t, 1, pulses)

	loopCtx, cancel := context.WithCancel(ctx)
	cancel()
	err = RunHeartbeatLoop(loopCtx, HeartbeatOptions{
		ProjectRoot: root,
		Storage:     store,
		Cadence:     10 * time.Millisecond,
		DryRun:      true,
		Once:        false,
	}, nil)
	require.ErrorIs(t, err, context.Canceled)

	_, err = SpawnCellSwarm(ctx, SpawnOptions{ProjectRoot: root})
	require.Error(t, err)

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:   "TCFG-EDGE",
		objects.FieldKeyKind: "team_configuration",
		"cell_type":          "neuron",
		"persona_allocations": []any{
			"invalid-entry",
			map[string]any{"role": "missing-ref"},
			map[string]any{objects.FieldKeyPersonaRef: "PER-1", "count": 0},
		},
	}))
	spawnDry, err := SpawnCellSwarm(ctx, SpawnOptions{
		ProjectRoot:    root,
		TeamConfigID:   "TCFG-EDGE",
		PriorityPlanID: "PRI-MISSING",
		Storage:        store,
		DryRun:         true,
	})
	require.NoError(t, err)
	assert.NotNil(t, spawnDry)
	assert.Empty(t, parsePersonaAllocations(map[string]any{}))
	assert.Empty(t, parsePersonaAllocations(map[string]any{"persona_allocations": "not-a-slice"}))

	blockedSpawnRoot := t.TempDir()
	meshBlocker := filepath.Join(blockedSpawnRoot, paths.ProjectDataDir, paths.StateDir, paths.MeshStateSubdir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(meshBlocker), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(meshBlocker, []byte("blocker"), paths.FilePerm644))
	persistSpawnManifest(blockedSpawnRoot, spawnDry)
}

func TestCoverageElevation_UsageIngestAndAttributionBoundaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	require.Error(t, AppendSubagentAttribution("", SubagentAttributionRecord{}))
	emptyAttr, err := ReadSubagentAttributions("")
	require.NoError(t, err)
	assert.Nil(t, emptyAttr)
	missingAttr, err := ReadSubagentAttributions(root)
	require.NoError(t, err)
	assert.Nil(t, missingAttr)

	require.NoError(t, AppendSubagentAttribution(root, SubagentAttributionRecord{
		Persona: "PER-ENG",
		PlanID:  "PRI-250",
		BLIID:   "BLI-250",
	}))
	attrs, err := ReadSubagentAttributions(root)
	require.NoError(t, err)
	require.Len(t, attrs, 1)
	assert.Equal(t, "PER-ENG", attrs[0].Persona)

	assert.Equal(t, SubagentAttributionRecord{}, ExtractKernelAttributionFromText("  "))
	parsedAttr := ExtractKernelAttributionFromText("zqk_context_hash: abc123\nTarget Agent/Pod: PER-TEST\nModel Routing: tier=heavy, model=pro\nplan: PRI-10\nBLI-20\nATK-30")
	assert.Equal(t, "abc123", parsedAttr.ContextHash)
	assert.Equal(t, "PRI-10", parsedAttr.PlanID)

	_, err = IngestHostUsage(UsageIngestOptions{})
	require.Error(t, err)
	_, err = IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: "unknown_vendor"})
	require.Error(t, err)
	_, err = IngestHostUsage(UsageIngestOptions{ProjectRoot: root, TranscriptDir: filepath.Join(root, "does-not-exist")})
	require.Error(t, err)

	notADir := filepath.Join(root, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(notADir, []byte("x"), paths.FilePerm644))
	_, err = IngestHostUsage(UsageIngestOptions{ProjectRoot: root, TranscriptDir: notADir})
	require.Error(t, err)

	// Valid transcript dir with main + subagent JSONL (including user prompt block + duplicate streaming chunk + attribution match).
	require.NoError(t, AppendSubagentAttribution(root, SubagentAttributionRecord{
		Timestamp:            "2026-12-25T10:01:05Z",
		SessionID:            "sess-1",
		SubagentType:         "zqk-engineer",
		TaskID:               "ATK-99",
		ModelTier:            UsageModelTierHeavy,
		ResolvedModelRouting: "tier=heavy, model=pro",
	}))
	transcriptDir := filepath.Join(root, "transcripts")
	subDir := filepath.Join(transcriptDir, "sess-1", "subagents")
	require.NoError(t, fileutil.EnsureDir(subDir))
	mainLine := `{"type":"assistant","sessionId":"sess-1","timestamp":"2026-12-25T10:00:00Z","message":{"id":"msg-main-1","role":"assistant","model":"claude-sonnet-4-5","content":"ok","usage":{"input_tokens":120,"output_tokens":30}}}` + "\n"
	subUser := `{"type":"user","sessionId":"sess-1","timestamp":"2026-12-25T10:00:50Z","message":{"role":"user","content":[{"type":"text","text":"zqk_context_hash: abc123\nTarget Agent/Pod: PER-ENG\nplan: PRI-250 BLI-250"}]}}` + "\n"
	subChunk1 := `{"type":"assistant","sessionId":"sess-1","timestamp":"2026-12-25T10:01:00Z","isSidechain":true,"agentId":"agent-sub-1","message":{"id":"msg-sub-1","role":"assistant","model":"claude-sonnet-4-5","content":"partial","usage":{"input_tokens":200,"output_tokens":10}}}` + "\n"
	subChunk2 := `{"type":"assistant","sessionId":"sess-1","timestamp":"2026-12-25T10:01:01Z","isSidechain":true,"agentId":"agent-sub-1","message":{"id":"msg-sub-1","role":"assistant","model":"claude-sonnet-4-5","content":"final","usage":{"input_tokens":200,"output_tokens":50}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(transcriptDir, "sess-1.jsonl"), []byte(mainLine), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "agent-agent-sub-1.jsonl"), []byte(subUser+subChunk1+subChunk2), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "agent-agent-sub-1.meta.json"), []byte(`{"agentType":"zqk-engineer","description":"BLI-250"}`), paths.FilePerm644))

	ingRes, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: "claude_code", TranscriptDir: transcriptDir})
	require.NoError(t, err)
	assert.Equal(t, 2, ingRes.FilesScanned)
	assert.Equal(t, 2, ingRes.RecordsIngested)
	assert.GreaterOrEqual(t, ingRes.AttributedRecords, 1)

	ingDup, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: "claude_code", TranscriptDir: transcriptDir})
	require.NoError(t, err)
	assert.Equal(t, 2, ingDup.SkippedDuplicates)
	assert.Equal(t, 0, ingDup.RecordsIngested)

	traceLog, stderrLog := resolveMCPLogPaths(root)
	assert.Contains(t, traceLog, "mcp-trace.log")
	assert.Contains(t, stderrLog, "mcp-stderr.log")
	tmpTrace, tmpStderr := resolveMCPLogPaths("")
	assert.Contains(t, tmpTrace, "mcp_trace.log")
	assert.Contains(t, tmpStderr, "mcp_stderr.log")
	closeMCPResources(nil, nil, nil, nil, false)
}

func TestCoverageElevation_UsageLedgerCSVAndPricingBoundaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	_, err := ReadUsageRecords("")
	require.Error(t, err)
	missingRecs, err := ReadUsageRecords(root)
	require.NoError(t, err)
	assert.Nil(t, missingRecs)

	_, err = QueryUsageLedger("", UsageFilter{})
	require.Error(t, err)
	qEmpty, err := QueryUsageLedger(root, UsageFilter{})
	require.NoError(t, err)
	assert.False(t, qEmpty.LedgerExists)

	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))
	require.NoError(t, fileutil.WriteFile(ledgerPath, []byte("\n{corrupt}\n{\"task_id\":\"ATK-1\",\"timestamp\":\"2026-12-25T10:00:00Z\"}\n"), paths.FilePerm644))
	_, err = ReadUsageRecords(root)
	require.Error(t, err)
	listed, err := ReadUsageLedger(root, UsageFilter{TaskID: "ATK-1"})
	require.NoError(t, err)
	assert.Len(t, listed, 1)

	d0, err := ParseUsageDuration("")
	require.NoError(t, err)
	assert.Equal(t, time.Duration(0), d0)
	dDay, err := ParseUsageDuration("1d12h")
	require.NoError(t, err)
	assert.Equal(t, 36*time.Hour, dDay)
	for _, bad := range []string{"-1h", "0h", "0d", "-2d", "999999999d", "1dbad", "1d-2h", "notaduration"} {
		_, err = ParseUsageDuration(bad)
		require.Error(t, err, "expected error for %q", bad)
	}

	require.Error(t, FormatUsageCSV(nil, nil))
	require.Error(t, FormatUsageCSV(failingWriter{}, nil))
	var csvBuf bytes.Buffer
	err = FormatUsageCSV(&csvBuf, []UsageRecord{
		{
			Timestamp:        "2026-12-25T10:00:00Z",
			TaskID:           "=CMD()",
			Provider:         "anthropic",
			Model:            "+plus",
			PromptTokens:     100,
			CompletionTokens: 50,
			CostUSD:          0.01,
			Status:           "success",
		},
	})
	require.NoError(t, err)
	csvStr := csvBuf.String()
	assert.Contains(t, csvStr, "'=CMD()")
	assert.Contains(t, csvStr, "'+plus")
	assert.Contains(t, csvStr, ",150,")

	assert.True(t, matchesModelPrefix("claude-sonnet-4", "claude-sonnet-4"))
	assert.False(t, matchesModelPrefix("claude-sonnet-4x", "claude-sonnet-4"))
	table, err := LoadModelPricingTable(root)
	require.NoError(t, err)
	assert.False(t, table.PriceRecord(nil))
	assert.True(t, table.PriceRecord(&UsageRecord{CostUSD: 1.25}))
	assert.False(t, table.PriceRecord(&UsageRecord{Model: "claude-sonnet-4-5", TotalTokens: 0}))
	assert.False(t, table.PriceRecord(&UsageRecord{Model: "unknown-model-xyz", PromptTokens: 100}))
	priced, err := ApplyPricingToUsageRecords(root, nil)
	require.NoError(t, err)
	assert.Nil(t, priced)
	priced, err = ApplyPricingToUsageRecords(root, []UsageRecord{{Model: "claude-sonnet-4-5", PromptTokens: 1000, CompletionTokens: 500}})
	require.NoError(t, err)
	require.Len(t, priced, 1)
	assert.Greater(t, priced[0].CostUSD, 0.0)
}

func TestCoverageElevation_UsageFilterBudgetAndRollupBoundaries(t *testing.T) {
	t.Parallel()

	rec := UsageRecord{
		Timestamp:        "2026-12-25T10:00:00Z",
		TaskID:           "ATK-9",
		Provider:         "anthropic",
		Model:            "claude-sonnet-4-5",
		ModelTier:        UsageModelTierStandard,
		Status:           "success",
		Scope:            "subagent",
		Persona:          "PER-ENG",
		Day:              "2026-12-25",
		PromptTokens:     100,
		CompletionTokens: 50,
		CostUSD:          2.5,
	}
	assert.True(t, matchesUsageFilter(rec, UsageFilter{
		Since:     time.Hour,
		Now:       time.Date(2026, 12, 25, 10, 30, 0, 0, time.UTC),
		TaskID:    "atk-9",
		Provider:  "ANTHROPIC",
		Model:     "claude-sonnet-4-5",
		ModelTier: UsageModelTierStandard,
		Status:    "SUCCESS",
		Scope:     "SUBAGENT",
		Persona:   "per-eng",
		Day:       "2026-12-25",
	}, time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Provider: "openai"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Model: "other"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{ModelTier: "unknown-tier"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Status: "error"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Scope: "main"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Persona: "PER-OTHER"}, time.Time{}))
	assert.False(t, matchesUsageFilter(rec, UsageFilter{Day: "2026-12-24"}, time.Time{}))

	assert.Equal(t, UsageScopeMain, resolveUsagePersonaLabel(UsageRecord{Scope: UsageScopeMain}))
	assert.Equal(t, "(unassigned)", resolveUsagePersonaLabel(UsageRecord{}))
	assert.False(t, isCSVFormulaTrigger(""))
	assert.True(t, isUsageSuccess(UsageRecord{Status: "completed"}))
	assert.False(t, isUsageSuccess(UsageRecord{Status: "completed", Error: "boom"}))
	assert.True(t, isUsageError(UsageRecord{Status: "failed"}))
	assert.True(t, isUsageError(UsageRecord{Error: "boom"}))

	evWarn, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 5.0}, 10.0, 4.0)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusWarn, evWarn.Status)

	evWarnNoMax, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 5.0}, 0, 4.0)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusWarn, evWarnNoMax.Status)

	evUnpriced, err := EvaluateUsageBudget(UsageSummary{TotalTokens: 1000, TotalRuns: 2, UnpricedTokens: 1000, UnpricedRuns: 2}, 10.0, 5.0)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusUnpriced, evUnpriced.Status)

	evOK, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 1.0}, 0, 5.0)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusOK, evOK.Status)

	tokMsgWarn := formatTokenBudgetEvaluationMessage(&TokenBudgetEvaluation{Status: BudgetStatusWarn, ActualTokens: 50, WarnTokens: 40})
	assert.Contains(t, tokMsgWarn, "warning threshold")
	tokMsgOK := formatTokenBudgetEvaluationMessage(&TokenBudgetEvaluation{Status: BudgetStatusOK, ActualTokens: 10, WarnTokens: 40})
	assert.Contains(t, tokMsgOK, "below warning threshold")

	recs := []UsageRecord{
		{Timestamp: "2026-12-25T10:00:00Z", BLIID: "BLI-1", ModelTier: UsageModelTierHeavy, PromptTokens: 100, CostUSD: 1.0},
		{Timestamp: "2026-12-25T10:30:00Z", TaskID: "PRI-2", ModelTier: UsageModelTierFast, PromptTokens: 50, CostUSD: 0.5},
		{Timestamp: "2026-12-25T11:00:00Z", TaskID: "ATK-3", PromptTokens: 25},
	}
	planRollups := SummarizeUsageByPlan(recs)
	assert.Len(t, planRollups, 3)
	burn := ComputeBurnRate(SummarizeUsage(recs), time.Hour)
	assert.Greater(t, burn.DailyCostUSD, 0.0)
	tierRollups := SummarizeUsageByModelTier(recs)
	assert.NotEmpty(t, tierRollups)
}

func TestCoverageElevation_EngineHermesVerifierAndQueueBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Hermes <tool_call> recovery + completion verifier repair then pass + OnStep error tolerance.
	repairs := 0
	eng := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{
			{Content: `<tool_call>{"name":"test_tool","arguments":{"k":"v"}}</tool_call>`},
			{Content: "first draft answer"},
			{Content: "repaired final answer"},
		},
	}, &mockExecutor{}, PreserveToolSchemas, "eng-hermes").
		VerifyCompletionWith(func(_ context.Context, _ []ToolCallRecord) (string, error) {
			repairs++
			if repairs == 1 {
				return "please refine", nil
			}
			return "", nil
		}, 1)
	eng.OnStep = func(context.Context, string) error {
		return errors.New("step listener error")
	}
	res, err := eng.Run(ctx, "sys", "usr")
	require.NoError(t, err)
	assert.Equal(t, "repaired final answer", res)

	// InMemoryTaskQueue cancelled ctx & closed queue errors.
	q := NewInMemoryTaskQueue()
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, q.Enqueue(cancelCtx, Task{ID: "t1"}), context.Canceled)
	q.Close()
	require.Error(t, q.Enqueue(ctx, Task{ID: "t2"}))

	engVerifyErr := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{{Content: "answer"}},
	}, &mockExecutor{}, PreserveToolSchemas, "eng-verr").
		VerifyCompletionWith(func(context.Context, []ToolCallRecord) (string, error) {
			return "", errors.New("verifier broke")
		}, 1)
	_, err = engVerifyErr.Run(ctx, "sys", "usr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "completion verification failed")

	engMaxRep := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{{Content: "bad"}, {Content: "still bad"}},
	}, &mockExecutor{}, PreserveToolSchemas, "eng-mrep").
		VerifyCompletionWith(func(context.Context, []ToolCallRecord) (string, error) {
			return "fix it", nil
		}, 1)
	_, err = engMaxRep.Run(ctx, "sys", "usr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "completion rejected")
}

func TestCoverageElevation_MCPExecutorAndFeedbackBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// NewMCPExecutorAt with empty mcpPath fails cleanly.
	_, err := NewMCPExecutorAt(ctx, "   ", "")
	require.Error(t, err)

	exec := &MCPExecutor{
		allTools: map[string]llm.ToolDefinition{
			"zqk_observer_search": {Name: "zqk_observer_search", Description: "search"},
		},
		lazyTools: []llm.ToolDefinition{
			{Name: "zqk_observer_search", Description: "search"},
		},
	}
	exec.SetTelemetryContext("PER-ENG", nil)

	// mcp_list_tools returns lazy tool summary JSON.
	listOut, err := exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_list_tools"})
	require.NoError(t, err)
	assert.Contains(t, listOut, "zqk_observer_search")

	// mcp_get_tool_schema: valid suffix match, missing tool, and invalid JSON.
	schemaOut, err := exec.ExecuteToolCall(ctx, llm.ToolCall{
		Name:      "zqk_mcp_get_tool_schema",
		Arguments: `{"tool_name":"zqk-tip_observer_search"}`,
	})
	require.NoError(t, err)
	assert.Contains(t, schemaOut, "zqk_observer_search")
	_, err = exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_get_tool_schema", Arguments: `{"tool_name":"missing_tool"}`})
	require.Error(t, err)
	_, err = exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_get_tool_schema", Arguments: `{bad`})
	require.Error(t, err)

	// mcp_call_tool: invalid JSON, whitespace tool name, unregistered tool.
	_, err = exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_call_tool", Arguments: `{bad`})
	require.Error(t, err)
	_, err = exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_call_tool", Arguments: `{"tool_name":"bad tool"}`})
	require.Error(t, err)
	_, err = exec.ExecuteToolCall(ctx, llm.ToolCall{Name: "zqk_mcp_call_tool", Arguments: `{"tool_name":"unknown_lazy"}`})
	require.Error(t, err)

	// FeedbackProcessor: context.Canceled passthrough and closed queue retry-enqueue failure passthrough.
	q := NewInMemoryTaskQueue()
	q.Close()
	fp := NewFeedbackProcessor(q)
	inCh := make(chan TaskResult, 2)
	inCh <- TaskResult{Task: Task{ID: "t-cancel", MaxRetries: 2}, Error: context.Canceled}
	inCh <- TaskResult{Task: Task{ID: "t-retry-fail", MaxRetries: 2}, Error: errors.New("transient")}
	close(inCh)

	outCh := fp.Process(ctx, inCh)
	var got []TaskResult
	for tr := range outCh {
		got = append(got, tr)
	}
	require.Len(t, got, 2)
	assert.Equal(t, "t-cancel", got[0].Task.ID)
	assert.Equal(t, "t-retry-fail", got[1].Task.ID)
}

func TestCoverageElevation_EngineDispatchSoftBlockAndPatterns(t *testing.T) {
	ctx, logger, eng := setupEngineLoggerTest(t, "eng-disp")

	tools := []llm.ToolDefinition{{Name: "zqk_read_code"}}
	state := &engineRunState{toolCallHistory: []ToolCallRecord{{Turn: 0, Name: "missing_far_tool"}}}

	// tool not found with minDist > 3 (both with closestMatch and empty tools).
	msg, err := eng.dispatchToolInvocation(ctx, logger, state, tools, llm.ToolCall{Name: "completely_unrelated_xyz"}, "completely_unrelated_xyz", 0, 1)
	require.NoError(t, err)
	assert.Contains(t, msg, "Did you mean")
	msg, err = eng.dispatchToolInvocation(ctx, logger, state, nil, llm.ToolCall{Name: "anything"}, "anything", 0, 1)
	require.NoError(t, err)
	assert.Contains(t, msg, "not found")

	// softBlockBashTool succeeds and aborts when hook.PostTool returns error.
	bashCall := llm.ToolCall{Name: ExecuteBashToolName(), Arguments: `{"command":"cat foo.go"}`}
	state.toolCallHistory = append(state.toolCallHistory, ToolCallRecord{Turn: 1, Name: bashCall.Name, Arguments: bashCall.Arguments})
	msg, err = eng.dispatchToolInvocation(ctx, logger, state, []llm.ToolDefinition{{Name: bashCall.Name}}, bashCall, bashCall.Name, 1, 1)
	require.NoError(t, err)
	assert.Contains(t, msg, "Soft-blocked")

	eng.SetHooks(&hookErrStub{postErr: errors.New("post-hook abort")})
	_, err = eng.softBlockBashTool(ctx, logger, state, bashCall, 1)
	require.Error(t, err)

	// invokeExecutorWithHooks PreTool error, PostTool error, and executor error.
	eng.SetHooks(&hookErrStub{preErr: errors.New("pre-hook abort")})
	_, err = eng.invokeExecutorWithHooks(ctx, logger, state, llm.ToolCall{Name: "test_tool"}, 1)
	require.Error(t, err)

	eng.SetHooks(&hookErrStub{postErr: errors.New("post-hook abort")})
	_, err = eng.invokeExecutorWithHooks(ctx, logger, state, llm.ToolCall{Name: "test_tool"}, 1)
	require.Error(t, err)

	engExecErr := NewEngine(&mockClient{}, &failingToolExecutor{err: errors.New("exec boom")}, PreserveToolSchemas, "eng-x").SetHooks()
	msg, err = engExecErr.invokeExecutorWithHooks(ctx, logger, state, llm.ToolCall{Name: "test_tool"}, 1)
	require.NoError(t, err)
	assert.Contains(t, msg, "exec boom")

	// detectRepeatingPattern with SoftBlocked, double-brace/fence recovery, and RunWakeupBus non-dry-run.
	tripped, reason := detectRepeatingPattern([]ToolCallRecord{
		{Name: "a", Arguments: "1", SoftBlocked: true},
		{Name: "a", Arguments: "1", SoftBlocked: true},
		{Name: "a", Arguments: "1"},
	})
	assert.True(t, tripped)
	assert.Contains(t, reason, "repeating pattern")

	calls, err := extractHallucinatedToolCalls("```\n{\"name\":\"test_tool\",\"arguments\":{}}\n```")
	require.NoError(t, err)
	assert.Len(t, calls, 1)

	calls2, err := extractHallucinatedToolCalls(`{{"name":"test_tool","arguments":{}}}`)
	require.NoError(t, err)
	assert.Len(t, calls2, 1)

	wakeReal, err := RunWakeupBus(ctx, t.TempDir(), nil, nil, false)
	require.NoError(t, err)
	assert.True(t, wakeReal.WakeupDispatched)

	// applyToolCallRecovery drops unpaid native lookup calls when write pin is unpaid.
	recResp := llm.StructuredCompletionResponse{
		ToolCalls: []llm.ToolCall{{Name: "zqk_object_get"}, {Name: "zqk_write_code"}},
	}
	unpaidState := &engineRunState{
		toolCallHistory: []ToolCallRecord{
			{Name: "zqk_object_get"},
			{Name: "zqk_object_list"},
			{Name: "zqk_read_code"},
			{Name: "zqk_read_code"},
		},
	}
	_, dropped := eng.applyToolCallRecovery(ctx, logger, &recResp, "required", true, unpaidState)
	assert.Equal(t, []string{"zqk_object_get"}, dropped)
}

func TestCoverageElevation_MCPProcessSpawnAndCompressBoundaries(t *testing.T) {
	isoRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), isoRoot)
	t.Setenv(zqkenv.TestRoot().Name(), isoRoot)

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	// NewMCPExecutorAt with nonexistent binary exercises cmd/env/stderr/pipe/start-failure cleanup.
	_, err := NewMCPExecutorAt(ctx, "/nonexistent-zqk-mcp-binary-plan250", isoRoot)
	require.Error(t, err)

	// compressSchema & isEagerTool & mcpChildEnviron boundaries.
	compressSchema(nil)
	schema := map[string]any{
		"$schema":  "http://json-schema.org/draft-07/schema#",
		"examples": []any{"x"},
		"properties": map[string]any{
			"items_list": map[string]any{
				"default": "none",
				"items": map[string]any{
					"format": "uuid",
				},
			},
		},
	}
	compressSchema(schema)
	_, hasSchemaKey := schema["$schema"]
	assert.False(t, hasSchemaKey)
	assert.True(t, isEagerTool("zqk_write_code"))
	assert.False(t, isEagerTool("zqk_special_lazy_tool"))

	envOut := mcpChildEnviron([]string{
		zqkenv.AgentWorktreeRoot().Name() + "=/old",
		zqkenv.MCPProfile().Name() + "=   ",
		"PLAIN_ENV=1",
	}, "/tmp/worktree-dir")
	assert.Contains(t, envOut, zqkenv.AgentWorktreeRoot().Name()+"=/tmp/worktree-dir")
	assert.Contains(t, envOut, zqkenv.MCPProfile().Name()+"=full")

	// SpawnCellSwarm nested unsupported archetype error & real attachPriorityPlanToTeam.
	store := newMockStorage()
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:   "TCFG-BAD-NESTED",
		objects.FieldKeyKind: "team_configuration",
		"team_configuration": map[string]any{"cell_type": "unknown_cell"},
	}))
	_, err = SpawnCellSwarm(ctx, SpawnOptions{
		ProjectRoot:  t.TempDir(),
		TeamConfigID: "TCFG-BAD-NESTED",
		Storage:      store,
	})
	require.Error(t, err)

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:   "TCFG-ATTACH",
		objects.FieldKeyKind: "team_configuration",
		"cell_type":          "neuron",
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:   "PRI-ATTACH",
		objects.FieldKeyKind: objects.KindPriorityPlan,
	}))
	spawnRoot := t.TempDir()
	manifest, err := SpawnCellSwarm(ctx, SpawnOptions{
		ProjectRoot:    spawnRoot,
		TeamConfigID:   "TCFG-ATTACH",
		PriorityPlanID: "PRI-ATTACH",
		Storage:        store,
	})
	require.NoError(t, err)
	assert.Equal(t, "PRI-ATTACH", manifest.PriorityPlanRef)

	// RunHeartbeatPulse with empty ProjectRoot defaults to resolved project root.
	pulseRep, err := RunHeartbeatPulse(ctx, HeartbeatOptions{DryRun: true})
	require.NoError(t, err)
	assert.NotNil(t, pulseRep)
}

type largeResultExecutor struct {
	mockExecutor
	payload string
}

func (l *largeResultExecutor) ExecuteToolCall(context.Context, llm.ToolCall) (string, error) {
	return l.payload, nil
}

type errLLMClient struct {
	mockClient
	err error
}

func (c *errLLMClient) GenerateStructuredCompletion(context.Context, []llm.Message, []llm.ToolDefinition) (llm.StructuredCompletionResponse, error) {
	return llm.StructuredCompletionResponse{}, c.err
}

func TestCoverageElevation_EngineClipFallbackAndUsageErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// executeStepToolCalls truncation branch when tool payload exceeds swarmListResultCap.
	engClip := NewEngine(&mockClient{
		responses: []llm.StructuredCompletionResponse{
			{ToolCalls: []llm.ToolCall{{Name: "test_tool", Arguments: `{}`}}},
			{Content: "done after clip"},
		},
	}, &largeResultExecutor{payload: strings.Repeat("x", swarmDefaultResultCap+10)}, PreserveToolSchemas, "eng-clip")
	out, err := engClip.Run(ctx, "sys", "usr")
	require.NoError(t, err)
	assert.Equal(t, "done after clip", out)

	// requestStepLLM error branch when LLM client fails.
	engLLMErr := NewEngine(&errLLMClient{err: errors.New("llm offline")}, &mockExecutor{}, PreserveToolSchemas, "eng-llm-err")
	_, err = engLLMErr.Run(ctx, "sys", "usr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LLM generation failed")

	// renderPromptTemplate invalid syntax fallback and double-invalid error.
	rendered, err := renderPromptTemplate("p", "{{.Unclosed", "fallback {{.ToolPrefix}}", SwarmWorkerSystemData{ToolPrefix: "zqk_"})
	require.NoError(t, err)
	assert.Equal(t, "fallback zqk_", rendered)
	_, err = renderPromptTemplate("p", "{{.Unclosed", "{{.AlsoUnclosed", SwarmWorkerSystemData{})
	require.Error(t, err)

	// ComputeBurnRate zero/NaN guards.
	assert.Equal(t, BurnRateProjection{}, ComputeBurnRate(UsageSummary{TotalRuns: 0}, time.Hour))
	nanProj := ComputeBurnRate(UsageSummary{TotalRuns: 1, TotalCostUSD: math.NaN()}, time.Hour)
	assert.Equal(t, 0.0, nanProj.DailyCostUSD)

	// ReadUsageLedger error propagation when ledger path is a directory.
	badLedgerRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(paths.LLMUsageLedgerPath(badLedgerRoot)))
	_, err = ReadUsageLedger(badLedgerRoot, UsageFilter{})
	require.Error(t, err)

	// RunAlignmentPulse error when align-latest parent dir is a regular file.
	badAlignRoot := t.TempDir()
	alignStateDir := filepath.Join(badAlignRoot, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignStateDir)))
	require.NoError(t, fileutil.WriteFile(alignStateDir, []byte("blocker"), paths.FilePerm644))
	_, err = RunAlignmentPulse(ctx, badAlignRoot, newMockStorage(), nil, false)
	require.Error(t, err)
}
