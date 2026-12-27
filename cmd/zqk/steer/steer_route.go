package steer

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// steerOptions holds parsed and validated flags and intent for zqk steer.
type steerOptions struct {
	intentText string
	hasIntent  bool
	dryRun     bool
	format     string
	agentID    string
	toAgentID  string
	noWake     bool
}

// SteerFeedRoute describes the resolved or executed agent-feed steering route.
type SteerFeedRoute struct {
	FeedEnabled         bool   `json:"feed_enabled" yaml:"feed_enabled"`
	DeliveryMode        string `json:"delivery_mode" yaml:"delivery_mode"`
	FeedID              string `json:"feed_id,omitempty" yaml:"feed_id,omitempty"`
	EventPath           string `json:"event_path,omitempty" yaml:"event_path,omitempty"`
	EventType           string `json:"event_type" yaml:"event_type"`
	Sender              string `json:"sender" yaml:"sender"`
	AgentID             string `json:"agent_id" yaml:"agent_id"`
	ToAgentID           string `json:"to_agent_id,omitempty" yaml:"to_agent_id,omitempty"`
	TargetKind          string `json:"target_kind" yaml:"target_kind"`
	Message             string `json:"message" yaml:"message"`
	WillAppend          bool   `json:"will_append" yaml:"will_append"`
	WillWake            bool   `json:"will_wake" yaml:"will_wake"`
	EventID             string `json:"event_id,omitempty" yaml:"event_id,omitempty"`
	WakeAttempted       bool   `json:"wake_attempted,omitempty" yaml:"wake_attempted,omitempty"`
	WakeTransport       string `json:"wake_transport,omitempty" yaml:"wake_transport,omitempty"`
	WakeDeliveryReceipt bool   `json:"wake_delivery_receipt,omitempty" yaml:"wake_delivery_receipt,omitempty"`
	WakeLive            bool   `json:"wake_live,omitempty" yaml:"wake_live,omitempty"`
}

// SteerAuditReceipt records auditable provenance for a steering preview or execution.
type SteerAuditReceipt struct {
	ReceiptID  string `json:"receipt_id,omitempty" yaml:"receipt_id,omitempty"`
	RecordedAt string `json:"recorded_at" yaml:"recorded_at"`
	AuditMode  string `json:"audit_mode" yaml:"audit_mode"`
	Mutated    bool   `json:"mutated" yaml:"mutated"`
	EventID    string `json:"event_id,omitempty" yaml:"event_id,omitempty"`
	EventPath  string `json:"event_path,omitempty" yaml:"event_path,omitempty"`
}

// SteerExecutionResult is the unified structured output for both dry-run and live steering.
type SteerExecutionResult struct {
	DryRun           bool                          `json:"dry_run" yaml:"dry_run"`
	Intent           steerpkg.SteeringIntent       `json:"intent" yaml:"intent"`
	Adjustments      []steerpkg.SteeringAdjustment `json:"adjustments,omitempty" yaml:"adjustments,omitempty"`
	SchedulerWeights map[string]float64            `json:"scheduler_weights,omitempty" yaml:"scheduler_weights,omitempty"`
	AppliedAt        *time.Time                    `json:"applied_at,omitempty" yaml:"applied_at,omitempty"`
	IsReset          bool                          `json:"is_reset,omitempty" yaml:"is_reset,omitempty"`
	FeedRoute        SteerFeedRoute                `json:"feed_route" yaml:"feed_route"`
	Receipt          SteerAuditReceipt             `json:"receipt" yaml:"receipt"`
}

func parseSteerOptions(cmd *cobra.Command, args []string) (steerOptions, error) {
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return steerOptions{}, fmt.Errorf("reading --dry-run flag: %w", err)
	}
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return steerOptions{}, fmt.Errorf("reading --format flag: %w", err)
	}
	agentID, err := cmd.Flags().GetString("agent-id")
	if err != nil {
		return steerOptions{}, fmt.Errorf("reading --agent-id flag: %w", err)
	}
	toAgentID, err := cmd.Flags().GetString("to-agent-id")
	if err != nil {
		return steerOptions{}, fmt.Errorf("reading --to-agent-id flag: %w", err)
	}
	noWake, err := cmd.Flags().GetBool("no-wake")
	if err != nil {
		return steerOptions{}, fmt.Errorf("reading --no-wake flag: %w", err)
	}

	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		agentID = "human"
	}
	if err := agentfeed.ValidateCallerAgentID(agentID); err != nil {
		return steerOptions{}, err
	}

	if cmd.Flags().Changed("to-agent-id") {
		if err := validateTargetAgentID(toAgentID); err != nil {
			return steerOptions{}, err
		}
	}
	toAgentID = strings.TrimSpace(toAgentID)

	intentText, hasIntent, err := resolveSteerIntent(cmd, args)
	if err != nil {
		return steerOptions{}, err
	}
	if !hasIntent && toAgentID != "" {
		return steerOptions{}, fmt.Errorf("steering intent is required when --to-agent-id is set. Usage: %s", paths.CLIUsage("steer", "<natural language intent>"))
	}

	return steerOptions{
		intentText: intentText,
		hasIntent:  hasIntent,
		dryRun:     dryRun,
		format:     format,
		agentID:    agentID,
		toAgentID:  toAgentID,
		noWake:     noWake,
	}, nil
}

func validateTargetAgentID(toAgentID string) error {
	trimmed := strings.TrimSpace(toAgentID)
	if trimmed == "" {
		return fmt.Errorf("invalid --to-agent-id: target agent ID cannot be blank")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") || strings.Contains(trimmed, "..") || strings.Contains(trimmed, "/") || strings.Contains(trimmed, `\`) {
		return fmt.Errorf("invalid --to-agent-id %q: whitespace, newlines, and path separators are prohibited", trimmed)
	}
	if strings.EqualFold(trimmed, agentfeed.FeedKernelAgentID) {
		return fmt.Errorf("invalid --to-agent-id %q: reserved kernel identity cannot be targeted", trimmed)
	}
	return nil
}

func resolveSteerIntent(cmd *cobra.Command, args []string) (string, bool, error) {
	msgFlag, err := cmd.Flags().GetString("message")
	if err != nil {
		return "", false, fmt.Errorf("reading --message flag: %w", err)
	}
	msgChanged := cmd.Flags().Changed("message")
	posText := strings.TrimSpace(strings.Join(args, " "))
	flagText := strings.TrimSpace(msgFlag)

	if len(args) > 0 && msgChanged {
		return "", false, fmt.Errorf("specify steering intent via positional arguments or --message, not both")
	}
	if msgChanged {
		if flagText == "" {
			return "", false, fmt.Errorf("steering intent cannot be blank. Usage: %s", paths.CLIUsage("steer", "<natural language intent>"))
		}
		return flagText, true, nil
	}
	if len(args) > 0 {
		if posText == "" {
			return "", false, fmt.Errorf("steering intent cannot be blank. Usage: %s", paths.CLIUsage("steer", "<natural language intent>"))
		}
		return posText, true, nil
	}
	return "", false, nil
}

func buildFeedRoutePreview(projectRoot string, opts steerOptions) (SteerFeedRoute, error) {
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return SteerFeedRoute{}, fmt.Errorf("reading agent chat channel config: %w", err)
	}

	mode := strings.TrimSpace(cfg.DeliveryMode)
	if mode == "" {
		mode = datacell.DeliveryModeOff
	}
	feedActive := cfg.Enabled && mode != datacell.DeliveryModeOff

	targetKind := "broadcast"
	if opts.toAgentID != "" {
		targetKind = agentfeed.SeatKindForAgentIn(projectRoot, opts.toAgentID)
	}

	return SteerFeedRoute{
		FeedEnabled:  feedActive,
		DeliveryMode: mode,
		FeedID:       cfg.FeedID,
		EventPath:    datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg),
		EventType:    agentfeed.FeedEventTypeSteering,
		Sender:       agentfeed.FeedSenderHumanSteer,
		AgentID:      opts.agentID,
		ToAgentID:    opts.toAgentID,
		TargetKind:   targetKind,
		Message:      opts.intentText,
		WillAppend:   feedActive,
		WillWake:     feedActive && !opts.noWake && agentfeed.ShouldWakePeer(mode),
	}, nil
}

func executeFeedSteerAndWake(
	ctx context.Context,
	projectRoot string,
	opts steerOptions,
	intent steerpkg.SteeringIntent,
	route SteerFeedRoute,
) (SteerFeedRoute, steerpkg.SteeringReceipt, error) {
	if !route.FeedEnabled {
		if opts.toAgentID != "" {
			return route, steerpkg.SteeringReceipt{}, fmt.Errorf("cannot route directed steering to %q: agent chat feed is disabled (delivery_mode=%s)", opts.toAgentID, route.DeliveryMode)
		}
		receipt, err := steerpkg.RecordAuditReceipt(projectRoot, steerpkg.SteeringReceipt{
			Intent:         opts.intentText,
			RouteMode:      steerpkg.RouteModeSteer,
			AgentID:        opts.agentID,
			ToAgentID:      opts.toAgentID,
			FeedEventType:  agentfeed.FeedEventTypeSteering,
			FeedSkipReason: "agent chat feed inactive",
		})
		return route, receipt, err
	}

	receipt, err := steerpkg.RouteToFeed(projectRoot, steerpkg.FeedRouteOptions{
		Intent:      opts.intentText,
		RouteMode:   steerpkg.RouteModeSteer,
		AgentID:     opts.agentID,
		ToAgentID:   opts.toAgentID,
		RequireFeed: opts.toAgentID != "",
	})
	if err != nil {
		return route, steerpkg.SteeringReceipt{}, err
	}

	route.EventID = receipt.FeedEventID
	route.EventPath = receipt.FeedEventPath
	route.FeedID = receipt.FeedID
	route.WillAppend = receipt.FeedRouted

	if receipt.FeedRouted && !opts.noWake && agentfeed.ShouldWakePeer(route.DeliveryMode) {
		wake := agentfeed.WakePeerOpts(ctx, agentfeed.WakePeerOptions{
			ProjectRoot:  projectRoot,
			Message:      opts.intentText,
			InReplyTo:    receipt.FeedEventID,
			FromAgentID:  opts.agentID,
			DeliveryMode: route.DeliveryMode,
			ToAgentID:    opts.toAgentID,
		})
		route.WakeAttempted = wake.Attempted
		route.WakeTransport = wake.Transport
		route.WakeDeliveryReceipt = wake.DeliveryReceipt
		route.WakeLive = wake.Live
	}

	_ = intent // intensity/direction already stamped via metabolizer outcome
	return route, receipt, nil
}

func renderSteerDryRunText(cmd *cobra.Command, res SteerExecutionResult) {
	out := cmd.OutOrStdout()
	targetLabel := res.FeedRoute.ToAgentID
	if targetLabel == "" {
		targetLabel = "broadcast"
	}
	channel := res.FeedRoute.FeedID
	if channel == "" {
		channel = res.FeedRoute.EventPath
	}

	fmt.Fprintf(out, "🔍 [Dry Run] Parsed Steering Intent: %q\n", res.Intent.RawText)
	fmt.Fprintf(out, "  Intensity:     %.1fx\n", res.Intent.Intensity)
	fmt.Fprintf(out, "  Direction:     %s\n", res.Intent.Direction)
	fmt.Fprintf(out, "  Dimensions:    %v\n", res.Intent.Dimensions)
	fmt.Fprintf(out, "  Targets:       %v\n", res.Intent.TargetVectorIDs)
	fmt.Fprintln(out, "  Intended Feed Event:")
	fmt.Fprintf(out, "    agent_id:  %s\n", res.FeedRoute.AgentID)
	fmt.Fprintf(out, "    message:   %s\n", res.FeedRoute.Message)
	fmt.Fprintf(out, "    channel:   %s\n", channel)
	fmt.Fprintf(out, "    to:        %s (%s)\n", targetLabel, res.FeedRoute.TargetKind)
	fmt.Fprintf(out, "    append=%v wake=%v mode=%s\n", res.FeedRoute.WillAppend, res.FeedRoute.WillWake, res.FeedRoute.DeliveryMode)
	fmt.Fprintf(out, "  Audit Preview: mode=%s mutated=%v\n", res.Receipt.AuditMode, res.Receipt.Mutated)
	fmt.Fprintln(out, "  No files or chat streams were mutated.")
}

func renderSteerLiveText(cmd *cobra.Command, res SteerExecutionResult) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "🎯 Steering Applied: %q\n", res.Intent.RawText)
	fmt.Fprintf(out, "  Intensity: %.1fx | Direction: %s\n", res.Intent.Intensity, res.Intent.Direction)
	if len(res.Adjustments) > 0 {
		fmt.Fprintln(out, "  Adjusted Vectors:")
		for _, adj := range res.Adjustments {
			fmt.Fprintf(out, "    • %s (%s): weight %.2f -> %.2f (%+.2f), rank %d -> %d\n",
				adj.VectorID, adj.Dimension, adj.OldWeight, adj.NewWeight, adj.WeightDelta, adj.OldRank, adj.NewRank)
		}
	}
	if len(res.SchedulerWeights) > 0 {
		fmt.Fprintln(out, "  Scheduler Queue Weights:")
		weightKeys := make([]string, 0, len(res.SchedulerWeights))
		for k := range res.SchedulerWeights {
			weightKeys = append(weightKeys, k)
		}
		slices.Sort(weightKeys)
		for _, k := range weightKeys {
			fmt.Fprintf(out, "    • %s: %.2f\n", k, res.SchedulerWeights[k])
		}
	}
	if res.FeedRoute.EventID != "" {
		fmt.Fprintf(out, "  Feed Receipt: event_id=%s mode=%s wake_attempted=%v\n",
			res.FeedRoute.EventID, res.FeedRoute.DeliveryMode, res.FeedRoute.WakeAttempted)
	}
	fmt.Fprintf(out, "  Audit Receipt: id=%s mode=%s recorded_at=%s\n",
		res.Receipt.ReceiptID, res.Receipt.AuditMode, res.Receipt.RecordedAt)
	fmt.Fprintf(out, strutil.GlyphSuccess+" Dispatched event '%s'\n", steerpkg.EventSteeringApplied)
}
