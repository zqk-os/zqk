package mcp

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func NewSuperviseCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSuperviseCommandBuilder()
	cmd.RunE = runSupervise
	return cmd
}

func runEnsureOnce(projectRoot, tcpAddr string) {
	runEnsureOnceWithLogger(projectRoot, tcpAddr, logging.GetLoggerFromProfile(""))
}

func runEnsureOnceWithLogger(projectRoot, tcpAddr string, logger logging.Logger) {
	cmd := execwrap.Command(resolveMCPDaemonBinPath(projectRoot), "mcp", "ensure", "--tcp", tcpAddr, "--timeout", mcpSpawnTimeoutArg())
	cmd.Dir = projectRoot
	if err := cmd.Run(); err != nil {
		logging.Fluent(logger).Debug("mcp ensure subprocess exited with error").
			WithError(err).
			String("addr", tcpAddr).
			Log()
	}
}

func closeSuperviseLogFile(logF *os.File, logger logging.Logger) {
	if logF == nil {
		return
	}
	if closeErr := logF.Close(); closeErr != nil {
		logging.Fluent(logger).Debug("close supervise log handle failed").
			WithError(closeErr).
			Log()
	}
}

func stopSuperviseProcess(target mcpDaemonTarget) {
	if pid, ok := getSupervisePID(target.supPidFile); ok {
		killPIDBestEffort(pid)
		if rmErr := fileutil.Remove(target.supPidFile); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			logging.Fluent(target.logger).Debug("remove supervise PID file failed").
				WithError(rmErr).
				Log()
		}
	}
	if pid, ok := readPIDFile(target.pidFile); ok {
		killPIDBestEffort(pid)
	}
	if pid, ok := getDaemonPIDFromPort(target.port); ok {
		killPIDBestEffort(pid)
	}
	logging.Fluent(target.logger).Info("mcp-supervise stopped").String("addr", target.addr).Log()
}

func runSuperviseLoop(ctx context.Context, target mcpDaemonTarget, exe, logFile string) error {
	if pidErr := writePIDFile(target.supPidFile, os.Getpid()); pidErr != nil {
		logging.Fluent(target.logger).Warn("failed to write supervise PID file").
			WithError(pidErr).
			Log()
	}
	for {
		ensureCmd := execwrap.Command(exe, "mcp", "ensure", "--tcp", target.addr, "--timeout", mcpSpawnTimeoutArg())
		ensureCmd.Dir = target.projectRoot
		logF, err := fileutil.OpenAppend(logFile)
		if err == nil {
			ensureCmd.Stdout = logF
			ensureCmd.Stderr = logF
		}
		if runErr := ensureCmd.Run(); runErr != nil {
			logging.Fluent(target.logger).Debug("mcp ensure loop iteration exited with error").
				WithError(runErr).
				String("addr", target.addr).
				Log()
		}
		closeSuperviseLogFile(logF, target.logger)

		ensureTimer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			if !ensureTimer.Stop() {
				select {
				case <-ensureTimer.C:
				default:
				}
			}
			return nil
		case <-ensureTimer.C:
		}
	}
}

func spawnSuperviseDaemon(ctx context.Context, target mcpDaemonTarget, exe, logFile string) error {
	// --timeout 0: default CLI auto-timeout must not kill the Setsid child.
	// TRACK: same class as mcp daemon spawn in ensure.go.
	supCmd := execwrap.Command(exe, "mcp", "supervise", "--tcp", target.addr, "--loop", "--timeout", mcpSpawnTimeoutArg())
	supCmd.Dir = target.projectRoot
	setDetach(supCmd)
	logF, logErr := fileutil.OpenAppend(logFile)
	if logErr == nil {
		supCmd.Stdout = logF
		supCmd.Stderr = logF
	}

	startErr := supCmd.Start()
	closeSuperviseLogFile(logF, target.logger)
	if startErr != nil {
		return errfmt.Newf("failed to start supervisor").Wrap(startErr)
	}

	logging.Fluent(target.logger).Info("mcp-supervise started").Int("pid", supCmd.Process.Pid).Log()
	// Persist the child pid immediately so --status is useful before the loop writes it.
	if pidErr := writePIDFile(target.supPidFile, supCmd.Process.Pid); pidErr != nil {
		logging.Fluent(target.logger).Warn("failed to write started supervise PID file").
			WithError(pidErr).
			Log()
	}

	settleTimer := time.NewTimer(300 * time.Millisecond)
	select {
	case <-ctx.Done():
		settleTimer.Stop()
		return ctx.Err()
	case <-settleTimer.C:
	}
	runEnsureOnceWithLogger(target.projectRoot, target.addr, target.logger)
	return nil
}

func runSupervise(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		rawTCP := flags.String(cmd, "tcp")
		isStatus := flags.Bool(cmd, "status")
		isStop := flags.Bool(cmd, "stop")
		isLoop := flags.Bool(cmd, "loop")
		if err := flags.Err(); err != nil {
			return err
		}

		target := resolveMCPDaemonTarget(proc, rawTCP)
		if isStatus {
			return cli.FormatOutput(cmd, superviseStatusPayload(target.addr, target.port, target.supPidFile))
		}
		if isStop {
			stopSuperviseProcess(target)
			return nil
		}

		logFile := mcpSuperviseLogPath(target.projectRoot)
		if dirErr := fileutil.EnsureDir(filepath.Dir(logFile)); dirErr != nil {
			logging.Fluent(target.logger).Warn("failed to create mcp-supervise log directory").
				WithError(dirErr).
				Log()
		}
		exe := resolveMCPDaemonBinPath(target.projectRoot)

		// --loop must run before the "already running" check: the parent writes this
		// child's PID to the supervise pidfile before the child enters the loop, so a
		// premature check would self-exit as "already running".
		// TRACK: mcp supervise Setsid child longevity
		if isLoop {
			return runSuperviseLoop(proc.OperationContext(), target, exe, logFile)
		}

		if pid, ok := getSupervisePID(target.supPidFile); ok {
			logging.Fluent(target.logger).Info("mcp-supervise already running").Int("pid", pid).Log()
			runEnsureOnceWithLogger(target.projectRoot, target.addr, target.logger)
			return nil
		}

		if err := spawnSuperviseDaemon(proc.OperationContext(), target, exe, logFile); err != nil {
			return err
		}
		return cli.FormatOutput(cmd, superviseStatusPayload(target.addr, target.port, target.supPidFile))
	})(cmd, nil)
}
