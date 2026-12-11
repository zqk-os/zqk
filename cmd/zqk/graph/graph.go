package graph

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
)

// NewGraphCmd creates a new graph command group
func NewGraphCmd() *cobra.Command {
	helpBuilder := cli.DynamicHelpBuilder(
		"Graph-based operations and reasoning",
		"Advanced operations leveraging the graph backend for relationship discovery and reasoning.",
		"",
		"On the default file backend, use filter queries (--language filter) or 'zqk query' (ZPARQL).",
		"Raw Cypher queries require an external graph backend.",
	).
		AddExample("Run a filter query on the default file backend", "%s graph query --language filter \"status=planned\"").
		AddExample("Run a Cypher query (requires external graph backend)", "%s graph query \"MATCH (n:BacklogItem) RETURN n LIMIT 5\"").
		AddSection("Capabilities",
			"• filter queries (default file backend)\n"+
				"• raw Cypher queries (external graph backend)\n"+
				"• relationship discovery\n"+
				"• impact analysis",
		)

	graphCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewGraphCommandBuilder(), &cobra.Command{
		Use:   "graph",
		Short: "Graph operations and reasoning",
	})

	// Apply help builder to command
	helpBuilder.ApplyToCommand(graphCmd)

	// Add subcommands
	graphCmd.AddCommand(NewQueryCmd())
	graphCmd.AddCommand(NewDiscoverCmd())
	graphCmd.AddCommand(NewExportCmd())

	return graphCmd
}
