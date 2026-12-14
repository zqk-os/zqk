package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
)

// NewDoctorCommandBuilder creates the feed doctor command builder.
// Delegates to NewFeedDoctorCommandBuilder so flag/help DNA stays single-sourced
// from .zqk/cli/specs/feed/doctor_command.yaml.
func NewDoctorCommandBuilder() *cobra.Command {
	return NewFeedDoctorCommandBuilder()
}
