package ambient

import (
	"bytes"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAmbientStop_UnrelatedLiveProcessNeverSignaled_Issue1913(t *testing.T) {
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
	pidPath := ambientPIDFilePath(tmpDir)
	if err := fileutil.EnsureDir(filepath.Dir(pidPath)); err != nil {
		t.Fatalf("ensure ambient state dir: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), paths.FilePerm644); err != nil {
		t.Fatalf("write stale ambient daemon.pid: %v", err)
	}

	// Status check must treat unrelated PID as stale, remove daemon.pid, and report not running.
	if pid, running := readAmbientPID(tmpDir); running || pid != 0 {
		t.Fatalf("expected readAmbientPID not running for unrelated PID %d, got running=%v pid=%d", cmd.Process.Pid, running, pid)
	}
	if _, statErr := fileutil.Stat(pidPath); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected stale ambient daemon.pid to be removed by readAmbientPID, stat err=%v", statErr)
	}

	// Re-plant stale daemon.pid and verify StopDaemonWithOutput does NOT kill sleep and removes daemon.pid.
	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), paths.FilePerm644); err != nil {
		t.Fatalf("re-write stale ambient daemon.pid: %v", err)
	}
	var out bytes.Buffer
	if err := StopDaemonWithOutput(tmpDir, &out); err != nil {
		t.Fatalf("StopDaemonWithOutput failed: %v", err)
	}
	if !strings.Contains(out.String(), "not running") {
		t.Fatalf("expected 'not running' output, got %q", out.String())
	}
	if _, statErr := fileutil.Stat(pidPath); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected stale ambient daemon.pid to be removed by stop, stat err=%v", statErr)
	}

	// Unrelated process must still be alive.
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated sleep process (PID %d) was killed or stopped: %v", cmd.Process.Pid, err)
	}
}

func startFakeAmbientDaemonPID(t *testing.T) int {
	t.Helper()
	cmd := managedcmd.ManagedCommand(t, t.Context(), "sh", "-c", "trap 'kill $! 2>/dev/null; exit 0' TERM INT; sleep 30 & wait", "zqk-ambient", "ambient", "daemon")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fake ambient daemon: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	require.Eventually(t, func() bool {
		return strings.Contains(process.ProcessCommandLine(cmd.Process.Pid), "ambient daemon")
	}, 2*time.Second, 5*time.Millisecond, "fake ambient daemon cmdline not observable for PID %d", cmd.Process.Pid)
	return cmd.Process.Pid
}
