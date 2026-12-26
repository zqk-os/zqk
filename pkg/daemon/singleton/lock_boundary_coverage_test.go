package singleton

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestErrDaemonAlreadyRunning_Format(t *testing.T) {
	withPID := (&ErrDaemonAlreadyRunning{DaemonName: "sched", ProjectRoot: "/repo", PID: 42}).Error()
	if !strings.Contains(withPID, "PID: 42") {
		t.Fatalf("expected PID in error string, got %q", withPID)
	}
	noPID := (&ErrDaemonAlreadyRunning{DaemonName: "sched", ProjectRoot: "/repo"}).Error()
	if strings.Contains(noPID, "PID:") || !strings.Contains(noPID, "sched") {
		t.Fatalf("unexpected no-PID error string: %q", noPID)
	}
}

func TestCanonicalProjectRootAndForeignLock_Boundaries(t *testing.T) {
	if got := CanonicalProjectRoot("   "); got != "" {
		t.Fatalf("expected empty string for blank path, got %q", got)
	}
	// Non-existent path falls back to Abs without failing.
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if got := CanonicalProjectRoot(missing); got == "" {
		t.Fatal("expected non-empty canonical path for missing directory")
	}

	if IsForeignLock("", "/repo") || IsForeignLock("/repo", "") {
		t.Fatal("empty lock or current root must not be classified as foreign")
	}
	r1 := t.TempDir()
	r2 := t.TempDir()
	if IsForeignLock(r1, r1) {
		t.Fatal("same root must not be foreign")
	}
	if !IsForeignLock(r1, r2) {
		t.Fatal("different roots must be foreign")
	}

	// ReadLockMetadata & IsForeignLockFile on missing file.
	if _, err := ReadLockMetadata(filepath.Join(r1, "nope.lock")); err == nil {
		t.Fatal("expected error reading missing lock file")
	}
	if _, _, err := IsForeignLockFile(filepath.Join(r1, "nope.lock"), r1); err == nil {
		t.Fatal("expected error from IsForeignLockFile on missing lock file")
	}
}

func TestAcquireReleaseRunGuardedAndGuard_Boundaries(t *testing.T) {
	// Blank root / daemon name refused.
	if _, err := AcquireDaemonLock("  ", "sched"); err == nil {
		t.Fatal("expected error for blank projectRoot")
	}
	if _, err := AcquireDaemonLock(t.TempDir(), "  "); err == nil {
		t.Fatal("expected error for blank daemonName")
	}

	// Nil lock Release is safe no-op.
	var nilLock *DaemonLock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("nilLock.Release error: %v", err)
	}
	emptyLock := &DaemonLock{}
	if err := emptyLock.Release(); err != nil {
		t.Fatalf("emptyLock.Release error: %v", err)
	}

	// RunGuarded happy path and error propagation.
	root := t.TempDir()
	wantErr := errors.New("fn failed")
	if err := RunGuarded(root, "worker", func() error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
	if err := RunGuarded("", "worker", func() error { return nil }); err == nil {
		t.Fatal("expected RunGuarded error for blank root")
	}

	// Guard happy path, contention error, and release.
	release, err := Guard(root, "worker")
	if err != nil {
		t.Fatalf("Guard error: %v", err)
	}
	if _, err := Guard(root, "worker"); err == nil {
		t.Fatal("expected Guard contention error while lock is held")
	}
	release()
}

func TestIsDaemonRunningAndActiveDaemonPIDs_Boundaries(t *testing.T) {
	// Blank inputs.
	if running, pid, err := IsDaemonRunning("", "sched"); err != nil || running || pid != 0 {
		t.Fatalf("expected (false, 0, nil) for blank root, got (%v, %d, %v)", running, pid, err)
	}
	if running, pid, err := IsDaemonRunning(t.TempDir(), ""); err != nil || running || pid != 0 {
		t.Fatalf("expected (false, 0, nil) for blank daemon, got (%v, %d, %v)", running, pid, err)
	}

	// ActiveDaemonPIDs on blank root and missing locks dir.
	if pids, err := ActiveDaemonPIDs("   "); err != nil || len(pids) != 0 {
		t.Fatalf("expected empty map for blank root, got (%v, %v)", pids, err)
	}
	root := t.TempDir()
	if pids, err := ActiveDaemonPIDs(root); err != nil || len(pids) != 0 {
		t.Fatalf("expected empty map for missing locks dir, got (%v, %v)", pids, err)
	}

	// Populate locks dir with subdir, non-.lock file, and one active lock.
	locksDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	if err := fileutil.MkdirAll(filepath.Join(locksDir, "nested"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(locksDir, "ignore.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	lock, err := AcquireDaemonLock(root, "steward")
	if err != nil {
		t.Fatalf("AcquireDaemonLock: %v", err)
	}
	defer func() {
		if err := lock.Release(); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()

	pids, err := ActiveDaemonPIDs(root)
	if err != nil {
		t.Fatalf("ActiveDaemonPIDs error: %v", err)
	}
	if pids["steward"] != lock.PID {
		t.Fatalf("expected active steward PID %d, got %v", lock.PID, pids)
	}

	// Read-only lock file exercises IsDaemonRunning O_RDONLY fallback path.
	roRoot := t.TempDir()
	roLockPath := LockFilePath(roRoot, "readonly")
	if err := fileutil.MkdirAll(filepath.Dir(roLockPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(roLockPath, []byte("pid: 999999\ndaemon: readonly\n"), 0o400); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.Chmod(roLockPath, 0o600) })
	if running, _, err := IsDaemonRunning(roRoot, "readonly"); err != nil || running {
		t.Fatalf("expected unlocked read-only lock file to report not running, got (%v, %v)", running, err)
	}

	// Regular file at daemon_locks path exercises ActiveDaemonPIDs ReadDir error path.
	badRoot := t.TempDir()
	badLocksPath := filepath.Join(badRoot, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	if err := fileutil.MkdirAll(filepath.Dir(badLocksPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(badLocksPath, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := ActiveDaemonPIDs(badRoot); err == nil {
		t.Fatal("expected error when daemon_locks is a regular file")
	}
}
