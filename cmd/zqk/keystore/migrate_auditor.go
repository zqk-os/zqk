package keystore

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// NewMigrateAuditorCmd creates `zqk keystore migrate-auditor` to safely move
// .zqk/keystore/auditor.priv outside the project root (~/.config/zqk/auditor.priv).
func NewMigrateAuditorCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewKeystoreMigrateAuditorCommandBuilder()
	cli.AddCommonFlags(cmd)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runMigrateAuditor
	return cmd
}

func runMigrateAuditor(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		opts := qa.MigrateAuditorKeyOptions{
			ProjectRoot: proc.ProjectRoot(),
			DestPath:    flags.String(cmd, "dest"),
			DryRun:      flags.Bool(cmd, "dry-run"),
		}
		if err := flags.Err(); err != nil {
			return err
		}
		res, err := qa.MigrateAuditorPrivKey(opts)
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, res)
	})(cmd, nil)
}
