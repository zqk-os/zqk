// Package plan provides Priority Plan git-branch lifecycle primitives.
package plan

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

// NewPlanCmd creates the top-level `plan` command group.
func NewPlanCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPlanCommandBuilder()
	cmd.AddCommand(NewBranchCmd())
	cmd.AddCommand(NewPruneCmd())
	return cmd
}
