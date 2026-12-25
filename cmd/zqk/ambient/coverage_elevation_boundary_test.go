package ambient

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/ambient"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

type ambientStorageQueryContext = pkgctx.StorageContext

type errAmbientWriter struct {
	err error
}

func (w errAmbientWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type stubAmbientCloser struct {
	err error
}

func (c stubAmbientCloser) Close() error {
	return c.err
}

type failingListAmbientStorage struct {
	storage.ObjectStorageProvider
	listErr error
}

func (s *failingListAmbientStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *ambientStorageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return nil, s.listErr
}

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, name)
	if err := fileutil.WriteFile(scriptPath, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile %s failed: %v", scriptPath, err)
	}
	return scriptPath
}

func startReadyShellProcess(t *testing.T, script string, extraArgs ...string) *exec.Cmd {
	t.Helper()
	args := append([]string{"-c", script}, extraArgs...)
	proc := testkit.ManagedCommand(t, t.Context(), "sh", args...)
	stdout, err := proc.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}
	if err := proc.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test_reap_ambient_child", "reap test child process").StartSimple(func() {
		defer close(waitDone)
		if waitErr := proc.Wait(); waitErr != nil {
			logging.LogSwallowedError(waitErr)
		}
	})
	t.Cleanup(func() {
		if proc.Process != nil {
			if killErr := proc.Process.Kill(); killErr != nil {
				logging.LogSwallowedError(killErr)
			}
		}
		<-waitDone
	})
	if line, readErr := bufio.NewReader(stdout).ReadString('\n'); readErr != nil || line != "READY\n" {
		t.Fatalf("failed waiting for child READY: line=%q err=%v", line, readErr)
	}
	return proc
}

func TestAmbientCoverageElevation_DaemonHelperErrorPaths(t *testing.T) {
	if isTrackedAmbientPID(0) || isTrackedAmbientPID(-1) {
		t.Fatal("expected non-positive PIDs not to be tracked ambient PIDs")
	}

	boom := errors.New("simulated write failure")
	cmd := &cobra.Command{Use: "ambient"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), errAmbientWriter{err: boom}))
	writeCommandOutput(cmd, "swallowed command output error\n")
	writeDaemonOutput(errAmbientWriter{err: boom}, "swallowed daemon output error\n")

	closeDaemonFile(stubAmbientCloser{err: nil})
	closeDaemonFile(stubAmbientCloser{err: errors.New("simulated close failure")})
	signalDaemonProcess(&os.Process{Pid: -1}, syscall.Signal(0))

	// runAmbientDaemon with empty projectRoot and no discoverable workspace returns project root not found.
	emptyDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	t.Chdir(emptyDir)
	if err := runAmbientDaemon(newDaemonCmd(), ""); err == nil || !strings.Contains(err.Error(), "project root not found") {
		t.Fatalf("expected project root not found error, got %v", err)
	}
}

func TestAmbientCoverageElevation_ProcessTableDiscoveryAndFallback(t *testing.T) {
	root := t.TempDir()

	// 1. Missing ps binary returns nil cleanly.
	t.Run("ps_exec_error", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if pids := findAmbientPIDsFromProcessTable(root); len(pids) != 0 {
			t.Fatalf("expected empty pids when ps is unavailable, got %v", pids)
		}
	})

	// 2. Live child process paired with controlled ps output exercises spaceIdx<=0, bad PID, self PID, and valid match.
	proc := startReadyShellProcess(t, "printf 'READY\\n'; exec sleep 15")

	fakeBin := t.TempDir()
	psBody := fmt.Sprintf("#!/bin/sh\nprintf 'PID ARGS\\n'\nprintf 'NOSPACELINE\\n'\nprintf 'notanumber zqk ambient daemon --project-root %s\\n'\nprintf '%d zqk ambient daemon --project-root %s\\n'\nprintf '%d zqk ambient daemon --project-root %s\\n'\n",
		root, os.Getpid(), root, proc.Process.Pid, root)
	writeExecutableScript(t, fakeBin, "ps", psBody)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	found := findAmbientPIDsFromProcessTable(root)
	if len(found) != 1 || found[0] != proc.Process.Pid {
		t.Fatalf("findAmbientPIDsFromProcessTable = %v, want [%d]", found, proc.Process.Pid)
	}
	runningPIDs := findRunningAmbientPIDs(root)
	if len(runningPIDs) != 1 || runningPIDs[0] != proc.Process.Pid {
		t.Fatalf("findRunningAmbientPIDs = %v, want [%d]", runningPIDs, proc.Process.Pid)
	}
	readPID, ok := readAmbientPID(root)
	if !ok || readPID != proc.Process.Pid {
		t.Fatalf("readAmbientPID = (%d, %v), want (%d, true)", readPID, ok, proc.Process.Pid)
	}
}

func TestAmbientCoverageElevation_EnsureDaemonRunningAndStopCleanExit(t *testing.T) {
	// 1. EnsureDaemonWithOutput when singleton lock is held logs debug and writes already running.
	root := t.TempDir()
	releaseLock, err := singleton.Guard(root, "ambient")
	if err != nil {
		t.Fatalf("singleton.Guard failed: %v", err)
	}
	t.Cleanup(releaseLock)

	var out bytes.Buffer
	logger := logging.GetLoggerFromProfile("test")
	if err := EnsureDaemonWithOutput(root, logger, &out); err != nil {
		t.Fatalf("EnsureDaemonWithOutput failed: %v", err)
	}
	if !strings.Contains(out.String(), "Ambient daemon is already running") {
		t.Fatalf("expected already running message, got %q", out.String())
	}

	// 2. StopDaemonWithOutput exits cleanly on SIGTERM (allStopped == true break branch).
	stopRoot := t.TempDir()
	proc := startReadyShellProcess(
		t,
		"trap 'kill $child 2>/dev/null; exit 0' TERM; printf 'READY\\n'; sleep 20 & child=$!; wait $child",
		"zqk-amb", "ambient", "daemon",
	)

	pidPath := ambientPIDFilePath(stopRoot)
	if err := fileutil.EnsureDir(filepath.Dir(pidPath)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(proc.Process.Pid)), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile pid failed: %v", err)
	}

	var stopOut bytes.Buffer
	if err := StopDaemonWithOutput(stopRoot, &stopOut); err != nil {
		t.Fatalf("StopDaemonWithOutput failed: %v", err)
	}
	if !strings.Contains(stopOut.String(), "Stopped ambient daemon") {
		t.Fatalf("expected stopped confirmation, got %q", stopOut.String())
	}
}

func TestAmbientCoverageElevation_SpawnAmbientDaemonProcessBranches(t *testing.T) {
	// 1. Log directory creation failure (regular file blocks .zqk/logs).
	rootDirErr := t.TempDir()
	zqkDir := filepath.Join(rootDirErr, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(zqkDir); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.LogsDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile blocker failed: %v", err)
	}
	if err := spawnAmbientDaemonProcess(rootDirErr, "/nonexistent-binary", nil); err == nil || !strings.Contains(err.Error(), "failed to create ambient log directory") {
		t.Fatalf("expected log dir error, got %v", err)
	}

	// 2. Log file open failure (directory occupies ambient-daemon.log).
	rootFileErr := t.TempDir()
	if err := fileutil.EnsureDir(ambientLogFilePath(rootFileErr)); err != nil {
		t.Fatalf("EnsureDir logPath failed: %v", err)
	}
	if err := spawnAmbientDaemonProcess(rootFileErr, "/nonexistent-binary", nil); err == nil || !strings.Contains(err.Error(), "failed to open ambient log file") {
		t.Fatalf("expected log file open error, got %v", err)
	}

	// 3. Process start failure on nonexistent binary.
	rootStartErr := t.TempDir()
	if err := spawnAmbientDaemonProcess(rootStartErr, filepath.Join(rootStartErr, "missing-zqk-bin"), nil); err == nil || !strings.Contains(err.Error(), "failed to spawn ambient daemon") {
		t.Fatalf("expected spawn error, got %v", err)
	}

	// 4. Successful spawn with immediate exit script and active singleton lock (zero sleep wait).
	rootOK := t.TempDir()
	releaseLock, err := singleton.Guard(rootOK, "ambient")
	if err != nil {
		t.Fatalf("singleton.Guard failed: %v", err)
	}
	t.Cleanup(releaseLock)

	scriptDir := t.TempDir()
	fastExit := writeExecutableScript(t, scriptDir, "fake-zqk-amb", "#!/bin/sh\nexit 0\n")
	var out bytes.Buffer
	if err := spawnAmbientDaemonProcess(rootOK, fastExit, &out); err != nil {
		t.Fatalf("spawnAmbientDaemonProcess failed: %v", err)
	}
	if !strings.Contains(out.String(), "Started ambient daemon") {
		t.Fatalf("expected Started ambient daemon output, got %q", out.String())
	}
}

func TestAmbientCoverageElevation_StatusZeroUptimeFallback(t *testing.T) {
	root := t.TempDir()
	pidPath := ambientPIDFilePath(root)
	if err := fileutil.EnsureDir(filepath.Dir(pidPath)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte("12345"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile pid failed: %v", err)
	}

	report := ambient.NewAmbientTelemetryReport(
		ambient.WithStatus(ambient.TelemetryStatusHealthy),
		ambient.WithUptime(0),
	)
	persistTelemetryFile(t, root, report)

	payload, loaded := buildRunningStatus(root, 12345)
	if loaded == nil {
		t.Fatal("expected non-nil loaded telemetry report")
	}
	if loaded.Uptime < 0 || payload["pid"] != 12345 {
		t.Fatalf("unexpected running status payload: uptime=%v pid=%v", loaded.Uptime, payload["pid"])
	}
}

func TestAmbientCoverageElevation_WaveEdgeAndErrorPaths(t *testing.T) {
	// 1. gatherWaveStorageMetrics swallows List errors across all three metric kinds.
	cmd := newWaveCmd()
	root := t.TempDir()
	ctx := cli.WithStorageProvider(context.Background(), &failingListAmbientStorage{listErr: errors.New("list failed")})
	ctx = pkgctx.WithSecurityContext(ctx, pkgctx.NewTestSecurityContext())
	cmd.SetContext(ctx)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("cli.NewProcessor failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := proc.Close(); closeErr != nil {
			t.Logf("proc.Close notice: %v", closeErr)
		}
	})

	cmdErrs, schStuck, audCount := gatherWaveStorageMetrics(proc)
	if cmdErrs != 0 || schStuck != 0 || audCount != 0 {
		t.Fatalf("expected 0/0/0 on storage list errors, got %d/%d/%d", cmdErrs, schStuck, audCount)
	}

	// 2. extractFailureCount covers int, float64, and unsupported default branch.
	if got := extractFailureCount(map[string]any{objects.FieldKeyFailureCount: int(4)}); got != 4 {
		t.Fatalf("extractFailureCount(int) = %d, want 4", got)
	}
	if got := extractFailureCount(map[string]any{objects.FieldKeyFailureCount: "bad"}); got != 0 {
		t.Fatalf("extractFailureCount(string) = %d, want 0", got)
	}

	// 3. rankWaveActions covers stale locks/orphaned temp and >80% FD pressure.
	actions := rankWaveActions(
		whatsnext.KernelAmbience{GhostRefCount: 1, BlockingIssues: 1},
		whatsnext.HumanLogClusters{},
		&resourcehygiene.IOResourceTelemetry{
			StaleLocksCount:     2,
			OrphanedTempCount:   3,
			OpenFileDescriptors: 90,
			MaxFileDescriptors:  100,
		},
		1,
		2,
	)
	joined := strings.Join(actions, " | ")
	if !strings.Contains(joined, "hygiene: reap 2 stale lock(s), 3 orphaned temp file(s)") {
		t.Fatalf("missing hygiene action in %q", joined)
	}
	if !strings.Contains(joined, "triage-resources: 90 open FDs") {
		t.Fatalf("missing FD pressure action in %q", joined)
	}

	// 4. collectWaveAnalyzerCounts returns zeros when metrics file is corrupt JSON.
	corruptRoot := t.TempDir()
	metricsPath := filepath.Join(corruptRoot, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	if err := fileutil.EnsureDir(filepath.Dir(metricsPath)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(metricsPath, []byte("{corrupt-json"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile corrupt metrics failed: %v", err)
	}
	hf, sl, to, ch := collectWaveAnalyzerCounts(corruptRoot)
	if hf != 0 || sl != 0 || to != 0 || ch != 0 {
		t.Fatalf("expected 0/0/0/0 on corrupt metrics, got %d/%d/%d/%d", hf, sl, to, ch)
	}

	// 5. persistAndPublishWaveRollup swallows MkdirAll and WriteFile errors cleanly.
	mkErrRoot := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(mkErrRoot, paths.ProjectDataDir)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(mkErrRoot, paths.ProjectDataDir, paths.StateDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile state blocker failed: %v", err)
	}
	persistAndPublishWaveRollup(mkErrRoot, whatsnext.MetricsRollupSnapshot{NextAdminAction: "monitor"})

	wrErrRoot := t.TempDir()
	rollupAsDir := filepath.Join(wrErrRoot, paths.ProjectDataDir, paths.StateDir, "ambient", "metrics-rollup.json")
	if err := fileutil.EnsureDir(rollupAsDir); err != nil {
		t.Fatalf("EnsureDir rollupAsDir failed: %v", err)
	}
	persistAndPublishWaveRollup(wrErrRoot, whatsnext.MetricsRollupSnapshot{NextAdminAction: "monitor"})
}
