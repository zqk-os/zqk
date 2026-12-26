package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubAsyncHandler struct {
	fn func(ctx context.Context, method string, params json.RawMessage) (any, error)
}

func (h stubAsyncHandler) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return h.fn(ctx, method, params)
}

type fakeTLSConn struct {
	net.Conn
	state tls.ConnectionState
}

func (c *fakeTLSConn) ConnectionState() tls.ConnectionState { return c.state }

func writeSelfSignedCertPair(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := fileutil.WriteSecureFile(certPath, certPEM); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := fileutil.WriteSecureFile(keyPath, keyPEM); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

func TestAsyncHandlerAndServerMessaging_BoundaryPaths(t *testing.T) {
	ahDef := NewAsyncHandler(stubAsyncHandler{fn: func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return "ok", nil
	}}, AsyncHandlerConfig{MaxConcurrent: 0, Timeout: 0})
	if ahDef.maxConcurrent != 10 || ahDef.timeout != DefaultOperationTimeout {
		t.Fatalf("expected defaults, got max=%d timeout=%v", ahDef.maxConcurrent, ahDef.timeout)
	}

	// Handler returns partial stderr map right after ctx deadline expires.
	ahPartial := NewAsyncHandler(stubAsyncHandler{fn: func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		<-ctx.Done()
		return map[string]any{"stderr": "[MCP_INIT_TRACE] stuck"}, ctx.Err()
	}}, AsyncHandlerConfig{MaxConcurrent: 2, Timeout: 15 * time.Millisecond})
	_, err := ahPartial.Handle(context.Background(), "tools/call", nil)
	var rpcErr *JSONRPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected JSONRPCError on timeout, got %v", err)
	}

	if notificationLogLevel("low") != "debug" {
		t.Fatal("expected debug level for low priority")
	}
	if notificationQueuePriority("error", "normal") != "high" {
		t.Fatal("expected high queue priority for error messageType")
	}

	srv := NewServer()
	srv.initialized.Store(true)
	srv.clientInitialized.Store(true)
	// Client registered without writer/format -> resolveNotificationTransport returns false.
	srv.clients["c1"] = &ClientConnection{ID: "c1"}
	if err := srv.SendMessageToClientByID("c1", "hello", "info", "low"); err != nil {
		t.Fatalf("SendMessageToClientByID: %v", err)
	}
	// Enqueue with stopped defaultQueue exercises drop branch, then no queue exercises traceLogf drop.
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	q := NewMessageQueue(bw, &MessageFormat{IsRawJSON: true}, DefaultQueueConfig())
	q.Stop()
	srv.clients["c1"].Queue = q
	srv.enqueueNotificationPayload("c1", []byte(`{}`), &MessageFormat{IsRawJSON: true}, "error", "normal")
	srv.enqueueNotificationPayload("other", []byte(`{}`), &MessageFormat{IsRawJSON: true}, "info", "normal")
	srv.clients["c1"].Queue = nil
	srv.enqueueNotificationPayload("other", []byte(`{}`), &MessageFormat{IsRawJSON: true}, "info", "normal")
	srv.shutdownFlag.Store(1)
	if _, _, ok := srv.resolveNotificationTransport("c1"); ok {
		t.Fatal("expected false during shutdown")
	}
}

func TestPruneAndProjectContext_BoundaryPaths(t *testing.T) {
	if hasZQKMCPArgs([]string{"mcp"}) {
		t.Fatal("expected false for single arg")
	}
	root := t.TempDir()
	// Empty, corrupt, missing mcpServers, bad mcpServers, and stale ZQK server entries.
	cfgPath := filepath.Join(root, "mcp.json")
	if err := fileutil.WriteStandardFile(cfgPath, []byte(`{"mcpServers":{"bad":123,"non_zqk":{"command":"other"},"unpinned":{"command":"zqk","args":["mcp","serve"],"env":{"ZQK_MANAGED":"1"}},"live":{"command":"zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"`+filepath.ToSlash(root)+`"}},"stale":{"command":"zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"/nonexistent-zqk-prune-dir-xyz"}}}}`)); err != nil {
		t.Fatalf("write mcp.json: %v", err)
	}
	res, pruned, err := pruneConfigFile("Test", cfgPath, root, false)
	if err != nil || len(pruned) != 1 || !res.Modified {
		t.Fatalf("expected 1 pruned modified entry, got res=%+v pruned=%v err=%v", res, pruned, err)
	}
	// Corrupt JSON and bad mcpServers leave file untouched without error.
	corruptCfg := filepath.Join(root, "corrupt.json")
	if err := fileutil.WriteStandardFile(corruptCfg, []byte("{bad")); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, _, err := pruneConfigFile("Corrupt", corruptCfg, root, true); err != nil {
		t.Fatalf("corrupt prune should swallow error, got %v", err)
	}
	badServers := filepath.Join(root, "bad-servers.json")
	if err := fileutil.WriteStandardFile(badServers, []byte(`{"mcpServers":[]}`)); err != nil {
		t.Fatalf("write bad servers: %v", err)
	}
	if _, _, err := pruneConfigFile("BadServers", badServers, root, true); err != nil {
		t.Fatalf("bad mcpServers should swallow error, got %v", err)
	}

	// ProjectContextAssembler boundary paths: broken symlinks, bad yaml, no active mission/vision, policy categories.
	pcRoot := t.TempDir()
	mDir := filepath.Join(pcRoot, paths.ProcessMissionsDir)
	vDir := filepath.Join(pcRoot, paths.ProcessVisionsDir)
	pDir := filepath.Join(pcRoot, paths.ProcessPoliciesDir)
	for _, d := range []string{mDir, vDir, pDir} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
		if err := fileutil.Symlink(filepath.Join(d, "missing-target"), filepath.Join(d, "broken.yaml")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(d, "invalid.yaml"), []byte("id: [bad")); err != nil {
			t.Fatalf("write invalid yaml: %v", err)
		}
	}
	for name, body := range map[string]string{
		"arch.yaml":  "id: P1\ntitle: Arch\ncategory: architecture\nstatus: active\n",
		"onb.yaml":   "id: P2\ntitle: Onb\ncategory: onboarding\nstatus: active\n",
		"plan.yaml":  "id: P3\ntitle: Plan\ncategory: planning\nstatus: active\n",
		"wf1.yaml":   "id: P4\ntitle: Commit Standards\ncategory: workflow\nstatus: active\n",
		"wf2.yaml":   "id: P5\ntitle: Maintenance Guide\ncategory: workflow\nstatus: active\n",
		"draft.yaml": "id: P6\ntitle: Draft\ncategory: planning\nstatus: draft\n",
	} {
		if err := fileutil.WriteStandardFile(filepath.Join(pDir, name), []byte(body)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	pca := NewProjectContextAssembler(pcRoot)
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
	wf := pca.extractWorkflowPolicies(pols)
	if wf.CommitPolicy == nil || wf.BranchMaintenance == nil {
		t.Fatalf("expected commit and maintenance workflow policies, got %+v", wf)
	}
}

func TestServerToolExecutionAndWorkflow_BoundaryPaths(t *testing.T) {
	srv := NewServer()
	srv.RegisterTool("custom_suffix", "desc", map[string]any{"type": "object"}, nil)
	srv.RegisterTool("test_echo", "echo", map[string]any{"type": "object"}, nil)
	if !srv.isToolInActiveRegistry("zqk_custom_suffix", "custom_suffix") {
		t.Fatal("expected suffix match in active registry")
	}
	if !srv.isToolInActiveRegistry("echo", "echo") {
		t.Fatal("expected legacy alias match for unprefixed test_echo")
	}

	roCtx := pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{
		AccountID:   "ACC-RO",
		Permissions: []string{"read:*"},
	})
	if err := srv.requireSandboxWritePermission(roCtx, "write_file"); err == nil {
		t.Fatal("expected write permission denied for read-only security context")
	}
	if _, err := builtInToolDispatchers["write_file"](roCtx, srv, "write_file", map[string]any{"path": "a.txt", "content": "x"}); err == nil {
		t.Fatal("expected write_file denied for read-only context")
	}
	if _, err := builtInToolDispatchers["write_code"](roCtx, srv, "write_code", map[string]any{"path": "a.go", "content": "x"}); err == nil {
		t.Fatal("expected write_code denied for read-only context")
	}
	if _, err := srv.dispatchRegisteredMetricsTool(context.Background(), "get_metrics", LockNameMcpServerGetMetricsHandler, []string{"missing_metrics_tool"}, "not found: %s", nil); err == nil {
		t.Fatal("expected missing metrics tool handler error")
	}

	srv.cliToolPrefix = "custom_prefix_"
	if cmdPath, ok := srv.resolveCLIToolCommandPath(GetToolPrefix() + "system_status"); !ok || cmdPath != "system status" {
		t.Fatalf("expected GetToolPrefix fallback, got %q ok=%v", cmdPath, ok)
	}
	if err := srv.validateCLIToolAccess(roCtx, "object create", map[string]any{}); err == nil {
		t.Fatal("expected write permission denied in validateCLIToolAccess")
	}
	srv.clientID = "client-err-id"
	srv.reportCLIToolOutcome("zqk_object_create", "object create", errors.New("critical: database corruption"))
	srv.reportCLIToolOutcome("zqk_system_status", "system status", nil)

	// Workflow helpers: connection state propagation, timeout<=0 default, extractors.
	connState := newMCPConnectionState()
	wCtx := withMCPConnectionState(context.Background(), connState)
	execCtx, cancel := workflowExecContext(wCtx, srv, 0)
	defer cancel()
	if getMCPConnectionState(execCtx) != connState {
		t.Fatal("expected mcpConnectionState propagated into workflowExecContext")
	}
	if _, found, err := extractWorkflowResultItem(map[string]any{"objects": []any{}}); err != nil || found {
		t.Fatalf("expected not found for empty objects map, got found=%v err=%v", found, err)
	}
	if plan, found, err := extractWhatsNextLeadPlan(map[string]any{"data": map[string]any{"priority_plan": map[string]any{"id": "P1"}}}); err != nil || !found || plan == nil {
		t.Fatalf("expected nested data priority_plan, got %v found=%v err=%v", plan, found, err)
	}
}

func TestClientResourcesAndServerTCP_BoundaryPaths(t *testing.T) {
	// Client boundary paths: decodeRPCResult errors, waitResponse closed channel, sendRawMessage cancel, CallTool error+tracker.
	if err := decodeRPCResult(map[string]any{"ch": make(chan int)}, &ToolCallResult{}, "tool"); err == nil {
		t.Fatal("expected marshal error in decodeRPCResult")
	}
	if err := decodeRPCResult("not-a-struct", &InitializeResult{}, "init"); err == nil {
		t.Fatal("expected unmarshal error in decodeRPCResult")
	}

	c := &Client{
		out:       bufio.NewWriter(failingWriteCloser{err: errors.New("write fail")}),
		transport: NewDefaultTransport(),
		format:    &MessageFormat{IsRawJSON: true},
		pending:   make(map[int]chan JSONRPCResponse),
	}
	if _, err := c.callRPC(context.Background(), "m", "lbl", "desc", map[string]any{"ch": make(chan int)}, 0); err == nil {
		t.Fatal("expected params marshal error")
	}
	if err := c.sendRawMessage(context.Background(), "lbl", "desc", []byte(`{"id":1}`)); err == nil {
		t.Fatal("expected write message error on failing writer")
	}
	closedCh := make(chan JSONRPCResponse)
	close(closedCh)
	if _, err := c.waitResponse(context.Background(), 1, closedCh, 0); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("expected mcp connection closed error, got %v", err)
	}
	cancCtx, canc := context.WithCancel(context.Background())
	canc()
	if _, err := c.waitResponse(cancCtx, 1, closedCh, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on closedCh with cancelled ctx, got %v", err)
	}

	// Resources boundary paths: default file:// fallback + escaping path rejection + nil mimeAdapterRegistry.
	resRoot := t.TempDir()
	archDir := filepath.Join(resRoot, paths.ProcessArchitectureDir)
	if err := fileutil.EnsureDir(archDir); err != nil {
		t.Fatalf("mkdir archDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(archDir, "guide.md"), []byte("# Guide\nhello\n")); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(archDir, "._appledouble.md"), []byte("junk")); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(archDir, "blob.bin"), []byte{0, 1, 2}); err != nil {
		t.Fatalf("write bin: %v", err)
	}
	resSrv := NewServer()
	resSrv.SetProjectRoot(resRoot)
	resSrv.mimeAdapterRegistry = nil
	resSrv.resourceURISchemeResolver = nil
	DiscoverAdditionalResources(resSrv)
	if _, ok := normalizeResourcePath(filepath.Join(resRoot, "..", "outside.md"), resRoot); ok {
		t.Fatal("expected escaping path rejected")
	}
}

func TestServerTCP_ListenAndHandshakeBoundaries(t *testing.T) {
	tcpSrv := NewServer()
	if err := tcpSrv.ServeTCP("0.0.0.0:9999"); err == nil {
		t.Fatal("expected non-loopback ServeTCP refused")
	}
	if err := tcpSrv.ServeTCP("127.0.0.1:999999"); err == nil {
		t.Fatal("expected invalid port ServeTCP listen error")
	}
	certFile, keyFile := writeSelfSignedCertPair(t, t.TempDir())
	if err := tcpSrv.ServeTLS("127.0.0.1:999999", certFile, keyFile); err == nil {
		t.Fatal("expected invalid port ServeTLS listen error")
	}
	if err := tcpSrv.ServeMTLS("127.0.0.1:0", certFile, keyFile, filepath.Join(t.TempDir(), "missing-ca.pem")); err == nil {
		t.Fatal("expected missing CA cert error")
	}
	badCA := filepath.Join(t.TempDir(), "bad-ca.pem")
	if err := fileutil.WriteStandardFile(badCA, []byte("not-a-pem")); err != nil {
		t.Fatalf("write bad ca: %v", err)
	}
	if err := tcpSrv.ServeMTLS("127.0.0.1:0", certFile, keyFile, badCA); err == nil {
		t.Fatal("expected invalid CA PEM error")
	}
	if err := tcpSrv.ServeMTLS("127.0.0.1:999999", certFile, keyFile, certFile); err == nil {
		t.Fatal("expected invalid port ServeMTLS listen error")
	}
	c1, c2 := net.Pipe()
	t.Cleanup(func() { _ = c1.Close(); _ = c2.Close() })
	tlsState, err := tcpSrv.handshakeAndExtractTLSState(&fakeTLSConn{Conn: c1, state: tls.ConnectionState{HandshakeComplete: true}})
	if err != nil || tlsState == nil || !tlsState.HandshakeComplete {
		t.Fatalf("expected TLS state from provider, got %+v err=%v", tlsState, err)
	}
}
