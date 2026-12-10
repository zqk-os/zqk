package singleton

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSingletonEdgeCoverage_ErrorsPermissionsAndMetadata(t *testing.T) {
	t.Parallel()

	// Blank projectRoot / daemonName guards.
	if _, err := AcquireDaemonLock("   ", "overseer"); err == nil {
		t.Fatalf("expected error for blank projectRoot")
	}
	if _, err := AcquireDaemonLock(t.TempDir(), "   "); err == nil {
		t.Fatalf("expected error for blank daemonName")
	}

	// Nil and double Release are no-ops.
	var nilLock *DaemonLock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("expected nil from nilLock.Release, got %v", err)
	}

	// ReadLockMetadata on missing file returns error.
	if _, err := ReadLockMetadata(filepath.Join(t.TempDir(), "missing.lock")); err == nil {
		t.Fatalf("expected error reading missing lock metadata")
	}

	// Blocked daemon_locks directory (regular file) fails AcquireDaemonLock and ActiveDaemonPIDs.
	blockedRoot := t.TempDir()
	stateDir := filepath.Join(blockedRoot, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir stateDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(stateDir, "daemon_locks"), []byte("blocker")); err != nil {
		t.Fatalf("write daemon_locks blocker: %v", err)
	}
	if _, err := AcquireDaemonLock(blockedRoot, "overseer"); err == nil {
		t.Fatalf("expected AcquireDaemonLock error when daemon_locks is a regular file")
	}
	if _, err := ActiveDaemonPIDs(blockedRoot); err == nil {
		t.Fatalf("expected ActiveDaemonPIDs error when daemon_locks is a regular file")
	}

	// ActiveDaemonPIDs with blank root returns empty map.
	if pids, err := ActiveDaemonPIDs("   "); err != nil || len(pids) != 0 {
		t.Fatalf("expected empty pids for blank root, got (%v, %v)", pids, err)
	}

	// IsDaemonRunning with blank args returns (false, 0, nil).
	if running, pid, err := IsDaemonRunning("   ", "overseer"); err != nil || running || pid != 0 {
		t.Fatalf("expected (false, 0, nil) for blank projectRoot, got (%v, %d, %v)", running, pid, err)
	}

	// Read-only lock file exercises O_RDONLY fallback in IsDaemonRunning; stray subdir/file in ActiveDaemonPIDs.
	roRoot := t.TempDir()
	locksDir := filepath.Join(roRoot, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	if err := fileutil.MkdirAll(filepath.Join(locksDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir locksDir/subdir: %v", err)
	}
	_ = fileutil.WriteStandardFile(filepath.Join(locksDir, "notes.txt"), []byte("ignore"))
	roLock := LockFilePath(roRoot, "readonly")
	if err := fileutil.WriteFile(roLock, []byte("pid: 12345\ndaemon: readonly\n"), 0o444); err != nil {
		t.Fatalf("write readonly lock: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.Chmod(roLock, paths.FilePerm644) })
	if running, _, err := IsDaemonRunning(roRoot, "readonly"); err != nil || running {
		t.Fatalf("expected unheld readonly lock to report not running, got (%v, %v)", running, err)
	}
	if pids, err := ActiveDaemonPIDs(roRoot); err != nil || len(pids) != 0 {
		t.Fatalf("expected 0 active pids, got (%v, %v)", pids, err)
	}

	// writeLockMetadata and parseLockMetadata on a closed file handle hit error paths cleanly.
	tmpFilePath := filepath.Join(t.TempDir(), "closed.lock")
	f, err := fileutil.OpenFile(tmpFilePath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("open closed.lock: %v", err)
	}
	_ = f.Close()
	if err := writeLockMetadata(f, 1, "test", roRoot); err == nil {
		t.Fatalf("expected writeLockMetadata error on closed file")
	}
	if meta := parseLockMetadata(f); meta.PID != 0 {
		t.Fatalf("expected zero metadata from closed file, got %+v", meta)
	}

	// Acquire + hold lock, verify ActiveDaemonPIDs reports it, then double Release.
	liveRoot := t.TempDir()
	lock, err := AcquireDaemonLock(liveRoot, "live-daemon")
	if err != nil {
		t.Fatalf("AcquireDaemonLock live: %v", err)
	}
	if pids, err := ActiveDaemonPIDs(liveRoot); err != nil || pids["live-daemon"] <= 0 {
		t.Fatalf("expected live-daemon in ActiveDaemonPIDs, got (%v, %v)", pids, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release live lock: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("second Release should be nil, got %v", err)
	}
}
