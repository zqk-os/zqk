package steer

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubSteerWakeAdapter struct {
	mu       sync.Mutex
	requests []agentfeed.PeerWakeRequest
}

func (s *stubSteerWakeAdapter) Wake(_ context.Context, req agentfeed.PeerWakeRequest) (agentfeed.PeerWakeAdapterResult, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	return agentfeed.PeerWakeAdapterResult{
		Endpoint:  "stub://peer-wake",
		Transport: "stub_test",
		Live:      true,
		Output:    "ok",
	}, nil
}

func setupEnabledFeedRoot(t *testing.T, deliveryMode string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

	cfg := datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  deliveryMode,
		FeedID:        "AGF-STEER-TEST-001",
	}
	if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
		t.Fatalf("write agent chat channel config: %v", err)
	}
	return root
}

func TestSteerDryRun_NoFeedMutation(t *testing.T) {
	root := setupEnabledFeedRoot(t, datacell.DeliveryModeNotify)
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(root)
	statePath := filepath.Join(root, paths.ProjectDataDir, "steer", "state.json")

	// 1. JSON dry-run via --message and --to-agent-id
	cmd := NewSteerCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"--dry-run",
		"--to-agent-id", "peer-agent-01",
		"--agent-id", "tpm-seat",
		"--message", "prioritize security urgently",
		"-f", "json",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("dry-run json failed: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr, got: %q", stderr.String())
	}

	var res SteerExecutionResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal dry-run json: %v\nraw:\n%s", err, stdout.String())
	}
	if !res.DryRun {
		t.Fatalf("expected dry_run=true")
	}
	if res.Receipt.Mutated || res.Receipt.AuditMode != "dry_run_preview" {
		t.Fatalf("unexpected dry-run receipt: %+v", res.Receipt)
	}
	if res.Intent.RawText != "prioritize security urgently" {
		t.Fatalf("unexpected intent raw_text: %q", res.Intent.RawText)
	}
	if !res.FeedRoute.FeedEnabled || !res.FeedRoute.WillAppend || !res.FeedRoute.WillWake {
		t.Fatalf("expected feed route preview active with append & wake: %+v", res.FeedRoute)
	}
	if res.FeedRoute.ToAgentID != "peer-agent-01" || res.FeedRoute.AgentID != "tpm-seat" {
		t.Fatalf("unexpected feed route identities: %+v", res.FeedRoute)
	}

	// Verify ZERO mutations to agent_chat_channel.jsonl or steer/state.json
	if _, err := fileutil.Stat(eventsPath); !fileutil.IsNotExist(err) {
		t.Fatalf("dry-run must not create agent_chat_channel.jsonl, stat err=%v", err)
	}
	if _, err := fileutil.Stat(statePath); !fileutil.IsNotExist(err) {
		t.Fatalf("dry-run must not create steer/state.json, stat err=%v", err)
	}

	// 2. Multi-word positional args dry-run in text mode
	cmdText := NewSteerCmd()
	var textOut bytes.Buffer
	cmdText.SetOut(&textOut)
	cmdText.SetErr(&textOut)
	cmdText.SetArgs([]string{"prioritize", "security", "urgently", "--dry-run"})
	if err := cmdText.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("multi-word positional dry-run failed: %v", err)
	}
	if !strings.Contains(textOut.String(), "Intended Feed Event:") || !strings.Contains(textOut.String(), "Audit Preview:") {
		t.Fatalf("expected Intended Feed Event and Audit Preview in dry-run text output, got:\n%s", textOut.String())
	}
	if _, err := fileutil.Stat(eventsPath); !fileutil.IsNotExist(err) {
		t.Fatalf("positional dry-run must not create agent_chat_channel.jsonl, stat err=%v", err)
	}
}

func TestSteerLive_RoutesFeedWakeAndAuditReceipt(t *testing.T) {
	root := setupEnabledFeedRoot(t, datacell.DeliveryModeNotify)
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(root)

	prevAdapter := agentfeed.CurrentPeerWakeAdapter()
	stub := &stubSteerWakeAdapter{}
	agentfeed.SetPeerWakeAdapter(stub)
	t.Cleanup(func() {
		agentfeed.SetPeerWakeAdapter(prevAdapter)
	})

	// 1. Live execution with --to-agent-id and -f json
	cmd := NewSteerCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"--to-agent-id", "peer-agent-01",
		"--agent-id", "tpm-seat",
		"--message", "strictly harden reliability and tests",
		"-f", "json",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("live steer json failed: %v", err)
	}

	var res SteerExecutionResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal live steer json: %v\nraw:\n%s", err, stdout.String())
	}
	if res.DryRun {
		t.Fatalf("expected dry_run=false")
	}
	if !res.Receipt.Mutated || res.Receipt.AuditMode != "feed_and_vector" {
		t.Fatalf("unexpected live receipt: %+v", res.Receipt)
	}
	if !strings.HasPrefix(res.Receipt.EventID, "AFE-") || !strings.HasPrefix(res.Receipt.ReceiptID, "STR-") {
		t.Fatalf("expected AFE-* feed event and STR-* audit receipt ids, got: %+v", res.Receipt)
	}
	if !res.FeedRoute.WakeAttempted || !res.FeedRoute.WakeLive || res.FeedRoute.WakeTransport != "stub_test" {
		t.Fatalf("expected stub wake delivery receipt, got: %+v", res.FeedRoute)
	}

	stub.mu.Lock()
	reqCount := len(stub.requests)
	stub.mu.Unlock()
	if reqCount != 1 {
		t.Fatalf("expected 1 wake request, got %d", reqCount)
	}

	rawJSONL, err := fileutil.ReadFile(eventsPath)
	if err != nil {
		t.Fatalf("expected agent_chat_channel.jsonl to be written: %v", err)
	}
	if !strings.Contains(string(rawJSONL), res.Receipt.EventID) || !strings.Contains(string(rawJSONL), "strictly harden reliability and tests") {
		t.Fatalf("expected appended steering event in JSONL, got:\n%s", string(rawJSONL))
	}

	// 2. Live execution with --no-wake in text mode
	cmdNoWake := NewSteerCmd()
	var textOut bytes.Buffer
	cmdNoWake.SetOut(&textOut)
	cmdNoWake.SetErr(&textOut)
	cmdNoWake.SetArgs([]string{"--no-wake", "--message", "boost speed"})
	if err := cmdNoWake.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("live steer --no-wake failed: %v", err)
	}
	if !strings.Contains(textOut.String(), "Feed Receipt:") || !strings.Contains(textOut.String(), "Audit Receipt:") {
		t.Fatalf("expected Feed Receipt and Audit Receipt in text output, got:\n%s", textOut.String())
	}

	stub.mu.Lock()
	afterNoWakeCount := len(stub.requests)
	stub.mu.Unlock()
	if afterNoWakeCount != 1 {
		t.Fatalf("expected --no-wake to skip peer wake, wake count=%d", afterNoWakeCount)
	}
}

func TestSteer_AdversarialInputAndTargetBoundaries(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantError string
	}{
		{
			name:      "blank --message flag",
			args:      []string{"--message", "   "},
			wantError: "cannot be blank",
		},
		{
			name:      "both positional and --message",
			args:      []string{"prioritize security", "--message", "boost speed"},
			wantError: "not both",
		},
		{
			name:      "reserved caller agent-id kernel",
			args:      []string{"--agent-id", "kernel", "prioritize security"},
			wantError: "reserved",
		},
		{
			name:      "reserved caller agent-id operator",
			args:      []string{"--agent-id", "operator", "prioritize security"},
			wantError: "reserved",
		},
		{
			name:      "blank --to-agent-id",
			args:      []string{"--to-agent-id", "   ", "prioritize security"},
			wantError: "cannot be blank",
		},
		{
			name:      "path traversal --to-agent-id",
			args:      []string{"--to-agent-id", "../escape", "prioritize security"},
			wantError: "prohibited",
		},
		{
			name:      "whitespace in --to-agent-id",
			args:      []string{"--to-agent-id", "peer agent", "prioritize security"},
			wantError: "prohibited",
		},
		{
			name:      "reserved target --to-agent-id kernel",
			args:      []string{"--to-agent-id", "kernel", "prioritize security"},
			wantError: "reserved kernel",
		},
		{
			name:      "to-agent-id without intent",
			args:      []string{"--to-agent-id", "peer-agent-01"},
			wantError: "steering intent is required",
		},
		{
			name:      "directed live steer with feed disabled fails closed",
			args:      []string{"--to-agent-id", "peer-agent-01", "prioritize security"},
			wantError: "agent chat feed is disabled",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolateSteerTestRoot(t)
			cmd := NewSteerCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)

			err := cmd.ExecuteContext(context.Background())
			if err == nil {
				t.Fatalf("expected error containing %q, got nil (output: %s)", tc.wantError, buf.String())
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantError, err)
			}
		})
	}
}
