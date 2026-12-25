package object

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
)

// expandObjectIDArgs expands positional args and optional --ids into individual
// object IDs (comma-separated lists and whitespace segments). Shared by update,
// delete, get, promote, demote, and park so multi-ID CLI DNA stays aligned.
func expandObjectIDArgs(cmd *cobra.Command, args []string) []string {
	ids := clipkg.ExpandCommaSeparatedIDs(args...)
	if cmd == nil {
		return ids
	}
	if cmd.Flags().Lookup("ids") != nil && cmd.Flags().Changed("ids") {
		idsFlag, err := cmd.Flags().GetString("ids")
		if err != nil {
			logging.LogSwallowedError(err)
			return ids
		}
		ids = append(ids, clipkg.ExpandCommaSeparatedIDs(idsFlag)...)
	}
	return ids
}
