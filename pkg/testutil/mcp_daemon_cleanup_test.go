package testutil

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStopMCPDaemonsUnderRoot_TerminatesSpawnedProcessAndSkipsSelf(t *testing.T) {
	root := t.TempDir()
	mcpDir := paths.MCPDirPath(root)
	if err := fileutil.EnsureDir(mcpDir); err != nil {
		t.Fatalf("mkdir mcp dir: %v", err)
	}

	// Write current test PID into supervise PID file to ensure cleanup never kills itself.
	supPIDFile := filepath.Join(mcpDir, "daemon-59990.supervise.pid")
	if err := fileutil.WriteStandardFile(supPIDFile, []byte(strconv.Itoa(os.Getpid())+"\n")); err != nil {
		t.Fatalf("write supervise pid file: %v", err)
	}

	// Spawn a long-lived child process and reap it asynchronously so ProcessAlive
	// transitions to false immediately once terminated.
	cmd := testkit.ManagedCommand(t, t.Context(), "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep process: %v", err)
	}
	done := make(chan struct{})
	goroutinelabels.StartNamedGoroutine("testutil_reap_sleep_child", "reap sleep child for MCP cleanup test", func() {
		_ = cmd.Wait()
		close(done)
	})

	pid := cmd.Process.Pid
	daemonPIDFile := filepath.Join(mcpDir, "daemon-59990.pid")
	if err := fileutil.WriteStandardFile(daemonPIDFile, []byte(strconv.Itoa(pid)+"\n")); err != nil {
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("write daemon pid file: %v", err)
	}

	if !ProcessAlive(pid) {
		t.Fatalf("expected spawned process %d to be alive before cleanup", pid)
	}

	stopped := StopMCPDaemonsUnderRoot(t, root)
	<-done

	if len(stopped) != 1 || stopped[0] != pid {
		t.Fatalf("expected stopped PIDs [%d], got %v", pid, stopped)
	}
	if ProcessAlive(pid) {
		t.Fatalf("expected spawned process %d to be dead after StopMCPDaemonsUnderRoot", pid)
	}
	if _, err := fileutil.Stat(daemonPIDFile); !os.IsNotExist(err) {
		t.Fatalf("expected daemon PID file %s to be removed, err=%v", daemonPIDFile, err)
	}
}
