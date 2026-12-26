package swarm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestPlan326_HelperMCPStdioServer acts as a hermetic stdio MCP server subprocess
// when invoked with ZQK_PLAN326_MCP_HELPER_MODE set.
func TestPlan326_HelperMCPStdioServer(t *testing.T) {
	mode := os.Getenv("ZQK_PLAN326_MCP_HELPER_MODE")
	if mode == "" {
		return
	}
	if mode == "exit_immediately" {
		os.Exit(1)
	}
	tr := mcp.NewDefaultTransport()
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	for {
		raw, format, err := tr.ReadMessage(reader)
		if err != nil {
			os.Exit(0)
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			os.Exit(0)
		}
		resp := buildHelperMCPResponse(mode, req.ID, req.Method, req.Params)
		if resp == nil {
			continue
		}
		b, mErr := json.Marshal(resp)
		if mErr != nil {
			os.Exit(1)
		}
		if wErr := tr.WriteMessage(writer, b, format); wErr != nil {
			os.Exit(1)
		}
	}
}

func buildHelperMCPResponse(mode string, id any, method string, params map[string]any) map[string]any {
	switch method {
	case "initialize":
		return map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]any{"name": "plan326-mock", "version": "1.0.0"},
			},
		}
	case "tools/list":
		if mode == "list_err" {
			return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "list failed"}}
		}
		return map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{
				"tools": []map[string]any{
					{"name": "zqk_read_code", "description": "Read code", "inputSchema": nil},
					{"name": "zqk_custom_lazy", "description": "Lazy tool", "inputSchema": map[string]any{"type": "object"}},
				},
			},
		}
	case "tools/call":
		name, _ := params["name"].(string)
		if name == "zqk_custom_lazy" {
			return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32001, "message": "simulated call err"}}
		}
		return map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "helper-ok"}}}}
	default:
		return nil
	}
}

func TestPlan326_MCPExecutorLifecycleAndTools(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), workDir)
	t.Setenv(zqkenv.APIKey().Name(), "plan326-api-key")

	helperCmd := os.Args[0] + " -test.run=^TestPlan326_HelperMCPStdioServer$"

	t.Setenv("ZQK_PLAN326_MCP_HELPER_MODE", "exit_immediately")
	if _, err := NewMCPExecutorAt(context.Background(), helperCmd, workDir); err == nil {
		t.Fatal("expected init failure when helper exits immediately")
	}

	t.Setenv("ZQK_PLAN326_MCP_HELPER_MODE", "list_err")
	execListErr, err := NewMCPExecutorAt(context.Background(), helperCmd, workDir)
	if err != nil {
		t.Fatalf("NewMCPExecutorAt(list_err): %v", err)
	}
	if _, err := execListErr.GetTools(context.Background()); err == nil {
		t.Fatal("expected GetTools failure in list_err mode")
	}
	if err := execListErr.Close(); err != nil {
		t.Fatalf("Close(list_err): %v", err)
	}

	t.Setenv("ZQK_PLAN326_MCP_HELPER_MODE", "ok")
	execOK, err := NewMCPExecutorAt(context.Background(), helperCmd, workDir)
	if err != nil {
		t.Fatalf("NewMCPExecutorAt(ok): %v", err)
	}
	tools, err := execOK.GetTools(context.Background())
	if err != nil || len(tools) == 0 {
		t.Fatalf("GetTools(ok) = %d, %v", len(tools), err)
	}

	out, err := execOK.ExecuteToolCall(context.Background(), llm.ToolCall{Name: "zqk_read_cod", Arguments: ""})
	if err != nil || !strings.Contains(out, "helper-ok") {
		t.Fatalf("fuzzy ExecuteToolCall = %q, %v", out, err)
	}
	if _, err := execOK.ExecuteToolCall(context.Background(), llm.ToolCall{Name: "completely_unrelated_xyz"}); err == nil {
		t.Fatal("expected unknown tool error")
	}
	if _, err := execOK.ExecuteToolCall(context.Background(), llm.ToolCall{Name: "zqk_custom_lazy", Arguments: `{}`}); err == nil {
		t.Fatal("expected simulated tool call error")
	}
	if execOK.stderrFile != nil {
		if cErr := execOK.stderrFile.Close(); cErr != nil {
			t.Fatalf("pre-close stderrFile: %v", cErr)
		}
	}
	if err := execOK.Close(); err != nil {
		t.Fatalf("Close(ok): %v", err)
	}

	blockedRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	tracePath, stderrPath := resolveMCPLogPaths(blockedRoot)
	if tracePath == "" || stderrPath == "" {
		t.Fatalf("expected non-empty log paths: %q %q", tracePath, stderrPath)
	}
	if err := killMCPProcessGroup(&exec.Cmd{}); err != nil {
		t.Fatalf("killMCPProcessGroup(empty cmd) = %v", err)
	}
}

type plan326StubExecutor struct {
	tools      []llm.ToolDefinition
	toolOutput string
}

func (e *plan326StubExecutor) GetTools(context.Context) ([]llm.ToolDefinition, error) {
	return e.tools, nil
}

func (e *plan326StubExecutor) ExecuteToolCall(context.Context, llm.ToolCall) (string, error) {
	if e.toolOutput != "" {
		return e.toolOutput, nil
	}
	return "ok", nil
}

func (e *plan326StubExecutor) Close() error {
	return nil
}

func TestPlan326_EngineBudgetFallbackAndRecovery(t *testing.T) {
	t.Setenv("ZQK_SWARM_MAX_STEPS", "5")
	t.Setenv(zqkenv.LLMContextWindowSize().Name(), "400")

	execStub := &plan326StubExecutor{
		tools: []llm.ToolDefinition{
			{Name: "zqk_read_code"},
			{Name: "zqk_write_code"},
		},
	}

	cMock := &mockClient{responses: []llm.StructuredCompletionResponse{{Content: "[mock-fallback] offline"}}}
	engMock := NewEngine(cMock, execStub, 0, "eng-mock")
	if engMock.maxSteps != 5 {
		t.Fatalf("expected env maxSteps=5, got %d", engMock.maxSteps)
	}
	if _, err := engMock.Run(context.Background(), "sys", "usr"); err == nil || !strings.Contains(err.Error(), "mock fallback") {
		t.Fatalf("expected mock fallback error, got %v", err)
	}

	compactClient := &mockClient{responses: []llm.StructuredCompletionResponse{
		{ToolCalls: []llm.ToolCall{{ID: "1", Name: "zqk_read_code", Arguments: `{"path":"a.go"}`}}, Usage: llm.TokenUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}},
		{ToolCalls: []llm.ToolCall{{ID: "2", Name: "zqk_read_code", Arguments: `{"path":"b.go"}`}}, Usage: llm.TokenUsage{TotalTokens: 12}},
		{Content: "done", Usage: llm.TokenUsage{TotalTokens: 8}},
	}}
	bigExec := &plan326StubExecutor{
		tools:      []llm.ToolDefinition{{Name: "zqk_read_code"}},
		toolOutput: strings.Repeat("r", 900),
	}
	engCompact := NewEngine(compactClient, bigExec, 0, "eng-compact")
	res, err := engCompact.Run(context.Background(), "sys", strings.Repeat("a", 120))
	if err != nil || res != "done" || engCompact.LastRunUsage().TotalTokens != 35 {
		t.Fatalf("compact run = %q, %v, usage=%+v", res, err, engCompact.LastRunUsage())
	}

	if _, err := NewEngine(compactClient, bigExec, 0, "eng-over").Run(context.Background(), strings.Repeat("x", 2000), "usr"); err == nil {
		t.Fatal("expected context budget exceeded error")
	}

	badTools := []llm.ToolDefinition{{Name: "bad", Parameters: map[string]any{"ch": make(chan int)}}}
	if n := marshalToolDefinitionsLength(badTools); n != 0 {
		t.Fatalf("expected 0 for unmarshalable tools, got %d", n)
	}
	NewTokenTracker(1000, 0.9).EstimateTokens(nil, badTools)

	if got := extractHermesToolCalls("<tool_call>unclosed"); len(got) != 0 {
		t.Fatalf("expected empty for unclosed hermes tag, got %+v", got)
	}
	if got := extractHermesToolCalls("<tool_call>not-json</tool_call>"); len(got) != 0 {
		t.Fatalf("expected empty for invalid hermes json, got %+v", got)
	}
	if calls, err := extractHallucinatedToolCalls("prefix {bad\n```bash\ngo test ./...\n```"); err != nil || len(calls) != 1 {
		t.Fatalf("expected bash fallback after bad json object, got %+v %v", calls, err)
	}
	if _, err := extractHallucinatedToolCalls("prefix {bad"); err == nil {
		t.Fatal("expected decode error for malformed object without bash block")
	}
	if _, err := extractHallucinatedToolCalls(`{"name":""}`); err == nil {
		t.Fatal("expected error for empty tool call name")
	}
}

func TestPlan326_HooksGuardsAndPromptsBoundaries(t *testing.T) {
	t.Parallel()

	if _, err := NewCatastrophicErrorGuard().PostTool(context.Background(), llm.ToolCall{Name: "t"}, "partial", errors.New("boom")); err != nil {
		t.Fatalf("first PostTool should not abort: %v", err)
	}
	if gotPaths := MutationWriteRelPaths([]ToolCallRecord{{Name: "zqk_write_file", Arguments: `{"path":""}`}}, t.TempDir()); len(gotPaths) != 0 {
		t.Fatalf("expected empty paths, got %v", gotPaths)
	}
	if placeholderObjectID(`{"id":""}`) {
		t.Fatal("empty id should not be placeholder")
	}
	if !oversizedObjectList("not-json") {
		t.Fatal("invalid JSON should be treated as oversized")
	}
	if toolNameHasSuffix("", []string{"read_code"}) {
		t.Fatal("empty tool name should not match suffix")
	}
	var hist []ToolCallRecord
	for i := 0; i < 10; i++ {
		name := "zqk_read_code"
		if i == 5 {
			name = "zqk_write_code"
		}
		hist = append(hist, ToolCallRecord{Turn: i, Name: name})
	}
	if DetectContextGatheringLoop(hist) {
		t.Fatal("history with write_code should not trigger context gathering loop")
	}
	if turnChunksEqual([][]ToolCallRecord{{{Name: "a"}}, {{Name: "a"}, {Name: "b"}}}, 0, 1, 1, false) {
		t.Fatal("different turn lengths must not be equal")
	}
	if suffix := FormatAvailableToolsSuffix([]string{" ", "zqk_read_code"}, ""); !strings.Contains(suffix, "zqk_read_code") {
		t.Fatalf("unexpected tools suffix: %s", suffix)
	}
	var nilCtx context.Context
	emptyBodyStore := &plan326SwarmStore{objs: map[string]map[string]any{"PROMPT-EMPTY": {objects.FieldKeyPromptBody: ""}}}
	if got := ResolvePromptTemplate(nilCtx, emptyBodyStore, nil, "PROMPT-EMPTY", "fb"); got != "fb" {
		t.Fatalf("expected fallback, got %q", got)
	}
	if _, err := renderPromptTemplate("bad_exec", "{{.MissingField}}", "fb", struct{}{}); err == nil {
		t.Fatal("expected template execute error")
	}
}

type plan326SwarmStorageCtx = pkgctx.StorageContext

type plan326SwarmStore struct {
	storage.NoopObjectStorage
	objs      map[string]map[string]any
	lists     map[string][]map[string]any
	listErr   map[string]error
	updateErr error
}

func (s *plan326SwarmStore) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *plan326SwarmStore) List(_ context.Context, _ *pkgctx.SecurityContext, _ *plan326SwarmStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if err := s.listErr[filter.Kind]; err != nil {
		return nil, err
	}
	return &storage.QueryResult{Objects: s.lists[filter.Kind]}, nil
}

func (s *plan326SwarmStore) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func TestPlan326_HeartbeatBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()

	lockDir := filepath.Join(root, paths.ProjectDataDir, paths.LockDir)
	nestedProc := filepath.Join(root, paths.ProjectDataDir, paths.ProcessDir, "sub")
	if err := fileutil.MkdirAll(lockDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(nestedProc, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(lockDir, "note.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(nestedProc, "orphan.tmp"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	hyg, err := RunHygieneSweep(ctx, root, nil, nil, 0, false)
	if err != nil || hyg.TempFilesCleaned != 1 || hyg.StaleLocksCleared != 0 {
		t.Fatalf("hygiene sweep = %+v, %v", hyg, err)
	}

	errStore := &plan326SwarmStore{
		listErr: map[string]error{objects.KindBacklogItem: errors.New("bli list err")},
	}
	if _, err := RunAlignmentPulse(ctx, root, errStore, nil, true); err == nil {
		t.Fatal("expected RunAlignmentPulse error")
	}
	if _, err := RunHeartbeatPulse(ctx, HeartbeatOptions{ProjectRoot: root, Storage: errStore, DryRun: true}); err == nil {
		t.Fatal("expected RunHeartbeatPulse alignment error")
	}
	if err := RunHeartbeatLoop(ctx, HeartbeatOptions{ProjectRoot: root, Storage: errStore, Once: true, DryRun: true}, nil); err == nil {
		t.Fatal("expected RunHeartbeatLoop initial error")
	}

	contextErrStore := &plan326SwarmStore{
		listErr: map[string]error{
			objects.KindVision:      errors.New("v err"),
			objects.KindGoal:        errors.New("g err"),
			objects.KindRequirement: errors.New("r err"),
		},
		lists: map[string][]map[string]any{
			objects.KindBacklogItem: {{objects.FieldKeyID: "BLI-1", objects.FieldKeyGoalRefs: []string{"GOAL-PARKED"}}},
		},
	}
	alignCachePath := filepath.Join(root, paths.ProjectDataDir, "state", "ambient", "align-latest.json")
	if err := fileutil.MkdirAll(alignCachePath, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAlignmentPulse(ctx, root, contextErrStore, nil, false); err == nil {
		t.Fatal("expected persistAlignmentSnapshot write error")
	}
	withCnt, parked, gapCnt := countAlignmentItems(
		[]map[string]any{{objects.FieldKeyID: "BLI-P", objects.FieldKeyGoalRefs: []string{"GOAL-OUTSIDE"}}},
		map[string]bool{"GOAL-ACTIVE": true},
		nil,
	)
	if withCnt != 0 || parked != 1 || gapCnt != 0 {
		t.Fatalf("expected (0, 1, 0) for parked item, got (%d, %d, %d)", withCnt, parked, gapCnt)
	}
}

func TestPlan326_SpawnAndTraceBoundaries(t *testing.T) {
	ctx := context.Background()
	spawnRoot := t.TempDir()
	manifestPath := filepath.Join(spawnRoot, paths.ProjectDataDir, paths.StateDir, paths.MeshStateSubdir, "spawn-manifest-latest.json")
	if err := fileutil.MkdirAll(manifestPath, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	spawnStore := &plan326SwarmStore{
		objs: map[string]map[string]any{
			"PRI-ERR": {objects.FieldKeyID: "PRI-ERR"},
		},
		lists: map[string][]map[string]any{
			"team_configuration": {{
				objects.FieldKeyID: "TCFG-LIST",
				"cell_type":        CellArchetypeMuscle,
				"persona_allocations": []any{
					map[string]any{"persona_ref": "PER-A", "count": float64(2)},
					map[string]any{"persona_ref": "PER-B", "count": int64(1)},
				},
			}},
		},
		updateErr: errors.New("update boom"),
	}
	manifest, err := SpawnCellSwarm(ctx, SpawnOptions{
		ProjectRoot:    spawnRoot,
		TeamConfigID:   "TCFG-LIST",
		PriorityPlanID: "PRI-ERR",
		Storage:        spawnStore,
	})
	if err != nil || manifest.TotalPods != 3 {
		t.Fatalf("SpawnCellSwarm = %+v, %v", manifest, err)
	}
	attachPriorityPlanToTeam(ctx, SpawnOptions{PriorityPlanID: "PRI-MISSING", Storage: spawnStore}, pkgctx.NewSystemSecurityContext(), "TCFG-LIST")

	traceDir := t.TempDir()
	t.Setenv(zqkenv.LLMTrace().Name(), "1")
	t.Setenv(zqkenv.LLMTraceDir().Name(), traceDir)
	if err := fileutil.MkdirAll(filepath.Join(traceDir, "llm-trace-dirblock.log"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	writeLLMTrace(llmTraceRecord{EngineID: "dirblock", Step: 1})
}

type failingCSVWriter struct {
	failAfter int
	writes    int
}

func (w *failingCSVWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > w.failAfter {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

func TestPlan326_UsageIngestAndAttributionBoundaries(t *testing.T) {
	root := t.TempDir()

	blockedRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := AppendSubagentAttribution(blockedRoot, SubagentAttributionRecord{SessionID: "s1"}); err == nil {
		t.Fatal("expected EnsureDir error for AppendSubagentAttribution")
	}
	dirBlockRoot := t.TempDir()
	if err := fileutil.MkdirAll(SubagentAttributionLogPath(dirBlockRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := AppendSubagentAttribution(dirBlockRoot, SubagentAttributionRecord{SessionID: "s1"}); err == nil {
		t.Fatal("expected OpenAppend error for directory attribution log")
	}
	if _, err := ReadSubagentAttributions(dirBlockRoot); err == nil {
		t.Fatal("expected ReadSubagentAttributions error when log path is directory")
	}
	if err := fileutil.EnsureDir(filepath.Dir(SubagentAttributionLogPath(root))); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(SubagentAttributionLogPath(root), []byte("\n{bad-json\n{\"session_id\":\"s1\"}\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	attrs, err := ReadSubagentAttributions(root)
	if err != nil || len(attrs) != 1 {
		t.Fatalf("ReadSubagentAttributions = %+v, %v", attrs, err)
	}

	t.Setenv("HOME", t.TempDir())
	if _, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: UsageVendorClaudeCode}); err == nil {
		t.Fatal("expected auto-resolve transcript dir not found error")
	}
	if _, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: UsageVendorClaudeCode, TranscriptDir: filepath.Join(root, "nope")}); err == nil {
		t.Fatal("expected stat error for nonexistent transcript dir")
	}
	notDir := filepath.Join(root, "plain.txt")
	if err := fileutil.WriteFile(notDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: UsageVendorClaudeCode, TranscriptDir: notDir}); err == nil {
		t.Fatal("expected not-a-directory error")
	}

	tDir := t.TempDir()
	subDir := filepath.Join(tDir, "sess-fallback", "subagents")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	jsonlPath := filepath.Join(subDir, "agent-1.jsonl")
	metaPath := filepath.Join(subDir, "agent-1.meta.json")
	if err := fileutil.WriteFile(metaPath, []byte("{bad-meta"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		"",
		`{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"","model":"claude-sonnet-4-6","usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"m-zero","model":"claude-sonnet-4-6","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"m-b","model":"claude-sonnet-4-6","usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"m-a","model":"claude-sonnet-4-6","usage":{"input_tokens":10,"output_tokens":5}}}`,
	}, "\n") + "\n"
	if err := fileutil.WriteFile(jsonlPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	ledgerPath := paths.LLMUsageLedgerPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(ledgerPath, []byte("\n{corrupt\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	ingRes, err := IngestHostUsage(UsageIngestOptions{ProjectRoot: root, Vendor: UsageVendorClaudeCode, TranscriptDir: tDir})
	if err != nil || ingRes.RecordsIngested != 2 {
		t.Fatalf("IngestHostUsage = %+v, %v", ingRes, err)
	}
	if _, _, err := parseClaudeCodeTranscriptFile(filepath.Join(tDir, "missing.jsonl"), false, nil); err == nil {
		t.Fatal("expected open error for missing transcript file")
	}
	_, matched := matchSubagentAttribution([]SubagentAttributionRecord{
		{SessionID: "other", SubagentType: "qa", Timestamp: "2026-01-01T00:00:00Z"},
		{SessionID: "s1", SubagentType: "wrong", Timestamp: "2026-01-01T00:00:00Z"},
		{SessionID: "s1", SubagentType: "qa", Timestamp: "2026-01-01T01:00:00Z"},
	}, "s1", "qa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if matched {
		t.Fatal("expected no attribution match for mismatched/out-of-window entries")
	}
}

func TestPlan326_UsageLedgerAndPricingBoundaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if err := AppendUsageRecord("", UsageRecord{}); err == nil {
		t.Fatal("expected empty root error")
	}
	if _, err := ParseUsageDuration("106751d23h59m59s"); err == nil {
		t.Fatal("expected overflow error")
	}
	if _, err := ParseUsageDuration("not-a-dur"); err == nil {
		t.Fatal("expected parse duration error")
	}
	if _, err := QueryUsageLedger(root, UsageFilter{Since: time.Hour}); err != nil {
		t.Fatalf("QueryUsageLedger(Since) = %v", err)
	}
	if got := resolveUsagePersonaLabel(UsageRecord{AgentType: "qa-agent"}); got != "qa-agent" {
		t.Fatalf("expected qa-agent, got %q", got)
	}
	if isUsageRecordUnpriced(UsageRecord{CostUSD: 0}, 0) {
		t.Fatal("zero tokens should not be unpriced")
	}
	ev, err := EvaluateUsageBudget(UsageSummary{TotalTokens: 100, TotalRuns: 0, TotalCostUSD: 0}, 10, 0)
	if err != nil || ev.Status != BudgetStatusUnpriced || ev.UnpricedRuns != 1 {
		t.Fatalf("EvaluateUsageBudget = %+v, %v", ev, err)
	}
	if err := FormatUsageCSV(&failingCSVWriter{failAfter: 0}, []UsageRecord{{Model: "m"}}); err == nil {
		t.Fatal("expected CSV flush write error")
	}
	if err := FormatUsageCSV(&failingCSVWriter{failAfter: 0}, []UsageRecord{{Model: "m", Error: strings.Repeat("e", 5000)}}); err == nil {
		t.Fatal("expected CSV row write error")
	}
	planRoll := SummarizeUsageByPlan([]UsageRecord{{PlanID: "PRI-0"}})
	if len(planRoll) != 1 || planRoll[0].SharePct != 0 {
		t.Fatalf("unexpected zero-token plan rollup: %+v", planRoll)
	}
	burn := ComputeBurnRate(UsageSummary{TotalRuns: 1, TotalTokens: math.MaxInt}, time.Nanosecond)
	if burn.DailyTokens != math.MaxInt64 {
		t.Fatalf("expected MaxInt64 clamp, got %d", burn.DailyTokens)
	}
	populateUsageRollups(nil, []UsageRecord{{}})
	sum := SummarizeUsage([]UsageRecord{
		{Timestamp: "2026-01-01T00:00:00Z", Provider: "p", Model: "b", TotalTokens: 10, CostUSD: math.NaN(), Persona: "p2"},
		{Timestamp: "invalid-ts", Provider: "p", Model: "a", TotalTokens: 10, Persona: "p1"},
	})
	if len(sum.ByProviderModel) != 2 || sum.ByProviderModel[0].Model != "a" || len(sum.ByPersona) != 2 {
		t.Fatalf("unexpected summary ordering: %+v", sum)
	}

	tbl, err := LoadModelPricingTable("")
	if err != nil || tbl == nil {
		t.Fatalf("LoadModelPricingTable('') = %v, %v", tbl, err)
	}
	var nilTbl *ModelPricingTable
	if _, ok := nilTbl.Lookup("gpt-4o"); ok {
		t.Fatal("nil table Lookup should return false")
	}
	if _, ok := tbl.Lookup("   "); ok {
		t.Fatal("blank model Lookup should return false")
	}
	if c := ComputeUsageRecordCost(UsageRecord{PromptTokens: 100}, ModelPricingRate{InputPerMillion: math.NaN()}); c != 0 {
		t.Fatalf("expected 0 cost for NaN rate, got %v", c)
	}
	badPricingRoot := t.TempDir()
	cfgPath := paths.ModelPricingConfigPath(badPricingRoot)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("models:\n  \"\":\n    input_per_million: 1\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPricingToUsageRecords(badPricingRoot, []UsageRecord{{Model: "m"}}); err == nil {
		t.Fatal("expected empty model key pricing error")
	}
}
