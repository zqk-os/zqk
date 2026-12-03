package resourcehygiene

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInspectIOResources_DurableSchedulerFlockNotReportedStale(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	schedLockDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerLocksDir)
	stateLockDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "state", "locks")
	if err := fileutil.EnsureDir(schedLockDir); err != nil {
		t.Fatalf("ensure scheduler locks dir: %v", err)
	}
	if err := fileutil.EnsureDir(stateLockDir); err != nil {
		t.Fatalf("ensure scheduler state locks dir: %v", err)
	}

	jobLock := filepath.Join(schedLockDir, "SCH-cache-prewarm.lock")
	stateLock := filepath.Join(stateLockDir, "jobs.json.lock")
	for _, p := range []string{jobLock, stateLock} {
		if err := fileutil.WriteStandardFile(p, []byte{}); err != nil {
			t.Fatalf("write lock file %s: %v", p, err)
		}
		old := time.Now().Add(-15 * time.Minute)
		if err := fileutil.Chtimes(p, old, old); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	report, err := InspectIOResources(context.Background(), root)
	if err != nil {
		t.Fatalf("InspectIOResources failed: %v", err)
	}
	if report.StaleLocksCount != 0 {
		t.Fatalf("expected 0 stale locks for unheld durable scheduler flock inodes (#1316), got %d: %v", report.StaleLocksCount, report.StaleLockPaths)
	}
}
