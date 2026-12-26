package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingCloser struct {
	err error
}

func (f failingCloser) Close() error { return f.err }

type stubTimeoutManager struct {
	mu     sync.Mutex
	ctx    context.Context
	resets int
}

func (m *stubTimeoutManager) GetServerContext() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ctx
}

func (m *stubTimeoutManager) SetServerContext(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
}

func (m *stubTimeoutManager) ResetTimeout() {
	m.mu.Lock()
	m.resets++
	m.mu.Unlock()
}

func TestServerTrace_CovBoundary(t *testing.T) {
	// writeTraceMessage swallows writer error.
	writeTraceMessage(errByteWriter{err: errors.New("trace write boom")}, "hello")

	t.Setenv(zqkenv.MCPTraceFile().Name(), "")
	root := t.TempDir()
	falseVal := false

	// openTraceWriter non-rolling EnsureDir failure when parent is regular file.
	blocker := filepath.Join(root, "trace-parent-file")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	cfg := &ServerConfig{}
	cfg.MCPServer.Trace.Enabled = true
	cfg.MCPServer.Trace.Rolling.Enabled = &falseVal
	cfg.MCPServer.Trace.File = filepath.Join(blocker, "trace.log")
	w, c := openTraceWriter(cfg, root)
	if w == nil || c != nil {
		t.Fatalf("expected stderr fallback on EnsureDir failure, got w=%v c=%v", w, c)
	}

	// openTraceWriter non-rolling OpenFile failure when trace file path is a directory.
	traceDirAsFile := filepath.Join(root, "trace-as-dir.log")
	if err := fileutil.EnsureDir(traceDirAsFile); err != nil {
		t.Fatalf("mkdir traceDirAsFile: %v", err)
	}
	cfg.MCPServer.Trace.File = traceDirAsFile
	w, c = openTraceWriter(cfg, root)
	if w == nil || c != nil {
		t.Fatalf("expected stderr fallback on OpenFile failure, got w=%v c=%v", w, c)
	}

	// openClientSpecificTraceWriter relative basePath + OpenFile failure when target file is directory.
	srv := NewServer()
	srv.SetProjectRoot(root)
	relCfg := &ServerConfig{}
	relCfg.MCPServer.Trace.Rolling.Enabled = &falseVal
	relCfg.MCPServer.Trace.File = filepath.Join("rel-logs", "mcp-trace.log")
	clientDirAsFile := filepath.Join(root, "rel-logs", "mcp-trace-cid1.log")
	if err := fileutil.EnsureDir(clientDirAsFile); err != nil {
		t.Fatalf("mkdir clientDirAsFile: %v", err)
	}
	w, c = srv.openClientSpecificTraceWriter("cid1", relCfg, root)
	if w == nil || c != nil {
		t.Fatalf("expected stderr fallback on client trace OpenFile failure, got w=%v c=%v", w, c)
	}

	// switchToClientSpecificTrace with failing existing traceCloser.
	srv.SetConfig(relCfg)
	srv.traceCloser = failingCloser{err: errors.New("close boom")}
	srv.switchToClientSpecificTrace("cid2")
	if srv.traceCloser != nil {
		_ = srv.traceCloser.Close()
	}
}

func TestServerToolExecution_CovBoundary(t *testing.T) {
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())

	// isToolInActiveRegistry: toolSuffix match + legacy alias canonical and prefixed match.
	srv.RegisterTool("custom_suffix", "d", map[string]any{}, nil)
	if !srv.isToolInActiveRegistry(GetToolName("custom_suffix"), "custom_suffix") {
		t.Fatal("expected toolSuffix match")
	}
	srv.RegisterTool(GetToolName("test_echo"), "d", map[string]any{}, nil)
	if !srv.isToolInActiveRegistry("echo", "echo") {
		t.Fatal("expected prefixed legacy alias match")
	}
	delete(srv.tools, GetToolName("test_echo"))
	srv.RegisterTool("test_echo", "d", map[string]any{}, nil)
	if !srv.isToolInActiveRegistry("echo", "echo") {
		t.Fatal("expected unprefixed legacy alias match")
	}

	// Read-only security context denied on built-in write_file, write_code, and CLI write op.
	readOnlyCtx := pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{
		AccountID:   "ACC-RO",
		Permissions: []string{"read:*"},
	})
	if _, err := builtInToolDispatchers["write_file"](readOnlyCtx, srv, "write_file", map[string]any{"path": "a.txt", "content": "x"}); err == nil {
		t.Fatal("expected write_file permission denied")
	}
	if _, err := builtInToolDispatchers["write_code"](readOnlyCtx, srv, "write_code", map[string]any{"path": "a.go", "content": "x"}); err == nil {
		t.Fatal("expected write_code permission denied")
	}
	if err := srv.validateCLIToolAccess(readOnlyCtx, "object create", map[string]any{}); err == nil {
		t.Fatal("expected CLI write operation permission denied")
	}

	// Missing metrics handler error + resolveCLIToolCommandPath via GetToolPrefix().
	if _, err := srv.dispatchRegisteredMetricsTool(context.Background(), "get_metrics", LockNameMcpServerGetMetricsHandler, []string{"absent_metric_tool"}, "missing %s", nil); err == nil {
		t.Fatal("expected missing metrics handler error")
	}
	srv.cliToolPrefix = "custom_cli_"
	if cmdPath, ok := srv.resolveCLIToolCommandPath(GetToolPrefix() + "system_status"); !ok || cmdPath != "system status" {
		t.Fatalf("expected fallback prefix match, got %q ok=%v", cmdPath, ok)
	}

	// reportCLIToolOutcome with critical error.
	srv.clientID = "client-crit"
	srv.reportCLIToolOutcome("zqk_object_create", "object create", NewPermissionDeniedError("object create", "denied"))
}

func TestLockingHelpers_CovBoundary(t *testing.T) {
	srv := NewServer()
	var nilSrv *Server
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)

	// nil server / nil writer guards.
	if nilSrv.queueForWriter(bw, nil) != nil || srv.queueForWriter(nil, nil) != nil {
		t.Fatal("expected nil queue for nil server/writer")
	}
	if nilSrv.getWriterQueue(bw) != nil || srv.getWriterQueue(nil) != nil {
		t.Fatal("expected nil getWriterQueue for nil server/writer")
	}

	// Nil writerQueues map initialization + replacing an inactive queue.
	srv.writerQueues = nil
	q1 := srv.queueForWriter(bw, nil)
	if q1 == nil {
		t.Fatal("expected new queue")
	}
	q1.MarkInactive()
	q2 := srv.queueForWriter(bw, nil)
	if q2 == nil || q2 == q1 {
		t.Fatal("expected inactive queue replaced")
	}
	srv.stopConnectionWriter(bw)

	// stopConnectionWriter with no queue and failing underlying writer.
	failBW := bufio.NewWriterSize(errByteWriter{err: errors.New("flush boom")}, 16)
	_, _ = failBW.WriteString("pending")
	srv.stopConnectionWriter(failBW)

	// trackWriterSubscription with nil map + unsubscribeWriterSubscriptions with nil eventEmitter.
	srv.writerSubscriptions = nil
	srv.trackWriterSubscription(bw, "sub-1")
	srv.eventEmitter = nil
	srv.unsubscribeWriterSubscriptions(bw)

	// withClientsReadLock fails fast when clientsMu write lock is held.
	srv.clientsMu.Lock()
	if srv.withClientsReadLock(func() bool { return true }) {
		srv.clientsMu.Unlock()
		t.Fatal("expected withClientsReadLock false while write lock held")
	}
	srv.clientsMu.Unlock()

	// findClientByID empty string and shutdown guard.
	if c, ok := srv.findClientByID(""); c != nil || ok {
		t.Fatal("expected empty clientID lookup false")
	}
	srv.shutdownFlag.Store(1)
	if c, ok := srv.findClientByID("cid"); c != nil || ok {
		t.Fatal("expected findClientByID false during shutdown")
	}
}

func TestServerLifecycleBuilder_CovBoundary(t *testing.T) {
	root := t.TempDir()
	// Corrupt MCP config triggers LoadConfig debug trace.
	cfgPath := filepath.Join(root, paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure cfg dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte(":::bad-yaml:::\n\t[\n")); err != nil {
		t.Fatalf("write bad config: %v", err)
	}

	var traceBuf bytes.Buffer
	srv := NewServer()
	srv.SetProjectRoot(root)
	srv.traceWriter = &traceBuf

	b := NewServerLifecycleBuilder(srv).LoadConfig()
	// ApplyRateLimitConfig with Enabled=true and RequestsPerMinute<=0 defaults to 60.
	b.config = &ServerConfig{}
	b.config.MCPServer.RateLimit.Enabled = true
	b.config.MCPServer.RateLimit.RequestsPerMinute = 0
	b.ApplyRateLimitConfig()
	if srv.GetRateLimiter() == nil {
		t.Fatal("expected default 60 rpm rate limiter")
	}

	// InitializeClientMetrics with ZQK_TEST_ROOT pointing to directory blocking client-metrics.json.
	t.Setenv(zqkenv.TestRoot().Name(), root)
	metricsAsDir := filepath.Join(root, paths.ProjectDataDir, paths.MCPDir, paths.MCPLogsDir, "client-metrics.json")
	if err := fileutil.EnsureDir(metricsAsDir); err != nil {
		t.Fatalf("mkdir metricsAsDir: %v", err)
	}
	b.InitializeClientMetrics()

	// LoadMCPSpecs fallback directory with a spec whose tool handler is unregistered (hits runtime error log).
	specsDir := filepath.Join(root, paths.ProjectDataDir, "mcp", "specs")
	if err := fileutil.EnsureDir(specsDir); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	badSpecYAML := "name: bad-spec\nversion: 1.0.0\ntools:\n  - name: bad_tool\n    description: bad\n    handler: unregistered_handler_xyz\n"
	if err := fileutil.WriteStandardFile(filepath.Join(specsDir, "bad.yaml"), []byte(badSpecYAML)); err != nil {
		t.Fatalf("write bad spec: %v", err)
	}
	b.LoadMCPSpecs()

	// SetupHandlers with trace=true wraps TraceMiddleware; Cleanup logs traceCloser error.
	b.trace = true
	b.SetupHandlers()
	b.traceCloser = failingCloser{err: errors.New("cleanup close boom")}
	b.Cleanup()
}

func TestClientMetricsStore_CovBoundary(t *testing.T) {
	root := t.TempDir()
	// Stat non-NotExist error when parent of metrics file is a regular file.
	parentFile := filepath.Join(root, "parent-file")
	if err := fileutil.WriteStandardFile(parentFile, []byte("x")); err != nil {
		t.Fatalf("write parentFile: %v", err)
	}
	badStore := &ClientMetricsStore{
		filePath:  filepath.Join(parentFile, "metrics.json"),
		metrics:   map[string]*ClientSequenceMetrics{},
		buffer:    map[string][]bufferedEvent{},
		saveQueue: make(chan struct{}, 1),
	}
	if err := badStore.Load(); err == nil {
		t.Fatal("expected Stat error in Load")
	}
	if err := badStore.saveMetrics(badStore.metrics); err == nil {
		t.Fatal("expected EnsureDir error in saveMetrics")
	}

	// ReadFile non-NotExist error when filePath is a directory.
	dirPath := filepath.Join(root, "metrics-dir")
	if err := fileutil.EnsureDir(dirPath); err != nil {
		t.Fatalf("mkdir dirPath: %v", err)
	}
	badStore.filePath = dirPath
	if err := badStore.Load(); err == nil {
		t.Fatal("expected ReadFile error when filePath is directory")
	}

	// Load with {"metrics": null} initializes empty map.
	nullPath := filepath.Join(root, "null-metrics.json")
	if err := fileutil.WriteStandardFile(nullPath, []byte(`{"metrics": null}`)); err != nil {
		t.Fatalf("write null metrics: %v", err)
	}
	store, err := NewClientMetricsStore(nullPath, context.Background())
	if err != nil {
		t.Fatalf("NewClientMetricsStore: %v", err)
	}

	// saveMetrics WriteSecureFile failure when .tmp path is a directory.
	if err := fileutil.EnsureDir(nullPath + ".tmp"); err != nil {
		t.Fatalf("mkdir .tmp dir: %v", err)
	}
	if err := store.saveMetrics(store.metrics); err == nil {
		t.Fatal("expected WriteSecureFile error when .tmp is dir")
	}

	// UpdateClientID backfills empty ClientID on existing sequence and its events; float64 tools_count; duplicate long_gap.
	t0 := time.Now().Add(-20 * time.Minute)
	store.metrics["seq-empty"] = &ClientSequenceMetrics{
		SequenceID: "seq-empty",
		FirstEvent: t0,
		LastEvent:  t0,
		Events:     []ClientSequenceEvent{{EventType: "ping", Timestamp: t0}},
		EventTypes: map[string]int{"ping": 1},
		Anomalies:  []string{"long_gap_before_initialize: 10m"},
	}
	if err := store.UpdateClientID("seq-empty", "client-filled"); err != nil {
		t.Fatalf("UpdateClientID: %v", err)
	}
	store.metrics["seq-empty"].ClientID = ""
	if err := store.RecordEvent("seq-empty", "client-filled2", "initialize", map[string]any{"tools_count": float64(7)}); err != nil {
		t.Fatalf("RecordEvent float64 tools_count: %v", err)
	}
}

func TestProjectContextAssembler_CovBoundary(t *testing.T) {
	root := t.TempDir()
	missionDir := filepath.Join(root, paths.ProcessMissionsDir)
	visionDir := filepath.Join(root, paths.ProcessVisionsDir)
	policiesDir := filepath.Join(root, paths.ProcessPoliciesDir)
	lifecyclesDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	for _, d := range []string{missionDir, visionDir, policiesDir, lifecyclesDir} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
		// Broken symlink + corrupt YAML in each directory hits ReadFile and Unmarshal skip branches.
		if err := fileutil.Symlink(filepath.Join(d, "missing-target"), filepath.Join(d, "broken.yaml")); err != nil {
			t.Fatalf("symlink in %s: %v", d, err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(d, "corrupt.yaml"), []byte(":::[\n")); err != nil {
			t.Fatalf("write corrupt in %s: %v", d, err)
		}
	}
	// Non-active mission & vision trigger "no active mission/vision found".
	if err := fileutil.WriteStandardFile(filepath.Join(missionDir, "m.yaml"), []byte("id: M1\nstatus: draft\n")); err != nil {
		t.Fatalf("write draft mission: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(visionDir, "v.yaml"), []byte("id: V1\nstatus: draft\n")); err != nil {
		t.Fatalf("write draft vision: %v", err)
	}
	// Policies covering architecture, onboarding, planning, and workflow commit policy.
	for name, body := range map[string]string{
		"p_arch.yaml":   "id: P1\ntitle: Arch\ncategory: architecture\nstatus: active\n",
		"p_onb.yaml":    "id: P2\ntitle: Onb\ncategory: onboarding\nstatus: active\n",
		"p_plan.yaml":   "id: P3\ntitle: Plan\ncategory: planning\nstatus: active\n",
		"p_commit.yaml": "id: P4\ntitle: Commit Rules\ncategory: workflow\nstatus: active\n",
	} {
		if err := fileutil.WriteStandardFile(filepath.Join(policiesDir, name), []byte(body)); err != nil {
			t.Fatalf("write policy %s: %v", name, err)
		}
	}

	pca := NewProjectContextAssembler(root)
	if _, err := pca.loadMission(); err == nil {
		t.Fatal("expected no active mission error")
	}
	if _, err := pca.loadVision(); err == nil {
		t.Fatal("expected no active vision error")
	}
	pols, err := pca.loadPolicies()
	if err != nil || len(pols.Architecture) != 1 || len(pols.Onboarding) != 1 || len(pols.Planning) != 1 {
		t.Fatalf("unexpected policies: %+v err=%v", pols, err)
	}
	if wf := pca.extractWorkflowPolicies(pols); wf.CommitPolicy == nil {
		t.Fatal("expected CommitPolicy extracted")
	}
	if _, err := pca.loadLifecycles(); err != nil {
		t.Fatalf("loadLifecycles: %v", err)
	}
}

func TestServeCoordinator_CovBoundary(t *testing.T) {
	// Nil receiver guards.
	var nilSC *ServeCoordinator
	nilSC.SetIdleDiagnosticWriter(io.Discard)
	if nilSC.getIdleDiagnosticWriter() != nil {
		t.Fatal("expected nil diag writer")
	}

	// getValidServerContext with pre-cancelled context on iteration 1 with trace enabled.
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())
	var traceBuf bytes.Buffer
	srv.traceWriter = &traceBuf
	lifecycle := NewServerLifecycleBuilder(srv).
		WithReaderAndWriter(strings.NewReader(""), &bytes.Buffer{}).
		SetupTransport().SetupHandlers().Build()
	lifecycle.trace = true
	proc := NewMessageProcessor(srv, lifecycle.GetHandler(), lifecycle.GetTransport())
	sc := NewServeCoordinator(srv, proc, lifecycle)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	tm := &stubTimeoutManager{ctx: cancelledCtx}
	sc.SetTimeoutManager(tm)
	sc.loopIterationsTotal.Store(1)
	if got := sc.getValidServerContext(true, &traceBuf); got != nil {
		t.Fatalf("expected nil context for pre-cancelled ctx, got %v", got)
	}

	// handleReadResult resets timeoutManager and returns EOF.
	bw := bufio.NewWriter(&bytes.Buffer{})
	if err := sc.handleReadResult(ReadResult{Err: io.EOF}, context.Background(), bw, true, &traceBuf, context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}
	if tm.resets == 0 {
		t.Fatal("expected timeout reset")
	}

	// Multi-client idle timeout, context error (with trace), and loop timeout return io.EOF without killing server.
	srv.multiClient.Store(true)
	if err := sc.handleIdleTimeout(cancelledCtx, bw, true, &traceBuf, "during read"); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on multiClient idle timeout, got %v", err)
	}
	if err := sc.handleContextError(context.Canceled, bw, true, &traceBuf); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on multiClient context error, got %v", err)
	}
	if err := sc.handleTimeout(cancelledCtx, bw, true, &traceBuf); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on multiClient timeout, got %v", err)
	}

	// resetServerState closes traceCloser and resetTraceWriter opens new file closer when trace enabled.
	srv.multiClient.Store(false)
	srv.traceCloser = failingCloser{err: errors.New("reset close boom")}
	cfg := &ServerConfig{}
	cfg.MCPServer.Trace.Enabled = true
	cfg.MCPServer.Trace.File = filepath.Join(srv.GetProjectRoot(), "reset-trace.log")
	srv.SetConfig(cfg)
	sc.resetServerState()
	if srv.traceCloser != nil {
		_ = srv.traceCloser.Close()
	}
}
