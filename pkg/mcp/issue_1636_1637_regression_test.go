package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestDefaultTransport_TruncatedRawJSONPreservesNextLine verifies GH-1636 at the transport
// layer: a truncated raw JSON line returns ErrMalformedJSON without consuming or corrupting
// the subsequent valid JSON-RPC line.
func TestDefaultTransport_TruncatedRawJSONPreservesNextLine(t *testing.T) {
	t.Parallel()

	transport := NewDefaultTransport()
	stream := strings.Join([]string{
		`{"jsonrpc":"2.0","id":9,"method":"tools/li`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":11,"method":"broken_eof`,
	}, "\n")
	reader := bufio.NewReader(strings.NewReader(stream))

	// 1. Truncated line with trailing newline -> ErrMalformedJSON
	_, format1, err := transport.ReadMessage(reader)
	if !errors.Is(err, ErrMalformedJSON) {
		t.Fatalf("expected ErrMalformedJSON on truncated line, got %v", err)
	}
	if format1 == nil || !format1.IsRawJSON {
		t.Fatalf("expected raw JSON format on malformed line, got %+v", format1)
	}

	// 2. Subsequent valid line is intact
	msg2, format2, err := transport.ReadMessage(reader)
	if err != nil {
		t.Fatalf("expected valid second line after truncated line, got err=%v", err)
	}
	if format2 == nil || !format2.IsRawJSON {
		t.Fatalf("expected raw JSON format on second line, got %+v", format2)
	}
	if !strings.Contains(string(msg2), `"tools/list"`) {
		t.Fatalf("expected tools/list payload, got %s", string(msg2))
	}

	// 3. Truncated line at EOF without trailing newline -> ErrMalformedJSON
	_, _, err = transport.ReadMessage(reader)
	if !errors.Is(err, ErrMalformedJSON) {
		t.Fatalf("expected ErrMalformedJSON on EOF-truncated line, got %v", err)
	}

	// 4. Next read hits clean io.EOF
	_, _, err = transport.ReadMessage(reader)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after final line, got %v", err)
	}
}

// TestServeLoop_TruncatedJSONEmitsParseErrorAndContinues verifies GH-1636 end-to-end:
// initialize -> truncated JSON line -> valid tools/list emits a JSON-RPC 2.0 -32700 Parse error
// with explicit "id":null and keeps the stdio serve loop alive to answer tools/list.
func TestServeLoop_TruncatedJSONEmitsParseErrorAndContinues(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	seedActiveStdioTestAccount(t, tmpRoot, "ACC-TEST-1636")

	server := createTestServerWithoutRegistry()
	server.SetProjectRoot(tmpRoot)

	// Allow trusted test client so initialize succeeds cleanly.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"account_id":"ACC-TEST-1636"},"clientInfo":{"name":"test-client","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/li`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"

	var outBuf bytes.Buffer
	reader := bufio.NewReader(strings.NewReader(input))
	writer := bufio.NewWriter(&outBuf)

	transport := NewDefaultTransport()
	router := server.setupHandlers()
	processor := NewMessageProcessor(server, router, transport)
	lifecycle := NewServerLifecycleBuilder(server)
	lifecycle.reader = reader
	lifecycle.writer = writer
	lifecycle.baseCtx = pkgctx.NewSystemContext()

	sc := NewServeCoordinator(server, processor, lifecycle)
	if err := sc.ServeLoop(); err != nil {
		t.Fatalf("ServeLoop returned unexpected error: %v", err)
	}

	// Ensure all queued responses are flushed before inspecting outBuf.
	if server.shutdownFlag.Load() != 0 {
		t.Fatal("server must not initiate shutdown on malformed JSON line")
	}
	_ = writer.Flush()

	rawLines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	var responses []map[string]any
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("response line is not valid JSON (%v): %s", err, line)
		}
		// Skip server notifications (which have "method" and no "id").
		if _, isNotif := obj["method"]; isNotif {
			continue
		}
		responses = append(responses, obj)
	}

	if len(responses) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses (initialize, -32700 parse error, tools/list), got %d:\n%s", len(responses), outBuf.String())
	}

	// Response 0: initialize (id == 1)
	if id, ok := responses[0]["id"].(float64); !ok || id != 1 {
		t.Fatalf("response[0]: expected id=1, got %v", responses[0]["id"])
	}
	if _, hasResult := responses[0]["result"]; !hasResult {
		t.Fatalf("response[0]: expected initialize result, got %+v", responses[0])
	}

	// Response 1: -32700 Parse error with explicit "id": null per JSON-RPC 2.0 §5
	idVal, hasIDKey := responses[1]["id"]
	if !hasIDKey || idVal != nil {
		t.Fatalf("response[1]: expected explicit \"id\":null, hasKey=%v val=%v raw=%+v", hasIDKey, idVal, responses[1])
	}
	errObj, ok := responses[1]["error"].(map[string]any)
	if !ok {
		t.Fatalf("response[1]: expected error object, got %+v", responses[1])
	}
	if code, ok := errObj["code"].(float64); !ok || int(code) != ParseError {
		t.Fatalf("response[1]: expected error code %d, got %v", ParseError, errObj["code"])
	}
	if msg, _ := errObj["message"].(string); msg != "Parse error" {
		t.Fatalf("response[1]: expected message \"Parse error\", got %q", msg)
	}

	// Response 2: tools/list (id == 10) answered after the malformed line
	if id, ok := responses[2]["id"].(float64); !ok || id != 10 {
		t.Fatalf("response[2]: expected id=10, got %v", responses[2]["id"])
	}
	if _, hasResult := responses[2]["result"]; !hasResult {
		t.Fatalf("response[2]: expected tools/list result, got %+v", responses[2])
	}
}

func seedActiveStdioTestAccount(t *testing.T, root, accountID string) {
	t.Helper()
	rolesDir := paths.RolesDirPath(root)
	if err := fileutil.EnsureDir(rolesDir); err != nil {
		t.Fatalf("mkdir roles dir: %v", err)
	}
	roleYAML := "id: ROL-VIEWER\nkind: role\nname: viewer\nslug: viewer\nstatus: active\npermissions:\n  - \"read:*\"\n"
	if err := fileutil.WriteStandardFile(filepath.Join(rolesDir, "rol-viewer.yaml"), []byte(roleYAML)); err != nil {
		t.Fatalf("write role yaml: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(rolesDir, ".role.index"), []byte(`{"mappings":{"ROL-VIEWER":"rol-viewer"}}`)); err != nil {
		t.Fatalf("write role index: %v", err)
	}
	accountsDir := paths.AccountsDirPath(root)
	if err := fileutil.EnsureDir(accountsDir); err != nil {
		t.Fatalf("mkdir accounts dir: %v", err)
	}
	accYAML := "id: " + accountID + "\nkind: account\nstatus: active\nrevoked: false\npersona_ref: PER-VIEWER\nroles:\n  - ROL-VIEWER\n"
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, accountID+".yaml"), []byte(accYAML)); err != nil {
		t.Fatalf("write account yaml: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(`{"mappings":{"`+accountID+`":"`+accountID+`"}}`)); err != nil {
		t.Fatalf("write account index: %v", err)
	}
}

// TestInitialize_UnauthenticatedPersistsZeroSessionFiles verifies GH-1637:
// repeated unauthenticated initialize requests leave 0 files in .zqk/state/mcp_sessions/,
// while authenticated initialize (including promoting a pending session) persists properly.
func TestInitialize_UnauthenticatedPersistsZeroSessionFiles(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	seedActiveStdioTestAccount(t, tmpRoot, "ACC-AUTH-1637")

	server := createTestServerWithoutRegistry()
	server.SetProjectRoot(tmpRoot)
	server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: tmpRoot}
	// Configure strict auth (no trusted stdio client match) so unauthenticated initialize elicits credentials.
	server.config = &ServerConfig{}

	ctx := context.Background()
	unauthParams, err := json.Marshal(InitializeParams{
		ProtocolVersion: "2024-11-05",
		Capabilities:    map[string]any{},
		ClientInfo: struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}{Name: "unauth-probe", Version: "1.0"},
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	// Send 20 unauthenticated initialize requests (credentials elicitation path).
	var lastPendingSessionID string
	for i := 0; i < 20; i++ {
		_, initErr := server.handleInitialize(ctx, "initialize", unauthParams)
		if initErr == nil {
			t.Fatalf("iteration %d: expected authentication elicitation error, got nil", i)
		}
		var elicitErr *ElicitationError
		if errors.As(initErr, &elicitErr) {
			if sid, ok := elicitErr.Data[clientInfoSessionID].(string); ok {
				lastPendingSessionID = sid
			}
		}
	}

	// Also exercise account_id elicitation path.
	server.config.MCPServer.Security.RequireAccountID = true
	server.config.MCPServer.Security.AgentRegistry = map[string]AgentConfig{
		"ACC-EXAMPLE": {AccountID: "ACC-EXAMPLE"},
	}
	for i := 0; i < 5; i++ {
		if _, initErr := server.handleInitialize(ctx, "initialize", unauthParams); initErr == nil {
			t.Fatalf("account_id elicitation %d: expected error, got nil", i)
		}
	}

	// Verify 0 session files were written to .zqk/state/mcp_sessions/.
	sessionsDir := paths.MCPSessionsDirPath(tmpRoot)
	entries, readErr := fileutil.ReadDir(sessionsDir)
	if readErr == nil && len(entries) > 0 {
		t.Fatalf("expected 0 files in %s after 25 unauthenticated initializes, found %d", sessionsDir, len(entries))
	}
	if got := server.GetCurrentSessionID(); got != "" {
		t.Fatalf("expected empty currentSessionID after unauthenticated initializes, got %q", got)
	}
	if lastPendingSessionID == "" {
		t.Fatal("expected ephemeral pending session ID in elicitation data")
	}

	// Verify promoting a pending session upon authenticated initialize persists to disk.
	server.config.MCPServer.Security.RequireAccountID = false
	server.config.MCPServer.Security.AgentRegistry = nil
	authParams, err := json.Marshal(InitializeParams{
		ProtocolVersion: "2024-11-05",
		Capabilities: map[string]any{
			clientInfoAccountID: "ACC-AUTH-1637",
			clientInfoSessionID: lastPendingSessionID,
		},
		ClientInfo: struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}{Name: "auth-client", Version: "1.0"},
	})
	if err != nil {
		t.Fatalf("marshal auth params: %v", err)
	}
	if _, err := server.handleInitialize(ctx, "initialize", authParams); err != nil {
		t.Fatalf("authenticated initialize failed: %v", err)
	}
	if got := server.GetCurrentSessionID(); !strings.HasPrefix(got, "MCP-") || strings.HasPrefix(got, pendingAuthSessionPrefix) {
		t.Fatalf("expected promoted persisted session ID (MCP-NNN), got %q", got)
	}
	entries, readErr = fileutil.ReadDir(sessionsDir)
	if readErr != nil {
		t.Fatalf("expected %s to exist after authenticated initialize: %v", sessionsDir, readErr)
	}
	yamlCount := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "MCP-") && strings.HasSuffix(e.Name(), ".yaml") {
			yamlCount++
		}
	}
	if yamlCount != 1 {
		t.Fatalf("expected exactly 1 persisted session YAML after authenticated initialize, got %d", yamlCount)
	}
}

// TestPendingAuthSessionsBoundedInMemory verifies that even under a flood of
// unauthenticated initialize attempts on a long-lived server, in-memory pending
// sessions remain strictly bounded.
func TestPendingAuthSessionsBoundedInMemory(t *testing.T) {
	t.Parallel()

	server := NewServer()
	for i := 0; i < maxPendingAuthSessions+50; i++ {
		server.createPendingAuthSession("client-flood", "probe")
	}

	server.pendingAuthSessionsMu.Lock()
	count := len(server.pendingAuthSessions)
	server.pendingAuthSessionsMu.Unlock()

	if count > maxPendingAuthSessions {
		t.Fatalf("pendingAuthSessions exceeded bound: got %d, max %d", count, maxPendingAuthSessions)
	}
}
