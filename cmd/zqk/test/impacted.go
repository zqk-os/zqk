package test

import (
	"encoding/json"
	"fmt"
	"strings"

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
			return executeTestImpactedCmd(cmd, proc)
		})(cmd, args)
	}
	return cmd
}

func executeTestImpactedCmd(cmd *cobra.Command, proc *cli.Processor) error {
	clipkg.ResetTimeout()

	var flags clipkg.FlagBag
	diffRef := flags.StringTrimmed(cmd, "diff")
	dryRun := flags.Bool(cmd, "dry-run")
	force := flags.Bool(cmd, "force")
	format := flags.String(cmd, "format")
	verbose := flags.Bool(cmd, "verbose")
	if err := flags.Err(); err != nil {
		return err
	}

	if diffRef == "" {
		return errfmt.Errorf("--diff <ref> is required")
	}

	opts := testdiscovery.ImpactedExecuteOptions{
		ImpactedRunOptions: testdiscovery.ImpactedRunOptions{
			ProjectRoot: proc.ProjectRoot(),
			DiffRef:     diffRef,
			DryRun:      dryRun,
			Force:       force,
		},
		Output: cmd.OutOrStdout(),
	}

	result, err := testdiscovery.ExecuteImpactedRun(cmd.Context(), opts)
	if err != nil && result == nil {
		return err
	}

	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if encErr := enc.Encode(result); encErr != nil {
			return encErr
		}
	case "yaml":
		enc := yaml.NewEncoder(out)
		if encErr := enc.Encode(result); encErr != nil {
			return encErr
		}
	default:
		renderImpactedPlanTable(out, result, verbose)
	}

	return err
}

func renderImpactedPlanTable(out interface{ Write([]byte) (int, error) }, result *testdiscovery.ImpactedRunResult, verbose bool) {
	if result == nil || result.Plan == nil {
		fmt.Fprintln(out, "No impacted plan.")
		return
	}
	plan := result.Plan
	mode := "execute"
	if plan.DryRun {
		mode = "dry-run"
	}
	fmt.Fprintf(out, "Impacted test plan (%s) vs %s\n", mode, plan.DiffRef)
	fmt.Fprintf(out, "  changed files: %d\n", len(plan.ChangedFiles))
	fmt.Fprintf(out, "  impacted packages: %d\n", len(plan.ImpactedPackages))
	fmt.Fprintf(out, "  to run: %d\n", len(plan.ToRun))
	fmt.Fprintf(out, "  skipped (receipt cache): %d\n", len(plan.SkippedCached))
	if plan.ExpandedFailOpen {
		fmt.Fprintf(out, "  fail-open: %s\n", plan.FailOpenReason)
	}
	if verbose {
		if len(plan.ChangedFiles) > 0 {
			fmt.Fprintln(out, "\nChanged files:")
			for _, f := range plan.ChangedFiles {
				fmt.Fprintf(out, "  - %s\n", f)
			}
		}
		if len(plan.SeedPackages) > 0 {
			fmt.Fprintln(out, "\nSeed packages:")
			for _, p := range plan.SeedPackages {
				fmt.Fprintf(out, "  - %s\n", p)
			}
		}
	}
	if len(plan.ToRun) > 0 {
		fmt.Fprintln(out, "\nPackages to run:")
		for _, p := range plan.ToRun {
			fmt.Fprintf(out, "  - %s\n", p)
		}
	}
	if len(plan.SkippedCached) > 0 {
		fmt.Fprintln(out, "\nSkipped (cached pass receipt):")
		for _, p := range plan.SkippedCached {
			fmt.Fprintf(out, "  - %s\n", p)
		}
	}
	if !plan.DryRun {
		if len(result.Passed) > 0 {
			fmt.Fprintf(out, "\nPassed: %d\n", len(result.Passed))
		}
		if len(result.Failed) > 0 {
			fmt.Fprintf(out, "Failed: %d\n", len(result.Failed))
		}
	}
}
