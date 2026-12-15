package object

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

// NewPPlanCmd creates a new priority plan command group
func NewPPlanCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Priority plan operations (current)",
		"Priority plan operations for viewing active priority plans.",
		"",
		"This command group provides operations for working with priority plans:",
		"  - current: View backlog items for the current priority plan",
	).
		AddExample("View backlog items for current priority plan", "%s pplan current")

	pplanCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewObjectPplanCommandBuilder(), &cobra.Command{
		Use:     "pplan",
		Aliases: []string{"plan"},
	})

	helpBuilder.ApplyToCommand(pplanCmd)

	pplanCmd.AddCommand(NewPPlanCurrentCmd())

	return pplanCmd
}

// NewRootPPlanCmd is the top-level `zqk pplan` shortcut.
// The object-scoped command keeps the "plan" alias (`zqk object plan`).
// The root shortcut must not: `zqk plan` is the branch lifecycle command, and
// cobra would shadow this alias.
func NewRootPPlanCmd() *cobra.Command {
	cmd := NewPPlanCmd()
	cmd.Aliases = withoutAlias(cmd.Aliases, "plan")
	return cmd
}

func withoutAlias(aliases []string, drop string) []string {
	if len(aliases) == 0 {
		return nil
	}
	kept := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if alias != drop {
			kept = append(kept, alias)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
