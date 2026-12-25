package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const readOnlyDirPerm fileutil.FileMode = 0o500

type recordingTB struct {
	testing.TB
	mu     sync.Mutex
	logs   []string
	errors []string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestStopMCPDaemonsUnderRoot_EmptyRootAndRuntimePIDDiscovery(t *testing.T) {
	// Valid non-empty root directory with zero PID files hits the len(pidFiles) == 0 early return.
	emptyRoot := t.TempDir()
	if stopped := StopMCPDaemonsUnderRoot(t, emptyRoot); stopped != nil {
		t.Fatalf("StopMCPDaemonsUnderRoot(emptyRoot) = %v, want nil", stopped)
	}

	// Verify runtime/*.pid discovery and supervisor-before-daemon sorting.
	root := t.TempDir()
	runtimeDir := filepath.Join(root, paths.ProjectDataDir, "runtime")
	if err := fileutil.MkdirAll(runtimeDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir runtime dir: %v", err)
	}

	cmd := testkit.ManagedCommand(t, t.Context(), "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start managed sleep helper: %v", err)
	}
	pid := cmd.Process.Pid

	runtimePIDFile := filepath.Join(runtimeDir, "worker.supervise.pid")
	if err := fileutil.WriteFile(runtimePIDFile, []byte(strconv.Itoa(pid)+"\n"), paths.FilePerm644); err != nil {
		if killErr := cmd.Process.Kill(); killErr != nil {
			t.Logf("cleanup kill after write failure: %v", killErr)
		}
		if waitErr := cmd.Wait(); waitErr != nil {
			t.Logf("cleanup wait after write failure: %v", waitErr)
		}
		t.Fatalf("write runtime pid file: %v", err)
	}

	stopped := StopMCPDaemonsUnderRoot(t, root)
	if waitErr := cmd.Wait(); waitErr == nil {
		t.Log("managed sleep process exited without signal error")
	}
	if len(stopped) != 1 || stopped[0] != pid {
		t.Fatalf("StopMCPDaemonsUnderRoot(runtime pid) = %v, want [%d]", stopped, pid)
	}
	if fileutil.Exists(runtimePIDFile) {
		t.Fatalf("expected runtime PID file %s to be removed", runtimePIDFile)
	}
}

func TestStopMCPDaemonsUnderRoot_ReadOnlyPIDDirLogsRemoveFailure(t *testing.T) {
	root := t.TempDir()
	mcpDir := paths.MCPDirPath(root)
	if err := fileutil.MkdirAll(mcpDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir mcp dir: %v", err)
	}

	pidFile := filepath.Join(mcpDir, "stale.pid")
	if err := fileutil.WriteFile(pidFile, []byte("99999999\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write stale pid file: %v", err)
	}

	if err := fileutil.Chmod(mcpDir, readOnlyDirPerm); err != nil {
		t.Fatalf("chmod mcp dir read-only: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(mcpDir, paths.DirPerm755); err != nil {
			t.Errorf("restore mcp dir permissions: %v", err)
		}
	})

	rec := &recordingTB{TB: t}
	stopped := StopMCPDaemonsUnderRoot(rec, root)
	if len(stopped) != 0 {
		t.Fatalf("expected 0 stopped for stale PID, got %v", stopped)
	}

	if os.Geteuid() != 0 {
		var sawRemoveLog bool
		for _, msg := range rec.logs {
			if strings.Contains(msg, "failed to remove PID file") {
				sawRemoveLog = true
				break
			}
		}
		if !sawRemoveLog {
			t.Fatalf("expected remove failure log when mcpDir is read-only, got logs=%v", rec.logs)
		}
	}
}

func TestTerminateProcessAndWait_PermissionDeniedEscalationBoundary(t *testing.T) {
	// Negative boundary: negative PID returns false immediately.
	if TerminateProcessAndWait(t, -42, 5*time.Millisecond) {
		t.Fatal("expected TerminateProcessAndWait(-42) == false")
	}

	// Non-root boundary: PID 1 returns EPERM on SIGTERM and SIGKILL without affecting PID 1,
	// exercising both signal-error log branches and the leaked-process error reporting branch.
	if os.Geteuid() != 0 && os.Getpid() != 1 {
		rec := &recordingTB{TB: t}
		terminated := TerminateProcessAndWait(rec, 1, 5*time.Millisecond)
		if terminated {
			t.Fatal("expected TerminateProcessAndWait(1) == false for unprivileged EPERM PID")
		}
		var sawTermLog, sawKillLog, sawLeakedErr bool
		for _, msg := range rec.logs {
			if strings.Contains(msg, "SIGTERM to PID 1") {
				sawTermLog = true
			}
			if strings.Contains(msg, "SIGKILL to PID 1") {
				sawKillLog = true
			}
		}
		for _, msg := range rec.errors {
			if strings.Contains(msg, "leaked process PID 1 did not exit after SIGTERM and SIGKILL") {
				sawLeakedErr = true
			}
		}
		if !sawTermLog || !sawKillLog || !sawLeakedErr {
			t.Fatalf("expected SIGTERM log, SIGKILL log, and leaked-process error; logs=%v errors=%v", rec.logs, rec.errors)
		}
	}
}
