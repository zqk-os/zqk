package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewObjectActivateCommandBuilder creates object activate (strategic active-set membership).
func NewObjectActivateCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("activate")
	builder.WithShort("Activate a vision, mission, or goal for alignment scoring")
	help := clipkg.DynamicHelpBuilder("Mark a vision, mission, or goal active")
	help.WithDescriptionLines(
		"Transitions strategic objects to lifecycle status 'active'. Exactly one vision",
		"may be active at a time by default: activating another vision is refused unless",
		"--switch is given (which deactivates the previous vision and its missions/goals,",
		"then activates the target and inherits activation to its linked missions/goals).",
		"Missions and goals may also be activated explicitly. Changes are audited via",
		"storage update / change journal.",
	)
	help.AddExample("Activate a vision", "%s object activate VIS-…")
	help.AddExample("Switch active vision", "%s object activate VIS-… --switch")
	help.AddExample("Activate a goal explicitly", "%s object activate GOAL-…")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlagsDefault(cli.AddCommonFlags)
	cmd := builder.Build()
	cmd.Use = "activate <id>"
	cmd.Flags().Bool("switch", false, "When activating a vision, deactivate the previously active vision and its missions/goals")
	cmd.Args = cobra.ExactArgs(1)
	return cmd
}
