package lockhealth

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func TestSweepAt_RejectsWhitespaceAndUncleanFilesystemRoots(t *testing.T) {
	t.Parallel()

	cases := []string{
		"   ",
		"\t\n",
		"//",
		"///",
		"/.",
		"/../",
		" / ",
	}
	for _, root := range cases {
		rep, err := SweepAt(root, 30*time.Second, referenceNow)
		if !errors.Is(err, ErrEmptyRoot) {
			t.Errorf("SweepAt(%q) err = %v, want ErrEmptyRoot", root, err)
		}
		if !errors.Is(rep.Err, ErrEmptyRoot) {
			t.Errorf("SweepAt(%q) rep.Err = %v, want ErrEmptyRoot", root, rep.Err)
		}
	}
}

func TestSweepAt_PreservesSymlinkLockEntriesAndTargets(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on windows")
	}

	dir := t.TempDir()
	outsideDir := t.TempDir()
	outsideTarget := writeLockFile(t, outsideDir, "important.lock", referenceNow.Add(-24*time.Hour))

	linkPath := filepath.Join(dir, "escape.lock")
	if err := os.Symlink(outsideTarget, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	realStale := writeLockFile(t, dir, "real_stale.lock", referenceNow.Add(-2*time.Hour))

	rep, err := SweepAt(dir, 30*time.Second, referenceNow)
	if err != nil {
		t.Fatalf("SweepAt: %v", err)
	}
	if rep.Stats.RemovedStale != 1 {
		t.Fatalf("expected 1 removed (real_stale.lock), got %d", rep.Stats.RemovedStale)
	}
	if rep.Stats.PreservedActive != 0 {
		t.Fatalf("expected 0 preserved active (symlink skipped), got %d", rep.Stats.PreservedActive)
	}
	mustNotExist(t, realStale)
	if _, err := fileutil.Lstat(linkPath); err != nil {
		t.Fatalf("expected symlink %s to be preserved: %v", linkPath, err)
	}
	mustExist(t, outsideTarget)
}

func TestSweepAt_UnreadableLockFileFailsClosedAndPreserves(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod 0000 semantics not supported on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 0000 read checks")
	}

	dir := t.TempDir()
	unreadable := writeLockFile(t, dir, "unreadable.lock", referenceNow.Add(-2*time.Hour))
	if err := fileutil.Chmod(unreadable, 0o000); err != nil {
		t.Fatalf("chmod 0000: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(unreadable, paths.FilePerm600); err != nil {
			t.Errorf("restore unreadable lock permissions: %v", err)
		}
	})

	rep, err := SweepAt(dir, 30*time.Second, referenceNow)
	if err != nil {
		t.Fatalf("SweepAt: %v", err)
	}
	if rep.Stats.RemovedStale != 0 {
		t.Fatalf("expected unreadable lock to be preserved (fail-closed), got RemovedStale=%d", rep.Stats.RemovedStale)
	}
	if rep.Stats.PreservedActive != 1 {
		t.Fatalf("expected 1 preserved active, got %d", rep.Stats.PreservedActive)
	}
	mustExist(t, unreadable)
}

func TestIsFlockHeldWith_UnlockFailureFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX flock semantics not supported on windows")
	}

	dir := t.TempDir()
	lockPath := writeLockFile(t, dir, "unlock_err.lock", referenceNow.Add(-2*time.Hour))

	held := isFlockHeldWith(lockPath, func(_ *os.File, how int) error {
		if how == syscallutil.LockUn {
			return errors.New("synthetic unlock failure")
		}
		return nil
	})
	if !held {
		t.Fatal("expected unlock failure during flock probe to fail closed as held")
	}
}
