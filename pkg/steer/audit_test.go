package steer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func enableTestChatChannel(t *testing.T, root, feedID, deliveryMode string) string {
	t.Helper()
	cfg := datacell.DefaultAgentChatChannelConfig()
	cfg.Enabled = true
	cfg.FeedID = feedID
	cfg.DeliveryMode = deliveryMode
	if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
		t.Fatalf("write chat channel config: %v", err)
	}
	return datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
}

func TestValidateRouteModeAndTarget_StaticFloor(t *testing.T) {
	mode, err := ValidateRouteMode("")
	if err != nil || mode != RouteModeSteer {
		t.Fatalf("expected empty mode -> steer, got %q err=%v", mode, err)
	}
	mode, err = ValidateRouteMode("  WAKE ")
	if err != nil || mode != RouteModeWake {
		t.Fatalf("expected WAKE -> wake, got %q err=%v", mode, err)
	}
	if _, err := ValidateRouteMode("invalid-mode"); err == nil {
		t.Fatalf("expected invalid mode error")
	}

	if FeedEventTypeForMode(RouteModeSteer) != agentfeed.FeedEventTypeSteering {
		t.Fatalf("expected steering event type")
	}
	if FeedEventTypeForMode(RouteModeWake) != agentfeed.FeedEventTypeWake {
		t.Fatalf("expected wake event type")
	}

	if err := ValidateTargetAgentID(""); err != nil {
		t.Fatalf("expected empty target valid, got %v", err)
	}
	if err := ValidateTargetAgentID("seat-worker-1"); err != nil {
		t.Fatalf("expected normal target valid, got %v", err)
	}
	for _, bad := range []string{"kernel", "operator", "../escape", "bad/path", "line\nbreak"} {
		if err := ValidateTargetAgentID(bad); err == nil {
			t.Fatalf("expected error for invalid target %q", bad)
		}
	}

	id1 := NewReceiptID()
	id2 := NewReceiptID()
	if !strings.HasPrefix(id1, receiptIDPrefix) || id1 == id2 {
		t.Fatalf("expected unique STR- receipt IDs, got %q and %q", id1, id2)
	}
	if !strings.HasSuffix(AuditLogPath(t.TempDir()), filepath.Join(".zqk", "steer", "audit.jsonl")) {
		t.Fatalf("unexpected audit log path: %s", AuditLogPath(t.TempDir()))
	}
}

func TestBuildFeedPreview_DoesNotMutateFilesystem(t *testing.T) {
	root := t.TempDir()
	preview, err := BuildFeedPreview(root, FeedRouteOptions{
		Intent:          "prioritize security checks",
		RouteMode:       RouteModeSteer,
		ToAgentID:       "seat-worker-1",
		NonInterrupting: true,
		InFlightRePrime: true,
	})
	if err != nil {
		t.Fatalf("BuildFeedPreview failed: %v", err)
	}
	if preview.EventType != agentfeed.FeedEventTypeSteering {
		t.Fatalf("expected event_type=steering, got %q", preview.EventType)
	}
	if preview.AgentID != DefaultOperatorAgentID {
		t.Fatalf("expected default operator agent_id, got %q", preview.AgentID)
	}
	if preview.ToAgentID != "seat-worker-1" || !preview.NonInterrupting || !preview.InFlightRePrime || !preview.SelfACK {
		t.Fatalf("unexpected preview fields: %+v", preview)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected dry-run preview to create zero files/dirs, found %d entries", len(entries))
	}
}

func TestRouteToFeed_EnabledSteerAndWakeWithAuditTrail(t *testing.T) {
	root := t.TempDir()
	eventsPath := enableTestChatChannel(t, root, "feed-test-001", datacell.DeliveryModeNotify)

	receipt1, err := RouteToFeed(root, FeedRouteOptions{
		Intent:    "prioritize security urgently",
		RouteMode: RouteModeSteer,
		AgentID:   "seat-tpm",
		ToAgentID: "seat-worker-1",
		FeedID:    "feed-test-001",
	})
	if err != nil {
		t.Fatalf("RouteToFeed steer failed: %v", err)
	}
	if !receipt1.FeedRouted || receipt1.FeedEventID == "" || receipt1.ReceiptID == "" {
		t.Fatalf("expected routed receipt with IDs, got %+v", receipt1)
	}
	if receipt1.FeedEventType != agentfeed.FeedEventTypeSteering || receipt1.FeedEventPath != eventsPath {
		t.Fatalf("unexpected receipt feed metadata: %+v", receipt1)
	}

	receipt2, err := RouteToFeed(root, FeedRouteOptions{
		Intent:    "wake up and run tests",
		RouteMode: RouteModeWake,
		ToAgentID: "seat-worker-2",
		NoAck:     true,
	})
	if err != nil {
		t.Fatalf("RouteToFeed wake failed: %v", err)
	}
	if !receipt2.FeedRouted || receipt2.FeedEventType != agentfeed.FeedEventTypeWake {
		t.Fatalf("expected wake receipt, got %+v", receipt2)
	}

	receipts, err := ReadAuditReceipts(root)
	if err != nil {
		t.Fatalf("ReadAuditReceipts failed: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("expected 2 audit receipts, got %d", len(receipts))
	}
	if receipts[0].ReceiptID != receipt1.ReceiptID || receipts[1].ReceiptID != receipt2.ReceiptID {
		t.Fatalf("audit receipt mismatch: got %+v", receipts)
	}

	rawFeed, err := fileutil.ReadFile(eventsPath)
	if err != nil {
		t.Fatalf("read feed events jsonl: %v", err)
	}
	if !strings.Contains(string(rawFeed), receipt1.FeedEventID) || !strings.Contains(string(rawFeed), receipt2.FeedEventID) {
		t.Fatalf("expected both event IDs in feed JSONL:\n%s", string(rawFeed))
	}
}

func TestRouteToFeed_DisabledAndDeliveryOffBehavior(t *testing.T) {
	// 1. Disabled feed, optional routing -> skips feed, records audit receipt
	rootDisabled := t.TempDir()
	r1, err := RouteToFeed(rootDisabled, FeedRouteOptions{
		Intent:      "boost speed",
		RequireFeed: false,
	})
	if err != nil {
		t.Fatalf("RouteToFeed disabled optional failed: %v", err)
	}
	if r1.FeedRouted || r1.FeedSkipReason != skipReasonFeedDisabled {
		t.Fatalf("expected feed skipped due to disabled, got %+v", r1)
	}

	// 2. Disabled feed, required routing -> fail closed, no new audit receipt
	if _, err := RouteToFeed(rootDisabled, FeedRouteOptions{
		Intent:      "directed steer",
		ToAgentID:   "seat-worker-1",
		RequireFeed: true,
	}); err == nil {
		t.Fatalf("expected error when feed disabled and RequireFeed=true")
	}

	// 3. delivery_mode=off, optional -> skips feed; required -> error
	rootOff := t.TempDir()
	enableTestChatChannel(t, rootOff, "feed-off", datacell.DeliveryModeOff)
	r2, err := RouteToFeed(rootOff, FeedRouteOptions{
		Intent:      "boost reliability",
		RequireFeed: false,
	})
	if err != nil {
		t.Fatalf("RouteToFeed delivery_mode=off optional failed: %v", err)
	}
	if r2.FeedRouted || r2.FeedSkipReason != skipReasonDeliveryOff {
		t.Fatalf("expected feed skipped due to delivery_mode=off, got %+v", r2)
	}
	if _, err := RouteToFeed(rootOff, FeedRouteOptions{
		Intent:      "wake peer",
		RouteMode:   RouteModeWake,
		RequireFeed: true,
	}); err == nil {
		t.Fatalf("expected error when delivery_mode=off and RequireFeed=true")
	}
}

func TestRouteToFeed_NegativeAdversarialInputs(t *testing.T) {
	root := t.TempDir()
	enableTestChatChannel(t, root, "feed-real", datacell.DeliveryModeNotify)

	cases := []struct {
		name string
		opts FeedRouteOptions
	}{
		{"blank intent", FeedRouteOptions{Intent: "   "}},
		{"invalid mode", FeedRouteOptions{Intent: "ok", RouteMode: "bogus"}},
		{"reserved caller agent", FeedRouteOptions{Intent: "ok", AgentID: "kernel"}},
		{"invalid target path", FeedRouteOptions{Intent: "ok", ToAgentID: "../etc/passwd"}},
		{"mismatched feed id", FeedRouteOptions{Intent: "ok", FeedID: "feed-wrong"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildFeedPreview(root, tc.opts); err == nil {
				t.Fatalf("BuildFeedPreview(%s): expected error", tc.name)
			}
			if _, err := RouteToFeed(root, tc.opts); err == nil {
				t.Fatalf("RouteToFeed(%s): expected error", tc.name)
			}
		})
	}

	// Verify ReadAuditReceipts on empty and corrupted audit logs
	emptyReceipts, err := ReadAuditReceipts(root)
	if err != nil || len(emptyReceipts) != 0 {
		t.Fatalf("expected nil/empty receipts before any valid steer, got %v err=%v", emptyReceipts, err)
	}

	auditPath := AuditLogPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(auditPath)); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	if err := fileutil.WriteFileAtomic(auditPath, []byte("{not-json}\n"), 0o600); err != nil {
		t.Fatalf("write corrupt audit: %v", err)
	}
	if _, err := ReadAuditReceipts(root); err == nil {
		t.Fatalf("expected parse error for corrupt audit log")
	}
}
