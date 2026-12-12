package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewJoinCommandBuilder creates a new join command
func NewJoinCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("join <peer-url>")
	builder.WithShort("Join a node or agent into an existing federation or mesh network")
	help := clipkg.DynamicHelpBuilder("Join a node or agent into an existing federation or mesh network")
	help.WithDescriptionLines(
		"Connect and register the local node or agent workspace into an existing",
		"federated swarm or distributed mesh network using the target peer's MCP URL.",
	)
	help.AddExample("Join a peer kernel by URL", "%s join http://peer-1.mesh/mcp --alias peer-1")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.ExactArgs(1))
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	return cmd
}
