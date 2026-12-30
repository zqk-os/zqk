package system

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/service"
)

type startDeps struct {
	resolveServiceManager func() *service.Manager
	executable            func() (string, error)
	absPath               func(string) (string, error)
	resolveHostEntry      func(string) (hostservice.Entry, error)
	runCommand            func(exe string, args ...string) ([]byte, error)
	ensureAmbientDaemon   func(string, logging.Logger) error
}

func defaultStartDeps() startDeps {
	return startDeps{
		resolveServiceManager: wave10ResolveServiceManager,
		executable:            os.Executable,
		absPath:               filepath.Abs,
		resolveHostEntry:      hostservice.ResolveEntry,
		runCommand: func(exe string, args ...string) ([]byte, error) {
			return execwrap.Command(exe, args...).CombinedOutput()
		},
		ensureAmbientDaemon: ambient.EnsureDaemon,
	}
}

func NewStartCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemStartCommandBuilder(), &cobra.Command{
		Run: func(cmd *cobra.Command, args []string) {
			runStart(defaultStartDeps())
		},
	})
	return cmd
}

func runStart(deps startDeps) {
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	logging.FluentEvent(logger).Info("Initiating system daemon start...").Log()

	// Pluggable host service manager check
	hostMgr := deps.resolveServiceManager()
	if hostMgr != nil && hostMgr.Adapter() != nil {
		logging.FluentEvent(logger).Info("Host service adapter resolved").
			String("adapter", hostMgr.Adapter().Name()).
			Log()
	}

	exe, exeErr := deps.executable()
	if exeErr != nil {
		logging.LogSwallowedError(exeErr)
	}
	if exe == "" {
		exe = "zqk"
	}

	absRoot, err := deps.absPath(".")
	if err != nil {
		absRoot = "."
	}

	// Ensure scheduler host service is installed for this project root
	if _, err := deps.resolveHostEntry(absRoot); err != nil {
		logging.FluentEvent(logger).Info("Host service not registered; installing scheduler service...").
			String("root", absRoot).
			Log()
		if out, err := deps.runCommand(exe, "scheduler", "service", "install", "--root", absRoot); err != nil {
			logging.FluentEvent(logger).Warn("Could not auto-install scheduler service").
				String("error", err.Error()).
				String("output", string(out)).
				Log()
		}
	}

	logging.FluentEvent(logger).Info("Starting scheduler daemon...").String("root", absRoot).Log()
	out, err := deps.runCommand(exe, "scheduler", "service", "start", "--root", absRoot)
	if err != nil {
		logging.FluentEvent(logger).Error("Failed to start scheduler", err).
			String("error", err.Error()).
			String("output", string(out)).
			Log()
	} else {
		logging.FluentEvent(logger).Info("Scheduler daemon started.").Log()
	}

	logging.FluentEvent(logger).Info("Starting ambient filesystem daemon...").String("root", absRoot).Log()
	if err := deps.ensureAmbientDaemon(absRoot, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))); err != nil {
		logging.FluentEvent(logger).Warn("Could not start ambient daemon").
			String("error", err.Error()).
			Log()
	} else {
		logging.FluentEvent(logger).Info("Ambient daemon started.").Log()
	}

	logging.FluentEvent(logger).Info("System start complete.").Log()
}
