package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubGraphPool struct {
	provider.ConnectionPool
	conn provider.GraphConnection
}

func (p *stubGraphPool) Execute(_ context.Context, fn func(provider.GraphConnection) error) error {
	return fn(p.conn)
}

type stubGraphConn struct {
	provider.GraphConnection
	listNodesErr error
	listEdgesErr error
	edges        []*provider.Edge
	nodes        map[string]*provider.Node
	getNodeErr   error
}

func (c *stubGraphConn) ListNodes(context.Context, provider.NodeFilter) ([]*provider.Node, error) {
	if c.listNodesErr != nil {
		return nil, c.listNodesErr
	}
	return nil, nil
}

func (c *stubGraphConn) ListEdges(_ context.Context, filter provider.EdgeFilter) ([]*provider.Edge, error) {
	if c.listEdgesErr != nil {
		return nil, c.listEdgesErr
	}
	var out []*provider.Edge
	for _, e := range c.edges {
		if filter.Type == "" || e.Type == filter.Type {
			out = append(out, e)
		}
	}
	return out, nil
}

func (c *stubGraphConn) GetNode(_ context.Context, id string, _ []string) (*provider.Node, error) {
	if c.getNodeErr != nil {
		return nil, c.getNodeErr
	}
	return c.nodes[id], nil
}

func TestGraphConnection_CovBoundary(t *testing.T) {
	t.Setenv("ZQK_BOUNDARY_STR_TEST", "custom-host")
	t.Setenv("ZQK_BOUNDARY_INT_TEST", "9876")
	if got := getEnvOrDefaultAny([]string{"ZQK_BOUNDARY_STR_TEST"}, "def"); got != "custom-host" {
		t.Fatalf("expected custom-host, got %q", got)
	}
	if got := getEnvIntOrDefaultAny([]string{"ZQK_BOUNDARY_INT_TEST"}, 1); got != 9876 {
		t.Fatalf("expected 9876, got %d", got)
	}

	// Disabled graph backend returns error for ResolveReferences & QueryStateAware.
	t.Setenv(brand.EnvVar(graphEnvSuffixEnabled), "false")
	t.Setenv(brand.DefaultEnvPrefix+"_"+graphEnvSuffixEnabled, "false")
	t.Setenv("GRAPH_ENABLED", "false")
	t.Setenv(brand.EnvVar("MOCK_GRAPH"), "false")
	gm := &GraphConnectionManager{}
	if _, _, err := gm.ResolveReferences(context.Background(), []string{"BLI-1"}, false, 1, 1); err == nil {
		t.Fatal("expected ResolveReferences disabled error")
	}
	if _, _, err := gm.QueryStateAware(context.Background(), "active_items", nil, false); err == nil {
		t.Fatal("expected QueryStateAware disabled error")
	}

	// Erroring GraphConnection exercises ResolveReferences, queryActiveItems, queryBlockedItems error paths.
	errConn := &stubGraphConn{listNodesErr: errors.New("list nodes boom"), listEdgesErr: errors.New("list edges boom")}
	gmErr := &GraphConnectionManager{enabled: true, pool: &stubGraphPool{conn: errConn}}
	_, unresolved, err := gmErr.ResolveReferences(context.Background(), []string{"BLI-1"}, false, 0, 0)
	if err != nil || len(unresolved) != 1 {
		t.Fatalf("expected 1 unresolved ref, got %v err=%v", unresolved, err)
	}
	if _, _, err := gmErr.QueryStateAware(context.Background(), "active_items", nil, false); err == nil {
		t.Fatal("expected active_items ListNodes error")
	}
	if _, _, err := gmErr.QueryStateAware(context.Background(), "blocked_items", nil, false); err == nil {
		t.Fatal("expected blocked_items ListNodes error")
	}

	// appendDependencyBlockedItems and appendIncomingBlocksItems edge/node boundary cases.
	_ = appendDependencyBlockedItems(context.Background(), errConn, nil)
	_ = appendIncomingBlocksItems(context.Background(), errConn, nil)

	richConn := &stubGraphConn{
		edges: []*provider.Edge{
			{FromID: "N1", ToID: "MISSING", Type: "DEPENDS_ON"},
			{FromID: "N2", ToID: "DONE", Type: "DEPENDS_ON"},
			{FromID: "B1", ToID: "T1", Type: "BLOCKS"},
			{FromID: "B2", ToID: "T1", Type: "BLOCKS"},
			{FromID: "B3", ToID: "MISSING", Type: "BLOCKS"},
		},
		nodes: map[string]*provider.Node{
			"DONE": {ID: "DONE", Properties: map[string]any{objects.FieldKeyStatus: graphStatusComplete}},
			"T1":   {ID: "T1", Properties: map[string]any{objects.FieldKeyStatus: "active"}},
		},
	}
	depRes := appendDependencyBlockedItems(context.Background(), richConn, nil)
	if len(depRes) != 0 {
		t.Fatalf("expected 0 dep blocked items, got %v", depRes)
	}
	blkRes := appendIncomingBlocksItems(context.Background(), richConn, []any{map[string]any{objects.FieldKeyID: "OTHER"}})
	if len(blkRes) != 2 {
		t.Fatalf("expected 2 items after incoming blocks, got %v", blkRes)
	}
	if related, err := findRelatedNodesWithDepth(context.Background(), richConn, "T1", 0, 1); err != nil || len(related) != 0 {
		t.Fatalf("expected 0 related at maxDepth=0, got %v err=%v", related, err)
	}
}

func TestProxyDaemon_CovBoundary(t *testing.T) {
	p := NewProxyDaemon("127.0.0.1:1", nil)
	p.ensureTransports()

	// writeDaemonJSONRPC marshal error & marshalInitializeEnvelope error.
	bw := bufio.NewWriter(&bytes.Buffer{})
	if err := p.writeDaemonJSONRPC(bw, map[string]any{"bad": make(chan int)}, "test"); err == nil {
		t.Fatal("expected marshal error in writeDaemonJSONRPC")
	}
	origMsg := []byte(`{"id":1}`)
	if got := marshalInitializeEnvelope(map[string]any{"bad": make(chan int)}, origMsg); !bytes.Equal(got, origMsg) {
		t.Fatalf("expected fallback to origMsg on marshal error")
	}

	// replyDaemonUnavailable failing stdout writer.
	p.stdout = errByteWriter{err: errors.New("stdout boom")}
	p.replyDaemonUnavailable([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), nil)

	// ensureIDEEventSubscription write failure on closed net.Pipe.
	c1, c2 := net.Pipe()
	_ = c1.Close()
	_ = c2.Close()
	p.conn = c1
	p.ensureIDEEventSubscription()
	if p.ideSubscribed.Load() {
		t.Fatal("expected ideSubscribed false after write error")
	}
	p.conn = nil

	// queryRPC & initializeRPCConn with a TCP server that closes after initialize.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	goroutinelabels.NewGoroutine("mcp_proxy_test_srv", "accept and close after init").StartSimple(func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		_, _ = br.ReadBytes('\n')
		_, _ = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"))
		_, _ = br.ReadBytes('\n')
	})
	p2 := NewProxyDaemon(ln.Addr().String(), nil)
	p2.SetDaemonToken("tok-boundary")
	if _, err := p2.QueryDiagnostics(context.Background()); err == nil {
		t.Fatal("expected queryRPC read response error when server closes")
	}
}

func TestServerAuthHandlers_CovBoundary(t *testing.T) {
	root := t.TempDir()
	srv := NewServer()

	// Empty project root error in validateCredentialsAndResolveAccount.
	srv.SetProjectRoot("")
	if _, _, _, err := srv.validateCredentialsAndResolveAccount(context.Background(), map[string]any{"username": "u"}); err == nil {
		t.Fatal("expected project root error")
	}
	srv.SetProjectRoot(root)

	// extractPresentedAPIKey from clientInfo["api_key"] and extractPasswordProof from clientInfo.
	if got := extractPresentedAPIKey(map[string]any{"api_key": "k1"}); got != "k1" {
		t.Fatalf("expected k1, got %q", got)
	}
	if got := extractPasswordProof(map[string]any{clientInfoPassword: "pw1"}); got != "pw1" {
		t.Fatalf("expected pw1, got %q", got)
	}
	// isKeystoreEntryExpired whitespace & invalid RFC3339 string.
	if isKeystoreEntryExpired(map[string]any{objects.FieldKeyExpiresAt: "   "}, time.Now()) {
		t.Fatal("expected whitespace expires_at not expired")
	}
	if isKeystoreEntryExpired(map[string]any{objects.FieldKeyExpiresAt: "not-a-date"}, time.Now()) {
		t.Fatal("expected invalid date not expired")
	}
	if isCASContentHashFilename(strings.Repeat("z", 64)) {
		t.Fatal("expected non-hex 64-char filename rejected")
	}

	// verifyKeystorePasswordEntry and verifyKeystoreAPIKeyEntry missing proof / missing hash.
	if _, _, _, err := srv.verifyKeystorePasswordEntry(map[string]any{}, "k1", "", root); err == nil {
		t.Fatal("expected missing password proof error")
	}
	if _, _, _, err := srv.verifyKeystorePasswordEntry(map[string]any{}, "k1", "pw", root); err == nil {
		t.Fatal("expected missing password hash error")
	}
	if _, _, _, err := srv.verifyKeystoreAPIKeyEntry(map[string]any{}, "k1", "raw", root); err == nil {
		t.Fatal("expected missing api key hash error")
	}
	if _, err := srv.loadKeystoreEntry("missing-key", root); err == nil {
		t.Fatal("expected missing keystore entry error")
	}

	// updateAuthenticationSession fallback to legacy process dir + OpenFile failure on directory.
	legacyDir := datacell.CellCASPrimaryDir(root, "mcp_sessions")
	if err := fileutil.EnsureDir(legacyDir); err != nil {
		t.Fatalf("mkdir legacy sessions dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(legacyDir, "MCP-LEG.yaml"), []byte("id: MCP-LEG\n")); err != nil {
		t.Fatalf("write legacy session: %v", err)
	}
	if err := srv.updateAuthenticationSession(context.Background(), "MCP-LEG", nil, nil); err != nil {
		t.Fatalf("updateAuthenticationSession legacy: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(mcpSessionsDir(root), "MCP-DIR.yaml")); err != nil {
		t.Fatalf("mkdir session dir: %v", err)
	}
	if err := srv.updateAuthenticationSession(context.Background(), "MCP-DIR", nil, nil); err == nil {
		t.Fatal("expected OpenFile error when session file is directory")
	}
}

func TestServerAuthKeystoreAndStrategies_CovBoundary(t *testing.T) {
	root := t.TempDir()
	srv := NewServer()
	srv.SetProjectRoot(root)

	// Seed legacy keystore dir with unsupported key type + empty/bad PAT hashes.
	ksDir := paths.KeystoreDirPath(root)
	if err := fileutil.EnsureDir(ksDir); err != nil {
		t.Fatalf("mkdir keystore: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(ksDir, "KEY-UNSUP.yaml"), []byte("id: KEY-UNSUP\nkey_type: ssh_cert\nstatus: active\n")); err != nil {
		t.Fatalf("write unsupported key: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(ksDir, "KEY-EMPTYHASH.yaml"), []byte("id: KEY-EMPTYHASH\nkey_type: api_key\nstatus: active\n")); err != nil {
		t.Fatalf("write empty hash key: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(ksDir, "KEY-BADHASH.yaml"), []byte("id: KEY-BADHASH\nkey_type: api_key\ncredential_hash: \"sha256:   \"\nstatus: active\n")); err != nil {
		t.Fatalf("write bad hash key: %v", err)
	}
	authcred.InvalidateKeystore(root)

	if _, _, _, err := srv.validateKeystoreKeyFromClient(context.Background(), "KEY-UNSUP", root, map[string]any{}); err == nil {
		t.Fatal("expected unsupported key type error from client")
	}
	if _, _, _, err := srv.validateKeystoreAPIKey(context.Background(), "KEY-UNSUP", "raw-secret", root); err == nil {
		t.Fatal("expected unsupported key type error for API key")
	}
	if _, _, _, err := srv.validatePersonalAccessToken(context.Background(), "no-match-pat", root); err == nil {
		t.Fatal("expected PAT mismatch error")
	}

	// username with password in initParams.Capabilities["password"] fails cleanly on missing account.
	if _, _, _, err := srv.validateCredentialsAndResolveAccount(
		context.Background(),
		map[string]any{clientInfoUsername: "nobody"},
		InitializeParams{Capabilities: map[string]any{"password": "pw"}},
	); err == nil {
		t.Fatal("expected invalid username/password error")
	}

	// loadEnabledAuthStrategies with explicit AuthStrategies allowlist in config.
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.AuthStrategies = []string{"AS-ALLOW-ONLY"}
	srv.SetConfig(cfg)
	if _, err := srv.loadEnabledAuthStrategies(context.Background()); err != nil {
		t.Fatalf("loadEnabledAuthStrategies: %v", err)
	}
}

func TestServerTCPMTLSAndClient_CovBoundary(t *testing.T) {
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())
	// ServeTCP / ServeTLS / ServeMTLS invalid address and missing/bad CA file errors.
	if err := srv.ServeTCP("127.0.0.1:999999"); err == nil {
		t.Fatal("expected ServeTCP listen error on invalid port")
	}
	if err := srv.ServeMTLS("127.0.0.1:0", "missing.crt", "missing.key", "missing-ca.crt"); err == nil {
		t.Fatal("expected ServeMTLS cert load error")
	}

	// mTLS SAN URI & certificate identity boundary cases.
	for _, rawURI := range []string{
		"zqk://other/ACC-1",
		"zqk://account/ACC-1?q=1",
		"zqk://account/",
		"spiffe:///account/ACC-1",
		"spiffe://trust.domain/account/ACC-1?q=1",
		"spiffe://trust.domain/",
		"spiffe://trust.domain/account/a/b",
		"spiffe://trust.domain/account/%20",
		"https://example.com/x",
	} {
		u, err := url.Parse(rawURI)
		if err != nil {
			t.Fatalf("parse uri %q: %v", rawURI, err)
		}
		_, _, _ = extractAccountFromSANURI(u)
	}
	if _, err := extractIdentityFromCertificate(nil); err == nil {
		t.Fatal("expected error for nil leaf cert")
	}
	if _, err := extractIdentityFromCertificate(&x509.Certificate{
		Subject:        pkix.Name{CommonName: "alice@example.com"},
		EmailAddresses: []string{"bob@example.com"},
	}); err == nil {
		t.Fatal("expected conflicting email SAN and CN error")
	}
	if _, err := extractVerifiedMTLSIdentity(&tls.ConnectionState{HandshakeComplete: false}); err == nil {
		t.Fatal("expected error when handshake incomplete")
	}

	// MCP Client decodeRPCResult marshal error & CallTool/ListTools error propagation.
	if err := decodeRPCResult(make(chan int), &InitializeResult{}, "init"); err == nil {
		t.Fatal("expected decodeRPCResult marshal error")
	}
	cIn, cOut := bytes.NewBuffer(nil), bytes.NewBuffer(nil)
	cli := NewClient(cIn, cOut, NewDefaultTransport())
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cli.Initialize(cancelCtx, InitializeParams{}); err == nil {
		t.Fatal("expected canceled Initialize error")
	}
	if _, err := cli.ListTools(cancelCtx); err == nil {
		t.Fatal("expected canceled ListTools error")
	}
	if _, err := cli.CallTool(cancelCtx, "echo", nil); err == nil {
		t.Fatal("expected canceled CallTool error")
	}
}
