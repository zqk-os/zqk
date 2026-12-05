package file_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileLockUnlinkHelperProcess(t *testing.T) {
	if os.Getenv("ZQK_FILELOCK_UNLINK_HELPER") != "1" {
		return
	}
	lockPath := os.Getenv("ZQK_FILELOCK_HELPER_LOCK_PATH")
	counterPath := os.Getenv("ZQK_FILELOCK_HELPER_COUNTER_PATH")
	iters, err := strconv.Atoi(os.Getenv("ZQK_FILELOCK_HELPER_ITERS"))
	if err != nil || iters <= 0 {
		t.Fatalf("invalid iters: %v", err)
	}

	for i := range iters {
		fl, err := file.NewFileLock(lockPath)
		if err != nil {
			t.Fatalf("iter %d NewFileLock: %v", i, err)
		}
		if err := fl.LockWithTimeout(20 * time.Second); err != nil {
			_ = fl.Close()
			t.Fatalf("iter %d LockWithTimeout: %v", i, err)
		}

		// Non-atomic read-modify-write on counterPath: any mutual exclusion violation drops increments.
		val := 0
		if raw, readErr := fileutil.ReadFile(counterPath); readErr == nil {
			trimmed := strings.TrimSpace(string(raw))
			if trimmed != "" {
				parsed, parseErr := strconv.Atoi(trimmed)
				if parseErr != nil {
					_ = fl.Unlock()
					_ = fl.Close()
					t.Fatalf("iter %d parse counter %q: %v", i, trimmed, parseErr)
				}
				val = parsed
			}
		}
		time.Sleep(time.Millisecond)
		if writeErr := fileutil.WriteFile(counterPath, []byte(strconv.Itoa(val+1)), paths.FilePerm644); writeErr != nil {
			_ = fl.Unlock()
			_ = fl.Close()
			t.Fatalf("iter %d write counter: %v", i, writeErr)
		}

		// Unlink while still holding LOCK_EX (exact WithSweepLock / AutoCleanupStrategy pattern).
		if rmErr := fileutil.Remove(lockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			_ = fl.Unlock()
			_ = fl.Close()
			t.Fatalf("iter %d remove lock: %v", i, rmErr)
		}
		if unlockErr := fl.Unlock(); unlockErr != nil {
			_ = fl.Close()
			t.Fatalf("iter %d unlock: %v", i, unlockErr)
		}
		_ = fl.Close()
	}
}

// TestFileLock_UnlinkOnUnlock_MultiProcessMutualExclusion verifies that FileLock's inode
// verification prevents split-inode mutual exclusion violations across 8 concurrent OS processes
// when holders unlink the lock file before unlocking.
func TestFileLock_UnlinkOnUnlock_MultiProcessMutualExclusion(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, ".test_unlink.lock")
	counterPath := filepath.Join(dir, "counter.txt")

	const workers = 8
	const iters = 10
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for w := range workers {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("file_lock_multiproc_test", "spawn concurrent file lock worker").StartSimple(func() {
			defer wg.Done()
			cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0], "-test.run=^TestFileLockUnlinkHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ZQK_FILELOCK_UNLINK_HELPER=1",
				"ZQK_FILELOCK_HELPER_LOCK_PATH="+lockPath,
				"ZQK_FILELOCK_HELPER_COUNTER_PATH="+counterPath,
				"ZQK_FILELOCK_HELPER_ITERS="+strconv.Itoa(iters),
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				errCh <- fmt.Errorf("worker %d failed: %w\noutput:\n%s", workerID, err, string(out))
			}
		})
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("multi-process lock worker failed: %v", err)
	}

	raw, err := fileutil.ReadFile(counterPath)
	if err != nil {
		t.Fatalf("ReadFile counter: %v", err)
	}
	got, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse counter %q: %v", string(raw), err)
	}
	want := workers * iters
	if got != want {
		t.Fatalf("mutual exclusion violation: expected counter %d, got %d (lost %d increments)", want, got, want-got)
	}
}
