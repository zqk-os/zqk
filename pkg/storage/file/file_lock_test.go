package file

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func TestFileLock_BasicLockUnlock(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	// Create lock
	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer func() { _ = fileLock.Close() }()

	// Acquire lock
	if err := fileLock.Lock(); err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}

	// Verify lock is held
	if !fileLock.IsLocked() {
		t.Error("Lock should be held")
	}

	// Release lock
	if err := fileLock.Unlock(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}

	// Verify lock is released
	if fileLock.IsLocked() {
		t.Error("Lock should not be held")
	}
}

func TestFileLock_TryLock_Success(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer func() { _ = fileLock.Close() }()

	// Try to acquire lock (should succeed)
	acquired, err := fileLock.TryLock()
	if err != nil {
		t.Fatalf("TryLock returned error: %v", err)
	}
	if !acquired {
		t.Error("TryLock should have acquired the lock")
	}

	// Release
	if err := fileLock.Unlock(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}
}

func TestFileLock_TryLock_AlreadyLocked(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	// First lock
	fileLock1, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer func() { _ = fileLock1.Close() }()

	if err := fileLock1.Lock(); err != nil {
		t.Fatalf("Failed to acquire first lock: %v", err)
	}

	// Second lock (should fail to acquire)
	fileLock2, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create second file lock: %v", err)
	}
	defer func() { _ = fileLock2.Close() }()

	acquired, err := fileLock2.TryLock()
	if err != nil {
		t.Fatalf("TryLock returned error: %v", err)
	}
	if acquired {
		t.Error("TryLock should not have acquired the lock (already held by first lock)")
	}

	// Release first lock
	if err := fileLock1.Unlock(); err != nil {
		t.Fatalf("Failed to release first lock: %v", err)
	}
}

func TestFileLock_LockWithTimeout_Success(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer func() { _ = fileLock.Close() }()

	// Acquire lock with timeout (should succeed immediately)
	if err := fileLock.LockWithTimeout(1 * time.Second); err != nil {
		t.Fatalf("LockWithTimeout failed: %v", err)
	}

	// Release
	if err := fileLock.Unlock(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}
}

func TestFileLock_LockWithTimeout_Timeout(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	// First lock (hold it)
	fileLock1, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer func() { _ = fileLock1.Close() }()

	if err := fileLock1.Lock(); err != nil {
		t.Fatalf("Failed to acquire first lock: %v", err)
	}

	// Second lock (should timeout)
	fileLock2, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create second file lock: %v", err)
	}
	defer func() { _ = fileLock2.Close() }()

	start := time.Now()
	err = fileLock2.LockWithTimeout(100 * time.Millisecond)
	duration := time.Since(start)

	if err == nil {
		t.Error("LockWithTimeout should have failed (lock already held)")
	}
	if duration < 100*time.Millisecond {
		t.Errorf("LockWithTimeout should have waited at least 100ms, waited %v", duration)
	}
	if duration > 2*time.Second {
		t.Errorf("LockWithTimeout should have timed out around 100ms, waited %v", duration)
	}

	// Release first lock
	if err := fileLock1.Unlock(); err != nil {
		t.Fatalf("Failed to release first lock: %v", err)
	}
}

func TestJitteredLockBackoff_BoundsAndDeadlineCap(t *testing.T) {
	if got := jitteredLockBackoff(50*time.Millisecond, 0); got != 0 {
		t.Fatalf("expected 0 when remaining=0, got %v", got)
	}
	if got := jitteredLockBackoff(50*time.Millisecond, -time.Millisecond); got != 0 {
		t.Fatalf("expected 0 when remaining<0, got %v", got)
	}
	if got := jitteredLockBackoff(time.Nanosecond, 10*time.Millisecond); got != time.Nanosecond {
		t.Fatalf("expected 1ns when backoff=1ns, got %v", got)
	}
	if got := jitteredLockBackoff(100*time.Millisecond, 7*time.Millisecond); got != 7*time.Millisecond {
		t.Fatalf("expected remaining cap 7ms, got %v", got)
	}

	backoff := 40 * time.Millisecond
	minBound := backoff / 2
	seen := make(map[time.Duration]struct{}, 64)
	for range 64 {
		got := jitteredLockBackoff(backoff, time.Second)
		if got < minBound || got > backoff {
			t.Fatalf("jittered backoff %v outside [%v, %v]", got, minBound, backoff)
		}
		seen[got] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("expected jittered backoff to vary across samples, got %d distinct values", len(seen))
	}
}

func TestFileLock_WithLock(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer fileLock.Close()

	// Use WithLock convenience method
	called := false
	err = fileLock.WithLock(func() error {
		called = true
		if !fileLock.IsLocked() {
			t.Error("Lock should be held inside WithLock callback")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("WithLock returned error: %v", err)
	}
	if !called {
		t.Error("WithLock callback was not called")
	}
	if fileLock.IsLocked() {
		t.Error("Lock should be released after WithLock")
	}
}

func TestFileLock_WithLockTimeout(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer fileLock.Close()

	// Use WithLockTimeout convenience method
	called := false
	err = fileLock.WithLockTimeout(1*time.Second, func() error {
		called = true
		if !fileLock.IsLocked() {
			t.Error("Lock should be held inside WithLockTimeout callback")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("WithLockTimeout returned error: %v", err)
	}
	if !called {
		t.Error("WithLockTimeout callback was not called")
	}
	if fileLock.IsLocked() {
		t.Error("Lock should be released after WithLockTimeout")
	}
}

func TestFileLock_ConcurrentAccess(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	const numGoroutines = 10
	var wg sync.WaitGroup
	var attemptWG sync.WaitGroup
	successCount := 0
	var mu sync.Mutex
	start := make(chan struct{})
	release := make(chan struct{})

	// Multiple goroutines trying to acquire lock
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		attemptWG.Add(1)
		goroutinelabels.NewGoroutine("storage_test", "concurrent file lock attempt").StartSimple(func() {
			func(id int) {
				defer wg.Done()
				<-start

				fileLock, err := NewFileLock(lockFile)
				if err != nil {
					t.Errorf("Goroutine %d: Failed to create file lock: %v", id, err)
					return
				}
				defer fileLock.Close()

				// Try to acquire lock
				acquired, err := fileLock.TryLock()
				attemptWG.Done()
				if err != nil {
					t.Errorf("Goroutine %d: TryLock returned error: %v", id, err)
					return
				}

				if acquired {
					mu.Lock()
					successCount++
					mu.Unlock()

					// Hold lock until all contenders attempted TryLock once.
					// This makes the test deterministic: only one acquisition should succeed.
					<-release

					// Release lock
					if err := fileLock.Unlock(); err != nil {
						t.Errorf("Goroutine %d: Failed to release lock: %v", id, err)
					}
				}
			}(i)
		})
	}

	close(start)
	attemptWG.Wait()
	close(release)
	wg.Wait()

	// Only one goroutine should have successfully acquired the lock
	if successCount != 1 {
		t.Errorf("Expected exactly 1 successful lock acquisition, got %d", successCount)
	}
}

func TestFileLock_DoubleLock_Error(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer fileLock.Close()

	// Acquire lock
	if err := fileLock.Lock(); err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}

	// Try to acquire again (should fail)
	if err := fileLock.Lock(); err == nil {
		t.Error("Double lock should have returned an error")
	}

	// Release
	if err := fileLock.Unlock(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}
}

func TestFileLock_UnlockWithoutLock_Error(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer fileLock.Close()

	// Try to unlock without locking (should fail)
	if err := fileLock.Unlock(); err == nil {
		t.Error("Unlock without lock should have returned an error")
	}
}

func TestFileLock_Close_ReleasesLock(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "test.lock")

	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}

	// Acquire lock
	if err := fileLock.Lock(); err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}

	// Close should release lock
	if err := fileLock.Close(); err != nil {
		t.Fatalf("Failed to close file lock: %v", err)
	}

	// Verify lock is released (by trying to acquire it again)
	fileLock2, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create second file lock: %v", err)
	}
	defer func() { _ = fileLock2.Close() }()

	acquired, err := fileLock2.TryLock()
	if err != nil {
		t.Fatalf("TryLock returned error: %v", err)
	}
	if !acquired {
		t.Error("Lock should be available after Close (first lock released)")
	}

	if err := fileLock2.Unlock(); err != nil {
		t.Fatalf("Failed to release second lock: %v", err)
	}
}

func TestFileLock_CreatesDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	lockDir := filepath.Join(tmpDir, "nested", "deep", "path")
	lockFile := filepath.Join(lockDir, "test.lock")

	// Directory doesn't exist yet
	if _, err := fileutil.Stat(lockDir); err == nil {
		t.Fatal("Lock directory should not exist yet")
	}

	// Create lock (should create directory)
	fileLock, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create file lock: %v", err)
	}
	defer fileLock.Close()

	// Directory should now exist
	if _, err := fileutil.Stat(lockDir); err != nil {
		t.Fatalf("Lock directory should have been created: %v", err)
	}
}

func TestFileLock_OwnershipMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "meta.lock")

	fl, err := NewFileLock(lockFile)
	if err != nil {
		t.Fatalf("Failed to create lock: %v", err)
	}
	defer func() { _ = fl.Close() }()

	if err := fl.Lock(); err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}

	meta, err := ReadLockMetadata(lockFile)
	if err != nil {
		t.Fatalf("ReadLockMetadata failed: %v", err)
	}
	if meta.PID == 0 {
		t.Errorf("expected non-zero PID in lock metadata, got 0")
	}
	if meta.CreatedAt.IsZero() {
		t.Errorf("expected non-zero CreatedAt in lock metadata")
	}

	if err := fl.Unlock(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}

	// After clean unlock, metadata should be cleared
	clearedMeta, err := ReadLockMetadata(lockFile)
	if err != nil {
		t.Fatalf("ReadLockMetadata failed after unlock: %v", err)
	}
	if clearedMeta.PID != 0 {
		t.Errorf("expected cleared PID after unlock, got %d", clearedMeta.PID)
	}
}

func TestFileLock_StaleLockRecovery_DeadPID(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "dead_pid.lock")

	// Simulate an abandoned lock from a dead process
	deadMeta := &LockMetadata{
		PID:       9999999, // Unlikely to be alive
		CreatedAt: time.Now().Add(-10 * time.Second),
	}
	if err := WriteLockMetadata(lockFile, deadMeta); err != nil {
		t.Fatalf("WriteLockMetadata failed: %v", err)
	}

	fl, err := NewFileLockWithConfig(lockFile, FileLockConfig{
		StaleLockTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewFileLock failed: %v", err)
	}
	defer func() { _ = fl.Close() }()

	// TryLock should detect dead PID, reclaim the stale lock, and succeed
	acquired, err := fl.TryLock()
	if err != nil {
		t.Fatalf("TryLock failed: %v", err)
	}
	if !acquired {
		t.Fatalf("expected TryLock to reclaim stale lock with dead PID")
	}

	// Verify new lock has current PID
	newMeta, err := ReadLockMetadata(lockFile)
	if err != nil {
		t.Fatalf("ReadLockMetadata failed: %v", err)
	}
	if newMeta.PID == 9999999 || newMeta.PID == 0 {
		t.Errorf("expected reclaimed lock to have active process PID, got %d", newMeta.PID)
	}

	_ = fl.Unlock()
}

func TestFileLock_StaleLockRecovery_TTLExpired(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "expired.lock")

	// Write lock metadata from 10 minutes ago
	oldMeta := &LockMetadata{
		PID:       1234,
		CreatedAt: time.Now().Add(-10 * time.Minute),
	}
	if err := WriteLockMetadata(lockFile, oldMeta); err != nil {
		t.Fatalf("WriteLockMetadata failed: %v", err)
	}

	// Configure 1 minute TTL
	fl, err := NewFileLockWithConfig(lockFile, FileLockConfig{
		StaleLockTTL: 1 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewFileLock failed: %v", err)
	}
	defer fl.Close()

	acquired, err := fl.TryLock()
	if err != nil {
		t.Fatalf("TryLock failed: %v", err)
	}
	if !acquired {
		t.Fatalf("expected TryLock to reclaim TTL-expired stale lock")
	}

	_ = fl.Unlock()
}

func TestFileLock_ReclaimIfStale_RespectsDeadPIDGraceWindow(t *testing.T) {
	tmpDir := t.TempDir()
	lockFile := filepath.Join(tmpDir, "fresh_dead_pid.lock")

	holder, err := NewFileLockWithConfig(lockFile, FileLockConfig{
		StaleLockTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewFileLock holder failed: %v", err)
	}
	defer func() { _ = holder.Close() }()

	if err := holder.Lock(); err != nil {
		t.Fatalf("holder.Lock failed: %v", err)
	}
	defer func() { _ = holder.Unlock() }()

	// Simulate a freshly exited previous holder's PID still present on disk while a live
	// holder owns flock (before writeOwnershipMetadata completes).
	freshDeadMeta := &LockMetadata{
		PID:       9999999,
		CreatedAt: time.Now().UTC(),
	}
	if err := WriteLockMetadata(lockFile, freshDeadMeta); err != nil {
		t.Fatalf("WriteLockMetadata failed: %v", err)
	}

	contender, err := NewFileLockWithConfig(lockFile, FileLockConfig{
		StaleLockTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewFileLock contender failed: %v", err)
	}
	defer func() { _ = contender.Close() }()

	acquired, err := contender.TryLock()
	if err != nil {
		t.Fatalf("contender.TryLock returned unexpected error: %v", err)
	}
	if acquired {
		_ = contender.Unlock()
		t.Fatalf("contender.TryLock reclaimed a lock within the dead-PID grace window while live holder held flock")
	}
}

func TestFileLock_ConcurrentStaleReclaim_NoSplitInodeTwoOwners(t *testing.T) {
	tmpDir := t.TempDir()
	const rounds = 20
	const contenders = 8

	for round := range rounds {
		lockFile := filepath.Join(tmpDir, fmt.Sprintf("concurrent_stale_%d.lock", round))

		// Simulate an abandoned/hung process still holding flock on an expired lock file.
		staleMeta := &LockMetadata{
			PID:       os.Getpid(),
			CreatedAt: time.Now().UTC().Add(-10 * time.Second),
		}
		if err := WriteLockMetadata(lockFile, staleMeta); err != nil {
			t.Fatalf("round %d WriteLockMetadata failed: %v", round, err)
		}
		heldFD, err := fileutil.OpenFile(lockFile, fileutil.O_RDWR, paths.FilePerm644)
		if err != nil {
			t.Fatalf("round %d OpenFile failed: %v", round, err)
		}
		if err := syscallutil.FileFlock(heldFD, syscallutil.LockEx|syscallutil.LockNB); err != nil {
			_ = heldFD.Close()
			t.Fatalf("round %d FileFlock failed: %v", round, err)
		}

		var winners atomic.Int32
		var activeHolders atomic.Int32
		var maxActive atomic.Int32
		var rejections atomic.Int32
		var wg sync.WaitGroup
		errCh := make(chan error, contenders)
		start := make(chan struct{})
		releaseWinners := make(chan struct{})

		for i := range contenders {
			id := i
			wg.Add(1)
			goroutinelabels.NewGoroutine("storage_stale_reclaim_test", "concurrent stale FileLock reclamation").StartSimple(func() {
				defer wg.Done()
				fl, newErr := NewFileLockWithConfig(lockFile, FileLockConfig{
					StaleLockTTL: 5 * time.Second,
				})
				if newErr != nil {
					errCh <- fmt.Errorf("round %d contender %d NewFileLockWithConfig: %w", round, id, newErr)
					return
				}
				defer func() { _ = fl.Close() }()

				<-start
				acquired, tryErr := fl.TryLock()
				if tryErr != nil {
					errCh <- fmt.Errorf("round %d contender %d TryLock: %w", round, id, tryErr)
					return
				}
				if acquired {
					cur := activeHolders.Add(1)
					for {
						prev := maxActive.Load()
						if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
							break
						}
					}
					winners.Add(1)
					<-releaseWinners
					activeHolders.Add(-1)
					if unlErr := fl.Unlock(); unlErr != nil {
						errCh <- fmt.Errorf("round %d contender %d Unlock: %w", round, id, unlErr)
					}
				} else {
					rejections.Add(1)
				}
			})
		}

		close(start)
		waitTimer := time.NewTimer(2 * time.Second)
		waitTicker := time.NewTicker(2 * time.Millisecond)
		for winners.Load() < 1 || winners.Load()+rejections.Load() != contenders {
			select {
			case <-waitTimer.C:
				goto waitRoundDone
			case <-waitTicker.C:
			}
		}
	waitRoundDone:
		waitTimer.Stop()
		waitTicker.Stop()
		close(releaseWinners)
		wg.Wait()
		close(errCh)

		_ = syscallutil.FileFlock(heldFD, syscallutil.LockUn)
		_ = heldFD.Close()

		for err := range errCh {
			t.Fatal(err)
		}
		if got := maxActive.Load(); got != 1 {
			t.Fatalf("round %d split-inode stale reclaim two-owners violation: maxActive=%d, want 1", round, got)
		}
		if got := winners.Load(); got != 1 {
			t.Fatalf("round %d split-inode stale reclaim violation: expected exactly 1 winner, got %d", round, got)
		}
	}

	// Ensure no coordinator sidecar files remain on disk.
	entries, err := fileutil.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".lock" {
			t.Fatalf("unexpected leftover file after stale reclaim: %s", entry.Name())
		}
	}
}
