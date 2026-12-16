package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewObjectDemoteCommandBuilder creates a new object_demote command
func NewObjectDemoteCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("demote")
	builder.WithShort("Demote one or more objects to a lower lifecycle status")
	help := clipkg.DynamicHelpBuilder("Demote one or more objects to a lower lifecycle status")
	help.WithDescriptionLines("Steps one valid downward lifecycle hop by default, or walks valid downward hops to --to <status>.")
	help.WithDescriptionLines("To recover an object from a terminal status (such as complete), pass both --to <status> and --reason \"<why>\" to record an audited terminal demotion.")
	help.WithDescriptionLines("IDs may be positional args, comma-separated (ID1,ID2), and/or --ids.")
	help.AddExample("Demote one step down", "%s object demote PER-001")
	help.AddExample("Demote to an explicit target status", "%s object demote PER-001 --to approved")
	help.AddExample("Audited demote out of terminal complete status", "%s object demote REQ-001 --to active --reason \"Reopening requirement: test cases unverified\"")
	help.AddExample("Preview demotion without mutating storage", "%s object demote PER-001 --to approved --dry-run")
	help.AddExample("Demote many (comma-separated)", "%s object demote ATK-001,ATK-002")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	cmd.Use = "demote <id>[,id...] [id...]"
	cmd.Flags().String("ids", "", "Comma-separated list of object IDs (same as positional multi-ID / comma lists)")
	cmd.Args = cobra.MinimumNArgs(0)
	return cmd
}
