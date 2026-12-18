package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewReportsRoiCommandBuilder creates a new reports_roi command.
func NewReportsRoiCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("")
	builder.WithShort("Executive ROI telemetry summary (token savings, AST-verified closures, defect prevention)")
	builder.WithCommonFlags(false, nil)
	builder.AddBoolFlag("benchmark", "", false, "Include single-repo or multi-repo fleet token-savings benchmark scorecard")
	builder.AddStringSliceFlag("repos", "", "Comma-separated or repeated repository paths to aggregate fleet ROI telemetry")
	cmd := builder.Build()
	return cmd
}
