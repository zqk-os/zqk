package scheduler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsSchedulerRunning_IgnoresForeignDaemonLockAndNeverSignals(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Simulate a copied project directory containing both a live PID file and a
	// scheduler.lock recording a foreign project_root.
	if err := WritePIDFile(tmpDir); err != nil {
		t.Fatalf("WritePIDFile failed: %v", err)
	}
	lockPath := singleton.LockFilePath(tmpDir, "scheduler")
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	foreignLock := fmt.Sprintf("pid: %d\ndaemon: scheduler\nproject_root: /some/other/project\n", os.Getpid())
	if err := fileutil.WriteFile(lockPath, []byte(foreignLock), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// Status MUST report not running (not os.Getpid()).
	running, pid, err := IsSchedulerRunning(tmpDir)
	if err != nil {
		t.Fatalf("IsSchedulerRunning returned error: %v", err)
	}
	if running || pid != 0 {
		t.Fatalf("expected foreign scheduler lock to report running=false pid=0, got running=%v pid=%d", running, pid)
	}

	// Stop / signal MUST NOT send SIGTERM/SIGKILL to os.Getpid().
	if _, sigErr := SignalSchedulerByPID(tmpDir, syscall.SIGTERM); !errors.Is(sigErr, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown when signaling foreign scheduler lock, got: %v", sigErr)
	}
	if killErr := ForceKillSchedulerByPID(tmpDir); !errors.Is(killErr, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown when force-killing foreign scheduler lock, got: %v", killErr)
	}
}
