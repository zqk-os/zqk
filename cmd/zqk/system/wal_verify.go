package system

import (
	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// NewWALVerifyCmd creates the read-only `zqk system wal-verify` command.
func NewWALVerifyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemWalVerifyCommandBuilder()
	cmd.RunE = runWALVerify
	cli.RequireSchedulerCheck(cmd, false)
	cli.RequireSession(cmd, false)
	return cmd
}

func runWALVerify(cmd *cobra.Command, _ []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == "" {
		if ctx := cli.GetContext(cmd); ctx != nil && ctx.ProjectRoot != "" {
			projectRoot = ctx.ProjectRoot
		}
	}
	if projectRoot == "" {
		return errfmt.Errorf("project root not found")
	}
	report, err := storagepkg.VerifyObjectWALSequences(projectRoot)
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, report)
}
