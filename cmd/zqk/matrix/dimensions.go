package matrix

import (
	"encoding/json"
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

		isJSON, _ := cmd.Flags().GetBool("json")
		formatVal, _ := cmd.Flags().GetString("format")
		formatNorm := strings.ToLower(strings.TrimSpace(formatVal))
		if isJSON {
			formatNorm = "json"
		}
		switch formatNorm {
		case "json":
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(dims)
		case "yaml":
			data, err := yaml.Marshal(dims)
			if err != nil {
				return err
			}
			cmd.Print(string(data))
			return nil
		}

		cmd.Println("================================================================================")
		cmd.Println("  Continuous Source Verification Matrix: Canonical Evaluation Dimensions")
		cmd.Println("================================================================================")
		for _, d := range dims {
			cmd.Printf("Code     : %s\n", d.Code)
			cmd.Printf("Name     : %s\n", d.Name)
			cmd.Printf("Policy   : %s\n", d.PolicyID)
			cmd.Printf("Severity : %s\n", d.Severity)
			cmd.Printf("Scope    : %s\n", d.Description)
			cmd.Println("--------------------------------------------------------------------------------")
		}
		return nil
	})
	cmd := builder.Build()
	cmd.Example = paths.RewriteCanonicalCLIInvocations(`  zqk matrix dimensions`)
	return cmd
}
