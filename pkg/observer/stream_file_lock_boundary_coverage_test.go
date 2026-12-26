package observer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLockObserverStreamFiles_DeduplicatesAndLogsSecondReleaseError(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	streamPath := filepath.Join(t.TempDir(), "events.jsonl")
	release, err := lockObserverStreamFiles("", streamPath, streamPath)
	if err != nil {
		t.Fatalf("lockObserverStreamFiles failed: %v", err)
	}

	// First release closes the underlying lock file cleanly.
	release()
	// Second release hits os.ErrClosed inside FileLock.Close() and exercises the swallowed-error branch.
	release()
}

func TestLockObserverStreamFiles_AcquireFailureReleasesPriorLocks(t *testing.T) {
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)

	base := t.TempDir()
	pathA := filepath.Join(base, "stream-a.jsonl")
	pathB := filepath.Join(base, "stream-b.jsonl")

	lockA, err := observerStreamLockPath(pathA)
	if err != nil {
		t.Fatalf("observerStreamLockPath(pathA): %v", err)
	}
	lockB, err := observerStreamLockPath(pathB)
	if err != nil {
		t.Fatalf("observerStreamLockPath(pathB): %v", err)
	}

	// Block the lexicographically larger lock path with a directory so the first lock
	// is acquired and then rolled back via release() when the second lock fails immediately.
	blockedLock := lockB
	if lockA > lockB {
		blockedLock = lockA
	}
	if err := fileutil.MkdirAll(blockedLock, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blockedLock: %v", err)
	}

	release, err := lockObserverStreamFiles(pathA, pathB)
	if err == nil || release != nil {
		t.Fatalf("expected acquire failure and nil release, got releaseNil=%v err=%v", release == nil, err)
	}
	if !strings.Contains(err.Error(), "acquire lock") {
		t.Fatalf("unexpected error: %v", err)
	}
}
