package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubEventCoordinator struct {
	err error
}

func (s stubEventCoordinator) Emit(context.Context, any) error { return s.err }

type stubRoleStorage struct {
	listFn func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error)
}

func (s *stubRoleStorage) List(ctx context.Context, sc *pkgctx.SecurityContext, stc *pkgctx.StorageContext, filter any) (any, error) {
	if s.listFn != nil {
		return s.listFn(ctx, sc, stc, filter)
	}
	return []map[string]any{}, nil
}
func (s *stubRoleStorage) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return nil
}
func (s *stubRoleStorage) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	return nil, errors.New("not found")
}

func TestDoctorProbeHelpers_CovBoundary(t *testing.T) {
	// readDoctorProbeResponses: blank lines skipped + non-EOF scanner error.
	if rr := readDoctorProbeResponses(strings.NewReader("\n\n")); rr.err == nil {
		t.Fatal("expected incomplete handshake error on blank lines")
	}
	// Trigger bufio.Scanner error via line exceeding max token buffer? Better: failing io.Reader.
	if rr := readDoctorProbeResponses(failingIOErrReader{err: errors.New("scan io boom")}); rr.err == nil || !strings.Contains(rr.err.Error(), "stdout scan error") {
		t.Fatalf("expected stdout scan error, got %+v", rr)
	}

	// cleanupDoctorProbeProcess with already-closed stdin & already-exited cmd.
	cmd := testkit.ManagedCommand(t, context.Background(), "true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start true: %v", err)
	}
	_ = cmd.Wait()
	cleanupDoctorProbeProcess(failingCloser{err: errors.New("stdin close boom")}, cmd)

	// runPipelinedStdioProbe with already-cancelled context (Skipped=true) + nonexistent command spawn error.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := runPipelinedStdioProbe(canceledCtx, 0, t.TempDir(), "test", mcpServerConfig{Command: "true"}, time.Second); !res.Skipped {
		t.Fatalf("expected skipped probe on canceled ctx, got %+v", res)
	}
	if res := runPipelinedStdioProbe(context.Background(), 0, t.TempDir(), "test", mcpServerConfig{Command: "/nonexistent/zqk-doctor-probe-bin"}, time.Second); res.OK || !strings.Contains(res.Error, "spawn failed") {
		t.Fatalf("expected spawn failed error, got %+v", res)
	}
}

type failingIOErrReader struct{ err error }

func (f failingIOErrReader) Read([]byte) (int, error) { return 0, f.err }

func TestInstallHelpers_CovBoundary(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// InstallToIDE EnsureDir failure when workspace config parent is a regular file.
	blocker := filepath.Join(root, ".cursor")
	if err := fileutil.WriteStandardFile(blocker, []byte("file")); err != nil {
		t.Fatalf("write .cursor blocker: %v", err)
	}
	if err := InstallToIDE("Cursor (Workspace)", filepath.Join(blocker, "mcp.json"), "/usr/bin/zqk", root, logger); err == nil {
		t.Fatal("expected EnsureDir error in InstallToIDE")
	}

	// readExistingMCPConfig with invalid typed mcpServers field (tolerated variance) + JSON null doc.
	cfgPath := filepath.Join(root, "variance.json")
	if err := fileutil.WriteStandardFile(cfgPath, []byte(`{"mcpServers": "not-a-map"}`)); err != nil {
		t.Fatalf("write variance.json: %v", err)
	}
	rawCfg, typedCfg, err := readExistingMCPConfig("Claude Code", cfgPath)
	if err != nil || rawCfg == nil || typedCfg.MCPServers == nil {
		t.Fatalf("expected tolerated schema variance, got raw=%v typed=%+v err=%v", rawCfg, typedCfg, err)
	}
	nullCfgPath := filepath.Join(root, "null.json")
	if err := fileutil.WriteStandardFile(nullCfgPath, []byte(`null`)); err != nil {
		t.Fatalf("write null.json: %v", err)
	}
	rawCfg, typedCfg, err = readExistingMCPConfig("Claude Code", nullCfgPath)
	if err != nil || rawCfg == nil || typedCfg.MCPServers == nil {
		t.Fatalf("expected nil rawConfig initialized, got raw=%v typed=%+v err=%v", rawCfg, typedCfg, err)
	}

	// resolveMCPServerCommandAndEnv with empty projectRoot + resolveMCPServerCommand empty inputs + sameProjectRootPath empty.
	_, cmd, _, _, _ := resolveMCPServerCommandAndEnv("Claude Code", filepath.Join(root, "other.json"), "/usr/local/bin/zqk", "", logger)
	if cmd != "zqk" {
		t.Fatalf("expected basename zqk for empty projectRoot, got %q", cmd)
	}
	if got := resolveMCPServerCommand("/usr/local/bin/zqk", ""); got != "zqk" {
		t.Fatalf("expected basename fallback, got %q", got)
	}
	// Executable inside projectRoot returns absolute path.
	localBin := filepath.Join(root, "bin", "zqk")
	if err := fileutil.EnsureDir(filepath.Dir(localBin)); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := fileutil.WriteExecutableFile(localBin, []byte("#!/bin/sh\n")); err != nil {
		t.Fatalf("write localBin: %v", err)
	}
	if got := resolveMCPServerCommand(localBin, root); !filepath.IsAbs(got) {
		t.Fatalf("expected absolute path for in-repo bin, got %q", got)
	}
	if sameProjectRootPath("", root) || !sameProjectRootPath("", "") {
		t.Fatal("unexpected sameProjectRootPath empty behavior")
	}
}

func TestMessageProcessor_CovBoundary(t *testing.T) {
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())
	var traceBuf bytes.Buffer
	srv.traceWriter = &traceBuf
	tr := NewDefaultTransport()
	mp := NewMessageProcessor(srv, HandlerFunc(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "ret_sentinel":
			return nil, &NotificationSentinel{}
		case "ret_err":
			return nil, errors.New("notif boom")
		default:
			return map[string]any{"ok": true}, nil
		}
	}), tr)

	// Nil receiver / nil connState attachConnectionContext & queueForConnectionWriter guards.
	var nilMP *MessageProcessor
	if nilMP.attachConnectionContext(context.Background()) == nil {
		t.Fatal("expected ctx back from nilMP.attachConnectionContext")
	}
	if nilMP.queueForConnectionWriter(nil, nil) != nil {
		t.Fatal("expected nil queue from nilMP")
	}

	// Unauthenticated TLS/mTLS notification event rejected in multiClient mode.
	srv.multiClient.Store(true)
	mp.connState = newMCPConnectionState()
	mp.connState.setTLSConnectionState(&tls.ConnectionState{HandshakeComplete: true})
	if err := mp.handleNotification(context.Background(), &JSONRPCRequest{Method: notificationMethodEvent}); err != nil {
		t.Fatalf("expected nil on rejected unauthenticated TLS notification, got %v", err)
	}
	// Notification returning error logs trace.
	if err := mp.handleNotification(context.Background(), &JSONRPCRequest{Method: "ret_err"}); err != nil {
		t.Fatalf("expected nil after notification error trace, got %v", err)
	}

	// Request returning NotificationSentinel skips response cleanly.
	mp.authenticated.Store(true)
	bw := bufio.NewWriter(&bytes.Buffer{})
	if err := mp.handleRequest(context.Background(), &JSONRPCRequest{ID: 1, Method: "ret_sentinel"}, nil, bw, nil); err != nil {
		t.Fatalf("expected nil for NotificationSentinel request, got %v", err)
	}

	// Inactive queue direct-fallback write error in handleParseError and sendResponse.
	srv.multiClient.Store(false)
	failBW := bufio.NewWriterSize(errByteWriter{err: errors.New("write boom")}, 1)
	inactiveQ := NewMessageQueue(failBW, &MessageFormat{IsRawJSON: true}, DefaultQueueConfig())
	inactiveQ.MarkInactive()
	srv.writerQueuesMu.Lock()
	srv.writerQueues[failBW] = inactiveQ
	srv.writerQueuesMu.Unlock()
	srv.clientsMu.Lock()
	srv.clients["c1"] = &ClientConnection{Writer: failBW, Queue: inactiveQ}
	srv.clientsMu.Unlock()
	if err := mp.handleParseError(errors.New("bad json"), &MessageFormat{IsRawJSON: true}, failBW); err == nil {
		t.Fatal("expected direct fallback write error in handleParseError")
	}
	if err := mp.sendResponse(NewResponse(1), &MessageFormat{IsRawJSON: true}, failBW, nil); err == nil {
		t.Fatal("expected direct fallback write error in sendResponse")
	}

	// isServerShutdown detects shutdownCtx cancellation.
	srv.shutdownCancel()
	if !mp.isServerShutdown() {
		t.Fatal("expected isServerShutdown true after shutdownCtx cancel")
	}
}

func TestServerInitRolePromptsAndResources_CovBoundary(t *testing.T) {
	// enabledAuthStrategiesOrDefault error branch when projectRoot empty.
	srv := NewServer()
	srv.SetProjectRoot("")
	strats := srv.enabledAuthStrategiesOrDefault(context.Background(), "cid-1")
	if !strats[authStrategyKeystore] {
		t.Fatal("expected default keystore strategy on error")
	}

	// shouldBootstrapCLITools respects RegisterCLITools=false.
	fVal := false
	cfg := &ServerConfig{}
	cfg.MCPServer.RegisterCLITools = &fVal
	srv.SetConfig(cfg)
	srv.SetRootCommand(&cobra.Command{Use: "zqk"})
	if srv.shouldBootstrapCLITools() {
		t.Fatal("expected shouldBootstrapCLITools false when RegisterCLITools=false")
	}

	// validateRolesAgainstSystem skips non-string elements in []any.
	if err := srv.validateRolesAgainstSystem(map[string]any{clientInfoRoles: []any{123}}); err != nil {
		t.Fatalf("expected nil for non-string roles slice, got %v", err)
	}

	// RoleAwarePromptGenerator: nil secCtx fallback, empty metrics, Workflow policies formatting, empty line in formatPolicyBody.
	gen := NewRoleAwarePromptGenerator(&ProjectContext{
		Workflows: &WorkflowsContext{
			GitBranchPolicy: &PolicySummary{Body: "line1\n\nline2"},
			PRPolicy:        &PolicySummary{Body: "pr rule"},
		},
	}, []string{"developer"}).WithStorageProvider(&stubRoleStorage{})
	if out := gen.GenerateExecutionContextPrompt(); !strings.Contains(out, "Git Branch Workflow") || !strings.Contains(out, "Pull Request Workflow") {
		t.Fatalf("expected workflow sections in execution context prompt, got %q", out)
	}
	if metrics := gen.pullObserverMetrics(); !strings.Contains(metrics, "No operational metrics found") {
		t.Fatalf("expected empty operational metrics fallback, got %q", metrics)
	}
	if myRole := gen.GenerateMyRolePrompt(); !strings.Contains(myRole, "Primary Role") {
		t.Fatalf("expected Primary Role in prompt, got %q", myRole)
	}

	// Resources: normalizeResourcePath outside root + resolveResourceURI default fallback + DiscoverAdditionalResources with nil mimeAdapterRegistry.
	root := t.TempDir()
	archDir := filepath.Join(root, paths.ProcessArchitectureDir)
	if err := fileutil.EnsureDir(archDir); err != nil {
		t.Fatalf("mkdir archDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(archDir, "doc.md"), []byte("# Title\n")); err != nil {
		t.Fatalf("write doc.md: %v", err)
	}
	srvRes := NewServer()
	srvRes.SetProjectRoot(root)
	srvRes.mimeAdapterRegistry = nil
	srvRes.resourceURISchemeResolver = nil
	DiscoverAdditionalResources(srvRes)
	if uri, cat := resolveResourceURI(srvRes, "docs/a.md"); uri != "file://docs/a.md" || cat != "documentation" {
		t.Fatalf("unexpected fallback URI/cat: %q %q", uri, cat)
	}
	if _, ok := normalizeResourcePath(filepath.Join(t.TempDir(), "outside.md"), root); ok {
		t.Fatal("expected normalizeResourcePath false for outside path")
	}

	// MCPServerAdapter emitCoordinatorEvent with nil coordinator and erroring coordinator.
	adapter := NewMCPServerAdapterWithCoordinator(srvRes, nil)
	adapter.emitCoordinatorEvent(context.Background(), map[string]any{"k": "v"})
	adapter.SetCoordinator(stubEventCoordinator{err: errors.New("emit boom")})
	adapter.emitCoordinatorEvent(context.Background(), map[string]any{"k": "v"})
}
