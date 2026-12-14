package feed

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	bridgeCmdName          = "bridge"
	bridgeStatusCmdName    = "status"
	bridgeDLQListCmdName   = "dlq-list"
	bridgeDLQReplayCmdName = "dlq-replay"

	bridgeFlagDLQPath = "dlq-path"
	bridgeFlagChannel = "channel"
	bridgeFlagLimit   = "limit"
	bridgeFlagDryRun  = "dry-run"

	bridgeStatusHealthy  = "healthy"
	bridgeStatusDegraded = "degraded"
)

type bridgeHelpExample struct {
	comment string
	command string
}

var (
	bridgeExcludeFlags           = []string{"columns", "ignore-scheduler-down"}
	bridgeParentExcludeFlags     = []string{"format", "output", "verbose", "quiet", "timeout", "columns"}
	bridgeEgressRegistryProvider = bridge.DefaultEgressRegistry
)

// NewBridgeCmd creates the zqk feed bridge operator command group (status / dlq-list / dlq-replay).
func NewBridgeCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder(bridgeCmdName)
	builder.WithShort("Inspect omnichannel bridge health and manage egress dead-letter queues")
	help := clipkg.DynamicHelpBuilder("Inspect omnichannel bridge health and manage egress dead-letter queues")
	help.WithDescriptionLines("Operator diagnostics and atomic dead-letter queue (DLQ) inspection/replay for the agent_feed omnichannel bridge.")
	help.AddExample("Inspect registered ingress/egress adapters and DLQ health", "%s feed bridge status -f json")
	help.AddExample("List dead-lettered bridge messages for Slack", "%s feed bridge dlq-list --channel slack --limit 20 -f json")
	help.AddExample("Preview DLQ replay without mutating disk", "%s feed bridge dlq-replay --dry-run -f json")
	for _, f := range bridgeParentExcludeFlags {
		help.ExcludeFlag(f)
	}
	builder.WithHelpBuilder(help)
	builder.WithCommonFlags(false, nil)

	cmd := builder.Build()
	cmd.AddCommand(NewBridgeStatusCmd())
	cmd.AddCommand(NewBridgeDLQListCmd())
	cmd.AddCommand(NewBridgeDLQReplayCmd())
	return cmd
}

func newBridgeLeafBuilder(name, short, description string, examples []bridgeHelpExample) *clipkg.CommandBuilder {
	builder := clipkg.NewCommandBuilder(name)
	builder.WithShort(short)
	help := clipkg.DynamicHelpBuilder(short)
	help.WithDescriptionLines(description)
	for _, ex := range examples {
		help.AddExample(ex.comment, ex.command)
	}
	for _, f := range bridgeExcludeFlags {
		help.ExcludeFlag(f)
	}
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.NoArgs)
	builder.AddStringFlag(bridgeFlagDLQPath, "", "", "Override path to egress dead-letter queue JSONL file")
	builder.WithCommonFlagsExcluding(cli.AddCommonFlagsExcluding, bridgeExcludeFlags)
	return builder
}

// NewBridgeStatusCmd creates zqk feed bridge status.
func NewBridgeStatusCmd() *cobra.Command {
	builder := newBridgeLeafBuilder(
		bridgeStatusCmdName,
		"Show registered ingress/egress bridge adapters and DLQ health",
		"Inspects registered ingress and egress bridge adapters plus dead-letter queue counts with all credentials redacted.",
		[]bridgeHelpExample{
			{comment: "Check bridge health as JSON", command: "%s feed bridge status -f json"},
			{comment: "Check bridge health with custom DLQ path", command: "%s feed bridge status --dlq-path /path/to/egress_dlq.jsonl -f table"},
		},
	)
	cmd := builder.Build()
	cmd.RunE = runFeedBridgeStatus
	return cmd
}

// NewBridgeDLQListCmd creates zqk feed bridge dlq-list.
func NewBridgeDLQListCmd() *cobra.Command {
	builder := newBridgeLeafBuilder(
		bridgeDLQListCmdName,
		"List dead-lettered egress bridge messages with redacted credentials",
		"Reads egress dead-letter entries, optionally filters by channel and limit, and renders redacted JSON or table output.",
		[]bridgeHelpExample{
			{comment: "List up to 10 dead-letter entries as JSON", command: "%s feed bridge dlq-list --limit 10 -f json"},
			{comment: "Filter dead-letter entries by channel", command: "%s feed bridge dlq-list --channel slack -f table"},
		},
	)
	builder.AddStringFlag(bridgeFlagChannel, "c", "", "Filter dead-letter entries by channel (slack, teams, telegram, signal, generic)")
	builder.AddIntFlag(bridgeFlagLimit, "n", 0, "Maximum number of dead-letter entries to return (0 = all)")
	cmd := builder.Build()
	cmd.RunE = runFeedBridgeDLQList
	return cmd
}

// NewBridgeDLQReplayCmd creates zqk feed bridge dlq-replay.
func NewBridgeDLQReplayCmd() *cobra.Command {
	builder := newBridgeLeafBuilder(
		bridgeDLQReplayCmdName,
		"Atomically replay dead-lettered egress bridge messages",
		"Replays dead-lettered messages through the EgressRegistry and atomically rewrites remaining entries via durable file replacement.",
		[]bridgeHelpExample{
			{comment: "Dry-run replay preview", command: "%s feed bridge dlq-replay --dry-run -f json"},
			{comment: "Replay Slack dead-letter messages", command: "%s feed bridge dlq-replay --channel slack -f json"},
		},
	)
	builder.AddStringFlag(bridgeFlagChannel, "c", "", "Replay only dead-letter entries matching channel")
	builder.AddBoolFlag(bridgeFlagDryRun, "", false, "Preview replay counts without dispatching or mutating the DLQ file")
	cmd := builder.Build()
	cmd.RunE = runFeedBridgeDLQReplay
	return cmd
}

func withBridgeDLQ(fn func(cmd *cobra.Command, proc *cli.Processor, dlqPath string, flags *clipkg.FlagBag) error) func(*cobra.Command, []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		dlqOverride := flags.String(cmd, bridgeFlagDLQPath)
		if err := flags.Err(); err != nil {
			return err
		}
		dlqPath, err := bridge.ResolveDLQPath(root, dlqOverride)
		if err != nil {
			return err
		}
		return fn(cmd, proc, dlqPath, flags)
	})
}

func runFeedBridgeStatus(cmd *cobra.Command, args []string) error {
	return withBridgeDLQ(func(cmd *cobra.Command, _ *cli.Processor, dlqPath string, _ *clipkg.FlagBag) error {
		st := bridge.InspectBridgeStatus(dlqPath, bridgeEgressRegistryProvider())
		state := bridgeStatusHealthy
		if !st.Healthy {
			state = bridgeStatusDegraded
		}
		out := map[string]any{
			objects.FieldKeyStatus: state,
			"healthy":              st.Healthy,
			"ingress_channels":     st.IngressChannels,
			"egress_channels":      st.EgressChannels,
			"dlq_path":             st.DLQPath,
			"dlq_exists":           st.DLQExists,
			"dlq_count":            st.DLQCount,
			"dlq_by_channel":       st.DLQByChannel,
			"credentials_redacted": st.CredentialsRedacted,
		}
		if st.DLQError != "" {
			out["dlq_error"] = st.DLQError
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func runFeedBridgeDLQList(cmd *cobra.Command, args []string) error {
	return withBridgeDLQ(func(cmd *cobra.Command, _ *cli.Processor, dlqPath string, flags *clipkg.FlagBag) error {
		channel := flags.String(cmd, bridgeFlagChannel)
		limit := flags.Int(cmd, bridgeFlagLimit)
		if err := flags.Err(); err != nil {
			return err
		}
		if limit < 0 {
			return errfmt.Errorf("invalid --limit %d: must be >= 0", limit)
		}

		entries, err := bridge.ReadDLQ(dlqPath)
		if err != nil {
			return errfmt.Newf("feed bridge dlq-list").Wrap(err)
		}
		filtered := bridge.FilterDLQEntries(entries, bridge.Channel(channel), limit)
		redacted := bridge.RedactDeadLetterEntries(filtered)

		out := map[string]any{
			"dlq_path":             dlqPath,
			"total":                len(entries),
			"returned":             len(redacted),
			"credentials_redacted": true,
			"entries":              redacted,
		}
		if ch := strings.ToLower(strings.TrimSpace(channel)); ch != "" {
			out["channel"] = ch
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func runFeedBridgeDLQReplay(cmd *cobra.Command, args []string) error {
	return withBridgeDLQ(func(cmd *cobra.Command, proc *cli.Processor, dlqPath string, flags *clipkg.FlagBag) error {
		channel := flags.String(cmd, bridgeFlagChannel)
		dryRun := flags.Bool(cmd, bridgeFlagDryRun)
		if err := flags.Err(); err != nil {
			return err
		}

		res, err := bridge.ReplayDLQ(proc.OperationContext(), bridge.DLQReplayOptions{
			DLQPath:  dlqPath,
			Channel:  bridge.Channel(channel),
			DryRun:   dryRun,
			Registry: bridgeEgressRegistryProvider(),
		})
		if err != nil {
			return errfmt.Newf("feed bridge dlq-replay").Wrap(err)
		}

		out := map[string]any{
			"dlq_path":             res.DLQPath,
			"dry_run":              res.DryRun,
			"total":                res.Total,
			"replayed":             res.Replayed,
			"failed":               res.Failed,
			"remaining":            res.Remaining,
			"credentials_redacted": true,
		}
		if res.Channel != "" {
			out["channel"] = res.Channel
		}
		if len(res.Errors) > 0 {
			out["errors"] = res.Errors
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}
