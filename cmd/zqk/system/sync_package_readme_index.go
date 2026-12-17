package system

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/packagereadme"
	"github.com/zqk-os/zqk/pkg/paths"
)

const syncPackageReadmeIndexResultSchema = "zqk_system_sync_package_readme_index_result_v1"

// SyncPackageReadmeIndexResult is the structured FormatOutput payload.
type SyncPackageReadmeIndexResult struct {
	Schema      string   `json:"schema" yaml:"schema"`
	DryRun      bool     `json:"dry_run" yaml:"dry_run"`
	Target      string   `json:"target" yaml:"target"`
	Updated     []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	WouldUpdate []string `json:"would_update,omitempty" yaml:"would_update,omitempty"`
	Unchanged   []string `json:"unchanged,omitempty" yaml:"unchanged,omitempty"`
	NextSteps   []string `json:"next_steps,omitempty" yaml:"next_steps,omitempty"`
}

// NewSyncPackageReadmeIndexCmd wires system sync-package-readme-index.
func NewSyncPackageReadmeIndexCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemSyncPackageReadmeIndexCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runSyncPackageReadmeIndex
	return cmd
}

func runSyncPackageReadmeIndex(cmd *cobra.Command, _ []string) error {
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return err
	}
	target, err := cmd.Flags().GetString("target")
	if err != nil {
		return err
	}
	projectRoot := ProjectRootOrResolve("")
	if projectRoot == emptyValue {
		return cli.Guard(cmd).Require(false, "project root not found (run from repo root or set ZQK_PROJECT_ROOT)").Return()
	}

	targets, err := packagereadme.NormalizeTargets([]string{target})
	if err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	res, err := packagereadme.Sync(projectRoot, packagereadme.SyncOptions{
		Targets: targets,
		DryRun:  dryRun,
	})
	if err != nil {
		return cli.Guard(cmd).Err(errfmt.Newf("sync-package-readme-index").Wrap(err)).Return()
	}

	out := &SyncPackageReadmeIndexResult{
		Schema:      syncPackageReadmeIndexResultSchema,
		DryRun:      res.DryRun,
		Target:      strings.Join(targets, ","),
		Updated:     res.Updated,
		WouldUpdate: res.WouldUpdate,
		Unchanged:   res.Unchanged,
	}
	if dryRun && len(res.WouldUpdate) > 0 {
		out.NextSteps = []string{
			fmt.Sprintf("Re-run without --dry-run to rewrite: %s", paths.CLIUsage("system", "sync-package-readme-index")),
			fmt.Sprintf("Verify with: zqk-vet -suite docs"),
		}
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, out)
	}
	return cli.WriteOutput(cmd, []byte(formatSyncPackageReadmeIndexHuman(out)))
}

func formatSyncPackageReadmeIndexHuman(res *SyncPackageReadmeIndexResult) string {
	var b strings.Builder
	mode := "applied"
	if res.DryRun {
		mode = "dry-run"
	}
	b.WriteString(fmt.Sprintf("Package README catalog sync (%s) target=%s\n", mode, res.Target))
	if len(res.WouldUpdate) > 0 {
		b.WriteString("Would update:\n")
		for _, p := range res.WouldUpdate {
			b.WriteString("  • " + p + "\n")
		}
	}
	if len(res.Updated) > 0 {
		b.WriteString("Updated:\n")
		for _, p := range res.Updated {
			b.WriteString("  • " + p + "\n")
		}
	}
	if len(res.Unchanged) > 0 {
		b.WriteString("Unchanged:\n")
		for _, p := range res.Unchanged {
			b.WriteString("  • " + p + "\n")
		}
	}
	for _, step := range res.NextSteps {
		b.WriteString("Next: " + step + "\n")
	}
	return b.String()
}
