package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestToolsSandbox_ReadWriteGuardAndWorkDirBoundaries(t *testing.T) {
	if isGuardedKernelDirCommandPermitted("cat .zqk/process/a.yaml > out.txt") {
		t.Fatal("expected redirection denied")
	}
	if isGuardedKernelDirCommandPermitted("cat 'unterminated") {
		t.Fatal("expected parse error denied")
	}

	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := fileutil.WriteStandardFile(outsideFile, []byte("secret")); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	ksDir := filepath.Join(root, paths.ProjectDataDir, "keystore")
	if err := fileutil.EnsureDir(ksDir); err != nil {
		t.Fatalf("mkdir keystore: %v", err)
	}
	ksFile := filepath.Join(ksDir, "auditor.priv")
	if err := fileutil.WriteStandardFile(ksFile, []byte("KEY=VAL")); err != nil {
		t.Fatalf("write keystore file: %v", err)
	}
	if err := fileutil.Symlink(root, filepath.Join(root, "link-root")); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	if err := fileutil.Symlink(outsideFile, filepath.Join(root, "link-out")); err != nil {
		t.Fatalf("symlink out: %v", err)
	}
	if err := fileutil.Symlink(ksFile, filepath.Join(root, "link-env")); err != nil {
		t.Fatalf("symlink keystore: %v", err)
	}

	for _, bad := range []string{".", "link-root", "link-out", "link-env"} {
		if _, err := readGuardedWorkspaceFileWithRoot(root, bad); err == nil {
			t.Fatalf("expected readGuardedWorkspaceFileWithRoot error for %q", bad)
		}
	}

	if err := writeGuardedWorkspaceFileWithRoot("", "", "x"); err == nil {
		t.Fatal("expected empty path error")
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, ".", "x"); err == nil {
		t.Fatal("expected root overwrite error")
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, "link-root", "x"); err == nil {
		t.Fatal("expected symlink root overwrite error")
	}
	fileAsDir := filepath.Join(root, "file-parent")
	if err := fileutil.WriteStandardFile(fileAsDir, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, "file-parent/child.txt", "x"); err == nil {
		t.Fatal("expected EnsureDir error when parent is a file")
	}

	if _, _, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": filepath.Join(paths.ProjectDataDir, "keystore")}); err == nil {
		t.Fatal("expected denylist error for keystore workdir")
	}
	if _, _, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": "../../outside"}); err == nil {
		t.Fatal("expected escape error for workdir")
	}
	dir, warn, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": "does-not-exist"})
	if err != nil || dir != "" || !strings.Contains(warn, "does not exist") {
		t.Fatalf("expected nonexistent fallback warning, got dir=%q warn=%q err=%v", dir, warn, err)
	}
}

func TestToolsSandbox_PipelineAndStageBoundaries(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(root, paths.ProjectDataDir), []byte("file")); err != nil {
		t.Fatalf("write .zqk blocker: %v", err)
	}
	if _, err := stageHighRiskBashCommand(root, "rm -rf /"); err == nil {
		t.Fatal("expected WAL open error when .zqk is a file")
	}

	dlCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	timeoutMsg := formatBashExecutionResult(dlCtx, "out", "err", context.DeadlineExceeded)
	if !strings.Contains(timeoutMsg, "timed out") {
		t.Fatalf("expected timeout message, got %q", timeoutMsg)
	}

	var stdout, stderr bytes.Buffer
	// Empty pipeline and single empty segment return nil cleanly.
	if err := runSandboxPipeline(context.Background(), nil, nil, "", &stdout, &stderr); err != nil {
		t.Fatalf("empty pipeline: %v", err)
	}
	if err := runSandboxPipeline(context.Background(), []sandboxCommandSegment{{}}, nil, "", &stdout, &stderr); err != nil {
		t.Fatalf("single empty segment: %v", err)
	}

	// prepareSandboxPipelineCmds rejects empty segment inside multi-stage pipeline.
	if _, _, _, _, err := prepareSandboxPipelineCmds(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"echo", "hi"}, nextOp: opPipe},
		{tokens: nil},
	}, nil, "", &stdout); err == nil {
		t.Fatal("expected error for empty segment in pipeline")
	}

	// Pipeline where second command fails to start triggers terminateStartedSandboxCmds.
	err := runSandboxPipeline(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"echo", "hello"}, nextOp: opPipe},
		{tokens: []string{"/nonexistent-zqk-sandbox-binary-xyz"}},
	}, nil, "", &stdout, &stderr)
	if err == nil {
		t.Fatal("expected start error for nonexistent pipeline stage")
	}

	// Pipeline with stage writing to stderr and failing stderr writer hits swallowed writeErr branch.
	err = runSandboxPipeline(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"ls", "/nonexistent-zqk-sandbox-dir-xyz"}, nextOp: opPipe},
		{tokens: []string{"cat"}},
	}, nil, "", &stdout, failingWriteCloser{err: errors.New("stderr fail")})
	if err == nil {
		t.Fatal("expected pipeline failure from ls nonexistent dir")
	}

	// closeSandboxPipeFile on already-closed pipe file hits swallowed close error.
	r, w, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatalf("pipe: %v", pipeErr)
	}
	_ = r.Close()
	_ = w.Close()
	closeSandboxPipeFile(&r)
	closeSandboxPipeFile(&r) // nil fast-path

	// executeSandboxSegments with opOr after failing first command.
	stdout.Reset()
	if err := executeSandboxSegments(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"false"}, nextOp: opOr},
		{tokens: []string{"echo", "recovered"}},
	}, os.Environ(), "", &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "recovered") {
		t.Fatalf("expected opOr recovery, got out=%q err=%v", stdout.String(), err)
	}
	// terminateStartedSandboxCmds with already-finished command exercises Kill error branch.
	doneCmd := testkit.ManagedCommand(t, context.Background(), "true")
	if err := doneCmd.Start(); err == nil {
		_ = doneCmd.Wait()
		terminateStartedSandboxCmds([]*exec.Cmd{doneCmd})
	}
}

func TestMCPSpecGeneratorAndSchemaHandlers_BoundaryPaths(t *testing.T) {
	srv := NewServer()
	gen := NewMCPSpecGenerator(srv)

	if err := gen.GenerateFromSpec(&MCPSpec{}); err == nil {
		t.Fatal("expected invalid spec error")
	}
	if err := gen.GenerateFromSpecs([]*MCPSpec{{Name: ""}}); err == nil {
		t.Fatal("expected GenerateFromSpecs error")
	}
	if err := gen.registerTool(ToolSpec{
		Name:        "t_missing_handler",
		Description: "desc",
		Handler:     "nonexistent_handler_name_xyz",
		Required:    []string{"p1"},
		Properties: map[string]PropertySpec{
			"p1": {
				Type:        "array",
				Description: "items prop",
				Default:     []string{"a"},
				Enum:        []string{"a", "b"},
				Items:       &PropertySpec{Type: "string"},
			},
		},
	}); err == nil {
		t.Fatal("expected unregistered handler error")
	}
	if err := gen.registerSchemaHandler(SchemaHandlerSpec{
		URIPattern: "schema://custom",
		Handler:    "unknown_schema_handler",
	}); err == nil {
		t.Fatal("expected unknown schema handler error")
	}
	for _, name := range []string{"handleSchemaRegistry", "handleCLIOntology", "handleCommonFieldsSchema", "handleObjectSchema"} {
		if h := getSchemaHandlerByName(name); h == nil {
			t.Fatalf("expected handler for %s", name)
		}
	}

	loader := NewMCPSpecLoader()
	if _, err := loader.LoadSpec(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected missing file error")
	}
	specDir := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(specDir, "subdir")); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specDir, "ignore.txt"), []byte("txt")); err != nil {
		t.Fatalf("write ignore: %v", err)
	}
	badYAML := filepath.Join(specDir, "bad.yaml")
	if err := fileutil.WriteStandardFile(badYAML, []byte("name: [invalid")); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := loader.LoadSpec(badYAML); err == nil {
		t.Fatal("expected bad yaml error")
	}
	if _, err := loader.LoadSpecs(specDir); err == nil {
		t.Fatal("expected LoadSpecs dir error on bad yaml")
	}
	if _, err := loader.LoadSpecs(badYAML); err == nil {
		t.Fatal("expected LoadSpecs single file error")
	}
	if _, err := loader.LoadSpecs(filepath.Join(specDir, "nope")); err == nil {
		t.Fatal("expected LoadSpecs stat error")
	}
}

func TestSchemaHandlers_BoundaryPaths(t *testing.T) {
	srv := NewServer()
	// SchemaHandlers boundary paths: nil map init, nil rootCmd, unknown kind, custom resource metadata.
	srv.schemaHandlers = nil
	srv.RegisterSchemaHandler("schema://prefix/", func(_ *Server, uri string) (any, error) {
		return uri, nil
	}, true)
	if got, err := srv.handleSchemaResource("schema://prefix/test"); err != nil || got != "schema://prefix/test" {
		t.Fatalf("expected prefix match, got %v err=%v", got, err)
	}
	if _, err := srv.handleCLIOntology(); err == nil {
		t.Fatal("expected error when rootCmd is nil")
	}
	srv.SetRootCommand(&cobra.Command{Use: "zqk"})
	srv.RegisterResource("schema://cli", "CLI", "CLI ontology", "application/custom+json")
	if _, err := srv.handleCLIOntology(); err != nil {
		t.Fatalf("handleCLIOntology with rootCmd: %v", err)
	}
	if _, err := srv.handleObjectSchema("nonexistent_kind_xyz"); err == nil {
		t.Fatal("expected unknown object kind error")
	}
	if _, err := srv.handleSchemaResourceDefault("schema://unsupported"); err == nil {
		t.Fatal("expected unknown schema URI error")
	}
}

func TestExternalTools_SignedURLAndFetchChunkBoundaries(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	sample := filepath.Join(root, "blob.bin")
	if err := fileutil.WriteStandardFile(sample, []byte("0123456789abcdefghij")); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected missing path error")
	}
	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "blob.bin"}); err == nil {
		t.Fatal("expected missing ttl_seconds error")
	}
	t.Setenv(zqkenv.MCPExternalSecretKey().Name(), "")
	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "blob.bin", "ttl_seconds": float64(60)}); err == nil {
		t.Fatal("expected missing secret env error")
	}
	t.Setenv(zqkenv.MCPExternalSecretKey().Name(), "test-signing-secret")
	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "blob.bin", "ttl_seconds": float64(0)}); err == nil {
		t.Fatal("expected non-positive ttl error")
	}
	res, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "blob.bin", "ttl_seconds": float64(60)})
	if err != nil || res == nil {
		t.Fatalf("expected signed url success, got %v err=%v", res, err)
	}

	if _, err := HandleFetchChunk(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected missing path error")
	}
	if _, err := HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(0)}); err == nil {
		t.Fatal("expected invalid chunk_size error")
	}
	if _, err := HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(maxExternalChunkSize + 1)}); err == nil {
		t.Fatal("expected oversized chunk_size error")
	}
	if _, err := HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(8), "chunk_index": float64(-1)}); err == nil {
		t.Fatal("expected negative chunk_index error")
	}
	if _, err := HandleFetchChunk(context.Background(), map[string]any{"path": "missing.bin", "chunk_size": float64(8), "chunk_index": float64(0)}); err == nil {
		t.Fatal("expected open error for missing file")
	}
	_, _ = HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(8), "chunk_index": float64(99)})
	c0, err := HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(8), "chunk_index": float64(0)})
	if err != nil || c0.(map[string]any)["is_last"] != false {
		t.Fatalf("expected non-last chunk 0, got %v err=%v", c0, err)
	}
	cLast, err := HandleFetchChunk(context.Background(), map[string]any{"path": "blob.bin", "chunk_size": float64(8), "chunk_index": float64(2)})
	if err != nil || cLast.(map[string]any)["is_last"] != true {
		t.Fatalf("expected last chunk 2, got %v err=%v", cLast, err)
	}
}

func TestServerTraceLifecycleAndLocking_BoundaryPaths(t *testing.T) {
	writeTraceMessage(nil, "noop")
	writeTraceMessage(failingWriteCloser{err: errors.New("write err")}, "msg")

	srv := NewServer()
	srv.traceWriter = nil
	srv.traceLogf("[MCP_DEBUG] suppressed")
	srv.traceLogf("[MCP_WARN] fallback warn")
	srv.traceLogf("[MCP_ERROR] fallback error")

	root := t.TempDir()
	blocker := filepath.Join(root, "file-blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	dirTarget := filepath.Join(root, "trace-as-dir")
	if err := fileutil.EnsureDir(dirTarget); err != nil {
		t.Fatalf("mkdir dirTarget: %v", err)
	}

	t.Setenv(zqkenv.MCPTraceFile().Name(), "")
	rollingOff := false
	cfgNoRollDir := &ServerConfig{}
	cfgNoRollDir.MCPServer.Trace.Rolling.Enabled = &rollingOff
	cfgNoRollDir.MCPServer.Trace.File = filepath.Join(blocker, "trace.log")
	w1, c1 := openTraceWriter(cfgNoRollDir, root)
	if w1 != os.Stderr || c1 != nil {
		t.Fatal("expected stderr fallback on EnsureDir error")
	}
	w2, c2 := srv.openClientSpecificTraceWriter("cli:1", cfgNoRollDir, root)
	if w2 != os.Stderr || c2 != nil {
		t.Fatal("expected stderr fallback on client EnsureDir error")
	}

	cfgNoRollOpenErr := &ServerConfig{}
	cfgNoRollOpenErr.MCPServer.Trace.Rolling.Enabled = &rollingOff
	cfgNoRollOpenErr.MCPServer.Trace.File = dirTarget
	w3, _ := openTraceWriter(cfgNoRollOpenErr, root)
	if w3 != os.Stderr {
		t.Fatal("expected stderr fallback on OpenFile dir error")
	}

	// Client-specific trace open error when mcp-trace-<id>.log is a directory.
	clientDir := filepath.Join(root, "client-dir")
	if err := fileutil.EnsureDir(filepath.Join(clientDir, "mcp-trace-cli_2.log")); err != nil {
		t.Fatalf("mkdir client trace dir: %v", err)
	}
	cfgClientOpenErr := &ServerConfig{}
	cfgClientOpenErr.MCPServer.Trace.Rolling.Enabled = &rollingOff
	cfgClientOpenErr.MCPServer.Trace.File = filepath.Join(clientDir, "base.log")
	w4, _ := srv.openClientSpecificTraceWriter("cli:2", cfgClientOpenErr, root)
	if w4 != os.Stderr {
		t.Fatal("expected stderr fallback on client OpenFile dir error")
	}

	// switchToClientSpecificTrace closes failing previous closer cleanly.
	srv.SetProjectRoot(root)
	srv.SetConfig(cfgClientOpenErr)
	srv.traceCloser = failingWriteCloser{err: errors.New("close err")}
	srv.switchToClientSpecificTrace("cli:ok")
	if srv.traceCloser != nil {
		_ = srv.traceCloser.Close()
	}

	// ServerLifecycleBuilder config & rate limit & trace boundaries.
	var traceBuf bytes.Buffer
	srv.traceWriter = &traceBuf
	b := NewServerLifecycleBuilder(srv)
	cfg := &ServerConfig{}
	cfg.MCPServer.Async.Timeout = "not-a-duration"
	cfg.MCPServer.RateLimit.Enabled = true
	cfg.MCPServer.RateLimit.RequestsPerMinute = 0
	b.config = cfg
	b.ApplyAsyncConfig().ApplyRateLimitConfig()
	cfg.MCPServer.Async.Timeout = ""
	b.ApplyAsyncConfig()
}

func TestLockingHelpers_BoundaryPaths(t *testing.T) {
	srv := NewServer()

	// TryRLock returns false while write lock is held.
	srv.clientsMu.Lock()
	if srv.withClientsReadLock(func() bool { return true }) {
		srv.clientsMu.Unlock()
		t.Fatal("expected withClientsReadLock false when write lock held")
	}
	srv.clientsMu.Unlock()

	// Shutdown flag blocks withClientsReadLock.
	srv.shutdownFlag.Store(1)
	if srv.withClientsReadLock(func() bool { return true }) {
		t.Fatal("expected withClientsReadLock false when shutdownFlag=1")
	}
	srv.shutdownFlag.Store(0)

	// Cancelled shutdownCtx blocks withClientsReadLock.
	srv.shutdownCancel()
	if srv.withClientsReadLock(func() bool { return true }) {
		t.Fatal("expected withClientsReadLock false after shutdownCtx cancel")
	}

	var nilSrv *Server
	if nilSrv.queueForWriter(nil, nil) != nil || nilSrv.getWriterQueue(nil) != nil {
		t.Fatal("expected nil queue on nil server/writer")
	}
	nilSrv.stopConnectionWriter(nil)
	nilSrv.forgetWriterSubscription("")
	nilSrv.trackWriterSubscription(nil, "")
	nilSrv.unsubscribeWriterSubscriptions(nil)

	srv2 := NewServer()
	srv2.writerQueues = nil
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	q1 := srv2.queueForWriter(bw, nil)
	if q1 == nil {
		t.Fatal("expected queue created")
	}
	q1.Stop()
	// Replacing stopped queue hits Abandon path.
	q2 := srv2.queueForWriter(bw, nil)
	if q2 == nil || q2 == q1 {
		t.Fatal("expected replacement queue after Stop")
	}
	srv2.stopConnectionWriter(bw)

	// Unregistered failing writer hits swallowed Flush error branch.
	failW := bufio.NewWriterSize(failingWriteCloser{err: errors.New("flush fail")}, 16)
	_, _ = failW.WriteString("pending")
	srv2.stopConnectionWriter(failW)

	// Subscription tracking, forget, and unsubscribe with nil and non-nil eventEmitter.
	srv2.writerSubscriptions = nil
	srv2.trackWriterSubscription(bw, "sub-1")
	srv2.trackWriterSubscription(bw, "sub-2")
	srv2.forgetWriterSubscription("sub-1")
	srv2.eventEmitter = nil
	srv2.unsubscribeWriterSubscriptions(bw)
	srv2.eventEmitter = NewEventEmitter(4)
	srv2.trackWriterSubscription(bw, "sub-3")
	srv2.unsubscribeWriterSubscriptions(bw)
}
