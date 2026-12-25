package system

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

const syncSpecsFlagDryRun = "dry-run"

// NewSyncSpecsCmd creates the `zqk system sync-specs` command.
func NewSyncSpecsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemSyncSpecsCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runSyncSpecs
	return cmd
}

func runSyncSpecs(cmd *cobra.Command, _ []string) error {
	var projectRoot string
	if ctx := cli.GetContext(cmd); ctx != nil && ctx.ProjectRoot != emptyValue {
		projectRoot = ctx.ProjectRoot
	}
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not found")
	}

	dryRun := wave10OptionalFlagBool(cmd, syncSpecsFlagDryRun)
	res, err := bootstrap.SyncBuiltinSpecs(projectRoot, bootstrap.SyncSpecsOptions{
		DryRun: dryRun,
	})
	if err != nil {
		return errfmt.Newf("sync built-in specs").Wrap(err)
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, res); err != nil {
			return err
		}
		if dryRun && len(res.Outdated) > 0 {
			return errfmt.Errorf("%d built-in spec file(s) out of date; run '%s'", len(res.Outdated), paths.CLIInvocation("system sync-specs"))
		}
		return nil
	}

	text, outErr := bootstrap.FormatSyncSpecsTextResult(res, dryRun, paths.CLIInvocation("system sync-specs"))
	cmd.Print(text)
	return outErr
}
