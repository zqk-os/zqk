package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewServeCommandBuilder creates a new serve command
func NewServeCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("serve")
	builder.WithShort("Serve private HTTP API for agent_feed (IDE-optional)")
	help := clipkg.DynamicHelpBuilder("Serve private HTTP API for agent_feed (IDE-optional)")
	help.WithDescriptionLines("Starts a node-local HTTP listener for steer / ack / pending against the same")
	help.WithDescriptionLines("agent_feed contract as CLI and MCP. Default bind is loopback. Set --token for")
	help.WithDescriptionLines("Authorization: Bearer auth (recommended outside pure localhost).")
	help.AddExample("Private loopback feed API", "%s feed serve --listen 127.0.0.1:8787")
	help.AddExample("Require bearer token", "%s feed serve --listen 127.0.0.1:8787 --token \"$FEED_TOKEN\"")
	help.ExcludeFlag("columns")
	help.ExcludeFlag("ignore-scheduler-down")
	help.ExcludeFlag("format")
	help.ExcludeFlag("output")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.NoArgs)
	builder.AddStringFlag("listen", "", "127.0.0.1:8787", "host:port to bind (prefer loopback for private API)")
	builder.AddStringFlag("token", "", "", "Optional bearer token required on feed routes (health stays open)")
	builder.AddStringFlag("alert-rules-file", "", "", "Optional path to alert rules JSON/YAML file (overrides ZQK_BRIDGE_ALERT_RULES_FILE)")
	builder.WithCommonFlagsExcluding(cli.AddCommonFlagsExcluding, []string{"columns", "ignore-scheduler-down", "format", "output"})
	cmd := builder.Build()
	return cmd
}
