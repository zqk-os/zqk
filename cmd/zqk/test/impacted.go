package test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"gopkg.in/yaml.v3"
)

// NewImpactedCmd creates the `zqk test impacted` command.
func NewImpactedCmd() *cobra.Command {
	cmd := bldr.NewTestImpactedCommandBuilder()

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			clipkg.ResetTimeout()

			diffRef, _ := cmd.Flags().GetString("diff")
			files, _ := cmd.Flags().GetStringArray("files")
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			force, _ := cmd.Flags().GetBool("force")
			verbose, _ := cmd.Flags().GetBool("verbose")
			format, _ := cmd.Flags().GetString("format")

			if strings.TrimSpace(diffRef) == "" && len(files) == 0 {
				return errfmt.Newf("--diff or --files is required")
			}

			resolveCtx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 5*time.Minute)
			defer cancel()

			result, err := testdiscovery.DefaultImpactResolver.Resolve(resolveCtx, testdiscovery.ImpactRequest{
				ProjectRoot:  proc.ProjectRoot(),
				DiffRef:      diffRef,
				ChangedFiles: files,
			})
			if err != nil {
				return errfmt.Newf("impact resolution failed").Wrap(err)
			}

			out := cmd.OutOrStdout()
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "json":
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(result)
			case "yaml":
				enc := yaml.NewEncoder(out)
				defer enc.Close()
				return enc.Encode(result)
			}

			fmt.Fprintf(out, "📦 Impacted test packages (%d):\n", len(result.Packages))
			for _, pkg := range result.Packages {
				fmt.Fprintf(out, "  - %s\n", pkg)
			}
			if verbose {
				if len(result.SeedPackages) > 0 {
					fmt.Fprintf(out, "🌱 Seed packages: %s\n", strings.Join(result.SeedPackages, ", "))
				}
				if len(result.ChangedFiles) > 0 {
					fmt.Fprintf(out, "📝 Changed files (%d):\n", len(result.ChangedFiles))
					for _, f := range result.ChangedFiles {
						fmt.Fprintf(out, "  - %s\n", f)
					}
				}
				if result.FailOpen {
					fmt.Fprintf(out, "⚠️  Fail-open: %s\n", result.Reason)
				}
			}
			if dryRun {
				fmt.Fprintln(out, "🔎 Dry-run: packages listed only (no test execution).")
			} else if !force {
				fmt.Fprintln(out, "ℹ️  Selection complete. Receipt-backed execution lands with plan BLI-2 runner.")
			}
			_ = force
			return nil
		})(cmd, args)
	}

	return cmd
}
