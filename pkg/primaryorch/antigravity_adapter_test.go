package primaryorch

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveAdapter_Antigravity(t *testing.T) {
	t.Parallel()
	b := Binding{
		Adapter: AdapterAntigravity,
		AgentID: "peer-agent-1",
	}
	ad, err := ResolveAdapter(b)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ad.Name() != AdapterAntigravity {
		t.Fatalf("ad.Name() = %q, want %q", ad.Name(), AdapterAntigravity)
	}
	if _, ok := ad.(AntigravityAdapter); !ok {
		t.Fatalf("expected AntigravityAdapter, got %T", ad)
	}
}

func setAntigravityTestEnv(t *testing.T, lsAddr, csrf, convID string) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", lsAddr)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", csrf)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", convID)
	t.Setenv("AGY_CONVERSATION_ID", "")
	t.Setenv("ANTIGRAVITY_PID", "")
}

func writeMockAgentAPIScript(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.WriteFile(path, []byte(content), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
}

func assertLogContainsAll(t *testing.T, logPath string, wants ...string) {
	t.Helper()
	rawLog, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read mock log: %v", err)
	}
	logStr := string(rawLog)
	for _, want := range wants {
		if !strings.Contains(logStr, want) {
			t.Errorf("mock log missing %q:\n%s", want, logStr)
		}
	}
}

func TestAntigravityAdapter_WakeSuccess(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "mock_agentapi.log")
	setAntigravityTestEnv(t, "", "", "")

	mockScript := filepath.Join(root, "mock_agentapi.sh")
	scriptContent := "#!/bin/sh\n" +
		"echo \"ARGS: $@\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_LS_ADDRESS=$ANTIGRAVITY_LS_ADDRESS\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_CSRF_TOKEN=$ANTIGRAVITY_CSRF_TOKEN\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_CONVERSATION_ID=$ANTIGRAVITY_CONVERSATION_ID\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_PID=$ANTIGRAVITY_PID\" >> \"" + logPath + "\"\n" +
		"echo '{\"status\": \"ok\"}'\n"
	writeMockAgentAPIScript(t, mockScript, scriptContent)

	b := Binding{
		AgentID:        "peer-agent-1",
		Adapter:        AdapterAntigravity,
		LSAddress:      "127.0.0.1:51753",
		CSRFToken:      "csrf-token-12345",
		ConversationID: "conv-1111-2222",
		PID:            4242,
	}

	adapter := AntigravityAdapter{AgentAPIBin: mockScript}
	req := WakeRequest{
		TaskID:  "ATK-100",
		Persona: "coder",
		Message: "please continue working on task",
	}

	res, err := adapter.Wake(context.Background(), root, b, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.AgentID != "peer-agent-1" || res.Adapter != AdapterAntigravity || res.DeliveredTo != "antigravity:conv-1111-2222" {
		t.Errorf("unexpected result: %+v", res)
	}

	assertLogContainsAll(t, logPath,
		"ARGS: send-message conv-1111-2222 please continue working on task",
		"ANTIGRAVITY_LS_ADDRESS=127.0.0.1:51753",
		"ANTIGRAVITY_CSRF_TOKEN=csrf-token-12345",
		"ANTIGRAVITY_CONVERSATION_ID=conv-1111-2222",
		"ANTIGRAVITY_PID=4242",
	)
}

func TestAntigravityAdapter_EnvironmentPrecedence(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "mock_env.log")

	mockScript := filepath.Join(root, "mock_env.sh")
	scriptContent := "#!/bin/sh\n" +
		"echo \"ANTIGRAVITY_LS_ADDRESS=$ANTIGRAVITY_LS_ADDRESS\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_CSRF_TOKEN=$ANTIGRAVITY_CSRF_TOKEN\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_CONVERSATION_ID=$ANTIGRAVITY_CONVERSATION_ID\" >> \"" + logPath + "\"\n"
	writeMockAgentAPIScript(t, mockScript, scriptContent)

	setAntigravityTestEnv(t, "env-host:9999", "env-csrf-token-xyz", "env-conv-999")

	b := Binding{
		AgentID:        "peer-agent-1",
		Adapter:        AdapterAntigravity,
		LSAddress:      "binding-host:1111",
		CSRFToken:      "binding-csrf-token",
		ConversationID: "binding-conv-111",
	}

	if _, err := (AntigravityAdapter{AgentAPIBin: mockScript}).Wake(context.Background(), root, b, WakeRequest{Message: "test"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertLogContainsAll(t, logPath,
		"ANTIGRAVITY_LS_ADDRESS=env-host:9999",
		"ANTIGRAVITY_CSRF_TOKEN=env-csrf-token-xyz",
		"ANTIGRAVITY_CONVERSATION_ID=env-conv-999",
	)
}

func TestAntigravityAdapter_PeerSeatsFallback(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "mock_peer.log")

	mockScript := filepath.Join(root, "mock_peer.sh")
	scriptContent := "#!/bin/sh\n" +
		"echo \"ARGS: $@\" >> \"" + logPath + "\"\n" +
		"echo \"ANTIGRAVITY_PID=$ANTIGRAVITY_PID\" >> \"" + logPath + "\"\n"
	writeMockAgentAPIScript(t, mockScript, scriptContent)
	setAntigravityTestEnv(t, "127.0.0.1:51753", "csrf-val", "")

	peerSeatsDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, paths.MeshStateSubdir)
	if err := fileutil.MkdirAll(peerSeatsDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	seatsData := map[string]any{
		"schema_version": "1",
		"seats": map[string]any{
			"peer-agent-1": map[string]any{
				"pid":          9876,
				"conversation": "conv-from-peer-seats",
				"wake":         "mcp",
			},
		},
	}
	rawSeats, err := json.Marshal(seatsData)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(paths.PeerSeatsPath(root), rawSeats, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	res, err := (AntigravityAdapter{AgentAPIBin: mockScript}).Wake(context.Background(), root, Binding{
		AgentID: "peer-agent-1",
		Adapter: AdapterAntigravity,
	}, WakeRequest{Message: "hello"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.DeliveredTo != "antigravity:conv-from-peer-seats" {
		t.Errorf("DeliveredTo = %q, want antigravity:conv-from-peer-seats", res.DeliveredTo)
	}

	assertLogContainsAll(t, logPath,
		"ARGS: send-message conv-from-peer-seats hello",
		"ANTIGRAVITY_PID=9876",
	)
}

func TestAntigravityAdapter_MissingCredentials(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		lsAddr  string
		csrf    string
		convID  string
		wantErr string
	}{
		{name: "missing_ls_address", lsAddr: "", csrf: "some-csrf", convID: "some-conv", wantErr: "missing LS address"},
		{name: "missing_csrf_token", lsAddr: "localhost:51753", csrf: "", convID: "some-conv", wantErr: "missing CSRF token"},
		{name: "missing_conversation_id", lsAddr: "localhost:51753", csrf: "some-csrf", convID: "", wantErr: "missing conversation ID"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setAntigravityTestEnv(t, tc.lsAddr, tc.csrf, tc.convID)
			adapter := AntigravityAdapter{AgentAPIBin: "/bin/echo"}
			_, err := adapter.Wake(context.Background(), root, Binding{AgentID: "p1"}, WakeRequest{Message: "test"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestAntigravityAdapter_MissingAgentAPI(t *testing.T) {
	root := t.TempDir()
	setAntigravityTestEnv(t, "localhost:51753", "csrf-token", "conv-id")
	t.Setenv("AGENTAPI", "/nonexistent/path/to/agentapi_binary_xyz")
	t.Setenv("ANTIGRAVITY_AGENTAPI_EXE", "/nonexistent/path/to/agy_binary_xyz")
	t.Setenv("PATH", t.TempDir()) // empty PATH
	t.Setenv("HOME", t.TempDir()) // empty HOME without .gemini

	adapter := AntigravityAdapter{}
	_, err := adapter.Wake(context.Background(), root, Binding{AgentID: "p1"}, WakeRequest{Message: "test"})
	if err == nil || !strings.Contains(err.Error(), "agentapi executable not found") {
		t.Fatalf("expected agentapi executable not found error, got: %v", err)
	}
}

func TestAntigravityAdapter_AgentAPIError(t *testing.T) {
	root := t.TempDir()

	mockScript := filepath.Join(root, "mock_err.sh")
	scriptContent := "#!/bin/sh\n" +
		"echo 'rpc error: code = Unauthenticated desc = unauthenticated: missing CSRF token' >&2\n" +
		"exit 1\n"
	writeMockAgentAPIScript(t, mockScript, scriptContent)

	b := Binding{
		AgentID:        "peer-agent-1",
		Adapter:        AdapterAntigravity,
		LSAddress:      "127.0.0.1:51753",
		CSRFToken:      "csrf-val",
		ConversationID: "conv-val",
	}

	_, err := (AntigravityAdapter{AgentAPIBin: mockScript}).Wake(context.Background(), root, b, WakeRequest{Message: "test"})
	if err == nil || !strings.Contains(err.Error(), "unauthenticated: missing CSRF token") {
		t.Fatalf("expected unauthenticated error wrapped, got: %v", err)
	}
}

func TestAntigravityAdapter_AgyCLIFlags(t *testing.T) {
	setAntigravityTestEnv(t, "", "", "")
	root := t.TempDir()
	logPath := filepath.Join(root, "agy_args.log")

	mockAgy := filepath.Join(root, "agy")
	scriptContent := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\necho '{\"ok\":true}'\n", logPath)
	writeMockAgentAPIScript(t, mockAgy, scriptContent)

	b := Binding{
		AgentID:        "peer-agent-1",
		Adapter:        AdapterAntigravity,
		LSAddress:      "127.0.0.1:51753",
		CSRFToken:      "csrf-val",
		ConversationID: "conv-agy-123",
	}

	res, err := (AntigravityAdapter{AgentAPIBin: mockAgy}).Wake(context.Background(), root, b, WakeRequest{Message: "hello agy"})
	if err != nil {
		t.Fatalf("expected agy wake to succeed, got: %v", err)
	}
	if res.DeliveredTo != "antigravity:conv-agy-123" {
		t.Fatalf("unexpected DeliveredTo: %s", res.DeliveredTo)
	}

	gotBytes, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read agy args log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(gotBytes)), "\n")
	want := []string{"--conversation", "conv-agy-123", "--print", "hello agy"}
	if len(lines) != len(want) {
		t.Fatalf("args mismatch: got %v, want %v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("arg[%d]: got %q, want %q", i, lines[i], want[i])
		}
	}
}
