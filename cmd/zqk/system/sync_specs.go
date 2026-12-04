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

	dryRun, _ := cmd.Flags().GetBool(syncSpecsFlagDryRun)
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

	if dryRun {
		if len(res.Outdated) == 0 {
			cmd.Printf("All %d built-in spec file(s) are up to date.\n", len(res.UpToDate))
			return nil
		}
		cmd.Printf("Outdated or missing built-in spec files (%d):\n", len(res.Outdated))
		for _, p := range res.Outdated {
			cmd.Printf("  - %s\n", p)
		}
		cmd.Printf("Run '%s' to refresh built-in specs from this binary.\n", paths.CLIInvocation("system sync-specs"))
		return errfmt.Errorf("%d built-in spec file(s) out of date", len(res.Outdated))
	}

	if len(res.Updated) == 0 {
		cmd.Printf("All %d built-in spec file(s) are up to date.\n", len(res.UpToDate))
		return nil
	}
	cmd.Printf("Synced %d built-in spec file(s) (%d already up to date):\n", len(res.Updated), len(res.UpToDate))
	for _, p := range res.Updated {
		cmd.Printf("  - %s\n", p)
	}
	return nil
}
