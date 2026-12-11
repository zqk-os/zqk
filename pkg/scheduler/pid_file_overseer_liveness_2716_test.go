package scheduler

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestIsSchedulerRunning_DetectsSingletonLockWithoutPIDFile_Issue2716 verifies that
// when the scheduler daemon holds the project-local singleton lock (as under overseer
// supervision or standalone startup) but .zqk/scheduler/scheduler.pid is absent,
// IsSchedulerRunning and IsSchedulerRunningForRoot still report the daemon as running.
func TestIsSchedulerRunning_DetectsSingletonLockWithoutPIDFile_Issue2716(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Ensure no PID file exists.
	pidPath := getPIDFilePath(tmpDir)
	if _, err := fileutil.Stat(pidPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected no scheduler.pid initially, stat err=%v", err)
	}

	// Acquire the same OS-enforced flock held by `zqk scheduler start --foreground`.
	release, err := singleton.Guard(tmpDir, "scheduler")
	if err != nil {
		t.Fatalf("singleton.Guard failed: %v", err)
	}

	running, pid, err := IsSchedulerRunning(tmpDir)
	if err != nil {
		release()
		t.Fatalf("IsSchedulerRunning returned error: %v", err)
	}
	if !running || pid != os.Getpid() {
		release()
		t.Fatalf("expected running=true pid=%d via singleton lock without scheduler.pid, got running=%v pid=%d", os.Getpid(), running, pid)
	}
	if !IsSchedulerRunningForRoot(tmpDir) {
		release()
		t.Fatalf("expected IsSchedulerRunningForRoot(%q)=true while singleton lock is held", tmpDir)
	}

	// Once the daemon releases the lock, liveness must return false.
	release()

	runningAfter, pidAfter, err := IsSchedulerRunning(tmpDir)
	if err != nil {
		t.Fatalf("IsSchedulerRunning after release returned error: %v", err)
	}
	if runningAfter || pidAfter != 0 {
		t.Fatalf("expected running=false pid=0 after lock release, got running=%v pid=%d", runningAfter, pidAfter)
	}
}

// TestRemovePIDFileIfOwned_PreservesNewerPID verifies that a shutting-down scheduler
// does not delete a scheduler.pid file that was already rewritten by a newer instance.
func TestRemovePIDFileIfOwned_PreservesNewerPID(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	pidPath := getPIDFilePath(tmpDir)
	if err := fileutil.MkdirAll(filepath.Dir(pidPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scheduler dir: %v", err)
	}

	newerPID := os.Getpid() + 1000
	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(newerPID)), paths.FilePerm644); err != nil {
		t.Fatalf("write pidfile: %v", err)
	}

	if err := removePIDFileIfOwned(tmpDir, os.Getpid()); err != nil {
		t.Fatalf("removePIDFileIfOwned mismatch returned error: %v", err)
	}
	if _, err := fileutil.Stat(pidPath); err != nil {
		t.Fatalf("expected scheduler.pid owned by newer PID to remain, stat err=%v", err)
	}

	if err := removePIDFileIfOwned(tmpDir, newerPID); err != nil {
		t.Fatalf("removePIDFileIfOwned match returned error: %v", err)
	}
	if _, err := fileutil.Stat(pidPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected scheduler.pid owned by matching PID to be removed, stat err=%v", err)
	}
}
