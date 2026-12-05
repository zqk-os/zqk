//go:build !windows

package syscallutil_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func TestFileFlock_NonBlockingContention(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "contention.lock")

	f1, err := fileutil.OpenFile(filePath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		t.Fatalf("open f1: %v", err)
	}
	defer func() { _ = f1.Close() }()

	f2, err := fileutil.OpenFile(filePath, fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		t.Fatalf("open f2: %v", err)
	}
	defer func() { _ = f2.Close() }()

	if err := syscallutil.FileFlock(f1, syscallutil.LockEx|syscallutil.LockNB); err != nil {
		t.Fatalf("f1 acquire LockEx|LockNB: %v", err)
	}

	err = syscallutil.FileFlock(f2, syscallutil.LockEx|syscallutil.LockNB)
	if !errors.Is(err, syscallutil.EWouldBlock) {
		t.Fatalf("expected EWouldBlock on contended LockEx|LockNB, got: %v", err)
	}

	if err := syscallutil.FileFlock(f1, syscallutil.LockUn); err != nil {
		t.Fatalf("f1 unlock: %v", err)
	}

	if err := syscallutil.FileFlock(f2, syscallutil.LockEx|syscallutil.LockNB); err != nil {
		t.Fatalf("f2 acquire after f1 unlock: %v", err)
	}
	if err := syscallutil.FileFlock(f2, syscallutil.LockUn); err != nil {
		t.Fatalf("f2 unlock: %v", err)
	}
}

func TestIsProcessAlive_EdgeCases(t *testing.T) {
	t.Parallel()

	if syscallutil.IsProcessAlive(0) {
		t.Fatal("expected IsProcessAlive(0) == false")
	}
	if syscallutil.IsProcessAlive(-1) {
		t.Fatal("expected IsProcessAlive(-1) == false")
	}
	if !syscallutil.IsProcessAlive(os.Getpid()) {
		t.Fatalf("expected IsProcessAlive(current pid %d) == true", os.Getpid())
	}
}

func TestSignalExistsAndTerminate_SubprocessLifecycle(t *testing.T) {
	t.Parallel()

	if err := syscallutil.SignalExists(os.Getpid()); err != nil {
		t.Fatalf("expected SignalExists(current pid) == nil, got: %v", err)
	}

	cmd := testkit.ManagedCommand(t, t.Context(), "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep subprocess: %v", err)
	}
	pid := cmd.Process.Pid

	if !syscallutil.IsProcessAlive(pid) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("expected running subprocess pid %d to be alive", pid)
	}
	if err := syscallutil.SignalExists(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("expected SignalExists(%d) == nil, got: %v", pid, err)
	}

	if err := syscallutil.SignalTerminate(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("SignalTerminate(%d): %v", pid, err)
	}

	// Reap the terminated child so it does not linger as a zombie.
	_ = cmd.Wait()

	if syscallutil.IsProcessAlive(pid) {
		t.Fatalf("expected reaped subprocess pid %d to be dead", pid)
	}
	if err := syscallutil.SignalExists(pid); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("expected ESRCH for reaped subprocess pid %d, got: %v", pid, err)
	}
}
