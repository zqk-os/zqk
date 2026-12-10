package meshbroker

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/mcp"
)

func startMockMCPTCPServer(t *testing.T, failToolCall bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	goroutinelabels.NewGoroutine("test_mock_mcp_tcp", "serve mock JSON-RPC MCP requests for meshbroker tests").
		StartSimple(func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				goroutinelabels.NewGoroutine("test_mock_mcp_conn", "handle single mock MCP TCP connection").
					StartSimple(func() {
						defer func() { _ = conn.Close() }()
						reader := bufio.NewReader(conn)
						writer := bufio.NewWriter(conn)
						tr := mcp.NewDefaultTransport()
						for {
							rawMsg, format, err := tr.ReadMessage(reader)
							if err != nil {
								return
							}
							var req struct {
								ID     any    `json:"id"`
								Method string `json:"method"`
							}
							if err := json.Unmarshal(rawMsg, &req); err != nil {
								return
							}
							switch req.Method {
							case "initialize":
								resp := map[string]any{
									"jsonrpc": "2.0",
									"id":      req.ID,
									"result": map[string]any{
										"protocolVersion": "2024-11-05",
										"capabilities":    map[string]any{},
										"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0.0"},
									},
								}
								b, _ := json.Marshal(resp)
								_ = tr.WriteMessage(writer, b, format)
							case "notifications/initialized":
								continue
							case "tools/call":
								if failToolCall {
									resp := map[string]any{
										"jsonrpc": "2.0",
										"id":      req.ID,
										"error": map[string]any{
											"code":    -32000,
											"message": "simulated tool failure",
										},
									}
									b, _ := json.Marshal(resp)
									_ = tr.WriteMessage(writer, b, format)
									continue
								}
								resp := map[string]any{
									"jsonrpc": "2.0",
									"id":      req.ID,
									"result": map[string]any{
										"content": []map[string]any{{"type": "text", "text": "ok"}},
									},
								}
								b, _ := json.Marshal(resp)
								_ = tr.WriteMessage(writer, b, format)
							}
						}
					})
			}
		})

	return "tcp://" + ln.Addr().String()
}

func TestMCPClientTransportEdgeCoverage_ExecuteToolPoolAndClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("execute_tool_success_and_close_pool", func(t *testing.T) {
		endpoint := startMockMCPTCPServer(t, false)
		tr := NewMCPClientTransport("")
		defer func() {
			if err := tr.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		}()

		raw, err := tr.ExecuteTool(ctx, endpoint, "zqk_ping", map[string]any{"x": 1})
		if err != nil {
			t.Fatalf("ExecuteTool success path failed: %v", err)
		}
		if !strings.Contains(string(raw), "ok") {
			t.Fatalf("unexpected tool result: %s", string(raw))
		}

		// Second call reuses the pooled client.
		raw2, err := tr.ExecuteTool(ctx, endpoint, "zqk_ping", nil)
		if err != nil {
			t.Fatalf("second ExecuteTool failed: %v", err)
		}
		if !strings.Contains(string(raw2), "ok") {
			t.Fatalf("unexpected second tool result: %s", string(raw2))
		}

		// Close drains and shuts down active pooled entries.
		if err := tr.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		tr.mu.Lock()
		remaining := len(tr.pool)
		tr.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("expected empty pool after Close, got %d", remaining)
		}
	})

	t.Run("execute_tool_error_evicts_pooled_client", func(t *testing.T) {
		endpoint := startMockMCPTCPServer(t, true)
		tr := NewMCPClientTransport("")
		defer func() { _ = tr.Close() }()

		_, err := tr.ExecuteTool(ctx, endpoint, "zqk_fail", nil)
		if err == nil || !strings.Contains(err.Error(), "mcp tool call failed") {
			t.Fatalf("expected mcp tool call failed error, got: %v", err)
		}
		tr.mu.Lock()
		_, stillPooled := tr.pool[endpoint]
		tr.mu.Unlock()
		if stillPooled {
			t.Fatalf("expected failed endpoint to be evicted from pool")
		}
	})

	t.Run("send_handshake_default_binary_and_api_key_start_error", func(t *testing.T) {
		tr := NewMCPClientTransport("")
		shortCtx, shortCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shortCancel()
		_, _ = tr.SendHandshake(shortCtx, "/nonexistent-meshbroker-endpoint", federation.HandshakeRequest{})

		t.Setenv("ZQK_API_KEY", "test-mesh-api-key")
		badTr := NewMCPClientTransport("/nonexistent/zqk-binary-path")
		defer func() { _ = badTr.Close() }()
		_, err := badTr.ExecuteTool(ctx, "/tmp/mesh-proj", "zqk_ping", nil)
		if err == nil || !strings.Contains(err.Error(), "start mcp server") {
			t.Fatalf("expected start mcp server error, got: %v", err)
		}
	})
}
