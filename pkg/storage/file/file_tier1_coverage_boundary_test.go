package file

import (
	"math"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTier1Boundary_ClosedHandleLockTryLockUnlockAndMetadata(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "closed-fd.lock")

	fl := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true})
	if err := fl.file.Close(); err != nil {
		t.Fatalf("close underlying fd: %v", err)
	}

	// Closed non-nil fd forces EBADF error paths in Lock, TryLock, metadata helpers, and Unlock.
	if err := fl.Lock(); err == nil {
		t.Fatal("expected Lock error on closed file descriptor")
	}
	if acq, err := fl.TryLock(); acq || err == nil {
		t.Fatalf("expected TryLock error on closed file descriptor, got (%v, %v)", acq, err)
	}

	fl.writeOwnershipMetadata()
	fl.clearOwnershipMetadata()

	fl.locked = true
	if err := fl.Unlock(); err == nil {
		t.Fatal("expected Unlock error on closed file descriptor")
	}
	fl.locked = false
	fl.file = nil
}

func TestTier1Boundary_ReclaimRemoveFailureAndAutoCleanupReadOnly(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// 1. reclaimIfStale remove error path inside read-only directory when coordinator file already exists.
	roReclaimDir := filepath.Join(tmpDir, "ro-reclaim")
	mustMakeDir(t, roReclaimDir)
	stalePath := filepath.Join(roReclaimDir, "stale.lock")
	coordPath := stalePath + ".reclaim"
	mustWriteFile(t, coordPath, nil)

	holder := mustNewLock(t, stalePath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
	reclaimer := mustNewLock(t, stalePath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Millisecond})
	t.Cleanup(func() {
		mustCloseLock(t, holder)
		mustCloseLock(t, reclaimer)
	})
	if err := holder.Lock(); err != nil {
		t.Fatalf("holder.Lock: %v", err)
	}
	writeStaleLockContent(t, stalePath)
	mustMakeReadOnlyDir(t, roReclaimDir)

	if reclaimer.reclaimIfStale() {
		t.Fatal("expected reclaimIfStale=false when directory denies unlink")
	}

	// 2. AutoCleanupStrategy Release handles non-NotExist remove error cleanly in read-only directory.
	roAutoDir := filepath.Join(tmpDir, "ro-auto")
	mustMakeDir(t, roAutoDir)
	autoPath := filepath.Join(roAutoDir, "auto.lock")
	strat := NewAutoCleanupStrategy()
	handle, err := strat.AcquireLock(autoPath, time.Second)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	mustMakeReadOnlyDir(t, roAutoDir)
	if err := handle.Release(); err != nil {
		t.Fatalf("expected non-critical cleanup remove error to be ignored, got %v", err)
	}
}

func TestTier1Boundary_BlockingLockReopenFailureAfterDirectoryReplacement(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "replace-dir.lock")
	holder := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: -1})
	waiter := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: -1})
	t.Cleanup(func() {
		mustCloseLock(t, holder)
		mustCloseLock(t, waiter)
	})

	if err := holder.Lock(); err != nil {
		t.Fatalf("holder.Lock: %v", err)
	}
	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("storage_file_tier1_test", "blocking lock wakeup dir replacement").StartSimple(func() {
		done <- waiter.Lock()
	})

	for waiter.mu.TryLock() {
		waiter.mu.Unlock()
		runtime.Gosched()
	}
	timer := time.NewTimer(50 * time.Millisecond)
	<-timer.C

	mustRemovePath(t, lockPath)
	mustMakeDir(t, lockPath)
	if err := holder.Unlock(); err != nil {
		t.Fatalf("holder.Unlock: %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("expected waiter.Lock to fail when unlinked lock path is replaced by directory")
	}
}

func TestTier1Boundary_StrategyMetricsAndShardedBitmaskGuard(t *testing.T) {
	// Run non-parallel so metricsrecording disabled state is deterministic.
	sm := &FileLockStrategyMetrics{
		StrategyAcquisitions: make(map[string]int64),
		StrategyFailures:     make(map[string]int64),
		StrategyTimeouts:     make(map[string]int64),
		ResourceTypeCounts:   make(map[string]int64),
		ResourceContention:   make(map[string]int64),
	}
	if !metricsrecording.Enabled() {
		sm.RecordFailure("auto-cleanup", "file")
		if sm.GetSnapshot().GetTotalOperations() != 0 {
			t.Fatal("expected RecordFailure no-op when metrics recording disabled")
		}
	}

	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	sm.RecordAcquisition("auto-cleanup", "system_object", 8*time.Millisecond)
	sm.RecordAcquisition("auto-cleanup", "public_object", 4*time.Millisecond)
	snap := sm.GetSnapshot()
	if snap.SystemObjectLocks != 1 || snap.PublicObjectLocks != 1 {
		t.Fatalf("expected system/public object lock counts 1/1, got %d/%d", snap.SystemObjectLocks, snap.PublicObjectLocks)
	}

	if math.MaxInt > 0x7FFFFFFF {
		maskedZero := &ShardedFileLockStrategy{shardCount: 1 << 31}
		if got := maskedZero.ShardForKey("resource-key"); got != 0 {
			t.Fatalf("expected shard 0 when masked shardCount is 0, got %d", got)
		}
	}

	// Ensure unused paths import is not needed; verify LockPathForKey with valid dir.
	dir := t.TempDir()
	sharded := NewShardedFileLockStrategy(4, dir)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if got := sharded.LockPathForKey("key"); filepath.Dir(got) != dir {
		t.Fatalf("unexpected lock path %q", got)
	}
}
