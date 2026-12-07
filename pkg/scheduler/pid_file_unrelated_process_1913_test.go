package scheduler

import (
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSchedulerPIDFile_UnrelatedLiveProcessNeverSignaled_Issue1913(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sleep subprocess test")
	}
	t.Parallel()

	// Spawn an unrelated live process (exact repro from issue #1913: `sleep 60`).
	cmd := managedcmd.ManagedCommand(t, t.Context(), "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start unrelated sleep process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	tmpDir := t.TempDir()
	pidFilePath := getPIDFilePath(tmpDir)
	if err := fileutil.MkdirAll(filepath.Dir(pidFilePath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scheduler dir: %v", err)
	}
	if err := fileutil.WriteFile(pidFilePath, []byte(strconv.Itoa(cmd.Process.Pid)), paths.FilePerm644); err != nil {
		t.Fatalf("write stale pidfile: %v", err)
	}

	// IsSchedulerRunning must treat the mismatched PID as stale, remove scheduler.pid, and report not running.
	running, pid, err := IsSchedulerRunning(tmpDir)
	if err != nil {
		t.Fatalf("IsSchedulerRunning error: %v", err)
	}
	if running || pid != 0 {
		t.Fatalf("expected not running for unrelated PID %d, got running=%v pid=%d", cmd.Process.Pid, running, pid)
	}
	if _, statErr := fileutil.Stat(pidFilePath); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected stale scheduler.pid to be removed, stat err=%v", statErr)
	}

	// Re-plant the stale PID and verify SignalSchedulerByPID refuses to SIGTERM the unrelated process.
	if err := fileutil.WriteFile(pidFilePath, []byte(strconv.Itoa(cmd.Process.Pid)), paths.FilePerm644); err != nil {
		t.Fatalf("re-write stale pidfile: %v", err)
	}
	if _, sigErr := SignalSchedulerByPID(tmpDir, syscall.SIGTERM); !errors.Is(sigErr, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown for unrelated PID, got %v", sigErr)
	}

	// Unrelated process must still be alive.
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated sleep process (PID %d) was killed or stopped: %v", cmd.Process.Pid, err)
	}
}
