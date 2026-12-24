package file

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func mustCloseLock(t *testing.T, fl *FileLock) {
	t.Helper()
	if err := fl.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Fatalf("close file lock: %v", err)
	}
}

func mustNewLock(t *testing.T, path string, cfg FileLockConfig) *FileLock {
	t.Helper()
	fl, err := NewFileLockWithConfig(path, cfg)
	if err != nil {
		t.Fatalf("NewFileLockWithConfig(%s): %v", path, err)
	}
	return fl
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.WriteStandardFile(path, data); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}

func mustMakeDir(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustRemovePath(t *testing.T, path string) {
	t.Helper()
	if err := fileutil.Remove(path); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("remove %s: %v", path, err)
	}
}

func mustMakeReadOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod read-only %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil && !os.IsNotExist(err) {
			t.Errorf("restore dir perm %s: %v", dir, err)
		}
	})
}

func writeStaleLockContent(t *testing.T, lockPath string) {
	t.Helper()
	oldTime := time.Now().UTC().Add(-2 * time.Hour)
	meta := &LockMetadata{PID: 999999999, CreatedAt: oldTime, JobID: "stale-job"}
	if err := WriteLockMetadata(lockPath, meta); err != nil {
		t.Fatalf("WriteLockMetadata: %v", err)
	}
	if err := fileutil.Chtimes(lockPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes stale lock: %v", err)
	}
}

func TestBoundary_StoreWriteParentBlockerAndReadOnly(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	store, err := NewStore(baseDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	blocker := filepath.Join(baseDir, "blocker")
	mustWriteFile(t, blocker, []byte("regular-file"))
	if err := store.Write(filepath.Join("blocker", "nested.txt"), []byte("payload")); err == nil {
		t.Fatal("expected Write to fail when parent component is a regular file")
	}

	roDir := filepath.Join(baseDir, "readonly")
	mustMakeDir(t, roDir)
	mustMakeReadOnlyDir(t, roDir)
	if err := store.Write(filepath.Join("readonly", "denied.txt"), []byte("payload")); err == nil {
		t.Fatal("expected Write to fail inside read-only directory")
	}
	if _, err := store.Read("missing.txt"); err == nil {
		t.Fatal("expected Read to fail on missing object")
	}
}

func TestBoundary_NewFileLockWithConfigErrors(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	blocker := filepath.Join(tmpDir, "blocker-file")
	mustWriteFile(t, blocker, []byte("x"))
	if _, err := NewFileLockWithConfig(filepath.Join(blocker, "child.lock"), FileLockConfig{EnableMetrics: true}); err == nil {
		t.Fatal("expected NewFileLockWithConfig to fail when parent dir is a regular file")
	}

	dirAsLock := filepath.Join(tmpDir, "existing-dir")
	mustMakeDir(t, dirAsLock)
	if _, err := NewFileLockWithConfig(dirAsLock, FileLockConfig{EnableMetrics: true}); err == nil {
		t.Fatal("expected NewFileLockWithConfig to fail when lock path is an existing directory")
	}
}

func TestBoundary_FileLockAlreadyHeldAndNilFileReopen(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "reopen.lock")

	fl := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true})
	t.Cleanup(func() { mustCloseLock(t, fl) })

	if err := fl.Lock(); err != nil {
		t.Fatalf("initial Lock: %v", err)
	}
	if err := fl.Lock(); err == nil || !strings.Contains(err.Error(), ConstMiscFileLockAlreadyHeld) {
		t.Fatalf("expected already-held error on second Lock, got %v", err)
	}
	if acquired, err := fl.TryLock(); acquired || err == nil || !strings.Contains(err.Error(), ConstMiscFileLockAlreadyHeld) {
		t.Fatalf("expected already-held error on TryLock, got (%v, %v)", acquired, err)
	}
	if err := fl.Close(); err != nil {
		t.Fatalf("Close while held: %v", err)
	}

	// After Close (fl.file == nil), Lock should reopen and succeed.
	if err := fl.Lock(); err != nil {
		t.Fatalf("Lock after Close should reopen: %v", err)
	}
	if err := fl.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	// Replace lock file with a directory so reopen fails closed in Lock, TryLock, and LockWithTimeout.
	mustRemovePath(t, lockPath)
	mustMakeDir(t, lockPath)
	if err := fl.Lock(); err == nil {
		t.Fatal("expected Lock to fail closed when reopen hits directory")
	}
	if acquired, err := fl.TryLock(); acquired || err == nil {
		t.Fatalf("expected TryLock to fail closed when reopen hits directory, got (%v, %v)", acquired, err)
	}
	if err := fl.LockWithTimeout(20 * time.Millisecond); err == nil {
		t.Fatal("expected LockWithTimeout to fail closed when reopen hits directory")
	}
}

func TestBoundary_FileLockInodeMismatchAndNilHelpers(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Exercise nil/empty guard paths on internal helpers.
	emptyPathLock := &FileLock{}
	if !emptyPathLock.verifyInodeLocked() {
		t.Fatal("expected empty filePath verifyInodeLocked=true")
	}
	nilFileLock := &FileLock{filePath: filepath.Join(tmpDir, "x.lock")}
	if nilFileLock.verifyInodeLocked() {
		t.Fatal("expected nil file verifyInodeLocked=false")
	}
	nilFileLock.writeOwnershipMetadata()
	nilFileLock.clearOwnershipMetadata()

	// Unlink before Lock(): acquires unlinked inode, detects mismatch, reopens live inode.
	lockPath := filepath.Join(tmpDir, "unlinked.lock")
	fl := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true})
	t.Cleanup(func() { mustCloseLock(t, fl) })
	mustRemovePath(t, lockPath)
	if err := fl.Lock(); err != nil {
		t.Fatalf("Lock after unlink should reopen: %v", err)
	}
	if err := fl.Unlock(); err != nil {
		t.Fatalf("Unlock after reopen: %v", err)
	}

	// Unlink and replace with directory before Lock() and TryLock(): reopen fails closed.
	mustRemovePath(t, lockPath)
	mustMakeDir(t, lockPath)
	if err := fl.Lock(); err == nil {
		t.Fatal("expected Lock to fail when unlinked path replaced by directory")
	}

	tryPath := filepath.Join(tmpDir, "try-unlinked.lock")
	flTry := mustNewLock(t, tryPath, FileLockConfig{EnableMetrics: true})
	t.Cleanup(func() { mustCloseLock(t, flTry) })
	mustRemovePath(t, tryPath)
	acquired, err := flTry.TryLock()
	if err != nil || !acquired {
		t.Fatalf("TryLock after unlink should reopen and acquire, got (%v, %v)", acquired, err)
	}
	if err := flTry.Unlock(); err != nil {
		t.Fatalf("Unlock flTry: %v", err)
	}
	mustRemovePath(t, tryPath)
	mustMakeDir(t, tryPath)
	if acq, err := flTry.TryLock(); acq || err == nil {
		t.Fatalf("expected TryLock reopen failure on directory, got (%v, %v)", acq, err)
	}
}

func TestBoundary_FileLockContentionUnlinkedInode(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Lock1 holds lock, Lock2 opens same inode, Lock1 unlinks path -> Lock2 hits EWouldBlock + !verifyInodeLocked.
	for _, useBlocking := range []bool{false, true} {
		name := "trylock-contend.lock"
		if useBlocking {
			name = "lock-contend.lock"
		}
		lockPath := filepath.Join(tmpDir, name)
		holder := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
		contender := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
		t.Cleanup(func() {
			mustCloseLock(t, holder)
			mustCloseLock(t, contender)
		})

		if err := holder.Lock(); err != nil {
			t.Fatalf("holder.Lock: %v", err)
		}
		mustRemovePath(t, lockPath)
		if useBlocking {
			if err := contender.Lock(); err != nil {
				t.Fatalf("contender.Lock after holder unlink: %v", err)
			}
		} else {
			acq, err := contender.TryLock()
			if err != nil || !acq {
				t.Fatalf("contender.TryLock after holder unlink: (%v, %v)", acq, err)
			}
		}
		if err := contender.Unlock(); err != nil {
			t.Fatalf("contender.Unlock: %v", err)
		}

		// Now replace path with directory while holder still holds original unlinked inode.
		contender2 := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
		t.Cleanup(func() { mustCloseLock(t, contender2) })
		if err := contender.Lock(); err != nil {
			t.Fatalf("re-acquire contender: %v", err)
		}
		mustRemovePath(t, lockPath)
		mustMakeDir(t, lockPath)
		if useBlocking {
			if err := contender2.Lock(); err == nil {
				t.Fatal("expected Lock reopen failure under EWouldBlock + directory")
			}
		} else {
			if acq, err := contender2.TryLock(); acq || err == nil {
				t.Fatalf("expected TryLock reopen failure under EWouldBlock + directory, got (%v, %v)", acq, err)
			}
		}
	}
}

func TestBoundary_FileLockBlockingWakeupAndUnlinkedWakeup(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	for _, unlinkBeforeUnlock := range []bool{false, true} {
		name := "blocking-wakeup.lock"
		if unlinkBeforeUnlock {
			name = "blocking-unlink-wakeup.lock"
		}
		lockPath := filepath.Join(tmpDir, name)
		holder := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
		waiter := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
		t.Cleanup(func() {
			mustCloseLock(t, holder)
			mustCloseLock(t, waiter)
		})

		if err := holder.Lock(); err != nil {
			t.Fatalf("holder.Lock: %v", err)
		}
		done := make(chan error, 1)
		goroutinelabels.NewGoroutine("storage_file_boundary_test", "blocking file lock waiter").StartSimple(func() {
			done <- waiter.Lock()
		})

		// Wait until waiter has acquired waiter.mu (entered Lock closure).
		for waiter.mu.TryLock() {
			waiter.mu.Unlock()
			runtime.Gosched()
		}
		// Give waiter a brief yield via timer channel to reach blocking flock.
		timer := time.NewTimer(15 * time.Millisecond)
		<-timer.C

		if unlinkBeforeUnlock {
			mustRemovePath(t, lockPath)
		}
		if err := holder.Unlock(); err != nil {
			t.Fatalf("holder.Unlock: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("waiter.Lock failed: %v", err)
		}
		if err := waiter.Unlock(); err != nil {
			t.Fatalf("waiter.Unlock: %v", err)
		}
	}
}

func TestBoundary_FileLockStaleReclaimAndCoordinatorContention(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Guard branches on reclaimIfStale.
	if (&FileLock{}).reclaimIfStale() {
		t.Fatal("expected false for empty FileLock")
	}
	if (&FileLock{filePath: filepath.Join(tmpDir, "a.lock"), config: FileLockConfig{StaleLockTTL: 0}}).reclaimIfStale() {
		t.Fatal("expected false for zero StaleLockTTL")
	}

	// Coordinator contention: hold .reclaim coordinator lock so reclaimIfStale returns false.
	coordLockPath := filepath.Join(tmpDir, "coord-contend.lock")
	writeStaleLockContent(t, coordLockPath)
	flCoord := mustNewLock(t, coordLockPath, FileLockConfig{StaleLockTTL: time.Millisecond, EnableMetrics: true})
	t.Cleanup(func() { mustCloseLock(t, flCoord) })
	coordFile, ok := syscallutil.AcquireCoordinatorLock(coordLockPath+".reclaim", paths.FilePerm600)
	if !ok {
		t.Fatal("failed to acquire coordinator lock")
	}
	if flCoord.reclaimIfStale() {
		t.Fatal("expected reclaimIfStale=false while coordinator lock is held")
	}
	syscallutil.ReleaseCoordinatorLock(coordLockPath+".reclaim", coordFile)

	// Unlinked inode inside reclaimIfStale returns false and reopens.
	mustRemovePath(t, coordLockPath)
	writeStaleLockContent(t, coordLockPath)
	if flCoord.reclaimIfStale() {
		t.Fatal("expected reclaimIfStale=false when fl.file points to unlinked inode")
	}

	// Stale reclaim while another handle holds flock (exercises unlink+reopen+lock in TryLock and Lock).
	for _, useLock := range []bool{false, true} {
		name := "stale-trylock.lock"
		if useLock {
			name = "stale-lock.lock"
		}
		stalePath := filepath.Join(tmpDir, name)
		holder := mustNewLock(t, stalePath, FileLockConfig{StaleLockTTL: time.Hour, EnableMetrics: true})
		reclaimer := mustNewLock(t, stalePath, FileLockConfig{StaleLockTTL: time.Millisecond, EnableMetrics: true})
		t.Cleanup(func() {
			mustCloseLock(t, holder)
			mustCloseLock(t, reclaimer)
		})
		if err := holder.Lock(); err != nil {
			t.Fatalf("holder.Lock: %v", err)
		}
		writeStaleLockContent(t, stalePath)
		if useLock {
			if err := reclaimer.Lock(); err != nil {
				t.Fatalf("reclaimer.Lock on stale lock: %v", err)
			}
		} else {
			acq, err := reclaimer.TryLock()
			if err != nil || !acq {
				t.Fatalf("reclaimer.TryLock on stale lock: (%v, %v)", acq, err)
			}
		}
		if err := reclaimer.Unlock(); err != nil {
			t.Fatalf("reclaimer.Unlock: %v", err)
		}
	}
}

func TestBoundary_FileLockEarlyBailoutAndWithLockErrors(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "bailout.lock")

	holder := mustNewLock(t, lockPath, FileLockConfig{EnableMetrics: true, StaleLockTTL: time.Hour})
	t.Cleanup(func() { mustCloseLock(t, holder) })
	if err := holder.Lock(); err != nil {
		t.Fatalf("holder.Lock: %v", err)
	}

	// Early bailout triggered before full timeout.
	contender := mustNewLock(t, lockPath, FileLockConfig{
		EnableMetrics:         true,
		EarlyBailoutThreshold: time.Millisecond,
		StaleLockTTL:          time.Hour,
	})
	t.Cleanup(func() { mustCloseLock(t, contender) })
	if err := contender.LockWithTimeout(200 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "early bailout") {
		t.Fatalf("expected early bailout error, got %v", err)
	}
	if err := contender.WithLockTimeout(15*time.Millisecond, func() error { return nil }); err == nil {
		t.Fatal("expected WithLockTimeout error while held")
	}

	// WithLock fails when already held on same handle.
	if err := holder.WithLock(func() error { return nil }); err == nil {
		t.Fatal("expected WithLock error when already held")
	}
	if err := holder.Unlock(); err != nil {
		t.Fatalf("holder.Unlock: %v", err)
	}

	// Callback unlocks prematurely so defer Unlock logs swallowed error cleanly.
	if err := holder.WithLock(func() error { return holder.Unlock() }); err != nil {
		t.Fatalf("WithLock early-unlock callback: %v", err)
	}
	if err := holder.WithLockTimeout(time.Second, func() error { return holder.Unlock() }); err != nil {
		t.Fatalf("WithLockTimeout early-unlock callback: %v", err)
	}
}

type failingReleaseStrategy struct {
	releaseErr error
	acquireErr error
}

type failingReleaseHandle struct {
	err error
}

func (h *failingReleaseHandle) Release() error { return h.err }
func (h *failingReleaseHandle) IsLocked() bool { return false }

func (s *failingReleaseStrategy) AcquireLock(string, time.Duration) (LockHandle, error) {
	if s.acquireErr != nil {
		return nil, s.acquireErr
	}
	return &failingReleaseHandle{err: s.releaseErr}, nil
}

func (s *failingReleaseStrategy) CleanupStaleLocks(string) error { return nil }
func (s *failingReleaseStrategy) Name() string                   { return "failing-release" }

func TestBoundary_LockStrategyHandlesAndFailurePaths(t *testing.T) {
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	tmpDir := t.TempDir()

	// Nil fileLockHandle guards.
	nilHandle := &fileLockHandle{}
	if nilHandle.IsLocked() {
		t.Fatal("expected nil handle IsLocked=false")
	}
	if err := nilHandle.Release(); err != nil {
		t.Fatalf("expected nil handle Release=nil, got %v", err)
	}

	// Handle whose cleanup returns error still closes lock cleanly.
	fl := mustNewLock(t, filepath.Join(tmpDir, "cleanup-err.lock"), FileLockConfig{EnableMetrics: true})
	if err := fl.Lock(); err != nil {
		t.Fatalf("fl.Lock: %v", err)
	}
	hErrCleanup := &fileLockHandle{
		fileLock:     fl,
		resourceType: "file",
		strategyName: "test",
		acquiredAt:   time.Now(),
		cleanup:      func() error { return errors.New("cleanup-boom") },
	}
	if err := hErrCleanup.Release(); err != nil {
		t.Fatalf("Release should succeed despite cleanup error: %v", err)
	}

	// cleanupStaleLockFile Stat error (ENOTDIR) and Remove error (read-only dir).
	blocker := filepath.Join(tmpDir, "blocker")
	mustWriteFile(t, blocker, []byte("x"))
	if err := cleanupStaleLockFile(filepath.Join(blocker, "a.lock"), time.Minute); err == nil {
		t.Fatal("expected cleanupStaleLockFile stat error")
	}
	roDir := filepath.Join(tmpDir, "ro-stale")
	mustMakeDir(t, roDir)
	staleFile := filepath.Join(roDir, "old.lock")
	mustWriteFile(t, staleFile, []byte("old"))
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := fileutil.Chtimes(staleFile, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	mustMakeReadOnlyDir(t, roDir)
	if err := cleanupStaleLockFile(staleFile, time.Minute); err == nil {
		t.Fatal("expected cleanupStaleLockFile remove error in read-only dir")
	}

	// AcquireLock failure when parent is regular file, and PersistentLockStrategy Chtimes error on Release.
	autoStrat := NewAutoCleanupStrategy()
	if _, err := autoStrat.AcquireLock(filepath.Join(blocker, "x.lock"), 20*time.Millisecond); err == nil {
		t.Fatal("expected AcquireLock error when parent is file")
	}
	pers := NewPersistentLockStrategy()
	persPath := filepath.Join(tmpDir, "pers-removed.lock")
	ph, err := pers.AcquireLock(persPath, time.Second)
	if err != nil {
		t.Fatalf("pers.AcquireLock: %v", err)
	}
	mustRemovePath(t, persPath)
	if err := ph.Release(); err != nil {
		t.Fatalf("pers Release after remove: %v", err)
	}

	// WithFileLock AcquireLock error and Release error paths.
	if err := WithFileLock(&failingReleaseStrategy{acquireErr: errors.New("acq-fail")}, persPath, time.Second, func() error { return nil }); err == nil {
		t.Fatal("expected WithFileLock error on AcquireLock failure")
	}
	if err := WithFileLock(&failingReleaseStrategy{releaseErr: errors.New("rel-fail")}, persPath, time.Second, func() error { return nil }); err != nil {
		t.Fatalf("expected WithFileLock nil on non-critical Release failure, got %v", err)
	}

	// ShardedFileLockStrategy nil and invalid shardCount guards.
	var nilSharded *ShardedFileLockStrategy
	if nilSharded.ShardForKey("k") != 0 {
		t.Fatal("expected nil sharded ShardForKey=0")
	}
	if (&ShardedFileLockStrategy{shardCount: 0}).ShardForKey("k") != 0 {
		t.Fatal("expected zero shardCount ShardForKey=0")
	}
}
