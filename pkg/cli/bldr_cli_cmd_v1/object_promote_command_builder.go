package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewObjectPromoteCommandBuilder creates a new object_promote command
func NewObjectPromoteCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("promote")
	builder.WithShort("Promote one or more objects to the highest valid lifecycle status they satisfy")
	help := clipkg.DynamicHelpBuilder("Promote one or more objects to the highest valid lifecycle status they satisfy")
	help.WithDescriptionLines("Promote one or more objects one lifecycle hop when preconditions pass.")
	help.WithDescriptionLines("Use --to <status> to stop explicitly at a target status (recommended to avoid overshooting intermediate lifecycle states).")
	help.WithDescriptionLines("IDs may be positional args, comma-separated (ID1,ID2), and/or --ids.")
	help.WithDescriptionLines("Multi-ID and --family/--cascade promotions are ordered topologically; use --dry-run (with optional -f json) to preview hops, blast radius, and fix hints without mutating storage.")
	help.AddExample("Promote one object", "%s object promote ATK-001")
	help.AddExample("Promote to an explicit target status (recommended)", "%s object promote REQ-001 --to active")
	help.AddExample("Promote many (comma-separated)", "%s object promote ATK-001,ATK-002,ATK-003")
	help.AddExample("Preview family blast radius without mutating", "%s object promote REQ-001 --family --dry-run")
	help.AddExample("Structured JSON dry-run preview", "%s object promote BLI-001,REQ-001,CRI-001 --dry-run -f json")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlagsDefault(cli.AddCommonFlags)
	cmd := builder.Build()
	cmd.Use = "promote <id>[,id...] [id...]"
	cmd.Flags().String("ids", "", "Comma-separated list of object IDs (same as positional multi-ID / comma lists)")
	cmd.Args = cobra.MinimumNArgs(0)
	return cmd
}
