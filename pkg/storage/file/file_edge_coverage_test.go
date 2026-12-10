package file

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/metricsrecording"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEdgeCoverage_MetricsSnapshotAndDerived(t *testing.T) {
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	m := &FileLockMetrics{}
	snap, derived := m.SnapshotAndDerived()
	if snap.TotalAcquisitions != 0 || derived.SuccessRate != 0 || derived.ContentionRate != 0 {
		t.Fatalf("unexpected non-zero initial metrics: %+v %+v", snap, derived)
	}

	m.RecordAcquisition(10 * time.Millisecond)
	m.RecordContention()
	m.RecordContentionAttempt()
	m.RecordFailure()
	m.RecordTimeout(5 * time.Millisecond)
	m.IncrementHolders()
	m.DecrementHolders()

	snap, derived = m.SnapshotAndDerived()
	if snap.TotalAcquisitions != 1 || snap.GetTotalOperations() != 1 || derived.AvgAcquisitionTime <= 0 || derived.AvgWaitTime <= 0 {
		t.Fatalf("expected populated derived metrics: %+v %+v", snap, derived)
	}
	if derived.ContentionRate <= 0 || derived.SuccessRate <= 0 {
		t.Fatalf("expected positive rates: %+v", derived)
	}
}

func TestEdgeCoverage_DetermineResourceTypeAndStoreErrors(t *testing.T) {
	t.Parallel()

	s := NewAutoCleanupStrategy()
	cases := map[string]string{
		"/repo/.zqk/objects.index.lock": "index",
		"/repo/cache/entries.lock":      "cache",
		"/repo/.zqk/internal/data.lock": "system_object",
		"/repo/process/goals/g1.lock":   "public_object",
		"/tmp/random/other.lock":        "file",
	}
	for p, want := range cases {
		if got := s.determineResourceType(p); got != want {
			t.Fatalf("determineResourceType(%q) = %q, want %q", p, got, want)
		}
	}

	// NewStore fails when base path is an existing regular file.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := NewStore(blocker); err == nil {
		t.Fatalf("expected NewStore error when root is a file")
	}
}

func TestEdgeCoverage_FileLockContentionStaleAndWithLock(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "test.lock")

	// ReadLockMetadata on missing, empty, plaintext PID, and corrupt files.
	if _, err := ReadLockMetadata(filepath.Join(tmpDir, "missing.lock")); err == nil {
		t.Fatalf("expected error on missing metadata file")
	}
	emptyPath := filepath.Join(tmpDir, "empty.lock")
	_ = fileutil.WriteStandardFile(emptyPath, []byte("   "))
	if meta, err := ReadLockMetadata(emptyPath); err != nil || meta.PID != 0 {
		t.Fatalf("expected zero metadata for empty file, got (%+v, %v)", meta, err)
	}
	pidPath := filepath.Join(tmpDir, "pid.lock")
	_ = fileutil.WriteStandardFile(pidPath, []byte("12345\n"))
	if meta, err := ReadLockMetadata(pidPath); err != nil || meta.PID != 12345 {
		t.Fatalf("expected PID 12345 for plaintext file, got (%+v, %v)", meta, err)
	}
	corruptPath := filepath.Join(tmpDir, "corrupt.lock")
	_ = fileutil.WriteStandardFile(corruptPath, []byte("{bad-json"))
	if meta, err := ReadLockMetadata(corruptPath); err != nil || meta.PID != 0 {
		t.Fatalf("expected zero metadata for corrupt file, got (%+v, %v)", meta, err)
	}
	if err := WriteLockMetadata(corruptPath, nil); err != nil {
		t.Fatalf("expected nil error for nil metadata, got %v", err)
	}

	// Acquire lock1; lock2 TryLock returns false and LockWithTimeout times out.
	lock1, err := NewFileLock(lockPath)
	if err != nil {
		t.Fatalf("NewFileLock 1: %v", err)
	}
	defer func() { _ = lock1.Close() }()

	if err := lock1.Lock(); err != nil {
		t.Fatalf("lock1.Lock: %v", err)
	}

	lock2, err := NewFileLock(lockPath)
	if err != nil {
		t.Fatalf("NewFileLock 2: %v", err)
	}
	defer func() { _ = lock2.Close() }()

	acquired, err := lock2.TryLock()
	if err != nil || acquired {
		t.Fatalf("expected TryLock=(false, nil) while held, got (%v, %v)", acquired, err)
	}
	if err := lock2.LockWithTimeout(50 * time.Millisecond); err == nil {
		t.Fatalf("expected timeout from LockWithTimeout while held")
	}

	// Test reopenLockFileLocked after unlinking underlying lock file.
	_ = fileutil.Remove(lockPath)
	if err := lock1.reopenLockFileLocked(); err != nil {
		t.Fatalf("reopenLockFileLocked failed: %v", err)
	}
	if err := lock1.Unlock(); err != nil {
		t.Fatalf("lock1.Unlock: %v", err)
	}

	// WithLock and WithLockTimeout propagate callback errors and release cleanly.
	sentinel := errors.New("callback-err")
	if err := lock1.WithLock(func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel from WithLock, got %v", err)
	}
	if err := lock1.WithLockTimeout(time.Second, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel from WithLockTimeout, got %v", err)
	}

	// Stale lock reclamation with dead PID + old timestamp.
	stalePath := filepath.Join(tmpDir, "stale.lock")
	staleMeta := &LockMetadata{
		PID:       999999999,
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
		JobID:     "test-job",
	}
	if err := WriteLockMetadata(stalePath, staleMeta); err != nil {
		t.Fatalf("WriteLockMetadata: %v", err)
	}
	staleLock, err := NewFileLockWithConfig(stalePath, FileLockConfig{
		StaleLockTTL:  1 * time.Millisecond,
		EnableMetrics: true,
	})
	if err != nil {
		t.Fatalf("NewFileLockWithConfig: %v", err)
	}
	defer func() { _ = staleLock.Close() }()
	_ = staleLock.reclaimIfStale()
}

func TestEdgeCoverage_StrategiesAndShards(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// PersistentLockStrategy AcquireLock, IsLocked, CleanupStaleLocks, Release.
	pers := NewPersistentLockStrategy()
	pPath := filepath.Join(tmpDir, "pers.lock")
	handle, err := pers.AcquireLock(pPath, time.Second)
	if err != nil {
		t.Fatalf("PersistentLockStrategy.AcquireLock: %v", err)
	}
	if !handle.IsLocked() {
		t.Fatalf("expected IsLocked=true while held")
	}
	if err := handle.Release(); err != nil {
		t.Fatalf("handle.Release: %v", err)
	}
	if handle.IsLocked() {
		t.Fatalf("expected IsLocked=false after Release")
	}
	// Second Release returns already-closed error cleanly without panicking.
	if err := handle.Release(); err == nil {
		t.Fatalf("expected error on second handle.Release after close")
	}
	_ = pers.CleanupStaleLocks(pPath)

	// PersistentLockStrategy AcquireLock timeout when lock is held.
	h1, err := pers.AcquireLock(pPath, time.Second)
	if err != nil {
		t.Fatalf("pers.AcquireLock h1: %v", err)
	}
	if _, err := pers.AcquireLock(pPath, 40*time.Millisecond); err == nil {
		t.Fatalf("expected timeout from held PersistentLockStrategy.AcquireLock")
	}
	_ = h1.Release()

	// AutoCleanupStrategy WithFileLock error path & timeout while held.
	autoStrat := NewAutoCleanupStrategy()
	autoPath := filepath.Join(tmpDir, "auto.lock")
	sentinel := errors.New("fn-failed")
	if err := WithFileLock(autoStrat, autoPath, time.Second, func() error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel from WithFileLock, got %v", err)
	}
	ah1, err := autoStrat.AcquireLock(autoPath, time.Second)
	if err != nil {
		t.Fatalf("autoStrat.AcquireLock ah1: %v", err)
	}
	if _, err := autoStrat.AcquireLock(autoPath, 40*time.Millisecond); err == nil {
		t.Fatalf("expected timeout from held AutoCleanupStrategy.AcquireLock")
	}
	_ = ah1.Release()

	// ShardedFileLockStrategy ShardForKey with empty and non-empty keys.
	sharded := NewShardedFileLockStrategy(4, tmpDir)
	if sharded.ShardForKey("") < 0 || sharded.ShardForKey("GOAL-1") < 0 {
		t.Fatalf("expected non-negative shard index")
	}
	defaultSharded := NewShardedFileLockStrategy(0, tmpDir)
	if defaultSharded.ShardForKey("REQ-1") < 0 {
		t.Fatalf("expected non-negative shard index for default shard count")
	}
}
