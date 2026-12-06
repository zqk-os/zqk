package resourcehygiene

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultFileBudgets_Inventory(t *testing.T) {
	budgets := DefaultFileBudgets()
	if len(budgets) != 6 {
		t.Fatalf("expected 6 default file budgets, got %d", len(budgets))
	}
	seen := make(map[string]bool, len(budgets))
	for _, b := range budgets {
		if b.Directory == "" || b.MaxBytes <= 0 || b.Policy == "" {
			t.Fatalf("invalid default budget entry: %+v", b)
		}
		seen[b.Directory] = true
	}
	for _, want := range []string{paths.LogsDir, paths.MetricsDir, paths.CacheDir, paths.StateDir, "streams"} {
		if !seen[want] {
			t.Fatalf("expected default budget for %q", want)
		}
	}
}

func TestSweepFileBudgets_EmptyRootAndDryRunDefaults(t *testing.T) {
	// Empty project root returns empty summary without error.
	emptySummary, err := SweepFileBudgets("   ", nil, false)
	if err != nil {
		t.Fatalf("SweepFileBudgets(empty) error: %v", err)
	}
	if emptySummary == nil || len(emptySummary.Directories) != 0 {
		t.Fatalf("expected empty summary for blank root, got %+v", emptySummary)
	}

	// Default policies with dryRun=true on a populated logs directory.
	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	oldLog := filepath.Join(logsDir, "old.log")
	if err := fileutil.WriteFile(oldLog, []byte(strings.Repeat("a", 2048)), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	oldTime := time.Now().Add(-72 * time.Hour)
	if err := fileutil.Chtimes(oldLog, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	summary, err := SweepFileBudgets(root, nil, true)
	if err != nil {
		t.Fatalf("SweepFileBudgets(default dryRun) error: %v", err)
	}
	if len(summary.Directories) != 6 {
		t.Fatalf("expected 6 tracked directories from DefaultFileBudgets, got %d", len(summary.Directories))
	}
	if !fileutil.Exists(oldLog) {
		t.Fatal("dryRun sweep must not delete old.log")
	}

	// Real sweep with over-budget policy records OverBudgetDirs when protected files exceed budget.
	metricsDir := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir)
	if err := fileutil.MkdirAll(metricsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	protected := filepath.Join(metricsDir, "issues.json")
	if err := fileutil.WriteFile(protected, []byte(strings.Repeat("x", 512)), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	overSummary, err := SweepFileBudgets(root, []FileBudgetPolicy{{
		Directory: paths.MetricsDir,
		MaxBytes:  64,
		Policy:    "prune_chunks_and_tmp",
	}}, false)
	if err != nil {
		t.Fatalf("SweepFileBudgets(over-budget) error: %v", err)
	}
	if len(overSummary.OverBudgetDirs) != 1 || overSummary.OverBudgetDirs[0] != paths.MetricsDir {
		t.Fatalf("expected metrics dir in OverBudgetDirs, got %v", overSummary.OverBudgetDirs)
	}
}

func TestPersistAndLoadStewardHealthSummary_Boundaries(t *testing.T) {
	// Blank root / nil summary are no-ops.
	if err := PersistStewardHealthSummary("", &StewardHealthSummary{}); err != nil {
		t.Fatalf("PersistStewardHealthSummary(blank) error: %v", err)
	}
	if err := PersistStewardHealthSummary(t.TempDir(), nil); err != nil {
		t.Fatalf("PersistStewardHealthSummary(nil) error: %v", err)
	}
	if got, err := LoadStewardHealthSummary("   "); err != nil || got != nil {
		t.Fatalf("LoadStewardHealthSummary(blank) = (%+v, %v), want (nil, nil)", got, err)
	}

	root := t.TempDir()
	// Missing summary returns (nil, nil).
	if got, err := LoadStewardHealthSummary(root); err != nil || got != nil {
		t.Fatalf("LoadStewardHealthSummary(missing) = (%+v, %v), want (nil, nil)", got, err)
	}

	// Round-trip persist and load.
	in := &StewardHealthSummary{
		CapturedAt:          "2026-12-06T00:00:00Z",
		TotalFilesReclaimed: 3,
		TotalBytesReclaimed: 1024,
		Directories:         map[string]DirectoryBudgetTelemetry{"logs": {Directory: "logs", FilesReclaimed: 3}},
	}
	if err := PersistStewardHealthSummary(root, in); err != nil {
		t.Fatalf("PersistStewardHealthSummary error: %v", err)
	}
	out, err := LoadStewardHealthSummary(root)
	if err != nil {
		t.Fatalf("LoadStewardHealthSummary error: %v", err)
	}
	if out == nil || out.TotalFilesReclaimed != 3 || out.TotalBytesReclaimed != 1024 {
		t.Fatalf("unexpected loaded summary: %+v", out)
	}

	// Corrupt JSON returns unmarshal error.
	if err := fileutil.WriteFile(StewardHealthSummaryPath(root), []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadStewardHealthSummary(root); err == nil {
		t.Fatal("expected error for corrupt steward health summary JSON")
	}
}

func TestIsProtectedStewardFile_Cases(t *testing.T) {
	cases := []struct {
		slashPath string
		name      string
		want      bool
	}{
		{"/repo/.zqk/daemon_locks/scheduler.lock", "scheduler.lock", true},
		{"/repo/.zqk/locks/index.lock", "index.lock", true},
		{"/repo/.zqk/state/daemon.pid", "daemon.pid", true},
		{"/repo/.zqk/state/mcp.keepalive", "mcp.keepalive", true},
		{"/repo/.zqk/metrics/issues.json", "issues.json", true},
		{"/repo/.zqk/metrics/" + StewardHealthSummaryFile, StewardHealthSummaryFile, true},
		{"/repo/.zqk/metrics/daily-summary.json", "daily-summary.json", true},
		{"/repo/.zqk/logs/old.log", "old.log", false},
	}
	for _, tc := range cases {
		if got := isProtectedStewardFile(tc.slashPath, tc.name); got != tc.want {
			t.Errorf("isProtectedStewardFile(%q, %q) = %v, want %v", tc.slashPath, tc.name, got, tc.want)
		}
	}
}
