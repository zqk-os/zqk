package testutil

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegisterMCPDaemonCleanup_And_EdgeCases(t *testing.T) {
	// Empty project root returns nil
	if got := StopMCPDaemonsUnderRoot(t, "   "); got != nil {
		t.Fatalf("expected nil for empty root, got %v", got)
	}

	// RegisterMCPDaemonCleanup registers cleanup without error on temp root
	tmpRoot := t.TempDir()
	RegisterMCPDaemonCleanup(t, tmpRoot)

	// Invalid PID, self-PID, duplicate PID, dead PID, and direct .zqk/mcp.pid files under discovered MCP paths
	mcpDir := paths.MCPDirPath(tmpRoot)
	if err := fileutil.MkdirAll(mcpDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "a.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "b.pid"), []byte("99999999\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "a.supervise.pid"), []byte("not-a-pid\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "b.supervise.pid"), []byte("not-a-pid-2\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(tmpRoot, paths.ProjectDataDir, "mcp.pid"), []byte("0\n"), paths.FilePerm644)
	if stopped := StopMCPDaemonsUnderRoot(t, tmpRoot); len(stopped) != 0 {
		t.Fatalf("expected 0 stopped for self/invalid/dead PIDs, got %v", stopped)
	}

	// Live process referenced by two PID files: terminates once on SIGTERM and removes both PID files
	liveCmd := testkit.ManagedCommand(t, t.Context(), "sleep", "30")
	if err := liveCmd.Start(); err != nil {
		t.Fatalf("failed to start sleep helper: %v", err)
	}
	livePID := liveCmd.Process.Pid
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "live1.pid"), []byte(strconv.Itoa(livePID)+"\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(mcpDir, "live2.pid"), []byte(strconv.Itoa(livePID)+"\n"), paths.FilePerm644)
	stopped := StopMCPDaemonsUnderRoot(t, tmpRoot)
	_ = liveCmd.Wait()
	if len(stopped) != 1 || stopped[0] != livePID {
		t.Fatalf("expected [%d] stopped, got %v", livePID, stopped)
	}

	// TerminateProcessAndWait guard rails: <=0 and self PID return false
	if TerminateProcessAndWait(t, 0, 10*time.Millisecond) {
		t.Fatal("expected false for pid 0")
	}
	if TerminateProcessAndWait(t, os.Getpid(), 10*time.Millisecond) {
		t.Fatal("expected false for self pid")
	}

	// Escalation path: spawn a subprocess that traps SIGTERM and signals readiness before looping.
	cmd := testkit.ManagedCommand(t, t.Context(), "sh", "-c", `trap '' TERM; echo READY; while :; do :; done`)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("failed to create stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start SIGTERM-ignoring helper: %v", err)
	}
	readyLine, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || readyLine != "READY\n" {
		t.Fatalf("helper failed to signal TERM trap readiness: line=%q err=%v", readyLine, err)
	}
	if !TerminateProcessAndWait(t, cmd.Process.Pid, 80*time.Millisecond) {
		t.Fatalf("expected TerminateProcessAndWait to kill PID %d via SIGKILL escalation", cmd.Process.Pid)
	}
	if waitErr := cmd.Wait(); waitErr == nil {
		t.Log("helper exited cleanly")
	}
}
