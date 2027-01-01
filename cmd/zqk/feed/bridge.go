package feed

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	bridgeCmdName           = "bridge"
	bridgeStatusCmdName     = "status"
	bridgeDLQListCmdName    = "dlq-list"
	bridgeDLQReplayCmdName  = "dlq-replay"
	bridgeCommandsCmdName   = "commands"
	bridgeMetricsCmdName    = "metrics"
	bridgeRulesCmdName      = "rules"
	bridgeNotifyTestCmdName = "notify-test"

	bridgeFlagDLQPath       = "dlq-path"
	bridgeFlagChannel       = "channel"
	bridgeFlagLimit         = "limit"
	bridgeFlagDryRun        = "dry-run"
	bridgeFlagReceiptsFile  = "receipts-file"
	bridgeFlagReceiptsLimit = "receipts-limit"

	bridgeMaxReceiptsLimit    = 200
	bridgeMetricsErrPrefix    = "feed bridge metrics"
	errFmtBridgeReceiptsLimit = "invalid --%s %d: must be between 0 and %d"

	bridgeFieldReceiptsFile        = "receipts_file"
	bridgeFieldReceiptsExists      = "receipts_exists"
	bridgeFieldReceiptCount        = "receipt_count"
	bridgeFieldCorruptLines        = "corrupt_lines"
	bridgeFieldCredentialsRedacted = "credentials_redacted"
	bridgeFieldMetrics             = "metrics"
	bridgeFieldReceipts            = "receipts"

	bridgeStatusHealthy  = "healthy"
	bridgeStatusDegraded = "degraded"
	bridgeAuthReadOnly   = "read-only"
	bridgeAuthApprover   = "approver"

	bridgeCmdDescStatus    = "Show current swarm and bridge health status"
	bridgeCmdDescWhatsNext = "Show next recommended workflow action"
	bridgeCmdDescApprove   = "Approve a gated target (approvers only)"
	bridgeCmdDescReject    = "Reject a gated target with reason (approvers only)"
	bridgeCmdDescPause     = "Pause autonomous execution (approvers only)"
	bridgeCmdDescResume    = "Resume autonomous execution (approvers only)"
	bridgeCmdDescHelp      = "Show supported bridge slash commands"

	bridgeFieldConfiguredApproverCount = "configured_approver_count"
	bridgeFieldConfiguredOperatorCount = "configured_operator_count"
	bridgeFieldApproverGateFailClosed  = "approver_gate_fail_closed"
	bridgeFieldApproverConfigError     = "approver_config_error"
	bridgeFieldOperatorConfigError     = "operator_config_error"
)

var (
	bridgeEgressRegistryProvider = bridge.DefaultEgressRegistry
	bridgeEnvProvider            = os.Getenv
)

// NewBridgeCmd creates the zqk feed bridge operator command group (status / dlq-list / dlq-replay / test-webhook / commands / metrics / rules / notify-test).
func NewBridgeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeCommandBuilder()
	cmd.AddCommand(NewBridgeStatusCmd())
	cmd.AddCommand(NewBridgeDLQListCmd())
	cmd.AddCommand(NewBridgeDLQReplayCmd())
	cmd.AddCommand(NewBridgeTestWebhookCmd())
	cmd.AddCommand(NewBridgeCommandsCmd())
	cmd.AddCommand(NewBridgeMetricsCmd())
	cmd.AddCommand(NewBridgeRulesCmd())
	cmd.AddCommand(NewBridgeNotifyTestCmd())
	cmd.AddCommand(NewBridgeSetupCmd())
	return cmd
}

// NewBridgeMetricsCmd creates zqk feed bridge metrics.
func NewBridgeMetricsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeMetricsCommandBuilder()
	cmd.RunE = runFeedBridgeMetrics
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

// NewBridgeCommandsCmd creates zqk feed bridge commands.
func NewBridgeCommandsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeCommandsCommandBuilder()
	cmd.RunE = runFeedBridgeCommands
	return cmd
}

type bridgeCommandDescriptor struct {
	Command     string `json:"command"`
	Usage       string `json:"usage"`
	AuthLevel   string `json:"auth_level"`
	Privileged  bool   `json:"privileged"`
	Description string `json:"description"`
}

func supportedBridgeCommandDescriptors() []bridgeCommandDescriptor {
	return []bridgeCommandDescriptor{
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandStatus),
			Usage:       "/status",
			AuthLevel:   bridgeAuthReadOnly,
			Privileged:  bridge.CommandStatus.IsPrivileged(),
			Description: bridgeCmdDescStatus,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandWhatsNext),
			Usage:       "/whats-next",
			AuthLevel:   bridgeAuthReadOnly,
			Privileged:  bridge.CommandWhatsNext.IsPrivileged(),
			Description: bridgeCmdDescWhatsNext,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandApprove),
			Usage:       "/approve <id> [note...]",
			AuthLevel:   bridgeAuthApprover,
			Privileged:  bridge.CommandApprove.IsPrivileged(),
			Description: bridgeCmdDescApprove,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandReject),
			Usage:       "/reject <id> <reason...>",
			AuthLevel:   bridgeAuthApprover,
			Privileged:  bridge.CommandReject.IsPrivileged(),
			Description: bridgeCmdDescReject,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandPause),
			Usage:       "/pause [reason...]",
			AuthLevel:   bridgeAuthApprover,
			Privileged:  bridge.CommandPause.IsPrivileged(),
			Description: bridgeCmdDescPause,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandResume),
			Usage:       "/resume [note...]",
			AuthLevel:   bridgeAuthApprover,
			Privileged:  bridge.CommandResume.IsPrivileged(),
			Description: bridgeCmdDescResume,
		},
		{
			Command:     bridge.CommandPrefix + string(bridge.CommandHelp),
			Usage:       "/help",
			AuthLevel:   bridgeAuthReadOnly,
			Privileged:  bridge.CommandHelp.IsPrivileged(),
			Description: bridgeCmdDescHelp,
		},
	}
}

func runFeedBridgeCommands(cmd *cobra.Command, _ []string) error {
	getenv := bridgeEnvProvider
	if getenv == nil {
		getenv = os.Getenv
	}
	_, _, approverCount, approverErr := parseBridgeCommandSenderList(envBridgeApproverAllowlist, getenv(envBridgeApproverAllowlist))
	_, _, operatorCount, operatorErr := parseBridgeCommandSenderList(envBridgeCommandAllowlist, getenv(envBridgeCommandAllowlist))

	cmds := supportedBridgeCommandDescriptors()
	out := map[string]any{
		objects.FieldKeyStatus:             objects.ObjectStatusSuccess,
		"command_count":                    len(cmds),
		bridgeFieldConfiguredApproverCount: approverCount,
		bridgeFieldConfiguredOperatorCount: operatorCount,
		bridgeFieldApproverGateFailClosed:  approverCount == 0,
		bridgeFieldCredentialsRedacted:     true,
		"commands":                         cmds,
	}
	if approverErr != nil {
		out[bridgeFieldApproverConfigError] = bridge.RedactString(approverErr.Error())
	}
	if operatorErr != nil {
		out[bridgeFieldOperatorConfigError] = bridge.RedactString(operatorErr.Error())
	}
	return cli.FormatOutput(cmd, out)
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

func inspectBridgeStatus(dlqPath string) (bridge.BridgeStatus, string) {
	st := bridge.InspectBridgeStatus(dlqPath, bridgeEgressRegistryProvider())
	state := bridgeStatusHealthy
	if !st.Healthy {
		state = bridgeStatusDegraded
	}
	return st, state
}

func mergeUniqueBridgeChannels(groups ...[]bridge.Channel) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, group := range groups {
		for _, ch := range group {
			s := strings.ToLower(strings.TrimSpace(string(ch)))
			if s == "" {
				continue
			}
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

func buildBridgeHealthSummary(projectRoot string) (map[string]any, string) {
	dlqPath := bridge.DefaultDLQPath(projectRoot)
	st, state := inspectBridgeStatus(dlqPath)
	summary := map[string]any{
		objects.FieldKeyStatus: state,
		"healthy":              st.Healthy,
		"dlq_depth":            st.DLQCount,
		"dlq_exists":           st.DLQExists,
		"registered_channels":  mergeUniqueBridgeChannels(st.IngressChannels, st.EgressChannels),
		"credentials_redacted": st.CredentialsRedacted,
	}
	if len(st.DLQByChannel) > 0 {
		summary["dlq_by_channel"] = st.DLQByChannel
	}
	var issue string
	if st.DLQError != "" {
		redactedErr := bridge.RedactString(st.DLQError)
		summary["dlq_error"] = redactedErr
		issue = "bridge_dlq_degraded: " + redactedErr
	}
	return summary, issue
}

func runFeedBridgeStatus(cmd *cobra.Command, args []string) error {
	return withBridgeDLQ(func(cmd *cobra.Command, _ *cli.Processor, dlqPath string, _ *clipkg.FlagBag) error {
		st, state := inspectBridgeStatus(dlqPath)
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

func runFeedBridgeMetrics(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, _ *cli.Processor, root string, flags *clipkg.FlagBag) error {
		receiptsOverride := flags.String(cmd, bridgeFlagReceiptsFile)
		receiptsLimit := flags.Int(cmd, bridgeFlagReceiptsLimit)
		if err := flags.Err(); err != nil {
			return err
		}
		if receiptsLimit < 0 || receiptsLimit > bridgeMaxReceiptsLimit {
			return errfmt.Errorf(errFmtBridgeReceiptsLimit, bridgeFlagReceiptsLimit, receiptsLimit, bridgeMaxReceiptsLimit)
		}

		receiptsPath, err := bridge.ResolveReceiptsPath(root, receiptsOverride)
		if err != nil {
			return errfmt.Newf(bridgeMetricsErrPrefix).Wrap(err)
		}

		exists := fileutil.Exists(receiptsPath)
		store, err := bridge.NewDeliveryReceiptStore(bridge.DeliveryReceiptStoreConfig{
			Path: receiptsPath,
		})
		if err != nil {
			return errfmt.Newf(bridgeMetricsErrPrefix).Wrap(err)
		}

		metrics := bridge.NewBridgeMetrics()
		for _, rec := range store.Recent(0) {
			metrics.RecordOutcomeWithError(
				rec.Channel,
				rec.Status,
				time.Duration(rec.LatencyMs)*time.Millisecond,
				rec.ErrorSummary,
			)
		}
		snap := metrics.Snapshot()

		recentReceipts := []bridge.DeliveryReceipt{}
		if receiptsLimit > 0 {
			recentReceipts = store.Recent(receiptsLimit)
		}

		out := map[string]any{
			objects.FieldKeyStatus:         objects.ObjectStatusSuccess,
			bridgeFieldReceiptsFile:        receiptsPath,
			bridgeFieldReceiptsExists:      exists,
			bridgeFieldReceiptCount:        store.Count(),
			bridgeFieldCorruptLines:        store.CorruptLines(),
			bridgeFieldCredentialsRedacted: true,
			bridgeFieldMetrics:             snap,
			bridgeFieldReceipts:            recentReceipts,
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}
