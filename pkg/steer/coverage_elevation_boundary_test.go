package steer

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vector"
)

func mustCreateBlockingDirAtAuditPath(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := fileutil.EnsureDir(AuditLogPath(root)); err != nil {
		t.Fatalf("create directory at audit log path: %v", err)
	}
	return root
}

func newBoundaryMetabolizer(t *testing.T, reg *vector.Registry) *Metabolizer {
	t.Helper()
	return &Metabolizer{
		projectRoot: t.TempDir(),
		bus:         events.NewTopicBus(16),
		registry:    reg,
	}
}

func TestAuditLogPath_EmptyRootFallsBackToResolvedProjectRoot(t *testing.T) {
	t.Parallel()

	wantSuffix := filepath.Join(paths.ProjectDataDir, steerDirName, steerAuditLogFilename)
	for _, rawRoot := range []string{"", "   "} {
		got := AuditLogPath(rawRoot)
		if !strings.HasSuffix(got, wantSuffix) {
			t.Fatalf("AuditLogPath(%q) = %q, want suffix %q", rawRoot, got, wantSuffix)
		}
	}
}

func TestBuildFeedPreviewAndRouteToFeed_CorruptChannelConfigError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfgPath := datacell.AgentChatChannelConfigPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure config dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte("{corrupt-channel-config")); err != nil {
		t.Fatalf("write corrupt channel config: %v", err)
	}

	opts := FeedRouteOptions{
		Intent:    "prioritize reliability checks",
		RouteMode: RouteModeSteer,
	}

	if _, err := BuildFeedPreview(root, opts); err == nil || !strings.Contains(err.Error(), "read agent chat channel config") {
		t.Fatalf("BuildFeedPreview error = %v, want read agent chat channel config error", err)
	}
	if _, err := RouteToFeed(root, opts); err == nil || !strings.Contains(err.Error(), "read agent chat channel config") {
		t.Fatalf("RouteToFeed error = %v, want read agent chat channel config error", err)
	}
}

func TestRouteToFeed_FeedAppendErrorWhenEventsPathIsDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	eventsPath := enableTestChatChannel(t, root, "feed-append-err", datacell.DeliveryModeNotify)
	if err := fileutil.EnsureDir(eventsPath); err != nil {
		t.Fatalf("create blocking directory at events path: %v", err)
	}

	_, err := RouteToFeed(root, FeedRouteOptions{
		Intent:    "harden security boundaries",
		RouteMode: RouteModeSteer,
		ToAgentID: "seat-worker-1",
	})
	if err == nil || !strings.Contains(err.Error(), "append steering event to agent feed") {
		t.Fatalf("RouteToFeed error = %v, want append steering event error", err)
	}
}

func TestRecordAuditReceipt_AutoPopulatesDefaults(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	rec, err := RecordAuditReceipt(root, SteeringReceipt{
		Intent:        "boost verification coverage",
		RouteMode:     RouteModeSteer,
		AgentID:       DefaultOperatorAgentID,
		FeedEventType: FeedEventTypeForMode(RouteModeSteer),
	})
	if err != nil {
		t.Fatalf("RecordAuditReceipt failed: %v", err)
	}
	if !strings.HasPrefix(rec.ReceiptID, receiptIDPrefix) {
		t.Fatalf("ReceiptID = %q, want prefix %q", rec.ReceiptID, receiptIDPrefix)
	}
	if rec.Timestamp.IsZero() {
		t.Fatal("expected non-zero auto-populated Timestamp")
	}
	if rec.AuditPath != AuditLogPath(root) {
		t.Fatalf("AuditPath = %q, want %q", rec.AuditPath, AuditLogPath(root))
	}
}

func TestRecordAuditReceipt_FilesystemErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("ensure dir failure when parent is regular file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		blocker := filepath.Dir(AuditLogPath(root))
		if err := fileutil.EnsureDir(filepath.Dir(blocker)); err != nil {
			t.Fatalf("ensure .zqk dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(blocker, []byte("not-a-directory")); err != nil {
			t.Fatalf("write blocking file: %v", err)
		}

		_, err := RecordAuditReceipt(root, SteeringReceipt{Intent: "blocked dir"})
		if err == nil || !strings.Contains(err.Error(), "ensure steer audit dir") {
			t.Fatalf("RecordAuditReceipt error = %v, want ensure steer audit dir error", err)
		}
	})

	t.Run("open append failure when audit log path is directory", func(t *testing.T) {
		t.Parallel()
		root := mustCreateBlockingDirAtAuditPath(t)

		_, err := RecordAuditReceipt(root, SteeringReceipt{Intent: "blocked file"})
		if err == nil || !strings.Contains(err.Error(), "open steer audit log") {
			t.Fatalf("RecordAuditReceipt error = %v, want open steer audit log error", err)
		}
	})
}

func TestReadAuditReceipts_SkipsBlankLines(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	auditPath := AuditLogPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(auditPath)); err != nil {
		t.Fatalf("ensure audit dir: %v", err)
	}

	r1 := SteeringReceipt{ReceiptID: "STR-1", Intent: "first", RouteMode: RouteModeSteer}
	r2 := SteeringReceipt{ReceiptID: "STR-2", Intent: "second", RouteMode: RouteModeWake}
	b1, err := json.Marshal(r1)
	if err != nil {
		t.Fatalf("marshal r1: %v", err)
	}
	b2, err := json.Marshal(r2)
	if err != nil {
		t.Fatalf("marshal r2: %v", err)
	}

	payload := string(b1) + "\n\n   \n\t\n" + string(b2) + "\n"
	if err := fileutil.WriteStandardFile(auditPath, []byte(payload)); err != nil {
		t.Fatalf("write audit log: %v", err)
	}

	receipts, err := ReadAuditReceipts(root)
	if err != nil {
		t.Fatalf("ReadAuditReceipts failed: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("got %d receipts, want 2", len(receipts))
	}
	if receipts[0].ReceiptID != "STR-1" || receipts[1].ReceiptID != "STR-2" {
		t.Fatalf("unexpected receipts: %+v", receipts)
	}
}

func TestReadAuditReceipts_DirectoryReadError(t *testing.T) {
	t.Parallel()

	root := mustCreateBlockingDirAtAuditPath(t)
	_, err := ReadAuditReceipts(root)
	if err == nil || !strings.Contains(err.Error(), "read steer audit log") {
		t.Fatalf("ReadAuditReceipts error = %v, want read steer audit log error", err)
	}
}

func TestMetabolizer_NilContextLazyRegistryAndMissingVectorBoundary(t *testing.T) {
	t.Parallel()

	t.Run("nil context and nil registry lazily initialize and metabolize", func(t *testing.T) {
		t.Parallel()
		m := newBoundaryMetabolizer(t, nil)

		var nilCtx context.Context
		outcome, err := m.Metabolize(nilCtx, "prioritize security urgently")
		if err != nil {
			t.Fatalf("Metabolize with nil ctx and nil registry failed: %v", err)
		}
		if m.registry == nil {
			t.Fatal("expected lazy initialization of registry")
		}
		if len(outcome.Adjustments) == 0 || outcome.Adjustments[0].VectorID != "VEC-SECURITY" {
			t.Fatalf("unexpected adjustments: %+v", outcome.Adjustments)
		}
	})

	t.Run("empty registry skips missing target vectors cleanly", func(t *testing.T) {
		t.Parallel()
		m := newBoundaryMetabolizer(t, &vector.Registry{})

		outcome, err := m.Metabolize(context.Background(), "boost security and speed")
		if err != nil {
			t.Fatalf("Metabolize with empty registry failed: %v", err)
		}
		if len(outcome.Adjustments) != 0 || len(outcome.SchedulerWeights) != 0 {
			t.Fatalf("expected empty adjustments/weights, got %+v / %+v", outcome.Adjustments, outcome.SchedulerWeights)
		}
	})
}
