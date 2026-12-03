package primaryorch

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveAdapter_ClaudeCode(t *testing.T) {
	t.Parallel()
	ad, err := ResolveAdapter(Binding{Adapter: AdapterClaudeCode})
	if err != nil {
		t.Fatalf("ResolveAdapter(%q) error = %v", AdapterClaudeCode, err)
	}
	if ad.Name() != AdapterClaudeCode {
		t.Fatalf("ad.Name() = %q, want %q", ad.Name(), AdapterClaudeCode)
	}
	if _, ok := ad.(ClaudeCodeAdapter); !ok {
		t.Fatalf("expected ClaudeCodeAdapter, got %T", ad)
	}
}

func TestBindingJSON_ClaudeCodeFieldsBackwardCompat(t *testing.T) {
	t.Parallel()

	// Empty Claude Code fields must be omitted for backward compatibility.
	minimal := Binding{
		SchemaVersion: SchemaVersion,
		AgentID:       "peer-tpm-01",
		Adapter:       AdapterAgentChat,
	}
	rawMinimal, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("marshal minimal: %v", err)
	}
	for _, field := range []string{"session_id", "dispatch_mode", "claude_binary"} {
		if strings.Contains(string(rawMinimal), field) {
			t.Errorf("minimal binding JSON unexpectedly contains %q: %s", field, rawMinimal)
		}
	}

	// Populated Claude Code fields round-trip cleanly through WriteBinding/LoadBinding.
	root := t.TempDir()
	want := Binding{
		SchemaVersion: SchemaVersion,
		AgentID:       "claude-tpm-01",
		Adapter:       AdapterClaudeCode,
		SessionID:     "sess-abc-123",
		DispatchMode:  ClaudeDispatchModeHeadless,
		ClaudeBinary:  "/usr/local/bin/claude",
	}
	if err := WriteBinding(root, want); err != nil {
		t.Fatalf("WriteBinding: %v", err)
	}
	got, err := LoadBinding(root)
	if err != nil {
		t.Fatalf("LoadBinding: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestClaudeCodeAdapter_DefaultAgentFeedMode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if err := WriteBinding(root, Binding{
		SchemaVersion: SchemaVersion,
		AgentID:       "claude-tpm-01",
		Adapter:       AdapterClaudeCode,
		SessionID:     "sess-feed-42",
	}); err != nil {
		t.Fatalf("WriteBinding: %v", err)
	}

	res, err := WakePrimary(context.Background(), root, WakeRequest{
		TaskID:  "ATK-1404",
		Persona: PersonaTPM,
		Message: "resume priority plan check",
	})
	if err != nil {
		t.Fatalf("WakePrimary error = %v", err)
	}
	if res.AgentID != "claude-tpm-01" {
		t.Errorf("res.AgentID = %q, want %q", res.AgentID, "claude-tpm-01")
	}
	if res.Adapter != AdapterClaudeCode {
		t.Errorf("res.Adapter = %q, want %q", res.Adapter, AdapterClaudeCode)
	}
	if !strings.HasPrefix(res.DeliveredTo, claudeDeliveredAgentFeedPrefix) {
		t.Fatalf("res.DeliveredTo = %q, want prefix %q", res.DeliveredTo, claudeDeliveredAgentFeedPrefix)
	}

	eventPath := strings.TrimPrefix(res.DeliveredTo, claudeDeliveredAgentFeedPrefix)
	raw, err := fileutil.ReadFile(eventPath)
	if err != nil {
		t.Fatalf("read feed events file %s: %v", eventPath, err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 feed event line, got %d: %s", len(lines), string(raw))
	}

	var ev map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatalf("unmarshal feed event: %v", err)
	}
	if got := ev[objects.FieldKeyEventType]; got != claudeFeedEventTypeWake {
		t.Errorf("event_type = %v, want %q", got, claudeFeedEventTypeWake)
	}
	if got := ev[claudeFeedFieldToAgent]; got != "claude-tpm-01" {
		t.Errorf("to_agent_id = %v, want %q", got, "claude-tpm-01")
	}
	if got := ev[claudeFeedFieldSender]; got != wakeEventSender {
		t.Errorf("sender = %v, want %q", got, wakeEventSender)
	}
	if got := ev[objects.FieldKeySessionID]; got != "sess-feed-42" {
		t.Errorf("session_id = %v, want %q", got, "sess-feed-42")
	}
	if got, _ := ev[claudeFeedFieldEventID].(string); !strings.HasPrefix(got, "AFE-") {
		t.Errorf("event_id = %q, want AFE- prefix", got)
	}
	if got, _ := ev[claudeFeedFieldMessage].(string); !strings.Contains(got, "resume priority plan check") {
		t.Errorf("message = %q, want to contain wake prompt", got)
	}
}

func TestClaudeCodeAdapter_HeadlessWithSessionID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var gotRoot, gotBin string
	var gotArgs []string
	adapter := ClaudeCodeAdapter{
		Runner: func(_ context.Context, projectRoot, binary string, args []string) ([]byte, error) {
			gotRoot = projectRoot
			gotBin = binary
			gotArgs = append([]string(nil), args...)
			return []byte("ok"), nil
		},
	}

	b := Binding{
		AgentID:      "claude-tpm-01",
		Adapter:      AdapterClaudeCode,
		DispatchMode: ClaudeDispatchModeHeadless,
		SessionID:    "sess-xyz-789",
		ClaudeBinary: "/custom/claude",
	}
	res, err := adapter.Wake(context.Background(), root, b, WakeRequest{
		Message: "check blocked BLIs",
	})
	if err != nil {
		t.Fatalf("Wake error = %v", err)
	}

	wantArgs := []string{"-p", "--resume", "sess-xyz-789", "check blocked BLIs"}
	if gotRoot != root {
		t.Errorf("projectRoot = %q, want %q", gotRoot, root)
	}
	if gotBin != "/custom/claude" {
		t.Errorf("binary = %q, want %q", gotBin, "/custom/claude")
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args = %#v, want %#v", gotArgs, wantArgs)
	}
	if res.AgentID != "claude-tpm-01" || res.Adapter != AdapterClaudeCode {
		t.Errorf("unexpected result metadata: %+v", res)
	}
	if res.DeliveredTo != "claude_code:headless:resume:sess-xyz-789" {
		t.Errorf("DeliveredTo = %q, want %q", res.DeliveredTo, "claude_code:headless:resume:sess-xyz-789")
	}
}

func TestClaudeCodeAdapter_HeadlessWithoutSessionID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var gotRoot, gotBin string
	var gotArgs []string
	adapter := ClaudeCodeAdapter{
		Runner: func(_ context.Context, projectRoot, binary string, args []string) ([]byte, error) {
			gotRoot = projectRoot
			gotBin = binary
			gotArgs = append([]string(nil), args...)
			return []byte("continued"), nil
		},
	}

	b := Binding{
		AgentID:      "claude-tpm-01",
		Adapter:      AdapterClaudeCode,
		DispatchMode: ClaudeDispatchModeHeadless,
	}
	res, err := adapter.Wake(context.Background(), root, b, WakeRequest{
		Message: "continue autonomous loop",
	})
	if err != nil {
		t.Fatalf("Wake error = %v", err)
	}

	wantArgs := []string{"--continue", "-p", "continue autonomous loop"}
	if gotRoot != root {
		t.Errorf("projectRoot = %q, want %q", gotRoot, root)
	}
	if gotBin != DefaultClaudeBinary {
		t.Errorf("binary = %q, want %q", gotBin, DefaultClaudeBinary)
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args = %#v, want %#v", gotArgs, wantArgs)
	}
	if res.DeliveredTo != claudeDeliveredContinueTarget {
		t.Errorf("DeliveredTo = %q, want %q", res.DeliveredTo, claudeDeliveredContinueTarget)
	}
}

func TestClaudeCodeAdapter_InvalidDispatchModeFailsClosed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	runnerCalled := false
	adapter := ClaudeCodeAdapter{
		Runner: func(_ context.Context, _, _ string, _ []string) ([]byte, error) {
			runnerCalled = true
			return nil, nil
		},
	}

	_, err := adapter.Wake(context.Background(), root, Binding{
		AgentID:      "claude-tpm-01",
		Adapter:      AdapterClaudeCode,
		DispatchMode: "telepathy",
	}, WakeRequest{Message: "wake"})
	if err == nil {
		t.Fatal("expected error for invalid dispatch_mode, got nil")
	}
	if !strings.Contains(err.Error(), "invalid dispatch_mode") {
		t.Errorf("error = %q, want to mention invalid dispatch_mode", err.Error())
	}
	if runnerCalled {
		t.Error("runner should not be invoked for invalid dispatch_mode")
	}
}

func TestClaudeCodeAdapter_HeadlessRunnerErrorPropagates(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	sentinel := errors.New("exit status 1")
	adapter := ClaudeCodeAdapter{
		Runner: func(_ context.Context, _, _ string, _ []string) ([]byte, error) {
			return []byte("session not found"), sentinel
		},
	}

	_, err := adapter.Wake(context.Background(), root, Binding{
		AgentID:      "claude-tpm-01",
		Adapter:      AdapterClaudeCode,
		DispatchMode: ClaudeDispatchModeHeadless,
		SessionID:    "sess-missing",
	}, WakeRequest{Message: "wake"})
	if err == nil {
		t.Fatal("expected runner error, got nil")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("expected errors.Is(err, sentinel), got %v", err)
	}
	if !strings.Contains(err.Error(), "session not found") {
		t.Errorf("expected stderr output in error message, got %q", err.Error())
	}
}

func TestClaudeCodeAdapter_DefaultRunnerExecutesBinaryInProjectRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	outFile := filepath.Join(root, "args.txt")
	script := filepath.Join(root, "fake-claude.sh")
	body := "#!/bin/sh\npwd > \"" + outFile + "\"\nprintf '%s\\n' \"$@\" >> \"" + outFile + "\"\n"
	if err := fileutil.WriteFile(script, []byte(body), paths.DirPerm755); err != nil {
		t.Fatalf("write fake claude script: %v", err)
	}

	res, err := (ClaudeCodeAdapter{}).Wake(context.Background(), root, Binding{
		AgentID:      "claude-tpm-01",
		Adapter:      AdapterClaudeCode,
		DispatchMode: ClaudeDispatchModeHeadless,
		SessionID:    "sess-exec-1",
		ClaudeBinary: script,
	}, WakeRequest{Message: "hello headless"})
	if err != nil {
		t.Fatalf("Wake with default runner error = %v", err)
	}
	if res.DeliveredTo != "claude_code:headless:resume:sess-exec-1" {
		t.Fatalf("DeliveredTo = %q", res.DeliveredTo)
	}

	raw, err := fileutil.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read args.txt: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines (pwd + 4 args), got %d: %q", len(lines), string(raw))
	}
	if !reflect.DeepEqual(lines[1:], []string{"-p", "--resume", "sess-exec-1", "hello headless"}) {
		t.Errorf("recorded args = %#v", lines[1:])
	}
}
