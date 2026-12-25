package validate

import (
	"github.com/spf13/cobra"
	matrixcmd "github.com/zqk-os/zqk/cmd/zqk/matrix"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

func runMatrixValidate(cmd *cobra.Command, _ []string) error {
	return matrixcmd.RunMatrixValidate(cmd, false, "matrix validate: one or more matrices failed checks")
}

// NewMatrixValidateCmd wires the generated validate spec builder to RunE.
func NewMatrixValidateCmd() *cobra.Command {
	c := bldr_cli_cmd_v1.NewMatrixValidateCommandBuilder()
	c.Use = "matrix"
	c.Flags().String("name", "", "Validate a single matrix alias")
	c.Flags().String("registry", "", "Path to matrix registry YAML")
	c.RunE = runMatrixValidate
	return c
}
