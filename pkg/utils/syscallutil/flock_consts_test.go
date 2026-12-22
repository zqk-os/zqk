//go:build !windows

package syscallutil

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func openTestFile(t *testing.T, path string) *fileutil.File {
	t.Helper()
	f, err := fileutil.OpenFile(path, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return f
}

func assertClosed(t *testing.T, f *fileutil.File) {
	t.Helper()
	if _, err := f.Stat(); err == nil {
		t.Error("expected file descriptor to be closed")
	}
}

func TestLockConstantsMatchSyscall(t *testing.T) {
	if LockEx != syscall.LOCK_EX {
		t.Errorf("LockEx = %d, want syscall.LOCK_EX %d", LockEx, syscall.LOCK_EX)
	}
	if LockNB != syscall.LOCK_NB {
		t.Errorf("LockNB = %d, want syscall.LOCK_NB %d", LockNB, syscall.LOCK_NB)
	}
	if LockUn != syscall.LOCK_UN {
		t.Errorf("LockUn = %d, want syscall.LOCK_UN %d", LockUn, syscall.LOCK_UN)
	}
	if EWouldBlock != syscall.EWOULDBLOCK {
		t.Errorf("EWouldBlock = %v, want syscall.EWOULDBLOCK %v", EWouldBlock, syscall.EWOULDBLOCK)
	}
}

func TestAcquireCoordinatorLockCreatesAndExcludes(t *testing.T) {
	coordPath := filepath.Join(t.TempDir(), "coordinator.lock")
	if fileutil.Exists(coordPath) {
		t.Fatalf("coordinator path %s exists before acquisition", coordPath)
	}

	f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || f == nil {
		t.Fatalf("AcquireCoordinatorLock = (%v, %v), want open file and true", f, ok)
	}
	defer ReleaseCoordinatorLock(coordPath, f)

	if !fileutil.Exists(coordPath) {
		t.Fatal("AcquireCoordinatorLock did not create the coordinator file")
	}
	if !fileutil.SameInode(coordPath, f) {
		t.Fatal("acquired descriptor does not refer to the coordinator path")
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatalf("stat acquired coordinator: %v", err)
	}
	if info.Mode().Perm() != paths.FilePerm600 {
		t.Errorf("coordinator mode = %v, want %v", info.Mode().Perm(), paths.FilePerm600)
	}

	contender := openTestFile(t, coordPath)
	defer func() { _ = contender.Close() }()
	if err := FileFlock(contender, LockEx|LockNB); err == nil {
		_ = FileFlock(contender, LockUn)
		t.Fatal("contender acquired exclusive lock while coordinator lock was held")
	} else if err != EWouldBlock {
		t.Fatalf("contender lock error = %v, want EWouldBlock", err)
	}

	second, secondOK := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if secondOK || second != nil {
		if second != nil {
			ReleaseCoordinatorLock(coordPath, second)
		}
		t.Fatalf("second AcquireCoordinatorLock = (%v, %v), want (nil, false) while held", second, secondOK)
	}
	if !fileutil.Exists(coordPath) {
		t.Fatal("failed contended acquisition removed the coordinator file")
	}
}

func TestReleaseCoordinatorLockUnlinksAndUnlocks(t *testing.T) {
	coordPath := filepath.Join(t.TempDir(), "coordinator.lock")
	f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || f == nil {
		t.Fatalf("AcquireCoordinatorLock = (%v, %v), want open file and true", f, ok)
	}

	ReleaseCoordinatorLock(coordPath, f)

	if fileutil.Exists(coordPath) {
		t.Fatal("ReleaseCoordinatorLock left the coordinator file linked")
	}
	assertClosed(t, f)

	again, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || again == nil {
		t.Fatalf("AcquireCoordinatorLock after release = (%v, %v), want open file and true", again, ok)
	}
	ReleaseCoordinatorLock(coordPath, again)
	if fileutil.Exists(coordPath) {
		t.Fatal("second release left the coordinator file linked")
	}
}

func TestReleaseCoordinatorLockNilIsNoop(t *testing.T) {
	coordPath := filepath.Join(t.TempDir(), "coordinator.lock")
	f := openTestFile(t, coordPath)
	if err := f.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	ReleaseCoordinatorLock(coordPath, nil)

	if !fileutil.Exists(coordPath) {
		t.Fatal("ReleaseCoordinatorLock(nil) removed the coordinator file")
	}
}

func TestReleaseCoordinatorLockKeepsReplacedPath(t *testing.T) {
	dir := t.TempDir()
	coordPath := filepath.Join(dir, "coordinator.lock")
	movedPath := filepath.Join(dir, "moved.lock")

	f, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || f == nil {
		t.Fatalf("AcquireCoordinatorLock = (%v, %v), want open file and true", f, ok)
	}

	if err := fileutil.Rename(coordPath, movedPath); err != nil {
		ReleaseCoordinatorLock(coordPath, f)
		t.Fatalf("move coordinator file: %v", err)
	}
	replacement := openTestFile(t, coordPath)
	if err := replacement.Close(); err != nil {
		t.Fatalf("close replacement: %v", err)
	}
	if fileutil.SameInode(coordPath, f) {
		t.Fatal("replacement unexpectedly shares the held inode")
	}

	ReleaseCoordinatorLock(coordPath, f)

	if !fileutil.Exists(coordPath) {
		t.Fatal("ReleaseCoordinatorLock removed a replacement file at the coordinator path")
	}
	if !fileutil.Exists(movedPath) {
		t.Fatal("ReleaseCoordinatorLock removed the moved original file")
	}
	assertClosed(t, f)

	next, ok := AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok || next == nil {
		t.Fatalf("AcquireCoordinatorLock on replacement after release = (%v, %v), want success", next, ok)
	}
	ReleaseCoordinatorLock(coordPath, next)
}

func TestAcquireCoordinatorLockOpenFailure(t *testing.T) {
	dir := t.TempDir()
	missingParent := filepath.Join(dir, "missing", "coordinator.lock")
	f, ok := AcquireCoordinatorLock(missingParent, paths.FilePerm600)
	if ok || f != nil {
		if f != nil {
			ReleaseCoordinatorLock(missingParent, f)
		}
		t.Fatalf("AcquireCoordinatorLock(missing parent) = (%v, %v), want (nil, false)", f, ok)
	}

	f, ok = AcquireCoordinatorLock(dir, paths.FilePerm600)
	if ok || f != nil {
		if f != nil {
			ReleaseCoordinatorLock(dir, f)
		}
		t.Fatalf("AcquireCoordinatorLock(directory) = (%v, %v), want (nil, false)", f, ok)
	}
	if !fileutil.Exists(dir) {
		t.Fatal("failed acquisition removed the directory")
	}
}
