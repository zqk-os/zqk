package ambient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/ambient"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

var (
	ambientPIDFileRel = filepath.Join(paths.ProjectDataDir, paths.StateDir, "ambient", "daemon.pid")
	ambientLogFileRel = filepath.Join(paths.ProjectDataDir, paths.LogsDir, "ambient-daemon.log")
)

func ambientPIDFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, ambientPIDFileRel)
}

func ambientLogFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, ambientLogFileRel)
}

// ambientCmdLineBelongsToProjectRoot reports whether cmdLine is an ambient daemon strictly
// scoped to projectRoot using exact token/path equality (never substring matching).
func ambientCmdLineBelongsToProjectRoot(cmdLine, projectRoot string) bool {
	return schedulerpkg.CmdLineBelongsToProjectRoot(cmdLine, "ambient daemon", projectRoot)
}

func findAmbientPIDsFromProcessTable(projectRoot string) []int {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == "" {
		return nil
	}
	cleanRoot := filepath.Clean(trimmed)
	out, err := execwrap.Command("ps", "-eo", "pid,args").Output()
	if err != nil {
		return nil
	}
	var pids []int
	lines := strings.Split(string(out), "\n")
	myPID := os.Getpid()
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "PID") {
			continue
		}
		spaceIdx := strings.IndexAny(line, " \t")
		if spaceIdx <= 0 {
			continue
		}
		pidStr := strings.TrimSpace(line[:spaceIdx])
		cmdLine := strings.TrimSpace(line[spaceIdx+1:])
		if !ambientCmdLineBelongsToProjectRoot(cmdLine, cleanRoot) {
			continue
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 || pid == myPID {
			continue
		}
		if proc, err := os.FindProcess(pid); err == nil {
			if err := proc.Signal(syscall.Signal(0)); err == nil {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

// isTrackedAmbientPID reports whether pid refers to a live ZQK ambient daemon process,
// preventing stale or tampered daemon.pid files from signaling unrelated processes (issue #1913).
func isTrackedAmbientPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	cmdLine := process.ProcessCommandLine(pid)
	return strings.Contains(cmdLine, "ambient daemon")
}

func isForeignAmbientLock(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	lockPath := singleton.LockFilePath(projectRoot, "ambient")
	isForeign, _, err := singleton.IsForeignLockFile(lockPath, projectRoot)
	return err == nil && isForeign
}

func findRunningAmbientPIDs(projectRoot string) []int {
	seen := make(map[int]bool)
	var pids []int
	addPID := func(pid int) {
		if pid > 0 && pid != os.Getpid() && !seen[pid] {
			if proc, err := os.FindProcess(pid); err == nil {
				if err := proc.Signal(syscall.Signal(0)); err == nil {
					seen[pid] = true
					pids = append(pids, pid)
				}
			}
		}
	}

	if !isForeignAmbientLock(projectRoot) {
		if running, pid, err := singleton.IsDaemonRunning(projectRoot, "ambient"); err == nil && running {
			addPID(pid)
		}
		pidPath := ambientPIDFilePath(projectRoot)
		if data, err := fileutil.ReadFile(pidPath); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				if isTrackedAmbientPID(pid) {
					addPID(pid)
				} else {
					removeDaemonFile(pidPath)
				}
			}
		}
	}
	for _, pid := range findAmbientPIDsFromProcessTable(projectRoot) {
		addPID(pid)
	}
	return pids
}

func readAmbientPID(projectRoot string) (int, bool) {
	if !isForeignAmbientLock(projectRoot) {
		if running, pid, err := singleton.IsDaemonRunning(projectRoot, "ambient"); err == nil && running {
			return pid, true
		}
		pidPath := ambientPIDFilePath(projectRoot)
		if data, err := fileutil.ReadFile(pidPath); err == nil {
			pidStr := strings.TrimSpace(string(data))
			if pid, err := strconv.Atoi(pidStr); err == nil && pid > 0 {
				if proc, err := os.FindProcess(pid); err == nil {
					if err := proc.Signal(syscall.Signal(0)); err == nil && isTrackedAmbientPID(pid) {
						return pid, true
					}
				}
				// Stale PID file (dead process or reused by unrelated process)
				removeDaemonFile(pidPath)
			}
		}
	}
	// Fallback: check process table for live ambient daemon strictly belonging to projectRoot
	// (read-only: never adopt or overwrite PID file during status/read checks).
	if pids := findAmbientPIDsFromProcessTable(projectRoot); len(pids) > 0 {
		return pids[0], true
	}
	return 0, false
}

func newDaemonCmd() *cobra.Command {
	var projectRoot string
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run the ambient filesystem and heuristics daemon in the foreground",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(projectRoot) == "" {
				projectRoot = cli.ResolveProjectRoot(".")
			}
			return runAmbientDaemon(cmd, projectRoot)
		},
	}
	cmd.Flags().StringVar(&projectRoot, "project-root", "", "Project root directory to monitor")
	return cmd
}

func runAmbientDaemon(cmd *cobra.Command, projectRoot string) error {
	cli.TouchMeaningfulActivity()

	if strings.TrimSpace(projectRoot) == "" {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if projectRoot == "" {
		return fmt.Errorf("project root not found")
	}

	cleanRoot := filepath.Clean(projectRoot)

	// Enforce single instance of ambient daemon per project root
	releaseLock, err := singleton.Guard(cleanRoot, "ambient")
	if err != nil {
		var alreadyRunning *singleton.ErrDaemonAlreadyRunning
		if errors.As(err, &alreadyRunning) {
			writeCommandOutput(cmd, fmt.Sprintf("Ambient daemon is already running for %s (PID: %d). Existing instance retained.\n", cleanRoot, alreadyRunning.PID))
			return nil
		}
		return err
	}
	defer releaseLock()

	// Terminate any stale orphaned ambient daemons running for this exact project root (e.g. from wiped workspace)
	currentPID := os.Getpid()
	daemonLogger := logging.GetLoggerFromProfile("cli")
	for _, oldPID := range findRunningAmbientPIDs(cleanRoot) {
		if oldPID != currentPID {
			if oldProc, err := os.FindProcess(oldPID); err == nil {
				logging.Fluent(daemonLogger).Info("ambient_signal_sent").
					Int("target_pid", oldPID).
					String("project_root", cleanRoot).
					String("signal", syscall.SIGTERM.String()).
					String("reason", "orphaned_daemon_cleanup_on_start").
					Log()
				signalDaemonProcess(oldProc, syscall.SIGTERM)
			}
		}
	}

	pidPath := ambientPIDFilePath(cleanRoot)
	if err := fileutil.EnsureDir(filepath.Dir(pidPath)); err != nil {
		return fmt.Errorf("failed to create ambient state directory: %w", err)
	}

	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(currentPID)), paths.FilePerm644); err != nil {
		return fmt.Errorf("failed to write ambient daemon PID: %w", err)
	}
	defer func() {
		removeDaemonFile(pidPath)
	}()

	writeCommandOutput(cmd, fmt.Sprintf("Starting ZQK Ambient Daemon (PID: %d)...\nMonitoring: %s\n", currentPID, cleanRoot))

	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()

	// Watchdog: If the project lock file is unlinked or removed from disk, exit cleanly.
	lockPath := singleton.LockFilePath(cleanRoot, "ambient")
	goroutinelabels.NewGoroutine("ambient_watchdog", "clean shutdown if lock file is removed").StartSimple(func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := fileutil.Stat(lockPath); err != nil {
					cancel()
					return
				}
			}
		}
	})

	return ambient.RunWatcherDaemon(ctx, cleanRoot, cli.TouchMeaningfulActivity)
}

func newStartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the ambient daemon in the background",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot := cli.ResolveProjectRoot(".")
			return StartDaemon(projectRoot, cmd.OutOrStdout())
		},
	}
	return cmd
}

func newEnsureCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ensure",
		Short: "Ensure the ambient daemon is running (idempotent)",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot := cli.ResolveProjectRoot(".")
			return EnsureDaemonWithOutput(projectRoot, nil, cmd.OutOrStdout())
		},
	}
	return cmd
}

func newStopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the background ambient daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot := cli.ResolveProjectRoot(".")
			return StopDaemonWithOutput(projectRoot, cmd.OutOrStdout())
		},
	}
	return cmd
}

// StartDaemon starts the ambient daemon in the background
func StartDaemon(projectRoot string, out interface{ Write([]byte) (int, error) }) error {
	if pid, ok := readAmbientPID(projectRoot); ok {
		writeDaemonOutput(out, "Ambient daemon is already running (PID: %d)\n", pid)
		return nil
	}

	exe := hostservice.ResolveServiceDaemonBinary(projectRoot, "amb")

	// Setsid + --timeout 0 from *.test orphans grandchildren onto PID 1.
	// Refuse here; tests that need a daemon must exec the product CLI and t.Cleanup(StopDaemon).
	if refuseDetachedAmbientSpawn(exe) {
		writeDaemonOutput(out, "Skipping ambient daemon spawn from test process (%s)\n", filepath.Base(exe))
		return nil
	}

	return spawnAmbientDaemonProcess(projectRoot, exe, out)
}

func spawnAmbientDaemonProcess(projectRoot, exe string, out io.Writer) error {
	logPath := ambientLogFilePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(logPath)); err != nil {
		return fmt.Errorf("failed to create ambient log directory: %w", err)
	}
	logFile, err := fileutil.OpenAppend(logPath)
	if err != nil {
		return fmt.Errorf("failed to open ambient log file: %w", err)
	}

	daemonCmd := execwrap.Command(exe, "ambient", "daemon", "--project-root", projectRoot)
	daemonCmd.Dir = projectRoot
	daemonCmd.Stdout = logFile
	daemonCmd.Stderr = logFile
	setDaemonSysProcAttr(daemonCmd)

	if err := daemonCmd.Start(); err != nil {
		closeDaemonFile(logFile)
		return fmt.Errorf("failed to spawn ambient daemon: %w", err)
	}
	closeDaemonFile(logFile)

	// Wait up to 2 seconds for PID file to appear
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := readAmbientPID(projectRoot); ok {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	writeDaemonOutput(out, "Started ambient daemon (PID: %d)\nLogs: %s\nNote: Running standalone (unsupervised). For unified supervision, run '%s' or '%s'.\n",
		daemonCmd.Process.Pid, logPath, paths.CLIUsage("daemon", "run"), paths.CLIUsage("daemon", "recycle"))
	return nil
}

// EnsureDaemon ensures the ambient daemon is running in the background without noisy output
func EnsureDaemon(projectRoot string, logger logging.Logger) error {
	return EnsureDaemonWithOutput(projectRoot, logger, nil)
}

// EnsureDaemonWithOutput ensures the ambient daemon is running and writes a status confirmation to out when non-nil.
func EnsureDaemonWithOutput(projectRoot string, logger logging.Logger, out io.Writer) error {
	if projectRoot == "" {
		writeDaemonOutput(out, "Ambient daemon: no project root found\n")
		return nil
	}
	if pid, ok := readAmbientPID(projectRoot); ok {
		if logger != nil {
			logging.Fluent(logger).Debug("ambient daemon already running").Int("pid", pid).Log()
		}
		writeDaemonOutput(out, "Ambient daemon is already running (PID: %d)\n", pid)
		return nil
	}
	return StartDaemon(projectRoot, out)
}

// StopDaemon stops the running ambient daemon
func StopDaemon(projectRoot string) error {
	return StopDaemonWithOutput(projectRoot, nil)
}

// StopDaemonWithOutput stops the running ambient daemon and prints confirmation feedback to out.
func StopDaemonWithOutput(projectRoot string, out io.Writer) error {
	logger := logging.GetLoggerFromProfile("cli")
	pids := findRunningAmbientPIDs(projectRoot)
	if len(pids) == 0 {
		// Cross-project safety (#1455): safely remove foreign ambient lock/PID copied from
		// another project without signaling its PID.
		if isForeignAmbientLock(projectRoot) {
			removeDaemonFile(singleton.LockFilePath(projectRoot, "ambient"))
			removeDaemonFile(ambientPIDFilePath(projectRoot))
		}
		logging.Fluent(logger).Info("Ambient daemon is not running.").Log()
		writeDaemonOutput(out, "Ambient daemon is not running.\n")
		return nil
	}

	for _, pid := range pids {
		if process, err := os.FindProcess(pid); err == nil {
			logging.Fluent(logger).Info("ambient_signal_sent").
				Int("target_pid", pid).
				String("project_root", projectRoot).
				String("signal", syscall.SIGTERM.String()).
				String("reason", "explicit_stop").
				Log()
			signalDaemonProcess(process, syscall.SIGTERM)
		}
	}

	// Wait up to 3 seconds for clean exit
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		allStopped := true
		for _, pid := range pids {
			if proc, err := os.FindProcess(pid); err == nil {
				if err := proc.Signal(syscall.Signal(0)); err == nil {
					allStopped = false
					break
				}
			}
		}
		if allStopped {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Force kill if still alive
	for _, pid := range pids {
		if proc, err := os.FindProcess(pid); err == nil {
			if err := proc.Signal(syscall.Signal(0)); err == nil {
				logging.Fluent(logger).Info("ambient_signal_sent").
					Int("target_pid", pid).
					String("project_root", projectRoot).
					String("signal", syscall.SIGKILL.String()).
					String("reason", "explicit_stop_force_kill").
					Log()
				signalDaemonProcess(proc, syscall.SIGKILL)
			}
		}
	}

	removeDaemonFile(ambientPIDFilePath(projectRoot))
	lockPath := singleton.LockFilePath(projectRoot, "ambient")
	removeDaemonFile(lockPath)

	for _, pid := range pids {
		logging.Fluent(logger).Info(fmt.Sprintf("Stopped ambient daemon (PID: %d).", pid)).Log()
		writeDaemonOutput(out, "Stopped ambient daemon (PID: %d).\n", pid)
	}
	return nil
}

func writeCommandOutput(cmd *cobra.Command, msg string) {
	if err := cli.WriteOutput(cmd, []byte(msg)); err != nil {
		logging.LogSwallowedError(err)
	}
}

func writeDaemonOutput(out io.Writer, format string, args ...any) {
	if out == nil {
		return
	}
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		logging.LogSwallowedError(err)
	}
}

func removeDaemonFile(path string) {
	if err := fileutil.Remove(path); err != nil {
		logging.LogSwallowedError(err)
	}
}

func closeDaemonFile(f io.Closer) {
	if err := f.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func signalDaemonProcess(proc *os.Process, sig syscall.Signal) {
	if err := proc.Signal(sig); err != nil {
		logging.LogSwallowedError(err)
	}
}

func refuseDetachedAmbientSpawn(exe string) bool {
	if testing.Testing() || zqkenv.IsInTest() {
		return true
	}
	return zqkenv.IsGoTestBinary(exe)
}
