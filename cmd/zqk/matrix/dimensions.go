package matrix

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

// NewMatrixDimensionsCmd creates the matrix dimensions CLI command.
func NewMatrixDimensionsCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("dimensions")
	builder.WithShort("List canonical verification matrix evaluation dimensions and bound kernel policies")
	builder.WithLong(`Displays the authoritative evaluation dimensions (HCODE, EFFPERF, ERRHYG, CONCURR, SECOBS, DOCSIG)
tracked in the Continuous Source Verification Matrix, along with their bound Knowledge Kernel policy IDs.`)
	builder.AddBoolFlag("json", "", false, "Output dimensions in JSON format")
	builder.AddStringFlag("format", "f", "table", "Output format: table | json | yaml")
	builder.WithRunE(func(cmd *cobra.Command, _ []string) error {
		dims := matrix.DefaultDimensions()

		out := cmd.OutOrStdout()
		isJSON, _ := cmd.Flags().GetBool("json")
		formatVal, _ := cmd.Flags().GetString("format")
		formatNorm := strings.ToLower(strings.TrimSpace(formatVal))
		if isJSON {
			formatNorm = "json"
		}
		switch formatNorm {
		case "json":
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(dims)
		case "yaml", "yml":
			data, err := yaml.Marshal(dims)
			if err != nil {
				return err
			}
			fmt.Fprint(out, string(data))
			return nil
		}

		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintln(out, "  Continuous Source Verification Matrix: Canonical Evaluation Dimensions")
		fmt.Fprintln(out, "================================================================================")
		for _, d := range dims {
			fmt.Fprintf(out, "Code     : %s\n", d.Code)
			fmt.Fprintf(out, "Name     : %s\n", d.Name)
			fmt.Fprintf(out, "Policy   : %s\n", d.PolicyID)
			fmt.Fprintf(out, "Severity : %s\n", d.Severity)
			fmt.Fprintf(out, "Scope    : %s\n", d.Description)
			fmt.Fprintln(out, "--------------------------------------------------------------------------------")
		}
		return nil
	})
	cmd := builder.Build()
	cmd.Example = paths.RewriteCanonicalCLIInvocations(`  zqk matrix dimensions`)
	return cmd
}
