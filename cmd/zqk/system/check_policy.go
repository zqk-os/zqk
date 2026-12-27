package system

import (
	"fmt"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/systemcheck/policy"
)

// NewCheckPolicyCmd creates a new check-policy command to run repo governance gates.
func NewCheckPolicyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemCheckPolicyCommandBuilder()
	cmd.Aliases = []string{"policy-check", "check-repo-policy"}
	cmd.RunE = cli.WithProcessor(runCheckPolicy)
	return cmd
}

func runCheckPolicy(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	var flags clipkg.FlagBag
	all := flags.Bool(cmd, "all")
	files := flags.StringArray(cmd, "files")
	scope := flags.String(cmd, "scope")
	verbose := flags.Bool(cmd, "verbose")
	if err := flags.Err(); err != nil {
		return errfmt.Newf("check-policy").Wrap(err)
	}

	gates := args
	if all || len(gates) == 0 {
		gates = []string{"doc-links", "secrets", "storage-boundaries", "goroutines", "field-keys", "project-nesting"}
	}

	opts := policy.RunOptions{
		ProjectRoot: proc.ProjectRoot(),
		Files:       files,
		Scope:       scope,
		Verbose:     verbose,
	}

	results, passed := policy.RunGates(cmd.Context(), opts, gates...)

	if err := writeCheckPolicyOutput(cmd, results, passed, verbose); err != nil {
		return err
	}

	if !passed {
		return errfmt.Errorf("one or more policy gates failed")
	}
	return nil
}

func writeCheckPolicyOutput(cmd *cobra.Command, results []*policy.Result, passed, verbose bool) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		payload := map[string]any{
			"passed":  passed,
			"results": results,
		}
		return cli.FormatOutput(cmd, payload)
	}

	out := cmd.OutOrStdout()
	for _, res := range results {
		if res.Passed {
			if _, err := fmt.Fprintf(out, strutil.GlyphSuccessEmoji+" PASS: %s - %s\n", res.GateName, res.Message); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintf(out, strutil.GlyphFailureEmoji+" FAIL: %s - %s\n", res.GateName, res.Message); err != nil {
				return err
			}
			for _, v := range res.Violations {
				if _, err := fmt.Fprintf(out, "   • %s\n", v); err != nil {
					return err
				}
			}
		}
		if verbose {
			for _, w := range res.Warnings {
				if _, err := fmt.Fprintf(out, "   "+strutil.GlyphWarningText+" %s\n", w); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
