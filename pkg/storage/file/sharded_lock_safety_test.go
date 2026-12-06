package file

import (
	"path/filepath"
	"testing"
	"time"
)

func TestShardedFileLockStrategy_NilReceiverAndNilFnGuards(t *testing.T) {
	var nilStrat *ShardedFileLockStrategy
	if got := nilStrat.ShardForKey("k"); got != 0 {
		t.Fatalf("expected 0 from nil ShardForKey, got %d", got)
	}
	if got := nilStrat.LockPathForKey("k"); got != "" {
		t.Fatalf("expected empty string from nil LockPathForKey, got %q", got)
	}
	if _, err := nilStrat.AcquireShardLock("k", time.Second); err == nil {
		t.Fatalf("expected error from nil AcquireShardLock")
	}
	if _, err := nilStrat.AcquireLock("p", time.Second); err == nil {
		t.Fatalf("expected error from nil AcquireLock")
	}
	if err := nilStrat.CleanupStaleLocks("p"); err == nil {
		t.Fatalf("expected error from nil CleanupStaleLocks")
	}
	if err := WithShardedFileLock(nilStrat, "k", time.Second, nil); err != nil {
		t.Fatalf("expected nil error from WithShardedFileLock with nil fn, got %v", err)
	}

	uninit := &ShardedFileLockStrategy{}
	if _, err := uninit.AcquireShardLock("k", time.Second); err == nil {
		t.Fatalf("expected error from uninitialized AcquireShardLock")
	}
}

func TestWriteLockMetadata_AtomicWriteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	want := &LockMetadata{PID: 4242, JobID: "job-1"}
	if err := WriteLockMetadata(path, want); err != nil {
		t.Fatalf("WriteLockMetadata: %v", err)
	}
	got, err := ReadLockMetadata(path)
	if err != nil {
		t.Fatalf("ReadLockMetadata: %v", err)
	}
	if got.PID != want.PID || got.JobID != want.JobID {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
}
