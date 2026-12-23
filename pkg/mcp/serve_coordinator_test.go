package mcp

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestServeCoordinator_HandleIdleTimeoutEmitsExplicitDiagnostic(t *testing.T) {
	server := NewServer()
	cfg := &ServerConfig{}
	cfg.MCPServer.IdleTimeout = "15m"
	server.SetConfig(cfg)

	processor := NewMessageProcessor(server, HandlerFunc(nil), NewDefaultTransport())
	lifecycle := NewServerLifecycleBuilder(server)
	sc := NewServeCoordinator(server, processor, lifecycle)

	var traceBuf bytes.Buffer
	var diagBuf bytes.Buffer
	sc.SetIdleDiagnosticWriter(&diagBuf)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := sc.handleIdleTimeout(ctx, bufio.NewWriter(io.Discard), false, &traceBuf, "during read"); err != nil {
		t.Fatalf("handleIdleTimeout returned error: %v", err)
	}

	_, timeouts := sc.GetServeCoordinatorStats()
	if timeouts != 1 {
		t.Fatalf("timeoutShutdownsTotal = %d, want 1", timeouts)
	}

	for name, out := range map[string]string{"diag": diagBuf.String(), "trace": traceBuf.String()} {
		if !strings.Contains(out, "[MCP_WARN]") {
			t.Fatalf("%s output missing [MCP_WARN]: %q", name, out)
		}
		if !strings.Contains(out, "idle_timeout=15m") {
			t.Fatalf("%s output missing configured idle_timeout=15m: %q", name, out)
		}
		if !strings.Contains(out, `mcp_server.idle_timeout: "0"`) {
			t.Fatalf("%s output missing disable remediation hint: %q", name, out)
		}
	}
}

func TestServeCoordinator_HandleTimeoutAndNilContextSafe(t *testing.T) {
	server := NewServer()
	processor := NewMessageProcessor(server, HandlerFunc(nil), NewDefaultTransport())
	lifecycle := NewServerLifecycleBuilder(server)
	sc := NewServeCoordinator(server, processor, lifecycle)

	var diagBuf bytes.Buffer
	sc.SetIdleDiagnosticWriter(&diagBuf)

	if err := sc.handleTimeout(context.Background(), bufio.NewWriter(io.Discard), false, nil); err != nil {
		t.Fatalf("handleTimeout returned error: %v", err)
	}

	_, timeouts := sc.GetServeCoordinatorStats()
	if timeouts != 1 {
		t.Fatalf("timeoutShutdownsTotal = %d, want 1", timeouts)
	}
	if out := diagBuf.String(); !strings.Contains(out, "[MCP_WARN]") || !strings.Contains(out, "default (disabled)") {
		t.Fatalf("expected [MCP_WARN] with default (disabled) label, got: %q", out)
	}
}
