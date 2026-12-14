package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewObjectDeactivateCommandBuilder creates object deactivate (park strategic direction).
func NewObjectDeactivateCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("deactivate")
	builder.WithShort("Deactivate a vision, mission, or goal without archiving")
	help := clipkg.DynamicHelpBuilder("Park a vision, mission, or goal (reversible; non-destructive)")
	help.WithDescriptionLines(
		"Moves strategic objects off 'active' without archiving: visions/missions → draft,",
		"goals → proposed. Linked missions/goals of a deactivated vision are cascaded.",
		"Objects, history, and links remain; reactivate restores them. Audited via storage",
		"update / change journal.",
	)
	help.AddExample("Deactivate a vision (cascade)", "%s object deactivate VIS-…")
	help.AddExample("Deactivate a goal explicitly", "%s object deactivate GOAL-…")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlagsDefault(cli.AddCommonFlags)
	cmd := builder.Build()
	cmd.Use = "deactivate <id>"
	cmd.Args = cobra.ExactArgs(1)
	return cmd
}
