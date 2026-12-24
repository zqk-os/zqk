package testutil

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

const (
	mcpCleanupGraceTimeout = 2 * time.Second
	mcpCleanupKillTimeout  = 2 * time.Second
	mcpCleanupPollInterval = 25 * time.Millisecond
)

// RegisterMCPDaemonCleanup registers a t.Cleanup hook that terminates any
// detached MCP supervisor or daemon processes whose PID files were written
// under projectRoot and verifies they have exited before t.TempDir() runs.
// Call this AFTER creating projectRoot (e.g. after PrepareIsolatedTempProject)
// so LIFO cleanup executes before temporary directory removal.
func RegisterMCPDaemonCleanup(t testing.TB, projectRoot string) {
	t.Helper()
	t.Cleanup(func() {
		StopMCPDaemonsUnderRoot(t, projectRoot)
	})
}

// StopMCPDaemonsUnderRoot discovers all MCP supervisor and daemon PID files
// under projectRoot, stops supervisors first (to prevent respawn), then stops
// daemons via SIGTERM -> wait -> SIGKILL, verifies each process has exited,
// removes the PID files, and returns the list of terminated PIDs.
func StopMCPDaemonsUnderRoot(t testing.TB, projectRoot string) []int {
	t.Helper()
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}

	pidFiles := discoverMCPPIDFiles(projectRoot)
	if len(pidFiles) == 0 {
		return nil
	}

	// Stop supervisor processes before daemons so a supervisor loop cannot
	// respawn a daemon right after we terminate it.
	sort.SliceStable(pidFiles, func(i, j int) bool {
		iSup := strings.HasSuffix(pidFiles[i], ".supervise.pid")
		jSup := strings.HasSuffix(pidFiles[j], ".supervise.pid")
		if iSup != jSup {
			return iSup
		}
		return pidFiles[i] < pidFiles[j]
	})

	selfPID := os.Getpid()
	seen := make(map[int]bool)
	var stopped []int

	for _, pidFile := range pidFiles {
		pid, ok := fileutil.ReadPIDFile(pidFile)
		if !ok || pid <= 0 || pid == selfPID {
			continue
		}
		if !seen[pid] {
			seen[pid] = true
			if TerminateProcessAndWait(t, pid, mcpCleanupGraceTimeout) {
				stopped = append(stopped, pid)
			}
		}
		if rmErr := fileutil.Remove(pidFile); rmErr != nil && !os.IsNotExist(rmErr) {
			t.Logf("cleanup: failed to remove PID file %s: %v", pidFile, rmErr)
		}
	}

	return stopped
}

// ProcessAlive reports whether a process with the given PID is currently alive.
func ProcessAlive(pid int) bool {
	return syscallutil.IsProcessAlive(pid)
}

// TerminateProcessAndWait sends SIGTERM to pid, waits up to grace for it to
// exit, escalates to SIGKILL if still alive, and asserts the process is no
// longer alive before returning. Returns true if the process was alive and
// terminated (or exited during termination).
func TerminateProcessAndWait(t testing.TB, pid int, grace time.Duration) bool {
	t.Helper()
	if pid <= 0 || pid == os.Getpid() || !ProcessAlive(pid) {
		return false
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	if sigErr := proc.Signal(syscall.SIGTERM); sigErr != nil && !errors.Is(sigErr, os.ErrProcessDone) {
		t.Logf("cleanup: SIGTERM to PID %d returned: %v", pid, sigErr)
	}
	if waitForProcessExit(pid, grace) {
		return true
	}

	if killErr := proc.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		t.Logf("cleanup: SIGKILL to PID %d returned: %v", pid, killErr)
	}
	if !waitForProcessExit(pid, mcpCleanupKillTimeout) {
		t.Errorf("leaked process PID %d did not exit after SIGTERM and SIGKILL", pid)
		return false
	}
	return true
}

func waitForProcessExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		// Reap if pid happens to be a direct child of the test process (e.g.
		// in-process runEnsure calling Start without Wait) so a zombie does not
		// report alive to signal 0; ECHILD is expected for detached grandchildren.
		if reapIfDirectChild(pid) || !ProcessAlive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(mcpCleanupPollInterval)
	}
}

func discoverMCPPIDFiles(projectRoot string) []string {
	var files []string
	globs := []string{
		filepath.Join(paths.MCPDirPath(projectRoot), "*.pid"),
		filepath.Join(projectRoot, paths.ProjectDataDir, "runtime", "*.pid"),
	}
	for _, pattern := range globs {
		matches, err := filepath.Glob(pattern)
		if err == nil {
			files = append(files, matches...)
		}
	}
	direct := filepath.Join(projectRoot, paths.ProjectDataDir, "mcp.pid")
	if info, err := fileutil.Stat(direct); err == nil && !info.IsDir() {
		files = append(files, direct)
	}
	return files
}
