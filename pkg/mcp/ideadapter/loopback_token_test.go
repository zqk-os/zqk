package ideadapter

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const loopbackAuthRequired = "Authentication required: loopback/TCP MCP listener requires verified credentials or mTLS (CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001)"

func randomLoopbackTestToken(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("generate test token: %v", err)
	}
	return hex.EncodeToString(buf)
}

func writeProjectLoopbackToken(t *testing.T, projectRoot, token string) {
	t.Helper()
	dir := filepath.Dir(paths.MCPConfigPath(projectRoot))
	if err := fileutil.MkdirAll(dir, paths.DirPerm700); err != nil {
		t.Fatalf("create mcp dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "daemon.token"), []byte(token+"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write project loopback token: %v", err)
	}
}

func newLoopbackTokenProject(t *testing.T) (root, token string) {
	t.Helper()
	root = t.TempDir()
	token = randomLoopbackTestToken(t)
	writeProjectLoopbackToken(t, root, token)
	return root, token
}

func newLoopbackTestAdapter(t *testing.T, cfg Config, daemonAddr string) *Adapter {
	t.Helper()
	cfg.DaemonTCP = daemonAddr
	cfg.RequestTimeout = 3 * time.Second
	adapter := New(cfg, logging.GetLoggerFromProfile("system"))
	t.Cleanup(adapter.session.Close)
	return adapter
}

func TestNew_RetainsProjectRootAndDaemonToken(t *testing.T) {
	root := t.TempDir()
	explicit := randomLoopbackTestToken(t)

	loaded := LoadConfig(root)
	if loaded.ProjectRoot != root {
		t.Fatal("LoadConfig did not retain the supplied project root")
	}

	adapter := New(loaded, logging.GetLoggerFromProfile("system"))
	if adapter.cfg.ProjectRoot != root {
		t.Fatal("New dropped ProjectRoot from the loaded configuration")
	}
	if adapter.session.cfg.ProjectRoot != root {
		t.Fatal("daemon session dropped ProjectRoot from the loaded configuration")
	}

	withToken := LoadConfig(root)
	withToken.DaemonToken = explicit
	tokenAdapter := New(withToken, logging.GetLoggerFromProfile("system"))
	if tokenAdapter.cfg.ProjectRoot != root {
		t.Fatal("New dropped ProjectRoot when DaemonToken was also supplied")
	}
	if tokenAdapter.cfg.DaemonToken != explicit {
		t.Fatal("New dropped the supplied DaemonToken")
	}
	if tokenAdapter.session.cfg.DaemonToken != explicit {
		t.Fatal("daemon session dropped the supplied DaemonToken")
	}
	if tokenAdapter.session.cfg.ProjectRoot != root {
		t.Fatal("daemon session dropped ProjectRoot when DaemonToken was also supplied")
	}
}

func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln
}

type capturedInitialize struct {
	clientName string
	token      string
	hasToken   bool
}

func startInitializeCaptureDaemon(t *testing.T) (string, <-chan capturedInitialize) {
	t.Helper()
	ln := listenLoopback(t)
	captured := make(chan capturedInitialize, 4)
	goroutinelabels.NewGoroutine("test.ideadapter.loopback_capture", "capture adapter initialize request").
		StartSimple(func() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			defer conn.Close()
			br := bufio.NewReader(conn)
			bw := bufio.NewWriter(conn)
			for {
				line, readErr := br.ReadBytes('\n')
				if readErr != nil {
					return
				}
				var req struct {
					ID     any    `json:"id"`
					Method string `json:"method"`
					Params struct {
						Capabilities map[string]any `json:"capabilities"`
						ClientInfo   struct {
							Name string `json:"name"`
						} `json:"clientInfo"`
					} `json:"params"`
				}
				if err := json.Unmarshal(line, &req); err != nil {
					continue
				}
				if req.Method == methodInitialize {
					got := capturedInitialize{clientName: req.Params.ClientInfo.Name}
					if tok, ok := req.Params.Capabilities["daemon_token"].(string); ok {
						got.token = tok
						got.hasToken = true
					}
					captured <- got
					writeJSON(bw, map[string]any{
						rpcKeyJSONRPC:      mcp.JSONRPCVersion,
						objects.FieldKeyID: req.ID,
						rpcKeyResult: map[string]any{
							wireProtocolVersion: defaultProtocolVersion,
							wireServerInfo:      map[string]any{objects.FieldKeyName: "capture", objects.FieldKeyVersion: "1"},
						},
					})
					continue
				}
				if req.ID != nil {
					writeJSON(bw, map[string]any{
						rpcKeyJSONRPC:      mcp.JSONRPCVersion,
						objects.FieldKeyID: req.ID,
						rpcKeyResult:       map[string]any{},
					})
				}
			}
		})
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Logf("close capture listener: %v", err)
		}
	})
	return ln.Addr().String(), captured
}

func TestAdapter_LoopbackInitializeSendsProjectToken(t *testing.T) {
	root, projectToken := newLoopbackTokenProject(t)
	addr, captured := startInitializeCaptureDaemon(t)
	adapter := newLoopbackTestAdapter(t, LoadConfig(root), addr)

	if err := adapter.session.EnsureConnected(context.Background()); err != nil {
		t.Fatalf("adapter daemon initialize failed: %v", err)
	}

	select {
	case got := <-captured:
		if got.clientName != mcp.IDEProxySubscriberClientID {
			t.Fatalf("initialize clientInfo.name = %q, want %q", got.clientName, mcp.IDEProxySubscriberClientID)
		}
		if !got.hasToken {
			t.Fatal("adapter initialize request omitted daemon_token")
		}
		if got.token != projectToken {
			t.Fatal("adapter initialize request did not carry the project loopback token")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for adapter initialize request")
	}
}

func TestAdapter_LoopbackInitializeSendsExplicitDaemonToken(t *testing.T) {
	explicit := randomLoopbackTestToken(t)
	addr, captured := startInitializeCaptureDaemon(t)
	cfg := DefaultConfig()
	cfg.DaemonToken = explicit
	adapter := newLoopbackTestAdapter(t, cfg, addr)

	if err := adapter.session.EnsureConnected(context.Background()); err != nil {
		t.Fatalf("adapter daemon initialize failed: %v", err)
	}
	select {
	case got := <-captured:
		if !got.hasToken || got.token != explicit {
			t.Fatal("adapter initialize request did not carry the explicitly configured DaemonToken")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for adapter initialize request")
	}
}

func startLoopbackAuthServer(t *testing.T, token string) string {
	t.Helper()
	return serveLoopbackAuthServer(t, newLoopbackAuthServer(t, token))
}

func newLoopbackAuthServer(t *testing.T, token string) *mcp.Server {
	t.Helper()
	s := mcp.NewServer()
	s.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: t.TempDir()})
	s.SetLoopbackToken(token)
	return s
}

func serveLoopbackAuthServer(t *testing.T, s *mcp.Server) string {
	t.Helper()
	ln := listenLoopback(t)
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("release probe listener: %v", err)
	}

	serveErr := make(chan error, 1)
	goroutinelabels.NewGoroutine("test.ideadapter.loopback_auth_server", "run loopback MCP server").
		StartSimple(func() {
			serveErr <- s.ServeTCP(addr)
		})
	t.Cleanup(func() {
		s.RequestShutdown("test complete")
		select {
		case err := <-serveErr:
			if err != nil {
				t.Errorf("loopback MCP server stopped with error: %v", err)
			}
		default:
		}
	})

	testkit.Eventually(t, 5*time.Second, 20*time.Millisecond, func() bool {
		conn, dialErr := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if dialErr != nil {
			return false
		}
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("close probe conn: %v", closeErr)
		}
		return true
	})
	return addr
}

func TestAdapter_LoopbackAuthenticationAcceptsProjectToken(t *testing.T) {
	root, projectToken := newLoopbackTokenProject(t)
	addr := startLoopbackAuthServer(t, projectToken)
	adapter := newLoopbackTestAdapter(t, LoadConfig(root), addr)

	if err := adapter.session.EnsureConnected(context.Background()); err != nil {
		t.Fatalf("adapter with project loopback token was rejected: %v", err)
	}
	raw, err := adapter.session.Call(context.Background(), methodToolsList, map[string]any{})
	if err != nil {
		t.Fatalf("tools/list after authenticated initialize failed: %v", err)
	}
	var resp struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("parse tools/list response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("tools/list after authenticated initialize returned error: %s", resp.Error.Message)
	}
}

func TestAdapter_LoopbackAuthenticationRejectsMissingOrInvalidProof(t *testing.T) {
	serverToken := randomLoopbackTestToken(t)
	addr := startLoopbackAuthServer(t, serverToken)

	cases := []struct {
		name  string
		setup func(t *testing.T) Config
	}{
		{
			name: "missing project token",
			setup: func(t *testing.T) Config {
				return LoadConfig(t.TempDir())
			},
		},
		{
			name: "project token does not match server",
			setup: func(t *testing.T) Config {
				root := t.TempDir()
				writeProjectLoopbackToken(t, root, randomLoopbackTestToken(t))
				return LoadConfig(root)
			},
		},
		{
			name: "invalid explicit daemon token",
			setup: func(t *testing.T) Config {
				cfg := LoadConfig(t.TempDir())
				cfg.DaemonToken = randomLoopbackTestToken(t)
				return cfg
			},
		},
		{
			name: "no project root and no token",
			setup: func(t *testing.T) Config {
				return DefaultConfig()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter := newLoopbackTestAdapter(t, tc.setup(t), addr)

			err := adapter.session.EnsureConnected(context.Background())
			if err == nil {
				t.Fatal("loopback authentication accepted a request without valid loopback proof")
			}
			if !strings.Contains(err.Error(), loopbackAuthRequired) {
				t.Fatalf("expected loopback authentication rejection, got: %v", err)
			}

			raw, callErr := adapter.session.Call(context.Background(), methodToolsList, map[string]any{})
			if callErr != nil {
				if !strings.Contains(callErr.Error(), loopbackAuthRequired) {
					t.Fatalf("tools/list without valid loopback proof failed for another reason: %v", callErr)
				}
				return
			}
			var resp struct {
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if unmarshalErr := json.Unmarshal(raw, &resp); unmarshalErr != nil {
				t.Fatalf("parse tools/list response: %v", unmarshalErr)
			}
			if resp.Error == nil {
				t.Fatal("tools/list succeeded without valid loopback proof")
			}
			if !strings.Contains(resp.Error.Message, "Authentication required") {
				t.Fatalf("tools/list without valid loopback proof returned an unexpected error: %s", resp.Error.Message)
			}
		})
	}
}
