package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewReportsForecastCommandBuilder creates a new reports_forecast command.
func NewReportsForecastCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("")
	builder.WithShort("Throughput-based delivery forecast (Monte Carlo)")
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	return cmd
}
