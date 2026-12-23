package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewWatchCommandBuilder creates a new watch command
func NewWatchCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("watch")
	builder.WithShort("Watch agent feed events via MCP daemon or direct file follow and process inbox")
	help := clipkg.DynamicHelpBuilder("Watch agent feed events via MCP daemon or direct file follow and process inbox")
	help.WithDescriptionLines("Connects to a local or remote MCP daemon over TCP, subscribes to notifications/event,")
	help.WithDescriptionLines("and on action.required ticks the agent feed inbox for --agent-id.")
	help.WithDescriptionLines("With --no-daemon, follows the agent feed JSONL file directly without dialing an")
	help.WithDescriptionLines("MCP daemon (ideal for shared/mounted project directories where no daemon runs).")
	help.WithDescriptionLines("Optionally appends peer_ack lines with --auto-ack.")
	help.WithDescriptionLines("Runs until interrupted (long-lived; prefer a dedicated terminal or supervisor).")
	help.WithDescriptionLines("For container-to-host or remote mTLS daemons, pass --tcp (or ZQK_MCP_TCP)")
	help.WithDescriptionLines("together with --tls-cert, --tls-key, and --tls-ca (or ZQK_MCP_TLS_CERT,")
	help.WithDescriptionLines("ZQK_MCP_TLS_KEY, ZQK_MCP_TLS_CA); the daemon authenticates the client")
	help.WithDescriptionLines("certificate without requiring a local loopback daemon token file.")
	help.AddExample("Watch operator seat inbox", "%s feed watch --agent-id peer-tpm-01 --persona-ref PER-DEFAULT-OPERATOR")
	help.AddExample("Watch and auto-ack", "%s feed watch --agent-id peer-tpm-01 --auto-ack")
	help.AddExample("Watch and auto-ack directly from feed JSONL without an MCP daemon", "%s feed watch --no-daemon --agent-id peer-tpm-01 --auto-ack")
	help.AddExample("Container-to-host remote mTLS watch (or export ZQK_MCP_TCP and ZQK_MCP_TLS_*)", "%s feed watch --tcp host.docker.internal:8443 --tls-cert /certs/client.crt --tls-key /certs/client.key --tls-ca /certs/ca.crt --agent-id remote-worker-01")
	help.ExcludeFlag("columns")
	help.ExcludeFlag("ignore-scheduler-down")
	help.ExcludeFlag("format")
	help.ExcludeFlag("output")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.NoArgs)
	builder.AddStringFlag("tcp", "", "127.0.0.1:8443", "MCP daemon TCP address (env: ZQK_MCP_TCP)")
	builder.AddStringFlag("tls-cert", "", "", "Path to client TLS certificate PEM file for mTLS (env: ZQK_MCP_TLS_CERT)")
	builder.AddStringFlag("tls-key", "", "", "Path to client TLS private key PEM file for mTLS (env: ZQK_MCP_TLS_KEY)")
	builder.AddStringFlag("tls-ca", "", "", "Path to CA certificate PEM file for verifying the MCP daemon (env: ZQK_MCP_TLS_CA)")
	builder.AddStringFlag("agent-id", "", "", "Swarm seat id whose inbox to process")
	builder.AddStringFlag("persona-ref", "", "PER-DEFAULT-OPERATOR", "Kernel persona id (PER-*) used when auto-acking")
	builder.AddBoolFlag("auto-ack", "", false, "Automatically peer-ack unacked inbox events")
	builder.AddBoolFlag("no-daemon", "", false, "Follow the agent feed JSONL file directly without connecting to an MCP daemon")
	builder.WithCommonFlagsExcluding(cli.AddCommonFlagsExcluding, []string{"columns", "ignore-scheduler-down", "format", "output"})
	cmd := builder.Build()
	return cmd
}
