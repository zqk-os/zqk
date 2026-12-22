package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/mitchellh/go-ps"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	// DefaultPIDFileName is the default name for the scheduler PID file
	DefaultPIDFileName = paths.SchedulerPIDFile
	// DefaultKeepAliveFileName is the default name for the scheduler keep-alive file
	DefaultKeepAliveFileName = paths.SchedulerKeepAliveFile
	// DefaultKeepAliveInterval is how often the scheduler should update the keep-alive file
	DefaultKeepAliveInterval = 30 * time.Second
	// DefaultKeepAliveTimeout is how long to wait before considering the daemon down
	DefaultKeepAliveTimeout = 2 * time.Minute
	// pidFileReadTimeout bounds PID/keep-alive file reads so status/start commands fail fast
	// instead of hanging indefinitely on blocked filesystem reads.
	pidFileReadTimeout = 2 * time.Second
	// pidFileRetryDelay is the pause before a single retry when the PID file read fails with
	// a transient error (timeout, contention) rather than file-not-found.
	pidFileRetryDelay = 150 * time.Millisecond
)

const (
	readFileWithTimeoutGoroutineName   = "scheduler_read_file_with_timeout"
	readFileWithTimeoutGoroutineReason = "read scheduler PID/keep-alive file with timeout cap"
	findSchedulerProcGoroutineName     = "scheduler_find_processes_by_command"
	findSchedulerProcGoroutineReason   = "scan processes for scheduler daemon candidates"
)

// readFileWithTimeout bounds file reads so command paths do not block forever if the
// underlying filesystem stalls. If timeout is hit, the caller gets a regular error and
// can continue with fallback behavior (e.g. assume not running and report diagnostics).
func readFileWithTimeout(path string, timeout time.Duration) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	goroutinelabels.NewGoroutine(readFileWithTimeoutGoroutineName, readFileWithTimeoutGoroutineReason).
		StartSimple(func() {
			data, err := fileutil.ReadFile(path)
			done <- result{data: data, err: err}
		})

	ctx, cancel := context.WithTimeout(context.Background(), timeout) // Background: request-or-shutdown derived
	defer cancel()

	select {
	case r := <-done:
		return r.data, r.err
	case <-ctx.Done():
		return nil, errfmt.Errorf("timed out reading %s after %v", path, timeout)
	}
}

// ResolveProjectRootFromCWD walks up from the current working directory looking for
// a directory containing ProjectDataDir (.zqk). Used when the scheduler is started
// without a project root (e.g. by launchd) so the PID file and keep-alive are still written.
func ResolveProjectRootFromCWD() string {
	return paths.ResolveProjectRoot(".")
}

// getPIDFilePath returns the path to the PID file
func getPIDFilePath(projectRoot string) string {
	return paths.SchedulerPIDFilePath(projectRoot)
}

// WritePIDFile writes the current process PID to the scheduler PID file.
// Exported so the CLI can register the daemon process early (before Scheduler.Start() runs),
// ensuring "scheduler status" sees the daemon even during slow initialization.
func WritePIDFile(projectRoot string) error {
	return writePIDFile(projectRoot)
}

// writePIDFile writes the current process PID to a file
func writePIDFile(projectRoot string) error {
	pidFilePath := getPIDFilePath(projectRoot)

	// Create scheduler directory if it doesn't exist
	schedulerDir := filepath.Dir(pidFilePath)
	if err := fileutil.MkdirAll(schedulerDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create scheduler directory").Wrap(err)
	}

	// Write PID to file atomically via temporary file
	pid := os.Getpid()
	pidStr := strconv.Itoa(pid)
	tmpFile := fmt.Sprintf("%s.tmp.%d", pidFilePath, pid)
	if err := fileutil.WriteFile(tmpFile, []byte(pidStr), paths.FilePerm644); err != nil {
		return errfmt.Newf("failed to write PID file").Wrap(err)
	}
	if err := fileutil.Rename(tmpFile, pidFilePath); err != nil {
		_ = fileutil.Remove(tmpFile)
		return errfmt.Newf("failed to update PID file").Wrap(err)
	}

	return nil
}

// readPIDFile reads the PID from the PID file
func readPIDFile(projectRoot string) (int, error) {
	pidFilePath := getPIDFilePath(projectRoot)

	data, err := readFileWithTimeout(pidFilePath, pidFileReadTimeout)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return 0, errfmt.Errorf("PID file does not exist")
		}
		return 0, errfmt.Newf("failed to read PID file").Wrap(err)
	}

	pidStr := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return 0, errfmt.Newf("invalid PID in file").Wrap(err)
	}

	return pid, nil
}

// isPIDFileNotExist returns true when the error from readPIDFile indicates the PID file
// does not exist (as opposed to a transient failure like a timeout).
func isPIDFileNotExist(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "does not exist")
}

// RemovePIDFile removes the PID file (exported for external cleanup)
func RemovePIDFile(projectRoot string) error {
	return removePIDFile(projectRoot)
}

// removePIDFile removes the PID file
func removePIDFile(projectRoot string) error {
	pidFilePath := getPIDFilePath(projectRoot)

	if err := fileutil.Remove(pidFilePath); err != nil {
		if fileutil.IsNotExist(err) {
			return nil // File doesn't exist - that's fine
		}
		return errfmt.Newf("failed to remove PID file").Wrap(err)
	}

	return nil
}

// IsDaemonProcessAlive reports whether pid refers to a live OS process (not defunct/zombie).
// Prefer this over raw Signal(0) in CLI wait loops so behavior matches IsSchedulerRunning / stop paths.
func IsDaemonProcessAlive(pid int) bool {
	return IsProcessRunning(pid)
}

// IsProcessRunning checks if a process with the given PID is running
func IsProcessRunning(pid int) bool {
	// Send signal 0 to check if process exists
	// This doesn't actually send a signal, just checks if the process exists
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	// On Unix, sending signal 0 checks if process exists
	err = process.Signal(syscall.Signal(0))
	if err != nil {
		return false
	}
	// A zombie can still have a PID and pass signal(0); treat it as not running.
	if isZombieProcess(pid) {
		return false
	}
	return true
}

// isZombieProcess returns true when OS process state includes "Z" (zombie/defunct).
// Uses a short timeout to keep status/start/stop paths responsive.
func isZombieProcess(pid int) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	if runtime.GOOS == "linux" {
		b, err := fileutil.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil {
			fields := strings.Fields(string(b))
			if len(fields) > 2 && fields[2] == "Z" {
				return true
			}
		}
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond) // Background: request-or-shutdown derived
	defer cancel()
	out, err := execwrap.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // intentional command
	if err != nil {
		return false
	}
	return strings.Contains(strings.TrimSpace(string(out)), "Z")
}

// isSchedulerDaemonProcess checks if the given PID is running the scheduler start --foreground command.
// This allows us to definitively separate legitimate daemon process doubles from other transient zqk commands.
func isSchedulerDaemonProcess(pid int) bool {
	cmdLine := process.ProcessCommandLine(pid)
	// Only match --foreground to avoid the child process mistaking the parent ('zqk scheduler start')
	// for an already-running daemon during the detachment phase.
	return strings.Contains(cmdLine, "scheduler start --foreground")
}

// orphanScanTimeout limits how long the process-list scan may run so status never hangs.
const orphanScanTimeout = 2 * time.Second

// findSchedulerProcessesByCommand returns PIDs of running processes whose executable looks like
// a scheduler binary. When projectRoot is non-empty, only PIDs whose command line embeds that
// root path (or ZQK_PROJECT_ROOT=root) are returned — never host-wide kill/adopt of other roots.
// Uses a timeout so status never blocks indefinitely on systems with many processes.
func findSchedulerProcessesByCommand(projectRoot string) (map[int]string, error) {
	if zqkenv.IsInTest() {
		// In tests, we do not want to scan the OS for real daemons,
		// otherwise tests using a fake TempDir projectRoot will falsely detect
		// the real daemon on the machine as an orphaned process for their fake root.
		return make(map[int]string), nil
	}

	currentPID := os.Getpid()
	rootNorm := strings.TrimRight(filepath.Clean(projectRoot), string(filepath.Separator))

	type result struct {
		m   map[int]string
		err error
	}
	done := make(chan result, 1)
	goroutinelabels.NewGoroutine(findSchedulerProcGoroutineName, findSchedulerProcGoroutineReason).
		StartSimple(func() {
			procs, err := ps.Processes()
			if err != nil {
				done <- result{nil, errfmt.Newf("failed to list processes").Wrap(err)}
				return
			}
			m := make(map[int]string)
			for _, p := range procs {
				pid := p.Pid()
				if pid == currentPID {
					continue
				}
				exe := p.Executable()
				base := filepath.Base(exe)
				if !brand.IsProductExecutable(base) && base != "zqk-scheduler" {
					continue
				}
				if !IsProcessRunning(pid) {
					continue
				}
				if rootNorm == emptyValue || !processBelongsToProjectRoot(pid, rootNorm) {
					continue
				}
				m[pid] = exe
			}
			done <- result{m, nil}
		})

	ctx, cancel := context.WithTimeout(context.Background(), orphanScanTimeout) // Background: request-or-shutdown derived
	defer cancel()

	select {
	case r := <-done:
		return r.m, r.err
	case <-ctx.Done():
		return nil, errfmt.Errorf("process list timed out after %v", orphanScanTimeout)
	}
}

// cleanProjectRootForMatch normalizes a project root path for exact identity comparisons.
func cleanProjectRootForMatch(p string) string {
	return process.CleanProjectRootForMatch(p)
}

// tokenizeCommandLine splits a command line string into tokens, respecting single and double quotes.
func tokenizeCommandLine(cmdLine string) []string {
	return process.TokenizeCommandLine(cmdLine)
}

// CmdLineBelongsToProjectRoot reports whether cmdLine is a daemon process containing requiredSubcmd
// strictly scoped to projectRoot. It delegates to process.CmdLineBelongsToProjectRoot so all
// kill/reap/shutdown paths share a single source of truth with exact token/path matching.
func CmdLineBelongsToProjectRoot(cmdLine, requiredSubcmd, rootNorm string) bool {
	return process.CmdLineBelongsToProjectRoot(cmdLine, requiredSubcmd, rootNorm)
}

// cmdLineBelongsToProjectRoot reports whether cmdLine is a foreground scheduler daemon
// strictly scoped to rootNorm.
func cmdLineBelongsToProjectRoot(cmdLine, rootNorm string) bool {
	return CmdLineBelongsToProjectRoot(cmdLine, "scheduler start --foreground", rootNorm)
}

// processBelongsToProjectRoot reports whether pid's command line strictly belongs to this project root.
func processBelongsToProjectRoot(pid int, rootNorm string) bool {
	if cleanProjectRootForMatch(rootNorm) == emptyValue {
		return false
	}
	return cmdLineBelongsToProjectRoot(process.ProcessCommandLine(pid), rootNorm)
}

// isTrackedSchedulerPID reports whether pid refers to a ZQK scheduler daemon process
// (preventing stale or tampered PID files from targeting unrelated processes on stop/status/start).
// Current-process PID is allowed here so in-process unit tests remain accurate; signaling self is
// independently refused by RefuseSupervisorSelfStop.
func isTrackedSchedulerPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	cmdLine := process.ProcessCommandLine(pid)
	if strings.TrimSpace(cmdLine) == "" {
		return false
	}
	if strings.Contains(cmdLine, "scheduler start") || strings.Contains(cmdLine, "zqk-scheduler") {
		return true
	}
	tokens := tokenizeCommandLine(cmdLine)
	if len(tokens) > 0 && brand.IsProductExecutable(filepath.Base(tokens[0])) && strings.Contains(cmdLine, "scheduler") {
		return true
	}
	return false
}

// Testable hooks for process scanning in IsSchedulerRunning.
var (
	findSchedulerProcessesFunc   = findSchedulerProcessesByCommand
	isSchedulerDaemonProcessFunc = isSchedulerDaemonProcess
	isTrackedSchedulerPIDFunc    = isTrackedSchedulerPID
)

// removePIDFileIfOwned removes the PID file only when its recorded PID matches expectedPID.
// Prevents a shutting-down daemon instance from deleting a newly-restarted instance's PID file.
func removePIDFileIfOwned(projectRoot string, expectedPID int) error {
	if expectedPID <= 0 {
		return nil
	}
	pid, err := readPIDFile(projectRoot)
	if err != nil {
		if isPIDFileNotExist(err) {
			return nil
		}
		return err
	}
	if pid != expectedPID {
		return nil
	}
	return removePIDFile(projectRoot)
}

// IsSchedulerRunning checks if the scheduler daemon is running by consulting the
// kernel-enforced singleton daemon lock (shared with overseer / `zqk daemon status`)
// and falling back to the legacy PID file.
// Read-only with respect to other processes: it NEVER kills processes or adopts untracked PIDs
// into this project's PID file.
func IsSchedulerRunning(projectRoot string) (isRunning bool, pid int, err error) {
	// Cross-project safety (#1455): if the singleton daemon lock records a foreign
	// project_root (e.g. copied project directory), treat the scheduler as not running
	// so status never reports and stop never signals another project's daemon.
	if strings.TrimSpace(projectRoot) != emptyValue {
		lockPath := singleton.LockFilePath(projectRoot, "scheduler")
		if isForeign, _, errForeign := singleton.IsForeignLockFile(lockPath, projectRoot); errForeign == nil && isForeign {
			return false, 0, nil
		}
		// Shared liveness source with `zqk daemon status` / overseer (#2716):
		// if the OS-enforced flock on .zqk/state/daemon_locks/scheduler.lock is held
		// for this project root, the scheduler daemon is live even if scheduler.pid
		// is absent or ps is unavailable.
		if lockRunning, lockPID, lockErr := singleton.IsDaemonRunning(projectRoot, "scheduler"); lockErr == nil && lockRunning && lockPID > 0 {
			return true, lockPID, nil
		}
	}

	pid, err = readPIDFile(projectRoot)
	if err != nil && !isPIDFileNotExist(err) {
		// Transient failure (timeout, contention) — retry once after a short delay
		// to avoid false negatives when the filesystem is momentarily slow.
		time.Sleep(pidFileRetryDelay)
		pid, err = readPIDFile(projectRoot)
	}
	if err == nil {
		// PID file exists - verify process is alive AND is a ZQK scheduler daemon (issue #1913).
		if IsProcessRunning(pid) && isTrackedSchedulerPIDFunc(pid) {
			return true, pid, nil
		}
		// Process is dead or PID was reused by an unrelated process - clean up stale PID/keep-alive files.
		_ = removePIDFile(projectRoot) //nolint:errcheck // Cleanup errors are non-critical
		if projectRoot != emptyValue {
			_ = RemoveKeepAlive(projectRoot) //nolint:errcheck // Cleanup errors are non-critical
		}
		return false, 0, nil
	}

	// PID file doesn't exist: report any untracked scheduler processes for this exact root
	// via structured logging only — NEVER kill or adopt them during a status check.
	if orphanedProcs, scanErr := findSchedulerProcessesFunc(projectRoot); scanErr == nil && len(orphanedProcs) > 0 {
		var untrackedPIDs []int
		for foundPID := range orphanedProcs {
			if IsProcessRunning(foundPID) && isSchedulerDaemonProcessFunc(foundPID) {
				untrackedPIDs = append(untrackedPIDs, foundPID)
			}
		}
		if len(untrackedPIDs) > 0 {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			SchedulerDaemonLog(logger).Warn("scheduler_untracked_processes_detected").
				ProjectRoot(projectRoot).
				Int("count", len(untrackedPIDs)).
				String("pids", fmt.Sprintf("%v", untrackedPIDs)).
				Log()
		}
	}

	return false, 0, nil
}

// StopSchedulerShutdownWait is the default poll budget for WaitForSchedulerDaemonExit when the CLI
// passes a non-positive --max-wait. It is not a guarantee that graceful shutdown finishes within
// this window; if the process is still alive after maxWait, we retain the PID file so operators can
// retry stop, raise --max-wait, or use --force (see WaitForSchedulerDaemonExit).
const StopSchedulerShutdownWait = 3 * time.Minute

// WaitForSchedulerDaemonExit polls until pid is gone or maxWait elapses.
// When the process exits, it removes the PID file and returns nil.
// If maxWait elapses while the daemon is still alive, it returns an error and keeps the PID file
// so zqk scheduler stop --force / another --wait can still target the same PID (removing the file
// while the process runs made the daemon uncontrollable from the CLI).
// Uses IsDaemonProcessAlive so behavior matches CLI stop paths (zombies count as exited).
func WaitForSchedulerDaemonExit(projectRoot string, pid int, maxWait time.Duration) error {
	if maxWait <= 0 {
		maxWait = StopSchedulerShutdownWait
	}
	deadline := time.Now().Add(maxWait)
	pollInterval := 200 * time.Millisecond
	for time.Now().Before(deadline) {
		if !IsDaemonProcessAlive(pid) {
			_ = removePIDFile(projectRoot) //nolint:errcheck // best-effort stale PID file cleanup after daemon exit
			return nil
		}
		time.Sleep(pollInterval)
	}
	if !IsDaemonProcessAlive(pid) {
		_ = removePIDFile(projectRoot) //nolint:errcheck // best-effort stale PID file cleanup after wait deadline
		return nil
	}
	return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("scheduler daemon (PID %d) still running after %v wait; PID file kept — run zqk scheduler stop --force, or stop --wait --max-wait <longer>", pid, maxWait)))
}

// StopSchedulerByPID stops the scheduler by sending SIGTERM to the process and waiting for it to exit.
// Polls until the process is gone or the wait budget elapses; removes the PID file only after confirming
// exit (or if the process is already gone). On timeout while still running, the PID file is kept.
func StopSchedulerByPID(projectRoot string) error {
	return StopSchedulerByPIDWithWait(projectRoot, StopSchedulerShutdownWait)
}

// StopSchedulerByPIDWithWait is like StopSchedulerByPID but uses maxWait as the poll budget.
// If maxWait <= 0, StopSchedulerShutdownWait is used.
func StopSchedulerByPIDWithWait(projectRoot string, maxWait time.Duration) error {
	pid, err := signalSchedulerByPIDWithReason(projectRoot, syscall.SIGTERM, "explicit_stop")
	if err != nil {
		return err
	}
	return WaitForSchedulerDaemonExit(projectRoot, pid, maxWait)
}

// SignalSchedulerByPID sends the provided signal to the scheduler daemon PID for projectRoot.
// Unlike StopSchedulerByPID, this does NOT wait for exit and does NOT remove PID/keep-alive files.
// This supports "initiate shutdown and return immediately" behavior for CLI UX (avoid misleading timeouts).
func SignalSchedulerByPID(projectRoot string, sig syscall.Signal) (pid int, err error) {
	return signalSchedulerByPIDWithReason(projectRoot, sig, "explicit_signal")
}

// signalSchedulerByPIDWithReason sends sig to the tracked scheduler daemon PID for projectRoot
// and emits a structured log recording target PID, project root, signal, and reason.
func signalSchedulerByPIDWithReason(projectRoot string, sig syscall.Signal, reason string) (pid int, err error) {
	running, pid, err := IsSchedulerRunning(projectRoot)
	if err != nil {
		return 0, err
	}
	if !running {
		return 0, fmt.Errorf("%w: scheduler daemon is not running", ErrSchedulerDown)
	}
	if err := RefuseSupervisorSelfStop(pid); err != nil {
		return pid, err
	}
	lockHeldByPID := false
	if strings.TrimSpace(projectRoot) != emptyValue {
		if lockRunning, lockPID, lockErr := singleton.IsDaemonRunning(projectRoot, "scheduler"); lockErr == nil && lockRunning && lockPID == pid {
			lockHeldByPID = true
		}
	}
	if !lockHeldByPID && !isTrackedSchedulerPIDFunc(pid) {
		_ = removePIDFile(projectRoot) //nolint:errcheck // best-effort removal of stale non-scheduler PID file
		return 0, fmt.Errorf("%w: pid %d is not a scheduler daemon", ErrSchedulerDown, pid)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return pid, errfmt.Errorf("failed to find process %d: %w", pid, err)
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	SchedulerDaemonLog(logger).Info("scheduler_signal_sent").
		Int("target_pid", pid).
		ProjectRoot(projectRoot).
		String("signal", sig.String()).
		String("reason", reason).
		Log()
	if err := proc.Signal(sig); err != nil {
		return pid, errfmt.Errorf("failed to send signal %v to process %d: %w", sig, pid, err)
	}
	return pid, nil
}

// ForceKillSchedulerByPID sends SIGKILL to the scheduler daemon PID for projectRoot and removes PID/keep-alive files.
// Use when a graceful stop is not completing and an operator needs an abrupt shutdown.
func ForceKillSchedulerByPID(projectRoot string) error {
	pid, err := signalSchedulerByPIDWithReason(projectRoot, syscall.SIGKILL, "explicit_force_kill")
	if err != nil {
		return err
	}
	// Best effort cleanup so status/start don't keep seeing stale PID.
	_ = removePIDFile(projectRoot)   //nolint:errcheck // best-effort PID file cleanup after stop signal
	_ = RemoveKeepAlive(projectRoot) //nolint:errcheck // best-effort keepalive file cleanup after stop signal
	_ = pid                          // logged by signalSchedulerByPIDWithReason
	return nil
}

// getKeepAliveFilePath returns the path to the keep-alive file
func getKeepAliveFilePath(projectRoot string) string {
	dataDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir)
	return filepath.Join(dataDir, DefaultKeepAliveFileName)
}

// writeKeepAlive writes the current timestamp to the keep-alive file
func writeKeepAlive(projectRoot string) error {
	keepAlivePath := getKeepAliveFilePath(projectRoot)

	// Create scheduler directory if it doesn't exist
	schedulerDir := filepath.Dir(keepAlivePath)
	if err := fileutil.MkdirAll(schedulerDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create scheduler directory").Wrap(err)
	}

	// Write current timestamp (RFC3339 format) atomically via temporary file
	timestamp := zqktime.NowRFC3339UTC()
	tmpFile := fmt.Sprintf("%s.tmp.%d", keepAlivePath, os.Getpid())
	if err := fileutil.WriteFile(tmpFile, []byte(timestamp), paths.FilePerm644); err != nil {
		return errfmt.Newf("failed to write keep-alive file").Wrap(err)
	}
	if err := fileutil.Rename(tmpFile, keepAlivePath); err != nil {
		_ = fileutil.Remove(tmpFile)
		return errfmt.Newf("failed to update keep-alive file").Wrap(err)
	}

	return nil
}

// readKeepAlive reads the timestamp from the keep-alive file
func readKeepAlive(projectRoot string) (time.Time, error) {
	keepAlivePath := getKeepAliveFilePath(projectRoot)

	data, err := readFileWithTimeout(keepAlivePath, pidFileReadTimeout)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return time.Time{}, errfmt.Errorf("keep-alive file does not exist")
		}
		return time.Time{}, errfmt.Newf("failed to read keep-alive file").Wrap(err)
	}

	timestampStr := string(data)
	timestamp, err := time.Parse(time.RFC3339, timestampStr)
	if err != nil {
		return time.Time{}, errfmt.Newf("invalid timestamp in keep-alive file").Wrap(err)
	}

	return timestamp, nil
}

// RemoveKeepAlive removes the keep-alive file (exported for external cleanup)
func RemoveKeepAlive(projectRoot string) error {
	return removeKeepAlive(projectRoot)
}

// removeKeepAlive removes the keep-alive file
func removeKeepAlive(projectRoot string) error {
	keepAlivePath := getKeepAliveFilePath(projectRoot)

	if err := fileutil.Remove(keepAlivePath); err != nil {
		if fileutil.IsNotExist(err) {
			return nil // File doesn't exist - that's fine
		}
		return errfmt.Newf("failed to remove keep-alive file").Wrap(err)
	}

	return nil
}

// IsSchedulerAlive checks if the scheduler daemon is alive by checking the keep-alive file
// Returns: (isAlive, lastKeepAlive, error)
// If keep-alive is within DefaultKeepAliveTimeout, the daemon is considered alive
func IsSchedulerAlive(projectRoot string) (bool, time.Time, error) {
	// First check if scheduler is running via PID file
	running, _, err := IsSchedulerRunning(projectRoot)
	if err != nil {
		return false, time.Time{}, err
	}
	if !running {
		// Clean up stale keep-alive file if it exists
		_ = removeKeepAlive(projectRoot) //nolint:errcheck // Cleanup errors are non-critical
		return false, time.Time{}, nil
	}

	// Check keep-alive file
	lastKeepAlive, err := readKeepAlive(projectRoot)
	if err != nil && !strings.Contains(err.Error(), "does not exist") {
		// Transient failure (timeout, contention) — retry once after a short delay
		time.Sleep(pidFileRetryDelay)
		lastKeepAlive, err = readKeepAlive(projectRoot)
	}
	if err != nil {
		// Keep-alive file doesn't exist or can't be read
		logging.LogSwallowedError(err)
		return false, time.Time{}, nil
	}

	// Check if keep-alive is recent enough
	now := time.Now().UTC()
	age := now.Sub(lastKeepAlive)
	if age > DefaultKeepAliveTimeout {
		// Keep-alive is stale - daemon may be hung or dead
		return false, lastKeepAlive, nil
	}

	return true, lastKeepAlive, nil
}
