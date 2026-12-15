package steer

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/events"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func setupSteerFeedRoot(t *testing.T, feedID string) (string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

	cfg := datacell.DefaultAgentChatChannelConfig()
	cfg.Enabled = true
	cfg.FeedID = feedID
	cfg.DeliveryMode = datacell.DeliveryModeNotify
	if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
		t.Fatalf("write agent chat channel config: %v", err)
	}
	return root, datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
}

func TestSteerCmd_HelpDiscoverability_StaticFloor(t *testing.T) {
	cmd := NewSteerCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer --help failed: %v", err)
	}
	helpText := buf.String()
	for _, flagName := range []string{"--dry-run", "--format", "--message", "--to-agent-id", "--agent-id", "--no-wake"} {
		if !strings.Contains(helpText, flagName) {
			t.Errorf("expected help output to advertise %s, got:\n%s", flagName, helpText)
		}
	}
}

func TestSteerCmd_ASTAuditor_ZeroHighMediumViolations(t *testing.T) {
	auditor := qa.NewASTAuditor()
	files := []string{
		"steer.go",
		"steer_route.go",
		filepath.Join("..", "..", "..", "pkg", "steer", "audit.go"),
	}
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		if err != nil {
			t.Fatalf("ASTAuditor.AuditFile(%s) error: %v", f, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(strings.TrimSpace(v.Severity))
			if sev == "high" || sev == "medium" || sev == "error" || sev == "critical" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}

func TestSteerCmd_DryRun_ImmutabilityAndPreview_CRIT(t *testing.T) {
	root, eventsPath := setupSteerFeedRoot(t, "feed-dryrun-001")
	initialContent := "{\"event_id\":\"AFE-seed\",\"message\":\"seed\"}\n"
	if err := fileutil.EnsureDir(filepath.Dir(eventsPath)); err != nil {
		t.Fatalf("ensure events dir: %v", err)
	}
	if err := fileutil.WriteFileAtomic(eventsPath, []byte(initialContent), 0o600); err != nil {
		t.Fatalf("seed events file: %v", err)
	}

	bus := events.GetDefaultBus()
	dispatched := false
	bus.Subscribe(steerpkg.EventSteeringApplied, func(ctx context.Context, topic string, payload any) error {
		dispatched = true
		return nil
	})

	cmd := NewSteerCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"prioritize security checks",
		"--to-agent-id", "seat-worker-1",
		"--agent-id", "seat-tpm",
		"--dry-run",
		"-f", "json",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer --dry-run --json failed: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr, got: %q", stderr.String())
	}

	var parsed SteerExecutionResult
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid dry-run json: %v\nraw:\n%s", err, stdout.String())
	}
	if !parsed.DryRun {
		t.Fatalf("expected dry_run=true")
	}
	if parsed.FeedRoute.EventType != agentfeed.FeedEventTypeSteering {
		t.Fatalf("expected event_type=steering, got %q", parsed.FeedRoute.EventType)
	}
	if parsed.FeedRoute.ToAgentID != "seat-worker-1" || parsed.FeedRoute.AgentID != "seat-tpm" {
		t.Fatalf("unexpected feed preview targeting: %+v", parsed.FeedRoute)
	}
	if parsed.FeedRoute.Message == "" {
		t.Fatalf("expected intended feed message in dry-run preview")
	}

	cmdText := NewSteerCmd()
	var textOut bytes.Buffer
	cmdText.SetOut(&textOut)
	cmdText.SetErr(&textOut)
	cmdText.SetArgs([]string{"wake worker now", "--to-agent-id", "seat-worker-2", "--dry-run"})
	if err := cmdText.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer --dry-run text failed: %v", err)
	}
	out := textOut.String()
	for _, want := range []string{"Intended Feed Event:", "agent_id:", "message:", "channel:", "No files or chat streams were mutated."} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in dry-run text, got:\n%s", want, out)
		}
	}

	afterBytes, err := fileutil.ReadFile(eventsPath)
	if err != nil {
		t.Fatalf("read events file after dry-run: %v", err)
	}
	if string(afterBytes) != initialContent {
		t.Fatalf("dry-run mutated chat plane! before=%q after=%q", initialContent, string(afterBytes))
	}
	if _, err := fileutil.Stat(steerpkg.AuditLogPath(root)); !fileutil.IsNotExist(err) {
		t.Fatalf("dry-run must not create audit log, stat err=%v", err)
	}
	statePath := filepath.Join(root, ".zqk", "steer", "state.json")
	if _, err := fileutil.Stat(statePath); !fileutil.IsNotExist(err) {
		t.Fatalf("dry-run must not create steer state file, stat err=%v", err)
	}
	if dispatched {
		t.Fatalf("dry-run must not dispatch steering.applied event")
	}
}

func TestSteerCmd_LiveFeedRoutingAndAuditReceipt(t *testing.T) {
	root, eventsPath := setupSteerFeedRoot(t, "feed-live-001")

	cmd := NewSteerCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{
		"strictly harden reliability",
		"--to-agent-id", "seat-worker-1",
		"--agent-id", "seat-tpm",
		"-f", "json",
		"--no-wake",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("live steer --json failed: %v", err)
	}

	var res SteerExecutionResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid live steer json: %v\nraw:\n%s", err, out.String())
	}
	if res.Receipt.ReceiptID == "" || res.FeedRoute.EventID == "" {
		t.Fatalf("expected feed + audit receipt, got receipt=%+v route=%+v", res.Receipt, res.FeedRoute)
	}
	if res.FeedRoute.ToAgentID != "seat-worker-1" {
		t.Fatalf("unexpected route targeting: %+v", res.FeedRoute)
	}

	cmdSecond := NewSteerCmd()
	var secondOut bytes.Buffer
	cmdSecond.SetOut(&secondOut)
	cmdSecond.SetErr(&secondOut)
	cmdSecond.SetArgs([]string{"wake", "up", "and", "verify", "tests", "--to-agent-id", "seat-worker-2", "--no-wake"})
	if err := cmdSecond.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("live steer second failed: %v", err)
	}
	if !strings.Contains(secondOut.String(), "Feed Receipt:") || !strings.Contains(secondOut.String(), "Audit Receipt:") {
		t.Fatalf("expected feed and audit receipt lines in text output, got:\n%s", secondOut.String())
	}

	receipts, err := steerpkg.ReadAuditReceipts(root)
	if err != nil {
		t.Fatalf("ReadAuditReceipts failed: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("expected 2 persisted audit receipts, got %d", len(receipts))
	}
	if receipts[1].Intent != "wake up and verify tests" {
		t.Fatalf("unexpected second receipt intent: %+v", receipts[1])
	}

	feedBytes, err := fileutil.ReadFile(eventsPath)
	if err != nil {
		t.Fatalf("read feed events: %v", err)
	}
	if !strings.Contains(string(feedBytes), receipts[0].FeedEventID) || !strings.Contains(string(feedBytes), receipts[1].FeedEventID) {
		t.Fatalf("expected both steered events in feed JSONL:\n%s", string(feedBytes))
	}
}

func TestSteerCmd_NegativeAdversarialBoundaries(t *testing.T) {
	isolateSteerTestRoot(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"blank intent", []string{"   "}, "cannot be blank"},
		{"invalid target traversal", []string{"prioritize security", "--to-agent-id", "../root"}, "invalid --to-agent-id"},
		{"reserved target kernel", []string{"prioritize security", "--to-agent-id", "kernel"}, "reserved"},
		{"directed steer on disabled feed", []string{"prioritize security", "--to-agent-id", "seat-worker-1"}, "disabled"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewSteerCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got: %v", tc.want, err)
			}
		})
	}
}
