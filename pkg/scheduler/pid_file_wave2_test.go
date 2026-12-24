package scheduler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeWave2PIDFileRaw(t *testing.T, root, content string) string {
	t.Helper()
	pidPath := getPIDFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(pidPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	return pidPath
}

func writeWave2KeepAliveRaw(t *testing.T, root, content string) string {
	t.Helper()
	kaPath := getKeepAliveFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(kaPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(kaPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	return kaPath
}

func startWave2SleepProcess(t *testing.T, seconds string) *exec.Cmd {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "/bin/sleep", seconds)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start sleep subprocess: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil && !strings.Contains(err.Error(), "already finished") {
				t.Logf("cleanup kill note: %v", err)
			}
		}
		if err := cmd.Wait(); err != nil {
			t.Logf("cleanup wait note: %v", err)
		}
	})
	return cmd
}

func TestWave2_PIDFile_WriteReadRemoveErrorBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Exported WritePIDFile and RemovePIDFile roundtrip.
	root := t.TempDir()
	if err := WritePIDFile(root); err != nil {
		t.Fatalf("WritePIDFile failed: %v", err)
	}
	if err := RemovePIDFile(root); err != nil {
		t.Fatalf("RemovePIDFile failed: %v", err)
	}
	// Removing non-existent PID file is idempotent.
	if err := RemovePIDFile(root); err != nil {
		t.Fatalf("idempotent RemovePIDFile failed: %v", err)
	}

	// 2. Blocking file where scheduler directory must be created triggers MkdirAll error.
	blockedRoot := t.TempDir()
	zqkDir := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk failed: %v", err)
	}
	schedulerAsFile := filepath.Join(zqkDir, paths.SchedulerDir)
	if err := fileutil.WriteFile(schedulerAsFile, []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker failed: %v", err)
	}
	if err := WritePIDFile(blockedRoot); err == nil {
		t.Fatalf("expected WritePIDFile error when scheduler dir is a regular file")
	}
	if err := writeKeepAlive(blockedRoot); err == nil {
		t.Fatalf("expected writeKeepAlive error when scheduler dir is a regular file")
	}

	// 3. Non-empty directory at PID and keep-alive paths triggers Rename, Read, and Remove errors.
	dirRoot := t.TempDir()
	pidDirPath := getPIDFilePath(dirRoot)
	if err := fileutil.MkdirAll(pidDirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pid dir failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pidDirPath, "child"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write child failed: %v", err)
	}
	if err := WritePIDFile(dirRoot); err == nil {
		t.Fatalf("expected WritePIDFile rename error over non-empty directory")
	}
	if _, err := readPIDFile(dirRoot); err == nil || isPIDFileNotExist(err) {
		t.Fatalf("expected non-NotExist readPIDFile error for directory, got %v", err)
	}
	if err := RemovePIDFile(dirRoot); err == nil {
		t.Fatalf("expected RemovePIDFile error for non-empty directory")
	}
}

func TestWave2_PIDFile_KeepAliveLifecycleAndErrors(t *testing.T) {
	t.Parallel()

	// 1. Directory at keep-alive path triggers write, read, and remove errors.
	dirRoot := t.TempDir()
	kaDirPath := getKeepAliveFilePath(dirRoot)
	if err := fileutil.MkdirAll(kaDirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir keepalive dir failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(kaDirPath, "child"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write child failed: %v", err)
	}
	if err := writeKeepAlive(dirRoot); err == nil {
		t.Fatalf("expected writeKeepAlive rename error over non-empty dir")
	}
	if _, err := readKeepAlive(dirRoot); err == nil {
		t.Fatalf("expected readKeepAlive error for directory")
	}
	if err := RemoveKeepAlive(dirRoot); err == nil {
		t.Fatalf("expected RemoveKeepAlive error for non-empty directory")
	}

	// 2. IsSchedulerAlive across not-running, missing, corrupt, stale, and fresh states.
	root := t.TempDir()
	writeWave2KeepAliveRaw(t, root, time.Now().UTC().Format(time.RFC3339))
	alive, _, err := IsSchedulerAlive(root)
	if err != nil || alive {
		t.Fatalf("expected alive=false when scheduler not running, got alive=%v err=%v", alive, err)
	}

	// Running with missing keep-alive -> false.
	if err := WritePIDFile(root); err != nil {
		t.Fatalf("WritePIDFile failed: %v", err)
	}
	alive, _, err = IsSchedulerAlive(root)
	if err != nil || alive {
		t.Fatalf("expected alive=false when keep-alive missing, got alive=%v err=%v", alive, err)
	}

	// Running with corrupt keep-alive -> retry and false.
	writeWave2KeepAliveRaw(t, root, "not-a-timestamp")
	alive, _, err = IsSchedulerAlive(root)
	if err != nil || alive {
		t.Fatalf("expected alive=false for corrupt keep-alive, got alive=%v err=%v", alive, err)
	}

	// Running with stale keep-alive -> false with timestamp returned.
	staleTime := time.Now().UTC().Add(-(DefaultKeepAliveTimeout + time.Minute)).Truncate(time.Second)
	writeWave2KeepAliveRaw(t, root, staleTime.Format(time.RFC3339))
	alive, ts, err := IsSchedulerAlive(root)
	if err != nil || alive || !ts.Equal(staleTime) {
		t.Fatalf("expected stale alive=false ts=%v, got alive=%v ts=%v err=%v", staleTime, alive, ts, err)
	}

	// Running with fresh keep-alive -> true.
	if err := writeKeepAlive(root); err != nil {
		t.Fatalf("writeKeepAlive failed: %v", err)
	}
	alive, ts, err = IsSchedulerAlive(root)
	if err != nil || !alive || ts.IsZero() {
		t.Fatalf("expected fresh alive=true, got alive=%v ts=%v err=%v", alive, ts, err)
	}
}

func TestWave2_PIDFile_RemoveIfOwnedAndProcessHelpers(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Non-positive expectedPID is a no-op.
	if err := removePIDFileIfOwned(root, 0); err != nil {
		t.Fatalf("expected nil for expectedPID <= 0, got %v", err)
	}
	// Missing PID file returns nil.
	if err := removePIDFileIfOwned(root, 12345); err != nil {
		t.Fatalf("expected nil for missing PID file, got %v", err)
	}
	// Corrupt PID file returns error.
	writeWave2PIDFileRaw(t, root, "corrupt-pid")
	if err := removePIDFileIfOwned(root, 12345); err == nil {
		t.Fatalf("expected error for corrupt PID file in removePIDFileIfOwned")
	}
	// Mismatched PID preserves file.
	writeWave2PIDFileRaw(t, root, "54321")
	if err := removePIDFileIfOwned(root, 12345); err != nil {
		t.Fatalf("expected nil for mismatched PID, got %v", err)
	}
	if _, err := fileutil.Stat(getPIDFilePath(root)); err != nil {
		t.Fatalf("expected PID file to remain when owned by different PID")
	}
	// Matching PID removes file.
	if err := removePIDFileIfOwned(root, 54321); err != nil {
		t.Fatalf("expected nil for matching PID, got %v", err)
	}
	if _, err := fileutil.Stat(getPIDFilePath(root)); !fileutil.IsNotExist(err) {
		t.Fatalf("expected PID file to be removed when owned by expectedPID")
	}

	// Process helper coverage: command line matching, tokenization, and tracked PID checks.
	if cleanProjectRootForMatch("/tmp/proj/") == "" {
		t.Fatalf("expected non-empty cleaned project root")
	}
	if tokens := tokenizeCommandLine(`zqk "scheduler start" --foreground`); len(tokens) != 3 {
		t.Fatalf("expected 3 tokens, got %v", tokens)
	}
	if !cmdLineBelongsToProjectRoot("/usr/bin/zqk scheduler start --foreground --project-root /tmp/proj", "/tmp/proj") {
		t.Fatalf("expected cmdLineBelongsToProjectRoot true for matching root")
	}
	if processBelongsToProjectRoot(os.Getpid(), "") {
		t.Fatalf("expected processBelongsToProjectRoot false for empty root")
	}
	if processBelongsToProjectRoot(os.Getpid(), "/nonexistent/wave2/root") {
		t.Fatalf("expected processBelongsToProjectRoot false for test binary")
	}
	if isTrackedSchedulerPID(0) || !isTrackedSchedulerPID(os.Getpid()) || isTrackedSchedulerPID(99999999) {
		t.Fatalf("unexpected isTrackedSchedulerPID results for boundary PIDs")
	}
	if isSchedulerDaemonProcess(os.Getpid()) {
		t.Fatalf("expected test binary not to be reported as scheduler daemon")
	}
	if !IsDaemonProcessAlive(os.Getpid()) || IsDaemonProcessAlive(99999999) {
		t.Fatalf("unexpected IsDaemonProcessAlive results")
	}
	if procs, err := findSchedulerProcessesByCommand(root); err != nil || len(procs) != 0 {
		t.Fatalf("expected empty test-mode process scan, got procs=%v err=%v", procs, err)
	}

	// Live non-scheduler child process is rejected by isTrackedSchedulerPID.
	sleepCmd := startWave2SleepProcess(t, "10")
	if isTrackedSchedulerPID(sleepCmd.Process.Pid) {
		t.Fatalf("expected sleep subprocess not to be treated as tracked scheduler PID")
	}
}

func TestWave2_PIDFile_ResolveProjectRootAndTimeoutRead(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk failed: %v", err)
	}
	t.Chdir(root)
	resolved := ResolveProjectRootFromCWD()
	if resolved == "" {
		t.Fatalf("expected ResolveProjectRootFromCWD to locate project root")
	}

	// Timeout branch of readFileWithTimeout using a FIFO that unblocks on cleanup.
	fifoPath := filepath.Join(root, "stall.fifo")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("Mkfifo failed: %v", err)
	}
	_, readErr := readFileWithTimeout(fifoPath, 25*time.Millisecond)
	if readErr == nil || !strings.Contains(readErr.Error(), "timed out") {
		t.Fatalf("expected timeout error reading stalled fifo, got %v", readErr)
	}
	// Open write end briefly so the background reader goroutine exits cleanly.
	writer, openErr := fileutil.OpenFile(fifoPath, os.O_WRONLY, 0)
	if openErr == nil {
		if closeErr := writer.Close(); closeErr != nil {
			t.Logf("fifo writer close note: %v", closeErr)
		}
	}
}

func TestWave2_PIDFile_UntrackedOrphansAndRetry(t *testing.T) {
	root := t.TempDir()

	// 1. Transient readPIDFile error (directory) exercises retry branch in IsSchedulerRunning.
	pidDirPath := getPIDFilePath(root)
	if err := fileutil.MkdirAll(pidDirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pid dir failed: %v", err)
	}
	running, pid, err := IsSchedulerRunning(root)
	if err != nil || running || pid != 0 {
		t.Fatalf("expected not running for unreadable pid dir, got running=%v pid=%d err=%v", running, pid, err)
	}

	// 2. Untracked orphan process logging branch via package hooks (restored on cleanup).
	origFind := findSchedulerProcessesFunc
	origIsDaemon := isSchedulerDaemonProcessFunc
	t.Cleanup(func() {
		findSchedulerProcessesFunc = origFind
		isSchedulerDaemonProcessFunc = origIsDaemon
	})

	orphanRoot := t.TempDir()
	findSchedulerProcessesFunc = func(_ string) (map[int]string, error) {
		return map[int]string{os.Getpid(): "zqk"}, nil
	}
	isSchedulerDaemonProcessFunc = func(_ int) bool { return true }
	running, pid, err = IsSchedulerRunning(orphanRoot)
	if err != nil || running || pid != 0 {
		t.Fatalf("expected read-only orphan report with running=false, got running=%v pid=%d err=%v", running, pid, err)
	}

	// 3. Singleton flock liveness path in IsSchedulerRunning.
	lockRoot := t.TempDir()
	release, acquireErr := singleton.Guard(lockRoot, "scheduler")
	if acquireErr != nil {
		t.Fatalf("singleton.Guard failed: %v", acquireErr)
	}
	t.Cleanup(release)
	lockRunning, lockPID, lockErr := IsSchedulerRunning(lockRoot)
	if lockErr != nil || !lockRunning || lockPID != os.Getpid() {
		t.Fatalf("expected singleton lock liveness, got running=%v pid=%d err=%v", lockRunning, lockPID, lockErr)
	}
}

func TestWave2_PIDFile_WaitAndSignalLifecycle(t *testing.T) {
	origIsTracked := isTrackedSchedulerPIDFunc
	t.Cleanup(func() {
		isTrackedSchedulerPIDFunc = origIsTracked
	})

	// 1. Non-running error paths for StopSchedulerByPID, StopSchedulerByPIDWithWait, ForceKillSchedulerByPID, and isPIDFileNotExist(nil).
	emptyRoot := t.TempDir()
	if isPIDFileNotExist(nil) {
		t.Fatalf("expected isPIDFileNotExist(nil) == false")
	}
	if err := StopSchedulerByPID(emptyRoot); err == nil {
		t.Fatalf("expected StopSchedulerByPID error when not running")
	}
	if err := ForceKillSchedulerByPID(emptyRoot); err == nil {
		t.Fatalf("expected ForceKillSchedulerByPID error when not running")
	}

	// 2. Foreign singleton lock file prevents cross-project status reporting.
	foreignRoot := t.TempDir()
	foreignLock := singleton.LockFilePath(foreignRoot, "scheduler")
	if err := fileutil.MkdirAll(filepath.Dir(foreignLock), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir foreign lock dir failed: %v", err)
	}
	foreignPayload := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"project_root":"/foreign/other/project"}`
	if err := fileutil.WriteFile(foreignLock, []byte(foreignPayload), paths.FilePerm644); err != nil {
		t.Fatalf("write foreign lock failed: %v", err)
	}
	if runF, pidF, errF := IsSchedulerRunning(foreignRoot); errF != nil || runF || pidF != 0 {
		t.Fatalf("expected foreign lock to report not running, got running=%v pid=%d err=%v", runF, pidF, errF)
	}

	// 3. WaitForSchedulerDaemonExit: timeout keeps PID file; dead PID with maxWait <= 0 removes PID file.
	waitRoot := t.TempDir()
	writeWave2PIDFileRaw(t, waitRoot, strconv.Itoa(os.Getpid()))
	if err := WaitForSchedulerDaemonExit(waitRoot, os.Getpid(), 40*time.Millisecond); err == nil {
		t.Fatalf("expected timeout waiting for current process to exit")
	}
	if _, statErr := fileutil.Stat(getPIDFilePath(waitRoot)); statErr != nil {
		t.Fatalf("expected PID file to be preserved after WaitForSchedulerDaemonExit timeout")
	}
	if err := WaitForSchedulerDaemonExit(waitRoot, 99999999, 0); err != nil {
		t.Fatalf("expected nil waiting for dead PID, got %v", err)
	}
	if _, statErr := fileutil.Stat(getPIDFilePath(waitRoot)); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected PID file to be removed when PID is already dead")
	}

	// Self-stop refusal path on current process PID.
	selfRoot := t.TempDir()
	writeWave2PIDFileRaw(t, selfRoot, strconv.Itoa(os.Getpid()))
	if _, selfErr := SignalSchedulerByPID(selfRoot, syscall.SIGTERM); selfErr == nil {
		t.Fatalf("expected supervisor self-stop refusal for current process")
	}

	// 2. StopSchedulerByPIDWithWait and ForceKillSchedulerByPID against disposable children.
	stopChild := startWave2SleepProcess(t, "30")
	stopRoot := t.TempDir()
	writeWave2PIDFileRaw(t, stopRoot, strconv.Itoa(stopChild.Process.Pid))
	isTrackedSchedulerPIDFunc = func(p int) bool { return p == stopChild.Process.Pid }
	if err := StopSchedulerByPIDWithWait(stopRoot, 2*time.Second); err != nil {
		t.Fatalf("StopSchedulerByPIDWithWait failed: %v", err)
	}

	killChild := startWave2SleepProcess(t, "30")
	killRoot := t.TempDir()
	writeWave2PIDFileRaw(t, killRoot, strconv.Itoa(killChild.Process.Pid))
	isTrackedSchedulerPIDFunc = func(p int) bool { return p == killChild.Process.Pid }
	if err := ForceKillSchedulerByPID(killRoot); err != nil {
		t.Fatalf("ForceKillSchedulerByPID failed: %v", err)
	}

	// 3. Non-scheduler PID rejected inside signalSchedulerByPIDWithReason when lock not held.
	rejectChild := startWave2SleepProcess(t, "30")
	rejectRoot := t.TempDir()
	writeWave2PIDFileRaw(t, rejectRoot, strconv.Itoa(rejectChild.Process.Pid))
	trackedCalls := 0
	isTrackedSchedulerPIDFunc = func(p int) bool {
		trackedCalls++
		return p == rejectChild.Process.Pid && trackedCalls == 1
	}
	if _, sigErr := SignalSchedulerByPID(rejectRoot, syscall.SIGTERM); sigErr == nil {
		t.Fatalf("expected error when PID fails second tracked-scheduler check")
	}
}
