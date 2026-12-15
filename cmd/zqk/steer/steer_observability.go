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

	steerHistoryMinLimit     = 1
	steerHistoryMaxLimit     = 500
	steerHistoryOrderNewest  = "newest_first"
	steerHistoryUsageArgSpec = "[--limit 1..500] [--agent-id <id>] [--to-agent-id <id>] [--since <duration>] [-f text|json|yaml]"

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

// NewHistoryCmd creates the 'zqk steer history' subcommand.
func NewHistoryCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSteerHistoryCommandBuilder(), &cobra.Command{
		RunE: runSteerHistory,
	})
}

// SteerHistoryFilters records active filter parameters applied to a steering history query.
type SteerHistoryFilters struct {
	Limit     int    `json:"limit" yaml:"limit"`
	AgentID   string `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	ToAgentID string `json:"to_agent_id,omitempty" yaml:"to_agent_id,omitempty"`
	Since     string `json:"since,omitempty" yaml:"since,omitempty"`
}

// SteerHistoryReport is the structured output for 'zqk steer history'.
type SteerHistoryReport struct {
	AuditLogPath string                     `json:"audit_log_path" yaml:"audit_log_path"`
	Order        string                     `json:"order" yaml:"order"`
	Total        int                        `json:"total" yaml:"total"`
	Matched      int                        `json:"matched" yaml:"matched"`
	Returned     int                        `json:"returned" yaml:"returned"`
	Truncated    bool                       `json:"truncated" yaml:"truncated"`
	Filters      SteerHistoryFilters        `json:"filters" yaml:"filters"`
	Receipts     []steerpkg.SteeringReceipt `json:"receipts" yaml:"receipts"`
}

type steerHistoryOptions struct {
	limit     int
	agentID   string
	toAgentID string
	since     time.Duration
	format    string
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

func parseSteerHistoryOptions(cmd *cobra.Command) (steerHistoryOptions, error) {
	limit, err := cmd.Flags().GetInt("limit")
	if err != nil {
		return steerHistoryOptions{}, fmt.Errorf("reading --limit flag: %w", err)
	}
	if limit < steerHistoryMinLimit || limit > steerHistoryMaxLimit {
		return steerHistoryOptions{}, fmt.Errorf(
			"invalid --limit %d: must be between %d and %d. Usage: %s",
			limit,
			steerHistoryMinLimit,
			steerHistoryMaxLimit,
			paths.CLIUsage("steer", "history", steerHistoryUsageArgSpec),
		)
	}

	since, err := cmd.Flags().GetDuration("since")
	if err != nil {
		return steerHistoryOptions{}, fmt.Errorf("reading --since flag: %w", err)
	}
	if since < 0 {
		return steerHistoryOptions{}, fmt.Errorf(
			"invalid --since %q: duration must be non-negative. Usage: %s",
			since.String(),
			paths.CLIUsage("steer", "history", steerHistoryUsageArgSpec),
		)
	}

	agentID, err := cmd.Flags().GetString("agent-id")
	if err != nil {
		return steerHistoryOptions{}, fmt.Errorf("reading --agent-id flag: %w", err)
	}
	toAgentID, err := cmd.Flags().GetString("to-agent-id")
	if err != nil {
		return steerHistoryOptions{}, fmt.Errorf("reading --to-agent-id flag: %w", err)
	}
	rawFormat, err := cmd.Flags().GetString("format")
	if err != nil {
		return steerHistoryOptions{}, fmt.Errorf("reading --format flag: %w", err)
	}
	format, err := validateSteerFormat(rawFormat, "steer", "history", steerHistoryUsageArgSpec)
	if err != nil {
		return steerHistoryOptions{}, err
	}

	return steerHistoryOptions{
		limit:     limit,
		agentID:   strings.TrimSpace(agentID),
		toAgentID: strings.TrimSpace(toAgentID),
		since:     since,
		format:    format,
	}, nil
}

func runSteerHistory(cmd *cobra.Command, _ []string) error {
	opts, err := parseSteerHistoryOptions(cmd)
	if err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	report, err := buildSteerHistoryReport(projectRoot, opts, time.Now().UTC())
	if err != nil {
		return err
	}

	if handled, err := writeSteerStructured(cmd, opts.format, report); handled {
		return err
	}
	renderSteerHistoryText(cmd, report)
	return nil
}

func buildSteerHistoryReport(projectRoot string, opts steerHistoryOptions, now time.Time) (SteerHistoryReport, error) {
	allReceipts, err := steerpkg.ReadAuditReceipts(projectRoot)
	if err != nil {
		return SteerHistoryReport{}, fmt.Errorf("reading steering audit receipts: %w", err)
	}

	filters := SteerHistoryFilters{
		Limit:     opts.limit,
		AgentID:   opts.agentID,
		ToAgentID: opts.toAgentID,
	}
	var cutoff time.Time
	if opts.since > 0 {
		filters.Since = opts.since.String()
		cutoff = now.UTC().Add(-opts.since)
	}

	matched := make([]steerpkg.SteeringReceipt, 0, len(allReceipts))
	for i := len(allReceipts) - 1; i >= 0; i-- {
		r := allReceipts[i]
		if !matchesSteerHistoryFilters(r, opts, cutoff) {
			continue
		}
		matched = append(matched, r)
	}

	truncated := len(matched) > opts.limit
	selected := matched
	if truncated {
		selected = matched[:opts.limit]
	}

	return SteerHistoryReport{
		AuditLogPath: steerpkg.AuditLogPath(projectRoot),
		Order:        steerHistoryOrderNewest,
		Total:        len(allReceipts),
		Matched:      len(matched),
		Returned:     len(selected),
		Truncated:    truncated,
		Filters:      filters,
		Receipts:     selected,
	}, nil
}

func matchesSteerHistoryFilters(r steerpkg.SteeringReceipt, opts steerHistoryOptions, cutoff time.Time) bool {
	if opts.agentID != "" && r.AgentID != opts.agentID {
		return false
	}
	if opts.toAgentID != "" && r.ToAgentID != opts.toAgentID {
		return false
	}
	if opts.since > 0 {
		if r.Timestamp.IsZero() || r.Timestamp.UTC().Before(cutoff) {
			return false
		}
	}
	return true
}

func renderSteerHistoryText(cmd *cobra.Command, report SteerHistoryReport) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Steering Audit History (%d/%d returned, matched=%d, order=%s):\n",
		report.Returned, report.Total, report.Matched, report.Order)
	fmt.Fprintf(out, "  Audit Log: %s\n", report.AuditLogPath)
	if report.Returned == 0 {
		fmt.Fprintln(out, "  No matching steering receipts recorded.")
		return
	}

	for _, r := range report.Receipts {
		target := "broadcast"
		if r.ToAgentID != "" {
			target = r.ToAgentID
		}
		fmt.Fprintf(out, "  • %s  %s  agent=%q -> %q  mode=%s routed=%v  intent=%q\n",
			r.ReceiptID,
			r.Timestamp.UTC().Format(time.RFC3339),
			r.AgentID,
			target,
			r.RouteMode,
			r.FeedRouted,
			r.Intent,
		)
	}
	if report.Truncated {
		fmt.Fprintf(out, "  (truncated: showing %d of %d matching receipts; increase --limit up to %d)\n",
			report.Returned, report.Matched, steerHistoryMaxLimit)
	}
}
