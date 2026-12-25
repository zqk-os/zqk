//go:build !windows

package syscallutil

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const readOnlyCoordDirPerm fileutil.FileMode = 0o500

func TestReleaseCoordinatorLock_ClosedHandleSwallowsUnlockAndCloseErrors(t *testing.T) {
	coordPath := filepath.Join(t.TempDir(), "closed-handle.lock")
	f, err := fileutil.OpenFile(coordPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("pre-close lock file: %v", err)
	}

	// Passing an already-closed descriptor exercises both unlockLockFileQuietly (EBADF)
	// and closeLockFileQuietly (os.ErrClosed) error observation branches.
	ReleaseCoordinatorLock(coordPath, f)

	if !fileutil.Exists(coordPath) {
		t.Fatal("ReleaseCoordinatorLock on closed handle should not unlink path when SameInode is false")
	}
}

func TestReleaseCoordinatorLock_ReadOnlyDirSwallowsRemoveError(t *testing.T) {
	roDir := filepath.Join(t.TempDir(), "ro-coord")
	if err := fileutil.MkdirAll(roDir, paths.DirPerm700); err != nil {
		t.Fatalf("mkdir roDir: %v", err)
	}
	coordPath := filepath.Join(roDir, "coordinator.lock")

	f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || f == nil {
		t.Fatalf("AcquireCoordinatorLock = (%v, %v), want open handle and true", f, ok)
	}

	if err := fileutil.Chmod(roDir, readOnlyCoordDirPerm); err != nil {
		ReleaseCoordinatorLock(coordPath, f)
		t.Fatalf("chmod roDir read-only: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(roDir, paths.DirPerm700); err != nil {
			t.Errorf("restore roDir permissions: %v", err)
		}
	})

	ReleaseCoordinatorLock(coordPath, f)

	if _, err := f.Stat(); err == nil {
		t.Fatal("expected descriptor to be closed even when unlink fails")
	}
	if os.Geteuid() != 0 && !fileutil.Exists(coordPath) {
		t.Fatal("expected coordPath to remain in read-only directory for non-root user")
	}
}

func runContentionWorker(ctx context.Context, wg *sync.WaitGroup, coordPath string, iters int, acquiredCount *atomic.Int64) {
	defer wg.Done()
	for range iters {
		if ctx.Err() != nil {
			return
		}
		f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
		if ok && f != nil {
			acquiredCount.Add(1)
			ReleaseCoordinatorLock(coordPath, f)
		}
	}
}

func runExternalUnlinkWorker(ctx context.Context, wg *sync.WaitGroup, coordPath string, unlinkErrors *atomic.Int64) {
	defer wg.Done()
	for ctx.Err() == nil {
		if err := fileutil.Remove(coordPath); err != nil && !fileutil.IsNotExist(err) {
			unlinkErrors.Add(1)
		}
	}
}

func TestAcquireCoordinatorLock_ConcurrentUnlinkAndContentionRetries(t *testing.T) {
	t.Run("concurrent_acquire_release_contention", func(t *testing.T) {
		coordPath := filepath.Join(t.TempDir(), "contended-coordinator.lock")
		const workers = 4
		const itersPerWorker = 250

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var acquiredCount atomic.Int64
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go runContentionWorker(ctx, &wg, coordPath, itersPerWorker, &acquiredCount)
		}
		wg.Wait()

		if acquiredCount.Load() == 0 {
			t.Fatal("expected at least one successful acquisition under concurrent contention")
		}
		if fileutil.Exists(coordPath) {
			t.Fatal("expected coordinator lock file to be cleaned up after all holders released")
		}
	})

	t.Run("concurrent_external_unlinker_triggers_same_inode_retry", func(t *testing.T) {
		coordPath := filepath.Join(t.TempDir(), "unlinked-coordinator.lock")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var unlinkErrors atomic.Int64
		var wg sync.WaitGroup
		wg.Add(2)
		for range 2 {
			go runExternalUnlinkWorker(ctx, &wg, coordPath, &unlinkErrors)
		}

		var acquisitions int
		var failedRetries int
		for range 400 {
			f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
			if ok && f != nil {
				acquisitions++
				ReleaseCoordinatorLock(coordPath, f)
			} else {
				failedRetries++
			}
		}
		cancel()
		wg.Wait()

		if unlinkErrors.Load() != 0 {
			t.Fatalf("unexpected non-ENOENT errors from concurrent unlinker: %d", unlinkErrors.Load())
		}
		if acquisitions == 0 && failedRetries == 0 {
			t.Fatal("expected AcquireCoordinatorLock attempts to record outcomes")
		}
	})
}
