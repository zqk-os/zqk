package file_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

const (
	helperLockTimeout = 45 * time.Second
	multiprocWorkers  = 8
	multiprocIters    = 10
)

func closeFileLockOrErrorf(t *testing.T, iter int, fl *file.FileLock) {
	t.Helper()
	if err := fl.Close(); err != nil {
		t.Errorf("iter %d close: %v", iter, err)
	}
}

func unlockFileLockOrErrorf(t *testing.T, iter int, fl *file.FileLock) {
	t.Helper()
	if err := fl.Unlock(); err != nil {
		t.Errorf("iter %d unlock: %v", iter, err)
	}
}

func incrementCounterFile(counterPath string) error {
	val := 0
	if raw, readErr := fileutil.ReadFile(counterPath); readErr == nil {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" {
			parsed, parseErr := strconv.Atoi(trimmed)
			if parseErr != nil {
				return fmt.Errorf("parse counter %q: %w", trimmed, parseErr)
			}
			val = parsed
		}
	} else if !fileutil.IsNotExist(readErr) {
		return fmt.Errorf("read counter: %w", readErr)
	}
	runtime.Gosched()
	if writeErr := fileutil.WriteFile(counterPath, []byte(strconv.Itoa(val+1)), paths.FilePerm644); writeErr != nil {
		return fmt.Errorf("write counter: %w", writeErr)
	}
	return nil
}

func runUnlinkLockIteration(t *testing.T, iter int, lockPath, counterPath string) {
	t.Helper()
	fl, err := file.NewFileLock(lockPath)
	if err != nil {
		t.Fatalf("iter %d NewFileLock: %v", iter, err)
	}
	defer closeFileLockOrErrorf(t, iter, fl)

	if err := fl.LockWithTimeout(helperLockTimeout); err != nil {
		t.Fatalf("iter %d LockWithTimeout: %v", iter, err)
	}

	unlocked := false
	defer func() {
		if !unlocked {
			unlockFileLockOrErrorf(t, iter, fl)
		}
	}()

	// Non-atomic read-modify-write on counterPath: any mutual exclusion violation drops increments.
	if err := incrementCounterFile(counterPath); err != nil {
		t.Fatalf("iter %d %v", iter, err)
	}

	// Unlink while still holding LOCK_EX (exact WithSweepLock / AutoCleanupStrategy pattern).
	if rmErr := fileutil.Remove(lockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		t.Fatalf("iter %d remove lock: %v", iter, rmErr)
	}
	unlocked = true
	if unlockErr := fl.Unlock(); unlockErr != nil {
		t.Fatalf("iter %d unlock: %v", iter, unlockErr)
	}
}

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
		runUnlinkLockIteration(t, i, lockPath, counterPath)
	}
}

// TestFileLock_UnlinkOnUnlock_MultiProcessMutualExclusion verifies that FileLock's inode
// verification prevents split-inode mutual exclusion violations across 8 concurrent OS processes
// when holders unlink the lock file before unlocking.
func TestFileLock_UnlinkOnUnlock_MultiProcessMutualExclusion(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, ".test_unlink.lock")
	counterPath := filepath.Join(dir, "counter.txt")

	var wg sync.WaitGroup
	errCh := make(chan error, multiprocWorkers)

	for w := range multiprocWorkers {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("file_lock_multiproc_test", "spawn concurrent file lock worker").StartSimple(func() {
			defer wg.Done()
			cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0], "-test.run=^TestFileLockUnlinkHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ZQK_FILELOCK_UNLINK_HELPER=1",
				"ZQK_FILELOCK_HELPER_LOCK_PATH="+lockPath,
				"ZQK_FILELOCK_HELPER_COUNTER_PATH="+counterPath,
				"ZQK_FILELOCK_HELPER_ITERS="+strconv.Itoa(multiprocIters),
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
	want := multiprocWorkers * multiprocIters
	if got != want {
		t.Fatalf("mutual exclusion violation: expected counter %d, got %d (lost %d increments)", want, got, want-got)
	}
}
