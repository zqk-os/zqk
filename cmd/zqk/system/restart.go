package system

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

var (
	newRestartShutdownCmd = NewShutdownCmd
	newRestartStartCmd    = NewStartCmd
)

func NewRestartCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemRestartCommandBuilder(), &cobra.Command{
		Run: func(cmd *cobra.Command, args []string) {
			logger := logging.NewEventLogger(pkgctx.NewSystemContext())
			logging.FluentEvent(logger).Info("Initiating system daemon restart...").Log()

			// Shutdown system daemons cleanly
			shutdownCmd := newRestartShutdownCmd()
			shutdownCmd.Run(shutdownCmd, args)

			// Start system daemons
			startCmd := newRestartStartCmd()
			startCmd.Run(startCmd, args)
		},
	})
	return cmd
}
