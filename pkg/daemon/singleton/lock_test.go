package singleton

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func TestAcquireDaemonLock_SingleInstancePerProjectRoot(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Initialize valid root
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	// First instance acquires lock successfully
	lock1, err := AcquireDaemonLock(tmpDir, "ambient")
	if err != nil {
		t.Fatalf("expected first acquire to succeed, got: %v", err)
	}
	defer func() {
		if err := lock1.Release(); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()

	// Verify IsDaemonRunning reports true
	running, pid, err := IsDaemonRunning(tmpDir, "ambient")
	if err != nil {
		t.Fatalf("unexpected error checking running status: %v", err)
	}
	if !running {
		t.Fatalf("expected ambient daemon to be reported as running")
	}
	if pid != lock1.PID {
		t.Fatalf("expected reported PID %d, got %d", lock1.PID, pid)
	}

	// Second instance for same daemon name MUST fail
	lock2, err := AcquireDaemonLock(tmpDir, "ambient")
	if err == nil {
		if lock2 != nil {
			if err := lock2.Release(); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		}
		t.Fatalf("expected duplicate daemon acquire to fail, but succeeded")
	}

	var alreadyRunning *ErrDaemonAlreadyRunning
	if !errors.As(err, &alreadyRunning) {
		t.Fatalf("expected ErrDaemonAlreadyRunning, got: %v", err)
	}
	if alreadyRunning.DaemonName != "ambient" {
		t.Fatalf("expected daemon name 'ambient', got %q", alreadyRunning.DaemonName)
	}
	if alreadyRunning.PID != lock1.PID {
		t.Fatalf("expected owner PID %d, got %d", lock1.PID, alreadyRunning.PID)
	}

	// Distinct daemon name on same root succeeds
	lockOther, err := AcquireDaemonLock(tmpDir, "privileged-writer")
	if err != nil {
		t.Fatalf("expected distinct daemon to acquire lock, got: %v", err)
	}
	defer func() {
		if err := lockOther.Release(); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()

	// Release first lock, then acquire again succeeds
	if err := lock1.Release(); err != nil {
		t.Fatalf("failed to release lock1: %v", err)
	}

	lock1Reacquired, err := AcquireDaemonLock(tmpDir, "ambient")
	if err != nil {
		t.Fatalf("expected reacquire after release to succeed, got: %v", err)
	}
	defer func() {
		if err := lock1Reacquired.Release(); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()
}

func TestAcquireDaemonLock_RejectsNestedProjectRoot(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Top level has .zqk
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create top data dir: %v", err)
	}

	// Subfolder also has .zqk (nested violation)
	subDir := filepath.Join(tmpDir, "nested", "subproject")
	if err := fileutil.MkdirAll(filepath.Join(subDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create nested data dir: %v", err)
	}

	// Attempting to acquire a daemon lock on the nested subproject root must be rejected
	_, err := AcquireDaemonLock(subDir, "scheduler")
	if err == nil {
		t.Fatalf("expected daemon lock acquire on nested root to fail, but it succeeded")
	}
	if !errors.Is(err, paths.ErrNestedProjectRoot) {
		t.Fatalf("expected error wrapping paths.ErrNestedProjectRoot, got: %v", err)
	}
}

func TestRunGuarded_ExecutesAndReleases(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	executed := false
	err := RunGuarded(tmpDir, "steward", func() error {
		executed = true
		// Verify lock is held inside the closure
		running, _, checkErr := IsDaemonRunning(tmpDir, "steward")
		if checkErr != nil || !running {
			t.Errorf("expected steward daemon to be running inside RunGuarded, running=%v, err=%v", running, checkErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RunGuarded returned unexpected error: %v", err)
	}
	if !executed {
		t.Fatal("expected RunGuarded action to execute")
	}

	// Lock should be released after RunGuarded exits
	running, _, checkErr := IsDaemonRunning(tmpDir, "steward")
	if checkErr != nil || running {
		t.Errorf("expected steward daemon lock to be released after RunGuarded, running=%v, err=%v", running, checkErr)
	}
}

func TestGuard_AcquiresAndReleases(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	release, err := Guard(tmpDir, "overseer")
	if err != nil {
		t.Fatalf("Guard failed unexpectedly: %v", err)
	}

	// Verify lock is held
	running, _, checkErr := IsDaemonRunning(tmpDir, "overseer")
	if checkErr != nil || !running {
		t.Errorf("expected overseer daemon to be running while Guard is held, running=%v, err=%v", running, checkErr)
	}

	// Secondary acquisition should fail
	_, err2 := Guard(tmpDir, "overseer")
	if err2 == nil {
		t.Fatal("expected secondary Guard acquisition to fail while held")
	}

	release()

	// Lock should now be released
	running, _, checkErr = IsDaemonRunning(tmpDir, "overseer")
	if checkErr != nil || running {
		t.Errorf("expected overseer daemon lock to be released after release(), running=%v, err=%v", running, checkErr)
	}
}

func TestActiveDaemonPIDs(t *testing.T) {
	tmpDir := t.TempDir()

	pids, err := ActiveDaemonPIDs(tmpDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pids) != 0 {
		t.Fatalf("expected 0 active pids, got %d", len(pids))
	}

	release1, err := Guard(tmpDir, "overseer")
	if err != nil {
		t.Fatalf("Guard failed: %v", err)
	}
	defer release1()

	release2, err := Guard(tmpDir, "steward")
	if err != nil {
		t.Fatalf("Guard failed: %v", err)
	}
	defer release2()

	pids, err = ActiveDaemonPIDs(tmpDir)
	if err != nil {
		t.Fatalf("ActiveDaemonPIDs failed: %v", err)
	}
	if len(pids) != 2 {
		t.Fatalf("expected 2 active daemons, got %d", len(pids))
	}

	self := os.Getpid()
	if pids["overseer"] != self || pids["steward"] != self {
		t.Fatalf("expected overseer and steward PID %d, got %v", self, pids)
	}
}

func TestIsForeignLock_CanonicalPaths(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	realDir := filepath.Join(tmpDir, "real-project")
	if err := fileutil.MkdirAll(realDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	linkDir := filepath.Join(tmpDir, "symlink-project")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	if IsForeignLock(realDir, linkDir) {
		t.Fatalf("expected symlink to same project not to be foreign")
	}
	if IsForeignLock("", realDir) {
		t.Fatalf("expected empty lock project_root (legacy) not to be foreign")
	}
	if !IsForeignLock("/some/other/project", realDir) {
		t.Fatalf("expected distinct project_root to be classified as foreign")
	}
}

func TestForeignDaemonLock_NotRunningAndReplacedOnAcquire(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	for _, daemonName := range []string{"scheduler", "ambient"} {
		t.Run(daemonName, func(t *testing.T) {
			lockPath := LockFilePath(tmpDir, daemonName)
			if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
				t.Fatalf("ensure dir failed: %v", err)
			}

			// Write a foreign lock containing a LIVE PID (os.Getpid()) and hold an exclusive flock
			// on the file descriptor to simulate the worst-case cross-project lock collision.
			foreignContent := fmt.Sprintf("pid: %d\ndaemon: %s\nproject_root: /some/other/project\n", os.Getpid(), daemonName)
			if err := fileutil.WriteFile(lockPath, []byte(foreignContent), paths.FilePerm644); err != nil {
				t.Fatalf("write foreign lock failed: %v", err)
			}
			heldFile, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, 0)
			if err != nil {
				t.Fatalf("open foreign lock failed: %v", err)
			}
			if err := syscallutil.FileFlock(heldFile, syscallutil.LockEx|syscallutil.LockNB); err != nil {
				_ = heldFile.Close()
				t.Fatalf("flock foreign lock failed: %v", err)
			}
			defer func() {
				_ = syscallutil.FileFlock(heldFile, syscallutil.LockUn)
				_ = heldFile.Close()
			}()

			// IsDaemonRunning MUST treat the foreign lock as NOT running.
			running, pid, err := IsDaemonRunning(tmpDir, daemonName)
			if err != nil {
				t.Fatalf("IsDaemonRunning unexpected error: %v", err)
			}
			if running || pid != 0 {
				t.Fatalf("expected foreign %s lock to report not running (0), got running=%v pid=%d", daemonName, running, pid)
			}

			// ActiveDaemonPIDs MUST NOT include the foreign lock.
			active, err := ActiveDaemonPIDs(tmpDir)
			if err != nil {
				t.Fatalf("ActiveDaemonPIDs unexpected error: %v", err)
			}
			if _, ok := active[daemonName]; ok {
				t.Fatalf("expected ActiveDaemonPIDs to exclude foreign %s lock, got %v", daemonName, active)
			}

			// AcquireDaemonLock MUST treat the foreign lock as stale/invalid and replace it cleanly.
			acquired, err := AcquireDaemonLock(tmpDir, daemonName)
			if err != nil {
				t.Fatalf("expected AcquireDaemonLock to replace foreign %s lock, got: %v", daemonName, err)
			}
			defer func() {
				_ = acquired.Release()
			}()

			meta, err := ReadLockMetadata(lockPath)
			if err != nil {
				t.Fatalf("ReadLockMetadata failed: %v", err)
			}
			if IsForeignLock(meta.ProjectRoot, tmpDir) {
				t.Fatalf("expected replaced lock project_root %q to match %q", meta.ProjectRoot, tmpDir)
			}
			if meta.PID != os.Getpid() {
				t.Fatalf("expected replaced lock PID %d, got %d", os.Getpid(), meta.PID)
			}
		})
	}
}

func TestDaemonLock_ConcurrentAcquireRelease_NoSplitInodeTwoOwners(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	const workers = 8
	const iters = 30
	var activeHolders atomic.Int32
	var successfulAcquires atomic.Int32
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters)
	start := make(chan struct{})

	for w := range workers {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("singleton_lock_race_test", "concurrent DaemonLock acquire and release").StartSimple(func() {
			defer wg.Done()
			<-start
			for i := range iters {
				lock, err := AcquireDaemonLock(tmpDir, "stress-daemon")
				if err != nil {
					var already *ErrDaemonAlreadyRunning
					if errors.As(err, &already) {
						runtime.Gosched()
						continue
					}
					errCh <- fmt.Errorf("worker %d iter %d unexpected error: %w", workerID, i, err)
					return
				}

				if cur := activeHolders.Add(1); cur != 1 {
					activeHolders.Add(-1)
					_ = lock.Release()
					errCh <- fmt.Errorf("worker %d iter %d split-inode two-owners violation: activeHolders=%d", workerID, i, cur)
					return
				}
				successfulAcquires.Add(1)

				if !fileutil.SameInode(lock.LockPath, lock.file) {
					activeHolders.Add(-1)
					_ = lock.Release()
					errCh <- fmt.Errorf("worker %d iter %d held lock inode mismatch at %s", workerID, i, lock.LockPath)
					return
				}

				runtime.Gosched()

				if cur := activeHolders.Add(-1); cur != 0 {
					_ = lock.Release()
					errCh <- fmt.Errorf("worker %d iter %d activeHolders=%d before release", workerID, i, cur)
					return
				}
				if relErr := lock.Release(); relErr != nil {
					errCh <- fmt.Errorf("worker %d iter %d release error: %w", workerID, i, relErr)
					return
				}
			}
		})
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}
	if successfulAcquires.Load() == 0 {
		t.Fatal("expected at least one successful lock acquisition")
	}

	running, _, err := IsDaemonRunning(tmpDir, "stress-daemon")
	if err != nil || running {
		t.Fatalf("expected daemon lock released after workers finished, running=%v err=%v", running, err)
	}
}

func TestDaemonLock_ConcurrentForeignReplace_NoSplitInode(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}

	lockPath := LockFilePath(tmpDir, "foreign-race")
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	foreignContent := fmt.Sprintf("pid: %d\ndaemon: foreign-race\nproject_root: /some/other/project\n", os.Getpid())
	if err := fileutil.WriteFile(lockPath, []byte(foreignContent), paths.FilePerm644); err != nil {
		t.Fatalf("write foreign lock: %v", err)
	}
	heldFile, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open foreign lock: %v", err)
	}
	if err := syscallutil.FileFlock(heldFile, syscallutil.LockEx|syscallutil.LockNB); err != nil {
		_ = heldFile.Close()
		t.Fatalf("flock foreign lock: %v", err)
	}
	defer func() {
		_ = syscallutil.FileFlock(heldFile, syscallutil.LockUn)
		_ = heldFile.Close()
	}()

	const contenders = 8
	var winners atomic.Int32
	var activeHolders atomic.Int32
	var maxActive atomic.Int32
	var rejections atomic.Int32
	var wg sync.WaitGroup
	errCh := make(chan error, contenders)
	start := make(chan struct{})
	releaseWinners := make(chan struct{})

	for range contenders {
		wg.Add(1)
		goroutinelabels.NewGoroutine("singleton_foreign_race_test", "concurrent foreign lock replacement").StartSimple(func() {
			defer wg.Done()
			<-start
			lock, acqErr := AcquireDaemonLock(tmpDir, "foreign-race")
			if acqErr != nil {
				var already *ErrDaemonAlreadyRunning
				if !errors.As(acqErr, &already) {
					errCh <- acqErr
				} else {
					rejections.Add(1)
				}
				return
			}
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
			if relErr := lock.Release(); relErr != nil {
				errCh <- relErr
			}
		})
	}

	close(start)
	require.Eventually(t, func() bool {
		return winners.Load() >= 1 && winners.Load()+rejections.Load() == contenders
	}, 2*time.Second, 5*time.Millisecond, "expected all foreign lock contenders to settle")
	close(releaseWinners)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("unexpected error during concurrent foreign replace: %v", err)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("split-inode two-owners violation replacing foreign lock: maxActive=%d, want 1", got)
	}
	if got := winners.Load(); got != 1 {
		t.Fatalf("expected exactly 1 winner replacing foreign lock, got %d", got)
	}
}
