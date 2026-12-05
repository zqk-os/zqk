package testutil

import (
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

	// Invalid PID and self-PID files are skipped cleanly
	stateDir := filepath.Join(tmpRoot, paths.ProjectDataDir, "state")
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	_ = fileutil.WriteFile(filepath.Join(stateDir, "mcp.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(stateDir, "mcp.supervise.pid"), []byte("not-a-pid\n"), paths.FilePerm644)
	if stopped := StopMCPDaemonsUnderRoot(t, tmpRoot); len(stopped) != 0 {
		t.Fatalf("expected 0 stopped for self/invalid PIDs, got %v", stopped)
	}

	// TerminateProcessAndWait guard rails: <=0 and self PID return false
	if TerminateProcessAndWait(t, 0, 10*time.Millisecond) {
		t.Fatal("expected false for pid 0")
	}
	if TerminateProcessAndWait(t, os.Getpid(), 10*time.Millisecond) {
		t.Fatal("expected false for self pid")
	}

	// Escalation path: spawn a subprocess that ignores SIGTERM so TerminateProcessAndWait escalates to SIGKILL
	cmd := testkit.ManagedCommand(t, t.Context(), "sh", "-c", `trap '' TERM; sleep 30`)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start SIGTERM-ignoring helper: %v", err)
	}
	// Give shell a brief moment to install the TERM trap
	time.Sleep(50 * time.Millisecond)
	if !TerminateProcessAndWait(t, cmd.Process.Pid, 80*time.Millisecond) {
		t.Fatalf("expected TerminateProcessAndWait to kill PID %d via SIGKILL escalation", cmd.Process.Pid)
	}
	_ = cmd.Wait()
}
