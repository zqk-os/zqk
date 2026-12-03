package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCmdLineBelongsToProjectRoot_SiblingAndAncestorIsolation(t *testing.T) {
	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	cases := []struct {
		name      string
		cmdLine   string
		root      string
		wantMatch bool
	}{
		{
			name:      "exact binary path under root/bin",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "sibling prefix proj-2 must not match proj",
			cmdLine:   "/tmp/x/proj-2/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "sibling prefix proj-3 must not match proj",
			cmdLine:   "/tmp/x/proj-3/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "sibling prefix in --project-root must not match",
			cmdLine:   "/usr/local/bin/" + bin + " scheduler start --foreground --project-root /tmp/x/proj-2",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "exact --project-root flag matches",
			cmdLine:   "/usr/local/bin/" + bin + " scheduler start --foreground --project-root /tmp/x/proj",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact --project-root= flag matches",
			cmdLine:   "/usr/local/bin/" + bin + " scheduler start --foreground --project-root=/tmp/x/proj/",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact env prefix matches",
			cmdLine:   envKey + "=/tmp/x/proj /usr/local/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "sibling env prefix must not match",
			cmdLine:   envKey + "=/tmp/x/proj-2 /usr/local/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "ancestor HOME must not match child project binary",
			cmdLine:   "/Users/alice/proj/bin/" + bin + " scheduler start --foreground",
			root:      "/Users/alice",
			wantMatch: false,
		},
		{
			name:      "ancestor HOME must not match HOME/bin binary with child --project-root",
			cmdLine:   "/Users/alice/bin/" + bin + " scheduler start --foreground --project-root /Users/alice/proj",
			root:      "/Users/alice",
			wantMatch: false,
		},
		{
			name:      "non-foreground command never matches",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " scheduler status",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "empty root never matches",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " scheduler start --foreground",
			root:      "",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cmdLineBelongsToProjectRoot(tc.cmdLine, tc.root)
			if got != tc.wantMatch {
				t.Errorf("cmdLineBelongsToProjectRoot(%q, %q) = %v, want %v", tc.cmdLine, tc.root, got, tc.wantMatch)
			}
		})
	}
}

func TestIsSchedulerRunning_NeverKillsOrAdoptsUntrackedProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sleep subprocess test")
	}

	tmpDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd1 := testkit.ManagedCommand(t, ctx, "sleep", "30")
	cmd2 := testkit.ManagedCommand(t, ctx, "sleep", "30")
	if err := cmd1.Start(); err != nil {
		t.Fatalf("failed to start dummy proc 1: %v", err)
	}
	if err := cmd2.Start(); err != nil {
		_ = cmd1.Process.Kill()
		_, _ = cmd1.Process.Wait()
		t.Fatalf("failed to start dummy proc 2: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd1.Process.Kill()
		_ = cmd2.Process.Kill()
		_, _ = cmd1.Process.Wait()
		_, _ = cmd2.Process.Wait()
	})

	pid1 := cmd1.Process.Pid
	pid2 := cmd2.Process.Pid

	origFind := findSchedulerProcessesFunc
	origIsDaemon := isSchedulerDaemonProcessFunc
	t.Cleanup(func() {
		findSchedulerProcessesFunc = origFind
		isSchedulerDaemonProcessFunc = origIsDaemon
	})

	findSchedulerProcessesFunc = func(string) (map[int]string, error) {
		return map[int]string{
			pid1: brand.ExecutableName(),
			pid2: brand.ExecutableName(),
		}, nil
	}
	isSchedulerDaemonProcessFunc = func(int) bool { return true }

	running, pid, err := IsSchedulerRunning(tmpDir)
	if err != nil {
		t.Fatalf("IsSchedulerRunning returned error: %v", err)
	}
	if running || pid != 0 {
		t.Fatalf("IsSchedulerRunning should not adopt untracked PIDs; got running=%v pid=%d", running, pid)
	}

	// Verify NO PID file was written (no adoption).
	if fileutil.Exists(getPIDFilePath(tmpDir)) {
		t.Fatalf("IsSchedulerRunning must not write/adopt PID file on status check")
	}

	// Verify BOTH processes are STILL ALIVE (never SIGKILLed!).
	if !IsProcessRunning(pid1) {
		t.Errorf("IsSchedulerRunning killed untracked process pid1=%d", pid1)
	}
	if !IsProcessRunning(pid2) {
		t.Errorf("IsSchedulerRunning killed untracked process pid2=%d", pid2)
	}
}

func TestHourglassProcessBelongsToProjectRoot_ExactBoundary(t *testing.T) {
	cases := []struct {
		name        string
		cmdline     string
		cwd         string
		projectRoot string
		want        bool
	}{
		{
			name:        "cwd equals projectRoot",
			cmdline:     "go test ./...",
			cwd:         "/tmp/x/proj",
			projectRoot: "/tmp/x/proj",
			want:        true,
		},
		{
			name:        "cwd inside projectRoot",
			cmdline:     "go test ./pkg/scheduler",
			cwd:         "/tmp/x/proj/pkg/scheduler",
			projectRoot: "/tmp/x/proj",
			want:        true,
		},
		{
			name:        "sibling cwd proj-2 must not match proj",
			cmdline:     "go test ./...",
			cwd:         "/tmp/x/proj-2/pkg/scheduler",
			projectRoot: "/tmp/x/proj",
			want:        false,
		},
		{
			name:        "cmdline sibling path must not match",
			cmdline:     "/tmp/x/proj-2/mcp.test -test.v",
			cwd:         "/tmp/other",
			projectRoot: "/tmp/x/proj",
			want:        false,
		},
		{
			name:        "cmdline exact project path matches",
			cmdline:     "/tmp/x/proj/bin/mcp.test -test.v",
			cwd:         "/tmp/other",
			projectRoot: "/tmp/x/proj",
			want:        true,
		},
		{
			name:        "empty projectRoot fails closed",
			cmdline:     "go test ./...",
			cwd:         "/tmp/x/proj",
			projectRoot: "",
			want:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hourglassProcessBelongsToProjectRoot(tc.cmdline, tc.cwd, tc.projectRoot); got != tc.want {
				t.Errorf("hourglassProcessBelongsToProjectRoot(%q, %q, %q) = %v, want %v", tc.cmdline, tc.cwd, tc.projectRoot, got, tc.want)
			}
		})
	}
}

func TestSchedulerIdleIntervals_NoTightBusyWake(t *testing.T) {
	if eventLogEOFRetryDelay < time.Second {
		t.Errorf("eventLogEOFRetryDelay = %v, want >= 1s", eventLogEOFRetryDelay)
	}
	if TriggerQueuePollInterval < time.Second {
		t.Errorf("TriggerQueuePollInterval = %v, want >= 1s", TriggerQueuePollInterval)
	}
	if notificationSuppressionCleanupInterval < 10*time.Second {
		t.Errorf("notificationSuppressionCleanupInterval = %v, want >= 10s", notificationSuppressionCleanupInterval)
	}
}

func TestExitDiagnostics_AppendAndReadLast(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing diagnostics file should return (nil, nil).
	rec, err := ReadLastExitDiagnostic(tmpDir)
	if err != nil {
		t.Fatalf("ReadLastExitDiagnostic on missing file error = %v", err)
	}
	if rec != nil {
		t.Fatalf("expected nil record when file missing, got %+v", rec)
	}

	// Write a non-exit JSONL line first to ensure ReadLastExitDiagnostic ignores unrelated entries.
	diagPath := SchedulerDiagnosticsPath(tmpDir)
	if err := fileutil.MkdirAll(filepath.Dir(diagPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(diagPath, []byte(`{"event":"scheduler_start","ts":"2026-01-01T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	first := ExitDiagnosticRecord{
		TS:            "2026-01-01T01:00:00Z",
		PID:           1111,
		Reason:        "shutdown",
		UptimeSeconds: 12.5,
	}
	if err := AppendExitDiagnostic(tmpDir, first); err != nil {
		t.Fatalf("AppendExitDiagnostic(first): %v", err)
	}

	second := ExitDiagnosticRecord{
		TS:            "2026-01-01T02:30:00Z",
		PID:           os.Getpid(),
		Reason:        "signal",
		Signal:        "terminated",
		UptimeSeconds: 45.25,
	}
	if err := AppendExitDiagnostic(tmpDir, second); err != nil {
		t.Fatalf("AppendExitDiagnostic(second): %v", err)
	}

	got, err := ReadLastExitDiagnostic(tmpDir)
	if err != nil {
		t.Fatalf("ReadLastExitDiagnostic: %v", err)
	}
	if got == nil {
		t.Fatalf("expected non-nil ExitDiagnosticRecord")
	}
	if got.Reason != "signal" || got.Signal != "terminated" || got.TS != second.TS || got.PID != second.PID || got.UptimeSeconds != 45.25 {
		raw, _ := json.Marshal(got)
		t.Fatalf("unexpected last exit record: %s", string(raw))
	}
}
