package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/migration/detector"
)

// TestDefaultTransportReadMessagePipelinedRawJSON is the regression test for #1303:
// when a client writes notifications/initialized and tools/list back-to-back into a
// single pipe write, json.Decoder's internal read-ahead buffer must not strand the
// second message while ReadMessage blocks on reader.Peek(1).
func TestDefaultTransportReadMessagePipelinedRawJSON(t *testing.T) {
	t.Parallel()

	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	transport := NewDefaultTransport()
	reader := bufio.NewReader(pr)

	msg1 := `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	msg2 := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_pipelined_write", "writing pipelined JSON-RPC messages").StartSimple(func() {
		_, err := pw.Write([]byte(msg1 + "\n" + msg2 + "\n"))
		errCh <- err
	})

	got1, fmt1, err := transport.ReadMessage(reader)
	if err != nil {
		t.Fatalf("first ReadMessage failed: %v", err)
	}
	if !fmt1.IsRawJSON || !strings.Contains(string(got1), "notifications/initialized") {
		t.Fatalf("unexpected first message: format=%+v body=%s", fmt1, string(got1))
	}

	type readOut struct {
		msg []byte
		err error
	}
	done := make(chan readOut, 1)
	goroutinelabels.NewGoroutine("test_pipelined_read", "reading second pipelined JSON-RPC message").StartSimple(func() {
		m, _, e := transport.ReadMessage(reader)
		done <- readOut{msg: m, err: e}
	})

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("second ReadMessage failed: %v", out.err)
		}
		if !strings.Contains(string(out.msg), "tools/list") {
			t.Fatalf("expected tools/list in second message, got %s", string(out.msg))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pipelined tools/list message (#1303 regression)")
	}

	if writeErr := <-errCh; writeErr != nil {
		t.Fatalf("pipe write failed: %v", writeErr)
	}
}

// TestSendMessageToClientSpecParams verifies #1313: notifications/message uses
// MCP logging notification params {level, logger, data}.
func TestSendMessageToClientSpecParams(t *testing.T) {
	server := NewServer()
	server.SetInitialized(true)
	server.SetClientInitialized(true)
	var buf bytes.Buffer
	writer := bufio.NewWriter(&buf)
	format := &MessageFormat{IsRawJSON: true}
	q := NewMessageQueue(writer, format, DefaultQueueConfig())
	defer q.Stop()
	server.clientID = "test-client"
	server.clients["test-client"] = &ClientConnection{
		ID:     "test-client",
		Writer: writer,
		Format: format,
		Queue:  q,
	}

	if err := server.SendMessageToClient("hello world", "info", "high"); err != nil {
		t.Fatalf("SendMessageToClient failed: %v", err)
	}
	q.Stop() // flushes queued writes before reading buf

	var payload map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &payload); err != nil {
		t.Fatalf("unmarshal notification: %v (raw=%s)", err, buf.String())
	}
	if payload["method"] != notificationMethodMessage {
		t.Fatalf("expected method %q, got %v", notificationMethodMessage, payload["method"])
	}
	params, ok := payload["params"].(map[string]any)
	if !ok {
		t.Fatalf("expected params object, got %T", payload["params"])
	}
	if params["level"] != "warning" {
		t.Fatalf("expected level=warning for priority=high, got %v", params["level"])
	}
	if params["logger"] == nil || params["logger"] == "" {
		t.Fatalf("expected non-empty logger in params, got %v", params["logger"])
	}
	data, ok := params["data"].(map[string]any)
	if !ok || data["message"] != "hello world" {
		t.Fatalf("expected data.message='hello world', got %#v", params["data"])
	}
}

// TestInitializeServerInfoVersionFromBuild verifies #1313: serverInfo.version uses
// detector.GetCLIVersion() instead of hardcoded 0.1.0.
func TestInitializeServerInfoVersionFromBuild(t *testing.T) {
	orig := detector.GetCLIVersion
	detector.GetCLIVersion = func() string { return "v0.8.0" }
	defer func() { detector.GetCLIVersion = orig }()

	server := NewServer()
	rawParams, _ := json.Marshal(InitializeParams{
		ProtocolVersion: "2024-11-05",
		ClientInfo: struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}{Name: "claude-code", Version: "2.1"},
	})
	rawRes, err := server.handleInitialize(pkgctx.NewSystemContext(), "initialize", rawParams)
	if err != nil {
		t.Fatalf("handleInitialize failed: %v", err)
	}
	res, ok := rawRes.(InitializeResult)
	if !ok {
		t.Fatalf("expected InitializeResult, got %T", rawRes)
	}
	if res.ServerInfo.Version != "0.8.0" {
		t.Fatalf("expected ServerInfo.Version=0.8.0, got %q", res.ServerInfo.Version)
	}
}

// TestHandleToolsCallSetsIsErrorOnUnsuccessfulResult verifies #1312: when a tool
// returns a result map with success=false (e.g., parse_error), ToolCallResult.IsError is true.
func TestHandleToolsCallSetsIsErrorOnUnsuccessfulResult(t *testing.T) {
	t.Parallel()

	server := NewServer()
	server.initialized.Store(true)
	server.RegisterTool(
		"failing_status_tool",
		"returns structured failure map",
		map[string]any{"type": "object"},
		func(_ context.Context, _ map[string]any) (any, error) {
			return map[string]any{
				"success":    false,
				"error_type": "parse_error",
			}, nil
		},
	)

	rawParams, _ := json.Marshal(ToolCallParams{
		Name:      "failing_status_tool",
		Arguments: map[string]any{},
	})
	res, err := server.handleToolsCall(pkgctx.NewSystemContext(), "tools/call", rawParams)
	if err != nil {
		t.Fatalf("handleToolsCall returned unexpected error: %v", err)
	}
	callRes, ok := res.(ToolCallResult)
	if !ok {
		t.Fatalf("expected ToolCallResult, got %T", res)
	}
	if !callRes.IsError {
		t.Fatal("expected ToolCallResult.IsError=true when result map has success=false")
	}
}
