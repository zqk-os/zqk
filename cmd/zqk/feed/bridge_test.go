package feed

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type testCLIEgressAdapter struct {
	ch      bridge.Channel
	mu      sync.Mutex
	sent    []bridge.EgressMessage
	failIDs map[string]error
}

func (a *testCLIEgressAdapter) Channel() bridge.Channel { return a.ch }

func (a *testCLIEgressAdapter) Send(_ stdctx.Context, msg bridge.EgressMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err, ok := a.failIDs[msg.EventID]; ok {
		return err
	}
	a.sent = append(a.sent, msg)
	return nil
}

func withIsolatedBridgeEgressRegistry(t *testing.T, reg *bridge.EgressRegistry) {
	t.Helper()
	prev := bridgeEgressRegistryProvider
	bridgeEgressRegistryProvider = func() *bridge.EgressRegistry { return reg }
	t.Cleanup(func() { bridgeEgressRegistryProvider = prev })
}

func TestNewBridgeCmd_Wiring(t *testing.T) {
	feedCmd := NewFeedCmd()
	var bridgeCmdFound bool
	for _, c := range feedCmd.Commands() {
		if c.Name() == bridgeCmdName {
			bridgeCmdFound = true
			sub := map[string]bool{}
			for _, sc := range c.Commands() {
				sub[sc.Name()] = true
			}
			for _, want := range []string{
				bridgeStatusCmdName,
				bridgeDLQListCmdName,
				bridgeDLQReplayCmdName,
				bridgeTestWebhookCmdName,
				bridgeMetricsCmdName,
				bridgeRulesCmdName,
				bridgeNotifyTestCmdName,
			} {
				if !sub[want] {
					t.Fatalf("missing bridge subcommand %q (got %v)", want, sub)
				}
			}
		}
	}
	if !bridgeCmdFound {
		t.Fatal("NewFeedCmd missing bridge subcommand")
	}
}

func TestFeedBridgeStatus_JSONAndTable(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	reg := bridge.NewEgressRegistry()
	if err := reg.Register(&testCLIEgressAdapter{ch: bridge.ChannelSlack}); err != nil {
		t.Fatalf("register egress: %v", err)
	}
	withIsolatedBridgeEgressRegistry(t, reg)

	// 1. Missing default DLQ -> healthy.
	out, err := executeFeedCommand(t, root, provider, "bridge", "status", "-f", "json")
	if err != nil {
		t.Fatalf("bridge status missing DLQ err = %v (out=%s)", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal status JSON: %v (out=%s)", err, out)
	}
	if res["healthy"] != true || res["credentials_redacted"] != true || res["dlq_exists"] != false {
		t.Fatalf("unexpected healthy status: %+v", res)
	}

	// 2. Populated custom DLQ -> healthy with counts + table output.
	dlqPath := filepath.Join(root, "custom_dlq.jsonl")
	seed := []bridge.DeadLetterEntry{
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       3,
			Error:          "503",
			Message:        bridge.EgressMessage{EventID: "EVT-1", Channel: bridge.ChannelSlack, Summary: "msg1"},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelTeams,
			Attempts:       2,
			Error:          "timeout",
			Message:        bridge.EgressMessage{EventID: "EVT-2", Channel: bridge.ChannelTeams, Summary: "msg2"},
		},
	}
	if err := bridge.WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("seed DLQ: %v", err)
	}

	out, err = executeFeedCommand(t, root, provider, "bridge", "status", "--dlq-path", dlqPath, "-f", "json")
	if err != nil {
		t.Fatalf("bridge status populated err = %v", err)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal populated status JSON: %v", err)
	}
	if res["dlq_count"] != float64(2) || res["dlq_exists"] != true || res["healthy"] != true {
		t.Fatalf("unexpected populated status: %+v", res)
	}

	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "status", "--dlq-path", dlqPath, "-f", "table")
	if err != nil {
		t.Fatalf("bridge status table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}

	// 3. Corrupt DLQ -> degraded status with dlq_error.
	if err := fileutil.WriteDurableSecureFile(dlqPath, []byte("{corrupt-json\n")); err != nil {
		t.Fatalf("write corrupt DLQ: %v", err)
	}
	out, err = executeFeedCommand(t, root, provider, "bridge", "status", "--dlq-path", dlqPath, "-f", "json")
	if err != nil {
		t.Fatalf("bridge status corrupt err = %v", err)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal corrupt status JSON: %v", err)
	}
	if res["healthy"] != false || res["status"] != bridgeStatusDegraded || res["dlq_error"] == nil {
		t.Fatalf("expected degraded status on corrupt DLQ: %+v", res)
	}

	// 4. Invalid --dlq-path with NUL byte fails closed.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "status", "--dlq-path", "bad\x00path", "-f", "json"); err == nil {
		t.Fatal("expected error for NUL byte in --dlq-path")
	}
}

func TestFeedBridgeDLQList_FilterLimitRedactAndFailClosed(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	dlqPath := filepath.Join(root, "list_dlq.jsonl")
	secretBearer := "synthetic-cli-bearer-555"
	secretWebhook := "T111/B222/SYNTHETICSECRET999"
	secretMeta := "synthetic-cli-meta-444"

	seed := []bridge.DeadLetterEntry{
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       4,
			Error:          "POST https://hooks.example.com/services/" + secretWebhook + " failed: Bearer " + secretBearer,
			Message: bridge.EgressMessage{
				EventID: "EVT-S1",
				Channel: bridge.ChannelSlack,
				Summary: "first slack",
				Metadata: map[string]string{
					"api_token": secretMeta,
					"env":       "prod",
				},
			},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       4,
			Error:          "502",
			Message:        bridge.EgressMessage{EventID: "EVT-S2", Channel: bridge.ChannelSlack, Summary: "second slack"},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelTeams,
			Attempts:       3,
			Error:          "timeout",
			Message:        bridge.EgressMessage{EventID: "EVT-T1", Channel: bridge.ChannelTeams, Summary: "teams"},
		},
	}
	if err := bridge.WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("seed DLQ: %v", err)
	}

	// Filter by channel + limit, verify zero secret leakage.
	out, err := executeFeedCommand(t, root, provider, "bridge", "dlq-list", "--dlq-path", dlqPath, "--channel", "slack", "--limit", "1", "-f", "json")
	if err != nil {
		t.Fatalf("dlq-list err = %v (out=%s)", err, out)
	}
	for _, secret := range []string{secretBearer, secretWebhook, secretMeta} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in dlq-list output: %s", secret, out)
		}
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal dlq-list JSON: %v", err)
	}
	if res["total"] != float64(3) || res["returned"] != float64(1) || res["channel"] != "slack" || res["credentials_redacted"] != true {
		t.Fatalf("unexpected dlq-list response: %+v", res)
	}

	// Table format works.
	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "dlq-list", "--dlq-path", dlqPath, "-f", "table")
	if err != nil {
		t.Fatalf("dlq-list table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}

	// Negative limit fails closed.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "dlq-list", "--dlq-path", dlqPath, "--limit", "-1", "-f", "json"); err == nil {
		t.Fatal("expected error for negative --limit")
	}

	// Invalid NUL path fails closed.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "dlq-list", "--dlq-path", "bad\x00path", "-f", "json"); err == nil {
		t.Fatal("expected error for NUL --dlq-path")
	}

	// Malformed JSONL fails closed.
	corruptPath := filepath.Join(root, "corrupt_list.jsonl")
	if err := fileutil.WriteDurableSecureFile(corruptPath, []byte("{bad-json\n")); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := executeFeedCommand(t, root, provider, "bridge", "dlq-list", "--dlq-path", corruptPath, "-f", "json"); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("expected fail-closed line 1 error, got %v", err)
	}
}

func TestFeedBridgeDLQReplay_DryRunAndAtomicLiveReplay(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	dlqPath := filepath.Join(root, "replay_dlq.jsonl")
	seed := []bridge.DeadLetterEntry{
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       3,
			Error:          "503",
			Message:        bridge.EgressMessage{EventID: "EVT-PASS", Channel: bridge.ChannelSlack, Summary: "ok"},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       3,
			Error:          "503",
			Message:        bridge.EgressMessage{EventID: "EVT-FAIL", Channel: bridge.ChannelSlack, Summary: "fail"},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelTeams,
			Attempts:       2,
			Error:          "timeout",
			Message:        bridge.EgressMessage{EventID: "EVT-TEAMS", Channel: bridge.ChannelTeams, Summary: "teams"},
		},
	}
	if err := bridge.WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("seed DLQ: %v", err)
	}

	reg := bridge.NewEgressRegistry()
	slackAdapter := &testCLIEgressAdapter{
		ch: bridge.ChannelSlack,
		failIDs: map[string]error{
			"EVT-FAIL": errors.New("upstream failed with Bearer synthetic-replay-secret-777"),
		},
	}
	if err := reg.Register(slackAdapter); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	withIsolatedBridgeEgressRegistry(t, reg)

	// 1. Dry-run preview does not mutate disk or dispatch.
	out, err := executeFeedCommand(t, root, provider, "bridge", "dlq-replay", "--dlq-path", dlqPath, "--channel", "slack", "--dry-run", "-f", "json")
	if err != nil {
		t.Fatalf("dlq-replay dry-run err = %v (out=%s)", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal dry-run JSON: %v", err)
	}
	if res["dry_run"] != true || res["total"] != float64(2) || res["replayed"] != float64(0) || res["remaining"] != float64(3) {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if len(slackAdapter.sent) != 0 {
		t.Fatalf("expected 0 dispatched messages in dry-run, got %d", len(slackAdapter.sent))
	}

	// 2. Live replay atomically rewrites DLQ and redacts failure errors.
	out, err = executeFeedCommand(t, root, provider, "bridge", "dlq-replay", "--dlq-path", dlqPath, "--channel", "slack", "-f", "json")
	if err != nil {
		t.Fatalf("dlq-replay live err = %v (out=%s)", err, out)
	}
	if strings.Contains(out, "synthetic-replay-secret-777") {
		t.Fatalf("secret leaked in dlq-replay output: %s", out)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal live replay JSON: %v", err)
	}
	if res["dry_run"] != false || res["total"] != float64(2) || res["replayed"] != float64(1) || res["failed"] != float64(1) || res["remaining"] != float64(2) {
		t.Fatalf("unexpected live replay result: %+v", res)
	}

	// Verify disk state after atomic rewrite.
	remaining, err := bridge.ReadDLQ(dlqPath)
	if err != nil {
		t.Fatalf("ReadDLQ after replay: %v", err)
	}
	if len(remaining) != 2 || remaining[0].Message.EventID != "EVT-FAIL" || remaining[1].Message.EventID != "EVT-TEAMS" {
		t.Fatalf("unexpected remaining DLQ entries: %+v", remaining)
	}

	// 3. Table output on dry-run works.
	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "dlq-replay", "--dlq-path", dlqPath, "--dry-run", "-f", "table")
	if err != nil {
		t.Fatalf("dlq-replay table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}

	// 4. Invalid NUL path and malformed JSONL fail closed.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "dlq-replay", "--dlq-path", "bad\x00path", "-f", "json"); err == nil {
		t.Fatal("expected error for NUL --dlq-path")
	}
	corruptPath := filepath.Join(root, "corrupt_replay.jsonl")
	if err := fileutil.WriteDurableSecureFile(corruptPath, []byte("{corrupt\n")); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := executeFeedCommand(t, root, provider, "bridge", "dlq-replay", "--dlq-path", corruptPath, "-f", "json"); err == nil {
		t.Fatal("expected error for corrupt DLQ on replay")
	}
}

func TestFeedBridgeMetrics_JSONTableAndValidation(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// 1. Missing default receipts file -> succeeds with 0 receipts and credentials_redacted=true.
	out, err := executeFeedCommand(t, root, provider, "bridge", "metrics", "-f", "json")
	if err != nil {
		t.Fatalf("bridge metrics missing file err = %v (out=%s)", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal metrics JSON: %v (out=%s)", err, out)
	}
	if res["status"] != "success" || res["receipts_exists"] != false || res["receipt_count"] != float64(0) || res["credentials_redacted"] != true {
		t.Fatalf("unexpected empty metrics response: %+v", res)
	}

	// 2. Populated custom receipts file with a secret in error_summary + corrupt line.
	receiptsPath := filepath.Join(root, "delivery_receipts.jsonl")
	store, err := bridge.NewDeliveryReceiptStore(bridge.DeliveryReceiptStoreConfig{
		Path:    receiptsPath,
		BaseDir: root,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore: %v", err)
	}
	for _, rec := range []bridge.DeliveryReceipt{
		{
			InReplyTo: "ext:slack:cli-1",
			Channel:   bridge.ChannelSlack,
			Recipient: "C100",
			Status:    bridge.DeliveryStatusSent,
			LatencyMs: 25,
		},
		{
			InReplyTo:    "ext:telegram:cli-2",
			Channel:      bridge.ChannelTelegram,
			Recipient:    "chat-7",
			Status:       bridge.DeliveryStatusDLQ,
			LatencyMs:    80,
			ErrorSummary: "upstream 502 Bearer tok_cli_secret_999 /bot777888:AAFakeBotSecret/sendMessage",
		},
	} {
		if _, err := store.Record(rec); err != nil {
			t.Fatalf("store.Record(%s): %v", rec.InReplyTo, err)
		}
	}
	// Append a malformed JSONL line to verify corrupt_lines reporting.
	existingBytes, err := fileutil.ReadFile(receiptsPath)
	if err != nil {
		t.Fatalf("read receipts file: %v", err)
	}
	if err := fileutil.WriteDurableSecureFile(receiptsPath, append(existingBytes, []byte("{corrupt-line\n")...)); err != nil {
		t.Fatalf("append corrupt line: %v", err)
	}

	out, err = executeFeedCommand(t, root, provider, "bridge", "metrics", "--receipts-file", receiptsPath, "--receipts-limit", "1", "-f", "json")
	if err != nil {
		t.Fatalf("bridge metrics populated err = %v (out=%s)", err, out)
	}
	for _, secret := range []string{"tok_cli_secret_999", "777888:AAFakeBotSecret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in bridge metrics output: %s", secret, out)
		}
	}
	var parsed struct {
		Status              string                       `json:"status"`
		ReceiptsExists      bool                         `json:"receipts_exists"`
		ReceiptCount        int                          `json:"receipt_count"`
		CorruptLines        int64                        `json:"corrupt_lines"`
		CredentialsRedacted bool                         `json:"credentials_redacted"`
		Metrics             bridge.BridgeMetricsSnapshot `json:"metrics"`
		Receipts            []bridge.DeliveryReceipt     `json:"receipts"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal populated metrics JSON: %v", err)
	}
	if parsed.Status != "success" || !parsed.ReceiptsExists || parsed.ReceiptCount != 2 || parsed.CorruptLines != 1 || !parsed.CredentialsRedacted {
		t.Fatalf("unexpected populated metrics summary: %+v", parsed)
	}
	if parsed.Metrics.Totals.Sent != 1 || parsed.Metrics.Totals.DLQ != 1 {
		t.Fatalf("unexpected metrics totals: %+v", parsed.Metrics.Totals)
	}
	if len(parsed.Receipts) != 1 || parsed.Receipts[0].InReplyTo != "ext:telegram:cli-2" {
		t.Fatalf("expected 1 most recent receipt, got %+v", parsed.Receipts)
	}

	// 3. --receipts-limit 0 returns empty receipts list; -f table renders non-empty output.
	zeroOut, err := executeFeedCommand(t, root, provider, "bridge", "metrics", "--receipts-file", receiptsPath, "--receipts-limit", "0", "-f", "json")
	if err != nil {
		t.Fatalf("bridge metrics limit=0 err = %v", err)
	}
	if err := json.Unmarshal([]byte(zeroOut), &parsed); err != nil {
		t.Fatalf("unmarshal limit=0 JSON: %v", err)
	}
	if len(parsed.Receipts) != 0 {
		t.Fatalf("expected 0 receipts with --receipts-limit 0, got %d", len(parsed.Receipts))
	}

	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "metrics", "--receipts-file", receiptsPath, "-f", "table")
	if err != nil {
		t.Fatalf("bridge metrics table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}

	// 4. Negative/oversized --receipts-limit and traversal/NUL --receipts-file fail closed.
	for _, badArgs := range [][]string{
		{"bridge", "metrics", "--receipts-limit", "-1", "-f", "json"},
		{"bridge", "metrics", "--receipts-limit", "201", "-f", "json"},
		{"bridge", "metrics", "--receipts-file", "../escape.jsonl", "-f", "json"},
		{"bridge", "metrics", "--receipts-file", "bad\x00path", "-f", "json"},
	} {
		if _, err := executeFeedCommand(t, root, provider, badArgs...); err == nil {
			t.Fatalf("expected fail-closed error for args %v", badArgs)
		}
	}
}
