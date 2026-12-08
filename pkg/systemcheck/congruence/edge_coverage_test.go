package congruence

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/operational"
)

func TestCongruenceAlertsAndHelpersCoverage(t *testing.T) {
	// 1. appendCongruenceAlerts covers all 4 alert branches.
	report := &operational.CongruenceReport{
		LegacyStreamBackedByDir: map[string]int{"audit_event": LegacyAdvisoryThreshold + 5},
	}
	integrity := ProcessIntegrity{
		MisplacedByKind: map[string][]string{"goal": {"/tmp/wrong.yaml"}},
		UnmanagedFiles:  []string{"/tmp/unmanaged.yaml"},
		UnknownDirs:     []string{"mystery_dir"},
		FilesAtRoot:     []string{"stray.yaml"},
	}
	appendCongruenceAlerts(report, integrity)
	if len(report.Alerts) != 4 {
		t.Fatalf("expected 4 congruence alerts, got %d (%v)", len(report.Alerts), report.Alerts)
	}
	if !strings.Contains(report.Alerts[1], "misplaced files: 1") || !strings.Contains(report.Alerts[2], "unmanaged files") || !strings.Contains(report.Alerts[3], "trash:") {
		t.Fatalf("unexpected alert messages: %v", report.Alerts)
	}

	// 2. captureFilesystemSnapshot: disabled, invalid scope, valid minimal scope.
	ctx := context.Background()
	tmpRoot := t.TempDir()
	if got := captureFilesystemSnapshot(ctx, tmpRoot, Options{IncludeFilesystemSnapshot: false}); got != nil {
		t.Fatalf("expected nil when IncludeFilesystemSnapshot=false")
	}
	if got := captureFilesystemSnapshot(ctx, tmpRoot, Options{IncludeFilesystemSnapshot: true, FilesystemSnapshotScopeStr: "not-a-valid-scope"}); got != nil {
		t.Fatalf("expected nil on invalid snapshot scope")
	}
	snap := captureFilesystemSnapshot(ctx, tmpRoot, Options{IncludeFilesystemSnapshot: true, FilesystemSnapshotScopeStr: "zqk"})
	if snap == nil {
		t.Fatalf("expected non-nil filesystem snapshot for valid zqk scope")
	}

	// 3. RecordFilesystemSnapshotMetrics with a real snapshot exercises series recording.
	logger := logging.GetLoggerFromProfile("system")
	RecordFilesystemSnapshotMetrics(tmpRoot, snap, logger, 7)

	// 4. int64OrZero, sanitizeFSSeriesPart, and ResolveMetricsChunkRetentionDays.
	_ = int64OrZero(math.MaxUint64)
	if got := int64OrZero(42); got != 42 {
		t.Fatalf("int64OrZero(42) = %d, want 42", got)
	}
	if got := sanitizeFSSeriesPart("  "); got == "" {
		t.Fatalf("sanitizeFSSeriesPart blank should return non-empty fallback")
	}
	if got := sanitizeFSSeriesPart("foo/bar:baz"); strings.ContainsAny(got, "/:") {
		t.Fatalf("sanitizeFSSeriesPart did not sanitize: %q", got)
	}
	if got := ResolveMetricsChunkRetentionDays(14); got != 14 {
		t.Fatalf("ResolveMetricsChunkRetentionDays(14) = %d, want 14", got)
	}
	if got := ResolveMetricsChunkRetentionDays(0); got <= 0 {
		t.Fatalf("ResolveMetricsChunkRetentionDays(0) = %d, want > 0", got)
	}
}
