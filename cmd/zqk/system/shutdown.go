package system

import (
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"os"
	"path/filepath"
	"strings"

	"github.com/mitchellh/go-ps"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
)

var (
	shutdownExecCommand   = execwrap.Command
	shutdownStopAmbient   = ambient.StopDaemon
	shutdownListProcesses = ps.Processes
)

func NewShutdownCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemShutdownCommandBuilder(), &cobra.Command{
		Run: func(cmd *cobra.Command, args []string) {
			logger := logging.NewEventLogger(pkgctx.NewSystemContext())
			logging.FluentEvent(logger).Info("Initiating system daemon shutdown...").Log()

			// Pluggable host service manager check
			hostMgr := resolveWave9HostServiceManager()
			if hostMgr != nil && hostMgr.Adapter() != nil {
				logging.FluentEvent(logger).Info("Host service adapter active for shutdown").
					String("adapter", hostMgr.Adapter().Name()).
					Log()
			}

			exe, exeErr := os.Executable()
			if exeErr != nil || exe == "" {
				exe = brand.ExecutableName()
			}

			absRoot, err := filepath.Abs(".")
			if err != nil {
				absRoot = "."
			}

			logging.FluentEvent(logger).Info("Stopping scheduler daemon (via host service manager)...").
				String("root", absRoot).
				Log()
			execCmd := shutdownExecCommand(exe, "scheduler", "service", "stop", "--root", absRoot)
			out, err := execCmd.CombinedOutput()
			if err != nil {
				logging.FluentEvent(logger).Warn("Scheduler daemon service may not be running or failed to stop").
					String("error", err.Error()).
					String("output", string(out)).
					Log()
			} else {
				logging.FluentEvent(logger).Info("Scheduler daemon service stopped.").Log()
			}

			// Stop standalone scheduler daemon
			stopCmd := shutdownExecCommand(exe, "scheduler", "stop", "--force")
			stopCmd.Dir = absRoot
			if stopErr := stopCmd.Run(); stopErr != nil {
				logging.FluentEvent(logger).Debug("Standalone scheduler stop returned non-zero (may not be running)").
					WithError(stopErr).
					Log()
			}

			// Stop ambient filesystem daemon
			logging.FluentEvent(logger).Info("Stopping ambient filesystem daemon...").
				String("root", absRoot).
				Log()
			if err := shutdownStopAmbient(absRoot); err != nil {
				logging.FluentEvent(logger).Warn("Ambient daemon failed to stop").
					String("error", err.Error()).
					Log()
			} else {
				logging.FluentEvent(logger).Info("Ambient daemon stopped.").Log()
			}

			logging.FluentEvent(logger).Info("Terminating any stray background services for this project...").Log()
			if procs, err := ps.Processes(); err == nil {
				curPid := os.Getpid()
				for _, p := range procs {
					pid := p.Pid()
					if pid <= 1 || pid == curPid {
						continue
					}
					base := filepath.Base(p.Executable())
					if !brand.IsProductExecutable(base) {
						continue
					}
					cmdLine := process.ProcessCommandLine(pid)
					if shutdownCmdLineMatchesProject(cmdLine, absRoot) {
						if proc, err := os.FindProcess(pid); err == nil {
							if killErr := proc.Kill(); killErr != nil {
								logging.FluentEvent(logger).Debug("Failed to kill stray background process").
									Int("pid", pid).
									WithError(killErr).
									Log()
							}
						}
					}
				}
			}

			logging.FluentEvent(logger).Info("System shutdown complete.").Log()
		},
	})
	return cmd
}

// shutdownCmdLineMatchesProject reports whether cmdLine is a stray background daemon
// (scheduler, ambient, or daemon) strictly scoped to projectRoot via exact root matching.
func shutdownCmdLineMatchesProject(cmdLine, projectRoot string) bool {
	if !strings.Contains(cmdLine, "scheduler") && !strings.Contains(cmdLine, "ambient") && !strings.Contains(cmdLine, "daemon") {
		return false
	}
	return process.CmdLineBelongsToProjectRoot(cmdLine, "", projectRoot)
}
