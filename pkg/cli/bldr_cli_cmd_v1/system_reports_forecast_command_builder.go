package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewSystemReportsForecastCommandBuilder creates a new system_reports_forecast command.
func NewSystemReportsForecastCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("forecast")
	builder.WithShort("Throughput-based delivery forecast (Monte Carlo)")
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	return cmd
}
