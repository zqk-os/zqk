package lockhealth

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSweepAt_RootStatNonNotExistErrorFailsClosed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	blocker := filepath.Join(dir, "regular_file_blocker")
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}

	nonDirChild := filepath.Join(blocker, "locks")
	rep, err := SweepAt(nonDirChild, 30*time.Second, referenceNow)
	if !errors.Is(err, ErrDirNotReadable) {
		t.Fatalf("expected ErrDirNotReadable for ENOTDIR stat failure, got %v", err)
	}
	if !errors.Is(rep.Err, ErrDirNotReadable) {
		t.Fatalf("expected report ErrDirNotReadable, got %v", rep.Err)
	}
}

func TestSweepAt_SkipsNonRegularLockEntries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "named_pipe.lock")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", fifoPath, err)
	}

	stalePath := filepath.Join(dir, "stale_regular.lock")
	if err := fileutil.WriteFile(stalePath, []byte("stale"), paths.FilePerm600); err != nil {
		t.Fatalf("write stale lock: %v", err)
	}
	staleMod := referenceNow.Add(-2 * time.Hour)
	if err := fileutil.Chtimes(stalePath, staleMod, staleMod); err != nil {
		t.Fatalf("chtimes stale lock: %v", err)
	}

	rep, err := SweepAt(dir, 30*time.Second, referenceNow)
	if err != nil {
		t.Fatalf("SweepAt returned unexpected error: %v", err)
	}
	if rep.Err != nil {
		t.Fatalf("report returned unexpected error: %v", rep.Err)
	}
	if rep.Stats.ScannedFiles != 2 {
		t.Fatalf("expected 2 scanned files (fifo + regular), got %d", rep.Stats.ScannedFiles)
	}
	if rep.Stats.RemovedStale != 1 {
		t.Fatalf("expected 1 removed stale lock, got %d", rep.Stats.RemovedStale)
	}
	if rep.Stats.PreservedActive != 0 {
		t.Fatalf("expected 0 preserved active (non-regular fifo skipped), got %d", rep.Stats.PreservedActive)
	}

	if _, statErr := fileutil.Lstat(stalePath); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected stale regular lock to be removed, lstat err=%v", statErr)
	}
	fifoInfo, fifoErr := fileutil.Lstat(fifoPath)
	if fifoErr != nil {
		t.Fatalf("expected named pipe lock entry to be preserved, lstat err=%v", fifoErr)
	}
	if fifoInfo.Mode().IsRegular() {
		t.Fatalf("expected %s to remain non-regular FIFO", fifoPath)
	}
}
