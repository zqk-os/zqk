package feed

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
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

var bridgeEgressRegistryProvider = bridge.DefaultEgressRegistry

// NewBridgeCmd creates the zqk feed bridge operator command group (status / dlq-list / dlq-replay).
func NewBridgeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeCommandBuilder()
	cmd.AddCommand(NewBridgeStatusCmd())
	cmd.AddCommand(NewBridgeDLQListCmd())
	cmd.AddCommand(NewBridgeDLQReplayCmd())
	return cmd
}

// NewBridgeStatusCmd creates zqk feed bridge status.
func NewBridgeStatusCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeStatusCommandBuilder()
	cmd.RunE = runFeedBridgeStatus
	return cmd
}

// NewBridgeDLQListCmd creates zqk feed bridge dlq-list.
func NewBridgeDLQListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeDlqListCommandBuilder()
	cmd.RunE = runFeedBridgeDLQList
	return cmd
}

// NewBridgeDLQReplayCmd creates zqk feed bridge dlq-replay.
func NewBridgeDLQReplayCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeDlqReplayCommandBuilder()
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
