package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestDefaultTransport_TruncatedJSONLinePreservesNextLine_GH1636 verifies that a
// truncated raw JSON line returns ErrMalformedJSON without consuming or poisoning
// subsequent valid newline-delimited JSON-RPC frames.
func TestDefaultTransport_TruncatedJSONLinePreservesNextLine_GH1636(t *testing.T) {
	t.Parallel()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":9,"method":"tools/li`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`,
		`not json at all`,
		`{"jsonrpc":"2.0","id":11,"method":"ping"}`,
	}, "\n") + "\n"

	transport := NewDefaultTransport()
	reader := bufio.NewReader(strings.NewReader(input))

	// 1. Truncated JSON line -> ErrMalformedJSON
	_, fmt1, err := transport.ReadMessage(reader)
	if !errors.Is(err, ErrMalformedJSON) {
		t.Fatalf("expected ErrMalformedJSON on truncated line, got err=%v", err)
	}
	if fmt1 != nil && !fmt1.IsRawJSON {
		t.Fatalf("expected raw JSON format on truncated line, got %+v", fmt1)
	}

	// 2. Subsequent valid tools/list line is intact
	msg2, fmt2, err := transport.ReadMessage(reader)
	if err != nil {
		t.Fatalf("expected valid tools/list after truncated line, got err=%v", err)
	}
	if !fmt2.IsRawJSON || !strings.Contains(string(msg2), `"tools/list"`) {
		t.Fatalf("unexpected second message: fmt=%+v body=%s", fmt2, string(msg2))
	}

	// 3. Non-JSON garbage line -> ErrMalformedJSON
	_, _, err = transport.ReadMessage(reader)
	if !errors.Is(err, ErrMalformedJSON) {
		t.Fatalf("expected ErrMalformedJSON on non-JSON line, got err=%v", err)
	}

	// 4. Subsequent valid ping line is intact
	msg4, fmt4, err := transport.ReadMessage(reader)
	if err != nil {
		t.Fatalf("expected valid ping after non-JSON line, got err=%v", err)
	}
	if !fmt4.IsRawJSON || !strings.Contains(string(msg4), `"ping"`) {
		t.Fatalf("unexpected fourth message: fmt=%+v body=%s", fmt4, string(msg4))
	}

	// 5. Clean EOF
	_, _, err = transport.ReadMessage(reader)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF at end of stream, got %v", err)
	}
}

// TestStdioTruncatedJSONEmitsParseErrorAndStaysAlive_GH1636 reproduces GitHub issue #1636:
// sending initialize, then a truncated JSON line, then a valid tools/list must emit a
// JSON-RPC 2.0 -32700 Parse error with id: null and continue serving tools/list.
func TestStdioTruncatedJSONEmitsParseErrorAndStaysAlive_GH1636(t *testing.T) {
	t.Parallel()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"account_id":"system"},"clientInfo":{"name":"test-client","version":"1.0.0"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/li`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"

	server := NewServer()
	server.SetProjectRoot(t.TempDir())
	server.SetTraceWriter(io.Discard)
	RegisterEchoTool(server)

	var out bytes.Buffer
	lifecycle := NewServerLifecycleBuilder(server).
		WithReaderAndWriter(strings.NewReader(input), &out).
		SetupTransport().
		SetupHandlers().
		Build()

	if err := server.RunServeLoop(lifecycle); err != nil {
		t.Fatalf("RunServeLoop failed: %v", err)
	}

	rawOut := strings.TrimSpace(out.String())
	lines := strings.Split(rawOut, "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC response lines (initialize, -32700 parse error, tools/list), got %d:\n%s", len(lines), out.String())
	}

	// Line 1: initialize response (id=1, result present)
	var resp1 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &resp1); err != nil {
		t.Fatalf("line 1 invalid JSON: %v (%s)", err, lines[0])
	}
	if resp1["error"] != nil {
		t.Fatalf("expected initialize to succeed, got error: %v", resp1["error"])
	}
	if id, ok := resp1["id"].(float64); !ok || int(id) != 1 {
		t.Fatalf("expected line 1 id=1, got %v", resp1["id"])
	}

	// Line 2: JSON-RPC 2.0 -32700 Parse error with explicit id: null
	var resp2 map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &resp2); err != nil {
		t.Fatalf("line 2 invalid JSON: %v (%s)", err, lines[1])
	}
	if resp2["jsonrpc"] != JSONRPCVersion {
		t.Fatalf("expected line 2 jsonrpc=%q, got %v", JSONRPCVersion, resp2["jsonrpc"])
	}
	idVal, hasID := resp2["id"]
	if !hasID || idVal != nil {
		t.Fatalf("expected line 2 to have explicit \"id\":null per JSON-RPC 2.0 §5, got hasID=%v val=%v (raw=%s)", hasID, idVal, lines[1])
	}
	errObj, ok := resp2["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected line 2 error object, got %v (raw=%s)", resp2["error"], lines[1])
	}
	if code, ok := errObj["code"].(float64); !ok || int(code) != ParseError {
		t.Fatalf("expected line 2 error code=%d, got %v", ParseError, errObj["code"])
	}
	if msg, _ := errObj["message"].(string); msg != "Parse error" {
		t.Fatalf("expected line 2 error message=\"Parse error\", got %q", msg)
	}

	// Line 3: tools/list response (id=10, result present -> server stayed alive)
	var resp3 map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &resp3); err != nil {
		t.Fatalf("line 3 invalid JSON: %v (%s)", err, lines[2])
	}
	if resp3["error"] != nil {
		t.Fatalf("expected tools/list to succeed after parse error, got error: %v", resp3["error"])
	}
	if id, ok := resp3["id"].(float64); !ok || int(id) != 10 {
		t.Fatalf("expected line 3 id=10, got %v", resp3["id"])
	}
	if resp3["result"] == nil {
		t.Fatalf("expected line 3 result to be non-nil: %s", lines[2])
	}
}

// TestStdioTruncatedJSONAtEOFWithoutNewline_GH1636 verifies a truncated JSON frame
// followed immediately by EOF (without trailing newline) still emits -32700 and exits cleanly.
func TestStdioTruncatedJSONAtEOFWithoutNewline_GH1636(t *testing.T) {
	t.Parallel()

	input := `{"jsonrpc":"2.0","id":9,"method":"tools/li`

	server := NewServer()
	server.SetProjectRoot(t.TempDir())
	server.SetTraceWriter(io.Discard)

	var out bytes.Buffer
	lifecycle := NewServerLifecycleBuilder(server).
		WithReaderAndWriter(strings.NewReader(input), &out).
		SetupTransport().
		SetupHandlers().
		Build()

	if err := server.RunServeLoop(lifecycle); err != nil {
		t.Fatalf("RunServeLoop failed: %v", err)
	}

	var resp map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
		t.Fatalf("expected valid JSON-RPC parse error response, got %q: %v", out.String(), err)
	}
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error object, got %v", resp)
	}
	if code, ok := errObj["code"].(float64); !ok || int(code) != ParseError {
		t.Fatalf("expected error code %d, got %v", ParseError, errObj["code"])
	}
}

// TestUnauthenticatedInitializeDoesNotPersistSessionFiles_GH1637 reproduces GitHub issue #1637:
// 20 unauthenticated initialize requests must leave 0 files in .zqk/state/mcp_sessions/,
// while authenticated initialize still works and only persists sessions after authentication succeeds.
func TestUnauthenticatedInitializeDoesNotPersistSessionFiles_GH1637(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(tmpRoot)
	if err := fileutil.MkdirAll(processDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create process dir: %v", err)
	}
	sessionsDir := paths.MCPSessionsDirPath(tmpRoot)

	unauthInitLine := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}` + "\n"

	const unauthAttempts = 20
	for i := 0; i < unauthAttempts; i++ {
		server := NewServer()
		server.SetProjectRoot(tmpRoot)
		server.SetTraceWriter(io.Discard)

		var out bytes.Buffer
		lifecycle := NewServerLifecycleBuilder(server).
			WithReaderAndWriter(strings.NewReader(unauthInitLine), &out).
			SetupTransport().
			SetupHandlers().
			Build()

		if err := server.RunServeLoop(lifecycle); err != nil {
			t.Fatalf("attempt %d: RunServeLoop failed: %v", i+1, err)
		}

		var resp map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
			t.Fatalf("attempt %d: invalid JSON response %q: %v", i+1, out.String(), err)
		}
		if resp["error"] == nil {
			t.Fatalf("attempt %d: expected unauthenticated initialize to return elicitation error, got %v", i+1, resp)
		}
	}

	// Verify 0 files were created in .zqk/state/mcp_sessions/
	if entries, err := fileutil.ReadDir(sessionsDir); err == nil && len(entries) > 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected 0 files in %s after %d unauthenticated initializes, found %d: %v",
			sessionsDir, unauthAttempts, len(entries), names)
	}

	// Defense-in-depth: createAuthenticationSession refuses empty accountID
	guardServer := createTestServerWithoutRegistry()
	guardServer.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: tmpRoot}
	if _, err := guardServer.createAuthenticationSession(context.Background(), "unauth-client", "t", ""); err == nil {
		t.Fatal("expected createAuthenticationSession to reject empty accountID")
	}

	// Authenticated initialize still succeeds and leaves server initialized
	seedActiveStdioTestAccount(t, tmpRoot, "ACC-AUTH-1637-B")
	authInitLine := `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"account_id":"ACC-AUTH-1637-B"},"clientInfo":{"name":"t","version":"1"}}}` + "\n"
	authServer := NewServer()
	authServer.SetProjectRoot(tmpRoot)
	authServer.SetTraceWriter(io.Discard)

	var authOut bytes.Buffer
	authLifecycle := NewServerLifecycleBuilder(authServer).
		WithReaderAndWriter(strings.NewReader(authInitLine), &authOut).
		SetupTransport().
		SetupHandlers().
		Build()

	if err := authServer.RunServeLoop(authLifecycle); err != nil {
		t.Fatalf("authenticated RunServeLoop failed: %v", err)
	}
	var authResp map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(authOut.String())), &authResp); err != nil {
		t.Fatalf("authenticated initialize invalid JSON: %v (%s)", err, authOut.String())
	}
	if authResp["error"] != nil {
		t.Fatalf("expected authenticated initialize to succeed, got error: %v", authResp["error"])
	}
	if authResp["result"] == nil {
		t.Fatalf("expected authenticated initialize result, got %v", authResp)
	}
}
