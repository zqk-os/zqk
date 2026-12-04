package sync

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

func configureSyncSubcommand(cmd *cobra.Command, runE func(*cobra.Command, []string) error) *cobra.Command {
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runE
	return cmd
}

func newSyncSpecsCmd() *cobra.Command {
	return configureSyncSubcommand(bldr.NewSyncSpecsCommandBuilder(), runSyncSpecs)
}

func resolveSyncRootAndDryRun(cmd *cobra.Command) (string, bool, error) {
	projectRoot, err := resolveSyncProjectRoot(cmd)
	if err != nil {
		return "", false, err
	}
	var flags clipkg.FlagBag
	dryRun := flags.Bool(cmd, FlagDryRun)
	if err := flags.Err(); err != nil {
		return "", false, err
	}
	return projectRoot, dryRun, nil
}

func resolveSyncProjectRoot(cmd *cobra.Command) (string, error) {
	var projectRoot string
	if ctx := cli.GetContext(cmd); ctx != nil && ctx.ProjectRoot != "" {
		projectRoot = ctx.ProjectRoot
	}
	if projectRoot == "" {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if projectRoot == "" {
		return "", errfmt.Errorf("project root not found")
	}
	return projectRoot, nil
}

func isStructuredFormat(format cli.OutputFormat) bool {
	return format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL
}

func writeStructuredSyncOutput(cmd *cobra.Command, format cli.OutputFormat, data any) error {
	var (
		raw []byte
		err error
	)
	switch format {
	case cli.FormatYAML:
		raw, err = yaml.Marshal(data)
	case cli.FormatJSONL:
		raw, err = json.Marshal(data)
	default:
		raw, err = json.MarshalIndent(data, "", "  ")
	}
	if err != nil {
		return errfmt.Newf("marshal sync output").Wrap(err)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
	return err
}

func runSyncSpecs(cmd *cobra.Command, _ []string) error {
	projectRoot, dryRun, err := resolveSyncRootAndDryRun(cmd)
	if err != nil {
		return err
	}
	res, err := bootstrap.SyncBuiltinSpecs(projectRoot, bootstrap.SyncSpecsOptions{
		DryRun: dryRun,
	})
	if err != nil {
		return errfmt.Newf("sync built-in specs").Wrap(err)
	}

	if format := cli.GetFormat(cmd); isStructuredFormat(format) {
		if err := writeStructuredSyncOutput(cmd, format, res); err != nil {
			return err
		}
		if dryRun && len(res.Outdated) > 0 {
			return errfmt.Errorf("%d built-in spec file(s) out of date; run '%s'", len(res.Outdated), paths.CLIInvocation("sync specs"))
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
		cmd.Printf("Run '%s' to refresh built-in specs from this binary.\n", paths.CLIInvocation("sync specs"))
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
