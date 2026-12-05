package ideadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
)

// TestAdapter_TruncatedJSONEmitsParseErrorAndContinues_GH1636 verifies that the IDE
// stdio adapter emits a JSON-RPC 2.0 -32700 Parse error with id: null on a truncated
// JSON line and continues serving subsequent valid requests.
func TestAdapter_TruncatedJSONEmitsParseErrorAndContinues_GH1636(t *testing.T) {
	t.Parallel()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":9,"method":"tools/li`,
		`{"jsonrpc":"2.0","id":10,"method":"ping"}`,
	}, "\n") + "\n"

	logger := logging.GetLoggerFromProfile("system")
	adapter := New(Config{DaemonTCP: "127.0.0.1:1"}, logger)
	var out bytes.Buffer
	adapter.WithStdio(strings.NewReader(input), &out)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := adapter.Run(ctx); err != nil {
		t.Fatalf("Adapter.Run failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 response lines (-32700 parse error + ping result), got %d:\n%s", len(lines), out.String())
	}

	var resp1 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &resp1); err != nil {
		t.Fatalf("line 1 invalid JSON: %v (%s)", err, lines[0])
	}
	idVal, hasID := resp1["id"]
	if !hasID || idVal != nil {
		t.Fatalf("expected line 1 explicit id:null, got hasID=%v val=%v (raw=%s)", hasID, idVal, lines[0])
	}
	errObj, ok := resp1["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected line 1 error object, got %v", resp1)
	}
	if code, ok := errObj["code"].(float64); !ok || int(code) != mcp.ParseError {
		t.Fatalf("expected line 1 error code %d, got %v", mcp.ParseError, errObj["code"])
	}

	var resp2 map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &resp2); err != nil {
		t.Fatalf("line 2 invalid JSON: %v (%s)", err, lines[1])
	}
	if resp2["error"] != nil {
		t.Fatalf("expected ping to succeed after parse error, got error: %v", resp2["error"])
	}
	if id, ok := resp2["id"].(float64); !ok || int(id) != 10 {
		t.Fatalf("expected line 2 id=10, got %v", resp2["id"])
	}
}
