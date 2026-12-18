package test

import (
	"github.com/spf13/cobra"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

// NewTestCmd creates the top-level `test` command group.
func NewTestCmd() *cobra.Command {
	cmd := bldr.NewTestCommandBuilder()
	cmd.AddCommand(NewRunCmd())
	cmd.AddCommand(NewDiscoverCmd())
	cmd.AddCommand(NewImpactedCmd())
	cmd.AddCommand(NewDashboardCmd())
	cmd.AddCommand(NewBindCmd())
	cmd.AddCommand(NewCheckContaminationCmd())
	cmd.AddCommand(NewIdentifyParallelCmd())
	cmd.AddCommand(NewStreamCmd())
	return cmd
}
