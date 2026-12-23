package singleton

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func restoreModeCleanup(t *testing.T, target string, perm os.FileMode) {
	t.Helper()
	t.Cleanup(func() {
		if err := fileutil.Chmod(target, perm); err != nil && !fileutil.IsNotExist(err) {
			t.Errorf("restore chmod %s: %v", target, err)
		}
	})
}

func holdForeignLockFile(t *testing.T, root, daemonName string) (*fileutil.File, string) {
	t.Helper()
	lockPath := LockFilePath(root, daemonName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	body := fmt.Sprintf("pid: %d\ndaemon: %s\nproject_root: /foreign/other/project\n", os.Getpid(), daemonName)
	require.NoError(t, fileutil.WriteFile(lockPath, []byte(body), paths.FilePerm644))
	f, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, 0)
	require.NoError(t, err)
	require.NoError(t, syscallutil.FileFlock(f, syscallutil.LockEx|syscallutil.LockNB))
	t.Cleanup(func() {
		if err := syscallutil.FileFlock(f, syscallutil.LockUn); err != nil {
			t.Errorf("unlock foreign lock: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Errorf("close foreign lock: %v", err)
		}
	})
	return f, lockPath
}

func TestSingleton_CorruptPIDAndStaleLockReclamation(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{name: "non-numeric-pid", content: "pid: notanumber\ndaemon: sched\nproject_root: /other\n"},
		{name: "negative-pid", content: "pid: -42\ndaemon: sched\n"},
		{name: "zero-pid", content: "pid: 0\ndaemon: sched\n"},
		{name: "binary-garbage", content: "\x00\xff\xfe\xfdcorrupt\n"},
		{name: "empty-stale", content: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			lockPath := LockFilePath(root, "reclaim-"+tc.name)
			require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
			require.NoError(t, fileutil.WriteFile(lockPath, []byte(tc.content), paths.FilePerm644))

			meta, err := ReadLockMetadata(lockPath)
			require.NoError(t, err)
			assert.Equal(t, 0, meta.PID)

			running, pid, runErr := IsDaemonRunning(root, "reclaim-"+tc.name)
			require.NoError(t, runErr)
			assert.False(t, running)
			assert.Equal(t, 0, pid)

			acquired, acqErr := AcquireDaemonLock(root, "reclaim-"+tc.name)
			require.NoError(t, acqErr)
			assert.Equal(t, os.Getpid(), acquired.PID)
			require.NoError(t, acquired.Release())
		})
	}
}

func TestSingleton_PermissionAndBlockedPathBoundaries(t *testing.T) {
	// 1. Directory at lockPath fails openAndFlockForProject and replaceForeignLockCoordinated.
	dirRoot := t.TempDir()
	dirLockPath := LockFilePath(dirRoot, "dirlock")
	require.NoError(t, fileutil.MkdirAll(dirLockPath, paths.DirPerm755))

	_, acqErr := AcquireDaemonLock(dirRoot, "dirlock")
	require.Error(t, acqErr)
	assert.Contains(t, acqErr.Error(), "failed to open daemon lock file")

	_, repErr := replaceForeignLockCoordinated(dirLockPath, CanonicalProjectRoot(dirRoot), "dirlock")
	require.Error(t, repErr)
	assert.Contains(t, repErr.Error(), "failed to inspect foreign daemon lock file")

	// 2. Unreadable 0000 lock file exercises both O_RDWR and O_RDONLY failure paths in IsDaemonRunning.
	noReadRoot := t.TempDir()
	noReadPath := LockFilePath(noReadRoot, "noread")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(noReadPath)))
	require.NoError(t, fileutil.WriteFile(noReadPath, []byte("pid: 123\n"), paths.FilePerm644))
	require.NoError(t, fileutil.Chmod(noReadPath, 0o000))
	restoreModeCleanup(t, noReadPath, paths.FilePerm644)

	running, pid, runErr := IsDaemonRunning(noReadRoot, "noread")
	require.NoError(t, runErr)
	assert.False(t, running)
	assert.Equal(t, 0, pid)

	// 3. closeLockFile and unlockAndCloseLockFile handle nil and closed files safely.
	closeLockFile(nil)
	unlockAndCloseLockFile(nil)

	closedPath := filepath.Join(t.TempDir(), "already-closed.lock")
	cf, openErr := fileutil.OpenFile(closedPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	require.NoError(t, openErr)
	require.NoError(t, cf.Close())
	closeLockFile(cf)
	unlockAndCloseLockFile(cf)

	// 4. Release on a lock whose fd was already closed returns an unlock error.
	closedLockRoot := t.TempDir()
	heldLock, err := AcquireDaemonLock(closedLockRoot, "closed-fd")
	require.NoError(t, err)
	require.NoError(t, heldLock.file.Close())
	require.Error(t, heldLock.Release())
}

func TestSingleton_ReadOnlyLockDirReleaseBoundaries(t *testing.T) {
	// 1. Direct Release fails when parent daemon_locks dir is 0555.
	root1 := t.TempDir()
	lock1, err := AcquireDaemonLock(root1, "ro-release")
	require.NoError(t, err)
	dir1 := filepath.Dir(lock1.LockPath)
	require.NoError(t, fileutil.Chmod(dir1, 0o555))
	restoreModeCleanup(t, dir1, paths.DirPerm755)
	require.Error(t, lock1.Release())

	// 2. RunGuarded logs release error cleanly when parent dir becomes read-only.
	root2 := t.TempDir()
	err = RunGuarded(root2, "ro-runguarded", func() error {
		d := filepath.Dir(LockFilePath(root2, "ro-runguarded"))
		restoreModeCleanup(t, d, paths.DirPerm755)
		return fileutil.Chmod(d, 0o555)
	})
	require.NoError(t, err)

	// 3. Guard release closure logs release error cleanly when parent dir becomes read-only.
	root3 := t.TempDir()
	rel, guardErr := Guard(root3, "ro-guard")
	require.NoError(t, guardErr)
	dir3 := filepath.Dir(LockFilePath(root3, "ro-guard"))
	require.NoError(t, fileutil.Chmod(dir3, 0o555))
	restoreModeCleanup(t, dir3, paths.DirPerm755)
	rel()
}

func TestSingleton_ForeignLockReclaimAndContention(t *testing.T) {
	// 1. Unlocked stale foreign lock is reclaimed directly by replaceForeignLockCoordinated.
	staleRoot := t.TempDir()
	stalePath := LockFilePath(staleRoot, "stale-foreign")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(stalePath)))
	require.NoError(t, fileutil.WriteFile(stalePath, []byte("pid: 99999\nproject_root: /foreign\n"), paths.FilePerm644))

	reclaimed, err := replaceForeignLockCoordinated(stalePath, CanonicalProjectRoot(staleRoot), "stale-foreign")
	require.NoError(t, err)
	require.NotNil(t, reclaimed)
	unlockAndCloseLockFile(reclaimed)

	// 2. Held same-project lock passed to replaceForeignLockCoordinated returns ErrDaemonAlreadyRunning.
	localRoot := t.TempDir()
	localLock, err := AcquireDaemonLock(localRoot, "local-held")
	require.NoError(t, err)
	t.Cleanup(func() {
		if relErr := localLock.Release(); relErr != nil {
			t.Errorf("release local lock: %v", relErr)
		}
	})

	_, sameErr := replaceForeignLockCoordinated(localLock.LockPath, localLock.ProjectRoot, "local-held")
	var already *ErrDaemonAlreadyRunning
	require.ErrorAs(t, sameErr, &already)
	assert.Equal(t, localLock.PID, already.PID)

	// 3. Held foreign lock in read-only dir fails closed on Remove inside replaceForeignLockCoordinated.
	roForeignRoot := t.TempDir()
	_, roForeignPath := holdForeignLockFile(t, roForeignRoot, "ro-foreign")
	roDir := filepath.Dir(roForeignPath)
	require.NoError(t, fileutil.Chmod(roDir, 0o555))
	restoreModeCleanup(t, roDir, paths.DirPerm755)

	_, roRepErr := replaceForeignLockCoordinated(roForeignPath, CanonicalProjectRoot(roForeignRoot), "ro-foreign")
	require.Error(t, roRepErr)
	assert.Contains(t, roRepErr.Error(), "failed to replace foreign daemon lock file")

	// 4. Held foreign lock + held .reclaim coordinator lock exhausts retries deterministically.
	stuckRoot := t.TempDir()
	_, stuckPath := holdForeignLockFile(t, stuckRoot, "stuck-foreign")
	coordPath := stuckPath + ".reclaim"
	coord, ok := syscallutil.AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	require.True(t, ok)
	t.Cleanup(func() {
		syscallutil.ReleaseCoordinatorLock(coordPath, coord)
	})

	_, retryErr := AcquireDaemonLock(stuckRoot, "stuck-foreign")
	require.Error(t, retryErr)
	assert.Contains(t, retryErr.Error(), "failed to acquire stable inode")
}

func TestSingleton_InodeMismatchAndMetadataWriteFailure(t *testing.T) {
	origSame := sameInodeFn
	origWrite := writeLockMetadataFn
	defer func() {
		sameInodeFn = origSame
		writeLockMetadataFn = origWrite
	}()

	// 1. openAndFlockForProject retries when flock succeeds on an unlinked inode.
	root1 := t.TempDir()
	var calls1 atomic.Int32
	sameInodeFn = func(path string, f *fileutil.File) bool {
		if calls1.Add(1) == 1 {
			return false
		}
		return origSame(path, f)
	}
	lock1, err := AcquireDaemonLock(root1, "retry-ok")
	require.NoError(t, err)
	require.NoError(t, lock1.Release())

	// 2. openAndFlockForProject retries when flock fails on an unlinked inode, then hits coordinator error path.
	root2 := t.TempDir()
	holdForeignLockFile(t, root2, "retry-fail")
	var calls2 atomic.Int32
	sameInodeFn = func(path string, f *fileutil.File) bool {
		switch calls2.Add(1) {
		case 1:
			return false // triggers openAndFlockForProject !sameInode on failed flock
		case 4:
			return false // triggers replaceForeignLockCoordinated !sameInode on recreated f2 -> nil, nil -> Gosched
		default:
			return origSame(path, f)
		}
	}
	lock2, err2 := AcquireDaemonLock(root2, "retry-fail")
	require.NoError(t, err2)
	assert.Equal(t, LockFilePath(CanonicalProjectRoot(root2), "retry-fail"), lock2.LockPath)
	require.NoError(t, lock2.Release())

	// 3. replaceForeignLockCoordinated returns (nil, nil) on inode mismatch for both unlocked and held paths.
	root3 := t.TempDir()
	stale3 := LockFilePath(root3, "stale3")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(stale3)))
	require.NoError(t, fileutil.WriteFile(stale3, []byte("pid: 1\nproject_root: /x\n"), paths.FilePerm644))
	sameInodeFn = func(string, *fileutil.File) bool { return false }

	fNil1, rErr1 := replaceForeignLockCoordinated(stale3, CanonicalProjectRoot(root3), "stale3")
	require.NoError(t, rErr1)
	assert.Nil(t, fNil1)

	_, held3Path := holdForeignLockFile(t, root3, "held3")
	fNil2, rErr2 := replaceForeignLockCoordinated(held3Path, CanonicalProjectRoot(root3), "held3")
	require.NoError(t, rErr2)
	assert.Nil(t, fNil2)

	// 4. IsDaemonRunning exhausts maxProbeRetries when held lock inode never matches.
	running, pid, probeErr := IsDaemonRunning(root3, "held3")
	require.NoError(t, probeErr)
	assert.False(t, running)
	assert.Equal(t, 0, pid)

	// 5. AcquireDaemonLock fails closed and logs close error when writeLockMetadata fails on closed fd.
	sameInodeFn = origSame
	wantWriteErr := errors.New("injected metadata write failure")
	writeLockMetadataFn = func(f *fileutil.File, _ int, _, _ string) error {
		if closeErr := f.Close(); closeErr != nil {
			return closeErr
		}
		return wantWriteErr
	}
	_, metaErr := AcquireDaemonLock(t.TempDir(), "write-fail")
	require.ErrorIs(t, metaErr, wantWriteErr)
}
