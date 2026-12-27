package steer

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vector"
)

// NewSteerCmd creates the 'zqk steer' command group.
func NewSteerCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSteerCommandBuilder(), &cobra.Command{
		RunE: runSteer,
	})

	cmd.AddCommand(NewStatusCmd())
	cmd.AddCommand(NewHistoryCmd())
	cmd.AddCommand(NewResetCmd())
	return cmd
}

// NewResetCmd creates the 'zqk steer reset' subcommand.
func NewResetCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSteerResetCommandBuilder(), &cobra.Command{
		RunE: runSteerReset,
	})
}

func newSteerMetabolizer(projectRoot string, loadRegistry bool) *steerpkg.Metabolizer {
	bus := events.GetDefaultBus()
	reg := vector.NewRegistry(projectRoot, bus)
	if loadRegistry {
		if err := reg.Load(); err != nil && !fileutil.IsNotExist(err) {
			reg = vector.NewRegistry(projectRoot, bus)
		}
	}
	return steerpkg.NewMetabolizer(projectRoot, reg, bus)
}

func writeSteerStructured(cmd *cobra.Command, format string, payload any) (bool, error) {
	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return true, err
		}
		_, err = fmt.Fprintln(out, string(data))
		return true, err
	case "yaml", "yml":
		data, err := yaml.Marshal(payload)
		if err != nil {
			return true, err
		}
		_, err = fmt.Fprint(out, string(data))
		return true, err
	default:
		return false, nil
	}
}

func runSteer(cmd *cobra.Command, args []string) error {
	opts, err := parseSteerOptions(cmd, args)
	if err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	if !opts.hasIntent {
		metabolizer := newSteerMetabolizer(projectRoot, true)
		return renderActiveSteeringState(cmd, metabolizer, opts.format)
	}

	if opts.dryRun {
		return runSteerDryRun(cmd, projectRoot, opts)
	}

	metabolizer := newSteerMetabolizer(projectRoot, true)
	return runSteerLive(cmd, projectRoot, metabolizer, opts)
}

func renderActiveSteeringState(cmd *cobra.Command, metabolizer *steerpkg.Metabolizer, format string) error {
	out := cmd.OutOrStdout()
	st, err := metabolizer.LoadState()
	if err != nil || st == nil || len(st.ActiveOffsets) == 0 {
		fmt.Fprintln(out, "No active steering offsets currently applied.")
		fmt.Fprintf(out, "Usage: %s\n", paths.CLIUsage("steer", "<natural language intent>"))
		logging.LogSwallowedError(err)
		return nil
	}

	if handled, err := writeSteerStructured(cmd, format, st); handled {
		return err
	}

	fmt.Fprintln(out, "Active Steering State:")
	if st.LastIntent != "" {
		fmt.Fprintf(out, "  Last Intent: %q (applied %s)\n", st.LastIntent, st.LastAppliedAt.UTC().Format("2006-01-02 15:04:05 UTC"))
	}
	fmt.Fprintln(out, "  Active Offsets:")
	offsetKeys := make([]string, 0, len(st.ActiveOffsets))
	for k := range st.ActiveOffsets {
		offsetKeys = append(offsetKeys, k)
	}
	slices.Sort(offsetKeys)
	for _, k := range offsetKeys {
		fmt.Fprintf(out, "    • %s: %+.2f\n", k, st.ActiveOffsets[k])
	}
	return nil
}

func runSteerDryRun(cmd *cobra.Command, projectRoot string, opts steerOptions) error {
	parsed := steerpkg.ParseIntent(opts.intentText)
	route, err := buildFeedRoutePreview(projectRoot, opts)
	if err != nil {
		return err
	}

	res := SteerExecutionResult{
		DryRun:    true,
		Intent:    parsed,
		FeedRoute: route,
		Receipt: SteerAuditReceipt{
			RecordedAt: time.Now().UTC().Format(time.RFC3339),
			AuditMode:  "dry_run_preview",
			Mutated:    false,
		},
	}

	if handled, err := writeSteerStructured(cmd, opts.format, res); handled {
		return err
	}
	renderSteerDryRunText(cmd, res)
	return nil
}

func runSteerLive(cmd *cobra.Command, projectRoot string, metabolizer *steerpkg.Metabolizer, opts steerOptions) error {
	routePreview, err := buildFeedRoutePreview(projectRoot, opts)
	if err != nil {
		return err
	}
	if !routePreview.FeedEnabled && opts.toAgentID != "" {
		return fmt.Errorf("cannot route directed steering to %q: agent chat feed is disabled (delivery_mode=%s)", opts.toAgentID, routePreview.DeliveryMode)
	}

	outcome, err := metabolizer.Metabolize(cmd.Context(), opts.intentText)
	if err != nil {
		return fmt.Errorf("applying steering: %w", err)
	}

	route, persisted, err := executeFeedSteerAndWake(cmd.Context(), projectRoot, opts, outcome.Intent, routePreview)
	if err != nil {
		return err
	}

	appliedAt := outcome.AppliedAt
	receipt := SteerAuditReceipt{
		ReceiptID:  persisted.ReceiptID,
		RecordedAt: appliedAt.UTC().Format(time.RFC3339),
		AuditMode:  "vector_only",
		Mutated:    true,
	}
	if receipt.ReceiptID == "" {
		receipt.ReceiptID = fmt.Sprintf("STEER-%d", appliedAt.UTC().UnixNano())
	}
	if route.EventID != "" {
		receipt.AuditMode = "feed_and_vector"
		receipt.EventID = route.EventID
		receipt.EventPath = route.EventPath
	}
	if !persisted.Timestamp.IsZero() {
		receipt.RecordedAt = persisted.Timestamp.UTC().Format(time.RFC3339)
	}

	res := SteerExecutionResult{
		DryRun:           false,
		Intent:           outcome.Intent,
		Adjustments:      outcome.Adjustments,
		SchedulerWeights: outcome.SchedulerWeights,
		AppliedAt:        &appliedAt,
		IsReset:          outcome.IsReset,
		FeedRoute:        route,
		Receipt:          receipt,
	}

	if handled, err := writeSteerStructured(cmd, opts.format, res); handled {
		return err
	}
	renderSteerLiveText(cmd, res)
	return nil
}

func runSteerReset(cmd *cobra.Command, _ []string) error {
	projectRoot := paths.ResolveProjectRoot(".")
	metabolizer := newSteerMetabolizer(projectRoot, false)

	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return fmt.Errorf("reading --format flag: %w", err)
	}

	outcome, err := metabolizer.Reset(cmd.Context())
	if err != nil {
		return fmt.Errorf("resetting steering offsets: %w", err)
	}

	if handled, err := writeSteerStructured(cmd, format, outcome); handled {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintln(out, strutil.GlyphSuccess+" Successfully reset all steering offsets and vector weights to kernel defaults.")
	fmt.Fprintf(out, strutil.GlyphSuccess+" Dispatched event '%s' (reset)\n", steerpkg.EventSteeringApplied)
	return nil
}
