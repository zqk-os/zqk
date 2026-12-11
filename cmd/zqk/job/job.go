package job

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/scheduler"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

// NewJobCmd creates the Job Management parent command group.
func NewJobCmd() *cobra.Command {
	jobCmd := bldr_cli_cmd_v1.NewJobCommandBuilder()

	subCmds := []*cobra.Command{
		scheduler.NewListCmd(),
		scheduler.NewTriggerCmd(),
		scheduler.NewActivityCmd(),
		scheduler.NewHistoryCmd(),
		scheduler.NewStateCmd(),
		scheduler.NewConfigCmd(),
		scheduler.NewClearIssuesCmd(),
		scheduler.NewHealthCheckCmd(),
		scheduler.NewDumpCmd(),
	}
	for _, sub := range subCmds {
		clipkg.RewriteSubcommandHelpPath(sub, "scheduler", "job")
		jobCmd.AddCommand(sub)
	}

	return jobCmd
}
