package resourcehygiene

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileBudgets_DefaultSweepAndHealthSummaryEdgeCases(t *testing.T) {
	defaults := DefaultFileBudgets()
	if len(defaults) == 0 {
		t.Fatalf("expected non-empty DefaultFileBudgets")
	}

	// Empty projectRoot returns empty summary without error.
	emptySummary, err := SweepFileBudgets("", nil, true)
	if err != nil || emptySummary == nil {
		t.Fatalf("SweepFileBudgets empty root: summary=%v err=%v", emptySummary, err)
	}

	// SweepFileBudgets with nil policies falls back to DefaultFileBudgets().
	tmpRoot := t.TempDir()
	logsDir := filepath.Join(tmpRoot, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(logsDir, "sample.log"), []byte("hello\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample log: %v", err)
	}

	summary, err := SweepFileBudgets(tmpRoot, nil, true)
	if err != nil {
		t.Fatalf("SweepFileBudgets failed: %v", err)
	}
	if len(summary.Directories) == 0 {
		t.Fatalf("expected Directories to be populated, got %+v", summary)
	}

	// Persist + Load round-trip, plus corrupt/missing LoadStewardHealthSummary.
	if err := PersistStewardHealthSummary(tmpRoot, summary); err != nil {
		t.Fatalf("PersistStewardHealthSummary failed: %v", err)
	}
	loaded, err := LoadStewardHealthSummary(tmpRoot)
	if err != nil || loaded == nil {
		t.Fatalf("LoadStewardHealthSummary failed: loaded=%v err=%v", loaded, err)
	}

	if missing, err := LoadStewardHealthSummary(t.TempDir()); err != nil || missing != nil {
		t.Fatalf("expected (nil, nil) loading missing steward health summary, got (%v, %v)", missing, err)
	}
	corruptRoot := t.TempDir()
	corruptPath := StewardHealthSummaryPath(corruptRoot)
	if err := fileutil.MkdirAll(filepath.Dir(corruptPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir corrupt: %v", err)
	}
	if err := fileutil.WriteFile(corruptPath, []byte("{bad json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := LoadStewardHealthSummary(corruptRoot); err == nil {
		t.Fatalf("expected error loading corrupt steward health summary")
	}
}
