package steer

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	steerFormatText = "text"
	steerFormatJSON = "json"
	steerFormatYAML = "yaml"
	steerFormatYML  = "yml"

	steerTimestampDisplayLayout = "2006-01-02 15:04:05 UTC"
)

// SteerStatusReport summarizes active N-Vector steering offsets and the latest audit receipt.
type SteerStatusReport struct {
	HasActiveOffsets bool                      `json:"has_active_offsets" yaml:"has_active_offsets"`
	ActiveOffsets    map[string]float64        `json:"active_offsets" yaml:"active_offsets"`
	SchedulerWeights map[string]float64        `json:"scheduler_weights,omitempty" yaml:"scheduler_weights,omitempty"`
	LastIntent       string                    `json:"last_intent,omitempty" yaml:"last_intent,omitempty"`
	LastAppliedAt    *time.Time                `json:"last_applied_at,omitempty" yaml:"last_applied_at,omitempty"`
	AuditLogPath     string                    `json:"audit_log_path" yaml:"audit_log_path"`
	TotalReceipts    int                       `json:"total_receipts" yaml:"total_receipts"`
	LatestReceipt    *steerpkg.SteeringReceipt `json:"latest_receipt" yaml:"latest_receipt"`
}

// NewStatusCmd creates the 'zqk steer status' subcommand.
func NewStatusCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSteerStatusCommandBuilder(), &cobra.Command{
		RunE: runSteerStatus,
	})
}

func validateSteerFormat(format string, usageParts ...string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(format))
	switch normalized {
	case "", steerFormatText:
		return steerFormatText, nil
	case steerFormatJSON:
		return steerFormatJSON, nil
	case steerFormatYAML, steerFormatYML:
		return steerFormatYAML, nil
	default:
		return "", fmt.Errorf(
			"unsupported --format %q: expected text, json, or yaml. Usage: %s",
			format,
			paths.CLIUsage(usageParts...),
		)
	}
}

func runSteerStatus(cmd *cobra.Command, _ []string) error {
	rawFormat, err := cmd.Flags().GetString("format")
	if err != nil {
		return fmt.Errorf("reading --format flag: %w", err)
	}
	format, err := validateSteerFormat(rawFormat, "steer", "status", "[-f text|json|yaml]")
	if err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	report, err := buildSteerStatusReport(projectRoot)
	if err != nil {
		return err
	}

	if handled, err := writeSteerStructured(cmd, format, report); handled {
		return err
	}
	renderSteerStatusText(cmd, report)
	return nil
}

func buildSteerStatusReport(projectRoot string) (SteerStatusReport, error) {
	report := SteerStatusReport{
		ActiveOffsets: make(map[string]float64),
		AuditLogPath:  steerpkg.AuditLogPath(projectRoot),
	}

	metabolizer := newSteerMetabolizer(projectRoot, true)
	st, err := metabolizer.LoadState()
	if err != nil && !fileutil.IsNotExist(err) {
		return SteerStatusReport{}, fmt.Errorf("loading steering state: %w", err)
	}
	if st != nil {
		if len(st.ActiveOffsets) > 0 {
			report.HasActiveOffsets = true
			report.ActiveOffsets = st.ActiveOffsets
		}
		if len(st.SchedulerWeights) > 0 {
			report.SchedulerWeights = st.SchedulerWeights
		}
		report.LastIntent = st.LastIntent
		if !st.LastAppliedAt.IsZero() {
			ts := st.LastAppliedAt.UTC()
			report.LastAppliedAt = &ts
		}
	}

	receipts, err := steerpkg.ReadAuditReceipts(projectRoot)
	if err != nil {
		return SteerStatusReport{}, fmt.Errorf("reading steering audit receipts: %w", err)
	}
	report.TotalReceipts = len(receipts)
	if len(receipts) > 0 {
		latest := receipts[len(receipts)-1]
		report.LatestReceipt = &latest
	}

	return report, nil
}

func renderSteerStatusText(cmd *cobra.Command, report SteerStatusReport) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "Steering Status:")
	if !report.HasActiveOffsets {
		fmt.Fprintln(out, "  Active Offsets: (none)")
	} else {
		fmt.Fprintln(out, "  Active Offsets:")
		keys := make([]string, 0, len(report.ActiveOffsets))
		for k := range report.ActiveOffsets {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(out, "    • %s: %+.2f\n", k, report.ActiveOffsets[k])
		}
	}
	if report.LastIntent != "" {
		if report.LastAppliedAt != nil {
			fmt.Fprintf(out, "  Last Intent: %q (applied %s)\n", report.LastIntent, report.LastAppliedAt.UTC().Format(steerTimestampDisplayLayout))
		} else {
			fmt.Fprintf(out, "  Last Intent: %q\n", report.LastIntent)
		}
	}
	fmt.Fprintf(out, "  Audit Log: %s\n", report.AuditLogPath)
	fmt.Fprintf(out, "  Total Receipts: %d\n", report.TotalReceipts)
	if report.LatestReceipt == nil {
		fmt.Fprintln(out, "  Latest Receipt: (none)")
		return
	}

	r := report.LatestReceipt
	fmt.Fprintln(out, "  Latest Receipt:")
	fmt.Fprintf(out, "    Receipt ID: %s\n", r.ReceiptID)
	fmt.Fprintf(out, "    Timestamp:  %s\n", r.Timestamp.UTC().Format(time.RFC3339))
	fmt.Fprintf(out, "    Agent ID:   %q\n", r.AgentID)
	if r.ToAgentID != "" {
		fmt.Fprintf(out, "    To Agent:   %q\n", r.ToAgentID)
	}
	fmt.Fprintf(out, "    Route Mode: %s (feed_routed=%v)\n", r.RouteMode, r.FeedRouted)
	if r.FeedEventID != "" {
		fmt.Fprintf(out, "    Feed Event: %s\n", r.FeedEventID)
	}
	fmt.Fprintf(out, "    Intent:     %q\n", r.Intent)
}
