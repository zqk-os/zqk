package system

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NewMetricsCmd creates a command to view command metrics
func NewMetricsCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"View command execution metrics and statistics",
		"View command execution metrics including timing, frequency, success rates, and timeout statistics.",
		"",
		"This command provides insights into:",
		"  - Command execution times (baseline, fastest, slowest, average)",
		"  - Invocation frequency",
		"  - Success, advisory warning (exit 3), and failure rates",
		"  - Non-zero exit codes and error classes",
		"  - Timeout occurrences",
		"  - Error rates",
	).
		AddExample("List all command metrics", "%s system metrics").
		AddExample("View metrics for a specific command", "%s system metrics --command \"%s system check\"").
		AddExample("Output as JSON", "%s system metrics --format json").
		AddExample("Show only commands with failures", "%s system metrics --filter failures").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemMetricsCommandBuilder(), &cobra.Command{
		Use:  "metrics",
		Args: cobra.NoArgs,
		RunE: runMetrics,
	})

	cmd.Flags().String("command", "", "Filter by specific command pattern")
	cmd.Flags().String("filter", "", "Filter by type (failures, advisory, timeouts, slow)")
	cmd.Flags().Int("limit", 0, "Limit number of results (0 = all)")
	cmd.Flags().Bool("summary", false, "Generate detailed analysis summary report")
	cmd.Flags().Bool("all-time", false, "Aggregate across current and all day-rolled historical chunks")
	cmd.Flags().Duration("window", 0, "Window duration to look back across historical chunks (e.g. 24h, 72h, 168h)")
	cmd.Flags().String("day", "", "View metrics for a specific date (YYYY-MM-DD or YYYYMMDD)")

	// Apply help builder to command after flags are declared
	helpBuilder.ApplyToCommand(cmd)

	// Add subcommands
	cmd.AddCommand(NewFileLockMetricsCmd())
	cmd.AddCommand(NewSchedulerHealthMetricsCmd())
	cmd.AddCommand(NewMetricsFeedCmd())
	cmd.AddCommand(NewLLMMetricsCmd())

	cli.AddCommonFlags(cmd)
	return cmd
}

// metricsOptions contains all options for metrics command execution
type metricsOptions struct {
	*cli.Context
	CommandFilter string
	TypeFilter    string
	Limit         int
	Summary       bool
	AllTime       bool
	Window        time.Duration
	Day           string
}

func runMetrics(cmd *cobra.Command, args []string) error {
	projectRoot, err := resolveCommandProjectRoot(cmd)
	if err != nil {
		return err
	}

	// Extract command-specific flags (these aren't in context yet, but could be added)
	flags := cmd.Flags()
	commandFilter := wave6ReadFlag(flags.GetString, "command")
	typeFilter := wave6ReadFlag(flags.GetString, "filter")
	limit := wave6ReadFlag(flags.GetInt, "limit")
	summary := wave6ReadFlag(flags.GetBool, "summary")
	allTime := wave6ReadFlag(flags.GetBool, "all-time")
	window := wave6ReadFlag(flags.GetDuration, "window")
	day := wave6ReadFlag(flags.GetString, "day")

	// Create options struct with context and command-specific flags
	opts := &metricsOptions{
		Context:       cli.GetContext(cmd),
		CommandFilter: commandFilter,
		TypeFilter:    typeFilter,
		Limit:         limit,
		Summary:       summary,
		AllTime:       allTime,
		Window:        window,
		Day:           day,
	}

	store, err := openCommandMetricsStore(projectRoot)
	if err != nil {
		return err
	}

	var allMetrics map[string]*clipkg.CommandMetrics
	switch {
	case opts.Day != "":
		allMetrics, err = store.GetMetricsForDate(opts.Day)
	case opts.AllTime:
		allMetrics, err = store.GetAllTimeMetrics()
	case opts.Window > 0:
		allMetrics, err = store.GetMetricsSince(opts.Window)
	default:
		allMetrics, err = store.GetAllMetrics()
	}
	if err != nil {
		return errfmt.Newf("failed to get metrics").Wrap(err)
	}

	// Apply filters
	filtered := filterMetrics(allMetrics, opts.CommandFilter, opts.TypeFilter)

	// Sort by invocation count (most used first)
	sorted := sortMetrics(filtered)

	// Apply limit
	if opts.Limit > 0 && opts.Limit < len(sorted) {
		sorted = sorted[:opts.Limit]
	}

	if opts.Summary {
		return outputMetricsSummary(cmd, store, sorted, opts)
	}

	// Output using format from context
	return outputMetrics(cmd, sorted, opts)
}

func filterMetrics(metrics map[string]*clipkg.CommandMetrics, cmdFilter, typeFilter string) []*clipkg.CommandMetrics {
	result := make([]*clipkg.CommandMetrics, 0)

	for _, m := range metrics {
		// Command filter
		if cmdFilter != emptyValue && !strings.Contains(m.NormalizedCmd, cmdFilter) {
			continue
		}

		// Type filter
		switch typeFilter {
		case "failures":
			if m.FailureCount == 0 {
				continue
			}
		case "advisory", "warnings":
			if m.AdvisoryCount == 0 {
				continue
			}
		case "timeouts":
			if m.TimeoutCount == 0 {
				continue
			}
		case "slow":
			// Commands that are slower than 10 seconds on average
			if m.AvgDuration < 10*time.Second {
				continue
			}
		}

		result = append(result, m)
	}

	return result
}

func sortMetrics(metrics []*clipkg.CommandMetrics) []*clipkg.CommandMetrics {
	sorted := make([]*clipkg.CommandMetrics, len(metrics))
	copy(sorted, metrics)

	sort.Slice(sorted, func(i, j int) bool {
		// Sort by invocation count (descending)
		return sorted[i].InvocationCount > sorted[j].InvocationCount
	})

	return sorted
}

func outputMetricsTable(cmd *cobra.Command, metrics []*clipkg.CommandMetrics) error {
	if len(metrics) == 0 {
		return cli.WriteOutput(cmd, []byte("No metrics found.\n"))
	}
	return cli.WriteOutput(cmd, formatMetricsTable(metrics))
}

func formatMetricsTable(metrics []*clipkg.CommandMetrics) []byte {
	var buf bytes.Buffer
	// One-line summary for quick observability
	totalInv, totalFail, totalAdvisory, totalTimeout := 0, 0, 0, 0
	for _, m := range metrics {
		totalInv += m.InvocationCount
		totalFail += m.FailureCount
		totalAdvisory += m.AdvisoryCount
		totalTimeout += m.TimeoutCount
	}
	errPct := 0.0
	if totalInv > 0 {
		errPct = 100 * float64(totalFail) / float64(totalInv)
	}
	fmt.Fprintf(&buf, "Commands: %d | Invocations: %d | Failures: %d (%.1f%%) | Advisory: %d | Timeouts: %d\n\n",
		len(metrics), totalInv, totalFail, errPct, totalAdvisory, totalTimeout)
	buf.WriteString("Command Metrics Summary\n")
	buf.WriteString("=======================\n\n")
	buf.WriteString(metricsSummaryTable(metrics).String())
	fmt.Fprintf(&buf, "\nTotal commands: %d\n", len(metrics))
	return buf.Bytes()
}

const (
	metricsCommandWidth = 45
	metricsRuleWidth    = 136
	// metricsExitsGap widens the single-space separator to two spaces before the last column.
	metricsExitsGap = " "
)

var (
	metricsSummaryHeaders = []string{"Command", "Count", "Success", "Advisory", "Failed", "Avg Time", "Baseline", "Err %", "Timeout", metricsExitsGap + "Non-Zero Exits"}
	metricsSummaryWidths  = []int{metricsCommandWidth, 7, 7, 8, 7, 9, 9, 7, 7}
	metricsSummaryAlign   = []strutil.Align{strutil.AlignLeft, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight, strutil.AlignRight}
)

func metricsSummaryTable(metrics []*clipkg.CommandMetrics) strutil.Table {
	rows := make([][]string, 0, len(metrics))
	for _, m := range metrics {
		rows = append(rows, []string{
			strutil.TruncateRunes(m.NormalizedCmd, metricsCommandWidth),
			strconv.Itoa(m.InvocationCount),
			strconv.Itoa(m.SuccessCount),
			strconv.Itoa(m.AdvisoryCount),
			strconv.Itoa(m.FailureCount),
			strutil.FormatDurationDecimal(m.AvgDuration),
			strutil.FormatDurationDecimal(m.BaselineDuration),
			fmt.Sprintf("%.1f%%", m.ErrorRate),
			strconv.Itoa(m.TimeoutCount),
			metricsExitsGap + formatNonZeroExits(m),
		})
	}
	return strutil.Table{
		Headers:         metricsSummaryHeaders,
		HeaderRule:      "-",
		HeaderRuleWidth: metricsRuleWidth,
		Rows:            rows,
		Separator:       strutil.NarrowColumnSeparator,
		Widths:          metricsSummaryWidths,
		Align:           metricsSummaryAlign,
	}
}

func formatNonZeroExits(m *clipkg.CommandMetrics) string {
	if m == nil || (len(m.ExitCodes) == 0 && len(m.ErrorClasses) == 0) {
		return "-"
	}
	parts := make([]string, 0, 2)
	if len(m.ExitCodes) > 0 {
		parts = append(parts, "exit="+formatCountBreakdown(m.ExitCodes))
	}
	if len(m.ErrorClasses) > 0 {
		parts = append(parts, "["+formatCountBreakdown(m.ErrorClasses)+"]")
	}
	return strings.Join(parts, " ")
}

func formatCountBreakdown(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, counts[k]))
	}
	return strings.Join(parts, ",")
}

func outputMetrics(cmd *cobra.Command, metrics []*clipkg.CommandMetrics, _ *metricsOptions) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, metrics)
	default:
		return outputMetricsTable(cmd, metrics)
	}
}

func outputMetricsSummary(cmd *cobra.Command, store clipkg.MetricsStore, _ []*clipkg.CommandMetrics, _ *metricsOptions) error {
	analyzer, analysis, err := analyzeCommandMetrics(store)
	if err != nil {
		return err
	}

	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, analyzer.AnalysisReportPayload(analysis))
	default:
		report := analyzer.GenerateReport(analysis)
		return cli.WriteOutput(cmd, []byte(report))
	}
}
