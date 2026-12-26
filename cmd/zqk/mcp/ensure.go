package mcp

import (
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func NewEnsureCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpEnsureCommandBuilder()
	cmd.RunE = runEnsure
	return cmd
}

func runEnsure(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		rawTCP := flags.String(cmd, "tcp")
		if err := flags.Err(); err != nil {
			return err
		}
		validatedTCP, err := validateMCPTCPAddr(rawTCP, cmd.Flags().Changed("tcp"))
		if err != nil {
			return err
		}
		target := resolveMCPDaemonTarget(proc, validatedTCP)
		binPath := resolveMCPDaemonBinPath(target.projectRoot)
		// Always refresh IDE role symlinks (daemon + ide-adapter), even when
		// the daemon is already up — rebuilds otherwise leave mcp.json's
		// zqk-mcp-ide-adapter missing and IDE shows a red MCP connector.
		if linkErr := mcppkg.EnsureMCPIDERoleSymlinks(target.projectRoot, binPath); linkErr != nil {
			logging.Fluent(target.logger).Warn("mcp IDE role symlinks unavailable").
				WithError(linkErr).
				String("bin", binPath).
				Log()
		}
		// Keep project-local MCP configs fresh without mutating user-global IDE configs
		// (explicit global writes remain behind `zqk mcp install --global`, #1339), and
		// propagate the resolved --tcp address into all daemon-bridging IDE configs (#3160).
		if err := ensureProjectIDEConfigsWithTCP(target.projectRoot, target.addr, target.logger); err != nil {
			return err
		}
		// Guarantee daemon.token, stdio.token, and daemon-*.pid are gitignored before spawning or probing (#3160).
		if err := ensureMCPGitignoreHygiene(target.projectRoot); err != nil {
			return err
		}
		// Ensure project-local .zqk/mcp/stdio.token exists (0600) for stdio host authentication.
		if _, tokErr := mcppkg.EnsureStdioToken(target.projectRoot); tokErr != nil {
			logging.Fluent(target.logger).Warn("mcp stdio.token unavailable").
				WithError(tokErr).
				Log()
		}

		if probeExistingMCPDaemon(target) {
			return nil
		}
		return startMCPDaemonProcess(target, binPath)
	})(cmd, nil)
}

func probeExistingMCPDaemon(target mcpDaemonTarget) bool {
	// Fast non-blocking probe: if port already responds, verify PID without expensive OS process scans.
	if conn, dialErr := net.DialTimeout("tcp", target.addr, 200*time.Millisecond); dialErr == nil {
		if closeErr := conn.Close(); closeErr != nil {
			logging.Fluent(target.logger).Debug("close mcp-daemon probe connection failed").
				WithError(closeErr).
				Log()
		}
		pid, ok := readPIDFile(target.pidFile)
		if !ok || !processAlive(pid) {
			pid, ok = getDaemonPIDFromPort(target.port)
			if ok {
				if pidErr := writePIDFile(target.pidFile, pid); pidErr != nil {
					logging.Fluent(target.logger).Warn("failed to update daemon PID file").
						WithError(pidErr).
						Log()
				}
			}
		}
		logging.Fluent(target.logger).Info("mcp-daemon already listening").
			String("addr", target.addr).
			Int("pid", pid).
			Log()
		return true
	}

	if pid, ok := getDaemonPIDFromPort(target.port); ok {
		if pidErr := writePIDFile(target.pidFile, pid); pidErr != nil {
			logging.Fluent(target.logger).Warn("failed to write discovered daemon PID file").
				WithError(pidErr).
				Log()
		}
		logging.Fluent(target.logger).Info("mcp-daemon already listening").
			String("addr", target.addr).
			Int("pid", pid).
			Log()
		return true
	}
	return false
}

func startMCPDaemonProcess(target mcpDaemonTarget, binPath string) error {
	// Prefer role symlink so ps shows zqk-mcp-daemon, not bare zqk.
	daemonBin := binPath
	if rolePath := mcppkg.MCPRoleBinPath(target.projectRoot, mcppkg.MCPRoleDaemon); fileutil.IsRegularFile(rolePath) {
		daemonBin = rolePath
	}
	logFile := mcpDaemonLogPath(target.projectRoot, target.port)
	if dirErr := fileutil.EnsureDir(filepath.Dir(logFile)); dirErr != nil {
		logging.Fluent(target.logger).Warn("failed to create mcp-daemon log directory").
			WithError(dirErr).
			Log()
	}

	logging.Fluent(target.logger).Info("mcp-daemon starting").
		String("bin", daemonBin).
		String("addr", target.addr).
		Log()

	daemonCmd := execwrap.Command(daemonBin, "mcp", "daemon", "--tcp", target.addr, "--timeout", mcpSpawnTimeoutArg())
	daemonCmd.Dir = target.projectRoot
	setDetach(daemonCmd)

	devNull, nullErr := fileutil.OpenFile(os.DevNull, os.O_RDWR, 0)
	if nullErr == nil {
		daemonCmd.Stdin = devNull
		defer func() {
			if closeErr := devNull.Close(); closeErr != nil {
				logging.Fluent(target.logger).Debug("close /dev/null handle failed").WithError(closeErr).Log()
			}
		}()
	}

	logF, err := fileutil.OpenAppend(logFile)
	if err == nil {
		daemonCmd.Stdout = logF
		daemonCmd.Stderr = logF
		defer func() {
			if closeErr := logF.Close(); closeErr != nil {
				logging.Fluent(target.logger).Debug("close daemon log handle failed").WithError(closeErr).Log()
			}
		}()
	} else if nullErr == nil {
		daemonCmd.Stdout = devNull
		daemonCmd.Stderr = devNull
	}

	if err := daemonCmd.Start(); err != nil {
		return errfmt.Newf("failed to start daemon").Wrap(err)
	}

	if pidErr := writePIDFile(target.pidFile, daemonCmd.Process.Pid); pidErr != nil {
		logging.Fluent(target.logger).Warn("failed to write started daemon PID file").
			WithError(pidErr).
			Log()
	}
	logging.Fluent(target.logger).Info("mcp-daemon started").
		Int("pid", daemonCmd.Process.Pid).
		String("addr", target.addr).
		Log()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", target.addr, 300*time.Millisecond)
		if dialErr == nil {
			if closeErr := conn.Close(); closeErr != nil {
				logging.Fluent(target.logger).Debug("close readiness probe connection failed").
					WithError(closeErr).
					Log()
			}
			logging.Fluent(target.logger).Info("mcp-daemon listening").String("addr", target.addr).Log()
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	return errfmt.Errorf("mcp-daemon: timed out waiting for listen on %s", target.addr)
}
