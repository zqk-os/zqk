package agent

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	usageFlagSince           = "since"
	usageFlagTaskID          = "task-id"
	usageFlagProvider        = "provider"
	usageFlagModel           = "model"
	usageFlagStatus          = "status"
	usageFlagScope           = "scope"
	usageFlagPersona         = "persona"
	usageFlagDay             = "day"
	usageFlagLimit           = "limit"
	usageFlagMaxCostUSD      = "max-cost-usd"
	usageFlagBudgetWarn      = "budget-warn"
	usageFlagMaxTokens       = "max-tokens"
	usageFlagTokenBudgetWarn = "token-budget-warn"
	usageFlagExportCSV       = "export-csv"
	usageFlagByPlan          = "by-plan"

	usageEnvMaxTokens       = "ZQK_USAGE_MAX_TOKENS"        //nolint:gosec // environment variable name, not a credential
	usageEnvTokenBudgetWarn = "ZQK_USAGE_TOKEN_BUDGET_WARN" //nolint:gosec // environment variable name, not a credential

	usageExportStdoutSentinel = "-"
	usageMaxErrorPreviewLen   = 48
)

// NewUsageCmd creates the `agent usage` subcommand for querying LLM token, cost, and error analytics.
func NewUsageCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentUsageCommandBuilder()
	addExtendedUsageFlags(cmd)
	cmd.RunE = runAgentUsage
	cmd.AddCommand(NewUsageIngestCmd())
	cmd.AddCommand(NewUsageReportCmd())
	return cmd
}

// NewUsageReportCmd creates the `agent usage report` subcommand as an explicit rollup report entry point.
func NewUsageReportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentUsageReportCommandBuilder()
	cmd.RunE = runAgentUsage
	return cmd
}

func addExtendedUsageFlags(cmd *cobra.Command) {
	if cmd.Flags().Lookup(usageFlagScope) == nil {
		cmd.Flags().String(usageFlagScope, "", "Filter by execution scope (main, subagent, direct)")
	}
	if cmd.Flags().Lookup(usageFlagPersona) == nil {
		cmd.Flags().String(usageFlagPersona, "", "Filter by agent persona or subagent type")
	}
	if cmd.Flags().Lookup(usageFlagDay) == nil {
		cmd.Flags().String(usageFlagDay, "", "Filter by UTC calendar day (YYYY-MM-DD)")
	}
	if cmd.Flags().Lookup(usageFlagMaxTokens) == nil {
		cmd.Flags().Int64(usageFlagMaxTokens, 0, "Fail with non-zero exit code when total tokens exceed this threshold (0 disables; env: ZQK_USAGE_MAX_TOKENS)")
	}
	if cmd.Flags().Lookup(usageFlagTokenBudgetWarn) == nil {
		cmd.Flags().Int64(usageFlagTokenBudgetWarn, 0, "Emit a budget warning when total tokens meet or exceed this threshold (0 disables; env: ZQK_USAGE_TOKEN_BUDGET_WARN)")
	}
}

func resolveUsageProjectRoot(cmd *cobra.Command) (string, error) {
	projectRoot, err := cli.ResolveCommandProjectRoot(cmd)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is required")
	}
	return projectRoot, nil
}

type usageRunOptions struct {
	filter          swarm.UsageFilter
	sinceDur        time.Duration
	limit           int
	maxCostUSD      float64
	budgetWarn      float64
	maxTokens       int64
	tokenBudgetWarn int64
	exportCSV       string
	byPlan          bool
}

func runAgentUsage(cmd *cobra.Command, _ []string) error {
	return withUsageProjectRoot(cmd, func(projectRoot string) error {
		opts, err := parseUsageRunOptions(cmd)
		if err != nil {
			return err
		}

		records, summary, err := computeUsageSummary(projectRoot, opts)
		if err != nil {
			return err
		}

		if opts.exportCSV != "" {
			if err := exportUsageCSVOutput(cmd, opts.exportCSV, records, summary); err != nil {
				return err
			}
		} else if err := writeUsageSummaryOutput(cmd, summary); err != nil {
			return err
		}

		if summary.Budget != nil && summary.Budget.Exceeded {
			cmd.SilenceUsage = true
			return errfmt.Errorf("LLM usage budget exceeded: %s", summary.Budget.Message)
		}
		if summary.TokenBudget != nil && summary.TokenBudget.Exceeded {
			cmd.SilenceUsage = true
			return errfmt.Errorf("LLM token budget exceeded: %s", summary.TokenBudget.Message)
		}
		return nil
	})
}

func parseUsageRunOptions(cmd *cobra.Command) (usageRunOptions, error) {
	var flags clipkg.FlagBag
	sinceRaw := flags.String(cmd, usageFlagSince)
	taskID := flags.String(cmd, usageFlagTaskID)
	provider := flags.String(cmd, usageFlagProvider)
	model := flags.String(cmd, usageFlagModel)
	status := flags.String(cmd, usageFlagStatus)
	scope := flags.String(cmd, usageFlagScope)
	persona := flags.String(cmd, usageFlagPersona)
	day := flags.String(cmd, usageFlagDay)
	limit := flags.Int(cmd, usageFlagLimit)
	maxCostUSD := flags.Float64(cmd, usageFlagMaxCostUSD)
	budgetWarn := flags.Float64(cmd, usageFlagBudgetWarn)
	maxTokens, err := cmd.Flags().GetInt64(usageFlagMaxTokens)
	if err != nil {
		return usageRunOptions{}, err
	}
	tokenBudgetWarn, err := cmd.Flags().GetInt64(usageFlagTokenBudgetWarn)
	if err != nil {
		return usageRunOptions{}, err
	}
	exportCSV := strings.TrimSpace(flags.String(cmd, usageFlagExportCSV))
	byPlan := flags.Bool(cmd, usageFlagByPlan)
	if err := flags.Err(); err != nil {
		return usageRunOptions{}, err
	}

	maxTokens, err = applyOptionalEnvInt64(cmd, usageFlagMaxTokens, usageEnvMaxTokens, maxTokens)
	if err != nil {
		return usageRunOptions{}, err
	}
	tokenBudgetWarn, err = applyOptionalEnvInt64(cmd, usageFlagTokenBudgetWarn, usageEnvTokenBudgetWarn, tokenBudgetWarn)
	if err != nil {
		return usageRunOptions{}, err
	}

	if limit < 0 {
		return usageRunOptions{}, errfmt.Errorf("--%s must be >= 0, got %d", usageFlagLimit, limit)
	}
	if err := swarm.ValidateUsageBudgetThresholds(maxCostUSD, budgetWarn); err != nil {
		return usageRunOptions{}, err
	}
	if err := swarm.ValidateUsageTokenBudgetThresholds(maxTokens, tokenBudgetWarn); err != nil {
		return usageRunOptions{}, err
	}
	sinceDur, err := swarm.ParseUsageDuration(sinceRaw)
	if err != nil {
		return usageRunOptions{}, errfmt.Newf("invalid --%s value", usageFlagSince).Wrap(err)
	}

	return usageRunOptions{
		filter: swarm.UsageFilter{
			Since:    sinceDur,
			TaskID:   strings.TrimSpace(taskID),
			Provider: strings.TrimSpace(provider),
			Model:    strings.TrimSpace(model),
			Status:   strings.TrimSpace(status),
			Scope:    strings.TrimSpace(scope),
			Persona:  strings.TrimSpace(persona),
			Day:      strings.TrimSpace(day),
		},
		sinceDur:        sinceDur,
		limit:           limit,
		maxCostUSD:      maxCostUSD,
		budgetWarn:      budgetWarn,
		maxTokens:       maxTokens,
		tokenBudgetWarn: tokenBudgetWarn,
		exportCSV:       exportCSV,
		byPlan:          byPlan,
	}, nil
}

func applyOptionalEnvInt64(cmd *cobra.Command, flagName, envName string, current int64) (int64, error) {
	if cmd.Flags().Changed(flagName) || current != 0 {
		return current, nil
	}
	envVal, envErr := parseOptionalPositiveEnvInt64(envName)
	if envErr != nil {
		return 0, envErr
	}
	if envVal > 0 {
		return envVal, nil
	}
	return current, nil
}

func computeUsageSummary(projectRoot string, opts usageRunOptions) ([]swarm.UsageRecord, swarm.UsageSummary, error) {
	queryRes, err := swarm.QueryUsageLedger(projectRoot, opts.filter)
	if err != nil {
		return nil, swarm.UsageSummary{}, err
	}
	pricedRecords, err := swarm.ApplyPricingToUsageRecords(projectRoot, queryRes.Records)
	if err != nil {
		return nil, swarm.UsageSummary{}, err
	}
	queryRes.Records = pricedRecords

	summary := swarm.SummarizeUsageWithLimit(queryRes.Records, opts.limit)
	summary.MalformedLines = queryRes.MalformedLines

	budgetEval, err := swarm.EvaluateUsageBudget(summary, opts.maxCostUSD, opts.budgetWarn)
	if err != nil {
		return nil, swarm.UsageSummary{}, err
	}
	summary.Budget = budgetEval

	tokenBudgetEval, err := swarm.EvaluateUsageTokenBudget(summary, opts.maxTokens, opts.tokenBudgetWarn)
	if err != nil {
		return nil, swarm.UsageSummary{}, err
	}
	summary.TokenBudget = tokenBudgetEval

	if opts.byPlan {
		summary.ByPlan = swarm.SummarizeUsageByPlan(queryRes.Records)
		burnWindow := opts.sinceDur
		if burnWindow <= 0 {
			burnWindow = swarm.InferUsageWindow(queryRes.Records)
		}
		burnRate := swarm.ComputeBurnRate(summary, burnWindow)
		summary.BurnRate = &burnRate
	}
	return queryRes.Records, summary, nil
}

func parseOptionalPositiveEnvInt64(name string) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, nil
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val < 0 {
		return 0, errfmt.Errorf("invalid %s value %q: expected non-negative integer", name, raw)
	}
	return val, nil
}

func exportUsageCSVOutput(cmd *cobra.Command, target string, records []swarm.UsageRecord, summary swarm.UsageSummary) error {
	var buf bytes.Buffer
	if err := swarm.FormatUsageCSV(&buf, records); err != nil {
		return err
	}

	if target == usageExportStdoutSentinel {
		return cli.WriteOutput(cmd, buf.Bytes())
	}

	if err := fileutil.WriteDurableStandardFile(target, buf.Bytes()); err != nil {
		return errfmt.Newf("export usage CSV to %q", target).Wrap(err)
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, summary)
	}
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Exported %d usage record(s) to %s\n", len(records), target)))
}

func writeUsageSummaryOutput(cmd *cobra.Command, summary swarm.UsageSummary) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, summary)
	}

	rendered := renderUsageSummaryTable(summary)
	return cli.WriteOutput(cmd, []byte(rendered))
}

func renderUsageSummaryTable(summary swarm.UsageSummary) string {
	var b strings.Builder
	writeUsageSummaryHeader(&b, summary)
	if summary.TotalRuns == 0 {
		fmt.Fprintf(&b, "\nNo LLM usage records found. Run `%s` or `%s` to record usage telemetry.\n",
			paths.CLIUsage("agent", "execute"),
			paths.CLIUsage("agent", "usage", "ingest", "--vendor", swarm.UsageVendorClaudeCode),
		)
		return b.String()
	}

	writeUsageProjectAndBurnSections(&b, summary)
	writeUsageByPlanTable(&b, summary.ByPlan)
	writeUsagePeriodTable(&b, "\nBy Day:\n", "DAY", summary.ByDay)
	writeUsagePeriodTable(&b, "\nBy Month:\n", "MONTH", summary.ByMonth)
	writeUsageDimensionTable(&b, "\nBy Scope:\n", "SCOPE", summary.ByScope)
	writeUsageDimensionTable(&b, "\nBy Persona / Agent Type:\n", "PERSONA", summary.ByPersona)
	writeUsageModelTierTable(&b, summary.ByModelTier)
	writeUsageProviderModelTable(&b, summary.ByProviderModel)
	writeUsageRecentTable(&b, summary.Recent)
	return b.String()
}

// writeUsageTable writes heading and an aligned table. Cells are re-split on
// embedded tabs, which text/tabwriter treated as column breaks.
func writeUsageTable(b *strings.Builder, heading string, headers []string, rows [][]string) {
	b.WriteString(heading)
	for i, row := range rows {
		rows[i] = strings.Split(strings.Join(row, "\t"), "\t")
	}
	b.WriteString(strutil.Table{Headers: headers, Rows: rows}.String())
}

func usageCostCell(usd float64) string {
	return fmt.Sprintf("$%.6f", usd)
}

func usagePercentCell(pct float64) string {
	return fmt.Sprintf("%.2f%%", pct)
}

func writeUsageSummaryHeader(b *strings.Builder, summary swarm.UsageSummary) {
	b.WriteString("LLM Usage Analytics\n")
	b.WriteString("===================\n\n")
	fmt.Fprintf(b, "Runs:           %d total (%d success, %d errors)\n", summary.TotalRuns, summary.SuccessRuns, summary.ErrorRuns)
	fmt.Fprintf(b, "Tokens:         %d total (%d prompt, %d completion)\n", summary.TotalTokens, summary.PromptTokens, summary.CompletionTokens)
	if summary.CacheCreationTokens > 0 || summary.CacheReadTokens > 0 {
		fmt.Fprintf(b, "Cache Tokens:   %d cache_read, %d cache_creation\n", summary.CacheReadTokens, summary.CacheCreationTokens)
	}
	fmt.Fprintf(b, "Total Cost USD: $%.6f\n", summary.TotalCostUSD)
	if summary.UnpricedRuns > 0 {
		fmt.Fprintf(b, "Unpriced Usage: %d tokens across %d run(s) (configure %s)\n",
			summary.UnpricedTokens, summary.UnpricedRuns, paths.ModelPricingConfigRel())
	}
	if summary.ModelRouting != nil {
		fmt.Fprintf(b, "Model Routing:  %d/%d resolved (%.2f%%) | latency p50=%s p95=%s\n",
			summary.ModelRouting.ResolvedRoutingCount,
			summary.ModelRouting.TotalRuns,
			summary.ModelRouting.RoutingHitRatePct,
			formatLatencyMSCell(summary.ModelRouting.P50LatencyMS, summary.ModelRouting.LatencySamples),
			formatLatencyMSCell(summary.ModelRouting.P95LatencyMS, summary.ModelRouting.LatencySamples),
		)
	}
	if summary.Budget != nil {
		fmt.Fprintf(b, "Budget Status:  %s (%s)\n", strings.ToUpper(summary.Budget.Status), summary.Budget.Message)
	}
	if summary.TokenBudget != nil {
		fmt.Fprintf(b, "Token Budget:   %s (%s)\n", strings.ToUpper(summary.TokenBudget.Status), summary.TokenBudget.Message)
	}
	if summary.MalformedLines > 0 {
		fmt.Fprintf(b, "Skipped Lines:  %d malformed JSONL line(s)\n", summary.MalformedLines)
	}
}

func writeUsageProjectAndBurnSections(b *strings.Builder, summary swarm.UsageSummary) {
	if summary.ProjectToDate != nil && summary.ProjectToDate.Days > 0 {
		fmt.Fprintf(b, "\nProject to Date (%s .. %s, %d day(s)): %d runs, %d tokens\n",
			summary.ProjectToDate.FirstDay,
			summary.ProjectToDate.LastDay,
			summary.ProjectToDate.Days,
			summary.ProjectToDate.Runs,
			summary.ProjectToDate.TotalTokens,
		)
	}

	if summary.BurnRate == nil {
		return
	}
	if summary.BurnRate.WindowHours > 0 {
		fmt.Fprintf(b, "\nBurn Rate Projection (window: %.2fh):\n", summary.BurnRate.WindowHours)
		fmt.Fprintf(b, "  Daily:   $%.6f/day (%d tokens/day)\n", summary.BurnRate.DailyCostUSD, summary.BurnRate.DailyTokens)
		fmt.Fprintf(b, "  Weekly:  $%.6f/week\n", summary.BurnRate.WeeklyCostUSD)
		fmt.Fprintf(b, "  30-Day:  $%.6f/30d\n", summary.BurnRate.MonthlyCostUSD)
		return
	}
	b.WriteString("\nBurn Rate Projection: insufficient window (pass --since, e.g. --since 24h)\n")
}

func writeUsageByPlanTable(b *strings.Builder, plans []swarm.PlanUsageRollup) {
	if len(plans) == 0 {
		return
	}
	rows := make([][]string, len(plans))
	for i, plan := range plans {
		rows[i] = []string{
			usageCellOrDash(plan.PlanID),
			strconv.Itoa(plan.Calls),
			strconv.Itoa(plan.ErrorCalls),
			strconv.FormatInt(plan.TotalTokens, 10),
			usageCostCell(plan.CostUSD),
			usagePercentCell(plan.SharePct),
		}
	}
	writeUsageTable(b, "\nBy Plan:\n", usagePlanHeaders, rows)
}

type usageTokenBreakdownRow struct {
	label               string
	runs                int
	promptTokens        int64
	completionTokens    int64
	cacheCreationTokens int64
	cacheReadTokens     int64
	totalTokens         int64
	costUSD             float64
}

func writeUsageTokenBreakdownTable(b *strings.Builder, heading, colName string, rows []usageTokenBreakdownRow) {
	if len(rows) == 0 {
		return
	}
	cells := make([][]string, len(rows))
	for i, r := range rows {
		cells[i] = []string{
			r.label,
			strconv.Itoa(r.runs),
			strconv.FormatInt(r.promptTokens, 10),
			strconv.FormatInt(r.completionTokens, 10),
			strconv.FormatInt(r.cacheCreationTokens, 10),
			strconv.FormatInt(r.cacheReadTokens, 10),
			strconv.FormatInt(r.totalTokens, 10),
			usageCostCell(r.costUSD),
		}
	}
	writeUsageTable(b, heading, append([]string{colName}, usageTokenBreakdownHeaders...), cells)
}

func writeUsagePeriodTable(b *strings.Builder, heading, colName string, rows []swarm.PeriodUsageRollup) {
	mapped := make([]usageTokenBreakdownRow, 0, len(rows))
	for _, r := range rows {
		mapped = append(mapped, usageTokenBreakdownRow{
			label:               r.Period,
			runs:                r.Runs,
			promptTokens:        r.PromptTokens,
			completionTokens:    r.CompletionTokens,
			cacheCreationTokens: r.CacheCreationTokens,
			cacheReadTokens:     r.CacheReadTokens,
			totalTokens:         r.TotalTokens,
			costUSD:             r.CostUSD,
		})
	}
	writeUsageTokenBreakdownTable(b, heading, colName, mapped)
}

func writeUsageDimensionTable(b *strings.Builder, heading, colName string, rows []swarm.DimensionUsageRollup) {
	mapped := make([]usageTokenBreakdownRow, 0, len(rows))
	for _, r := range rows {
		mapped = append(mapped, usageTokenBreakdownRow{
			label:               usageCellOrDash(r.Key),
			runs:                r.Runs,
			promptTokens:        r.PromptTokens,
			completionTokens:    r.CompletionTokens,
			cacheCreationTokens: r.CacheCreationTokens,
			cacheReadTokens:     r.CacheReadTokens,
			totalTokens:         r.TotalTokens,
			costUSD:             r.CostUSD,
		})
	}
	writeUsageTokenBreakdownTable(b, heading, colName, mapped)
}

func writeUsageModelTierTable(b *strings.Builder, rows []swarm.ModelTierUsageRollup) {
	if len(rows) == 0 {
		return
	}
	cells := make([][]string, len(rows))
	for i, mt := range rows {
		cells[i] = []string{
			usageCellOrDash(mt.ModelTier),
			strconv.Itoa(mt.Runs),
			strconv.Itoa(mt.ResolvedRoutingCount),
			usagePercentCell(mt.RoutingHitRatePct),
			formatLatencyMSValue(mt.P50LatencyMS, mt.LatencySamples),
			formatLatencyMSValue(mt.P95LatencyMS, mt.LatencySamples),
			strconv.FormatInt(mt.PromptTokens, 10),
			strconv.FormatInt(mt.CompletionTokens, 10),
			strconv.FormatInt(mt.TotalTokens, 10),
			usageCostCell(mt.CostUSD),
			usagePercentCell(mt.SharePct),
		}
	}
	writeUsageTable(b, "\nBy Model Tier:\n", usageModelTierHeaders, cells)
}

func writeUsageProviderModelTable(b *strings.Builder, rows []swarm.ProviderModelUsage) {
	if len(rows) == 0 {
		return
	}
	cells := make([][]string, len(rows))
	for i, pm := range rows {
		cells[i] = []string{
			usageCellOrDash(pm.Provider),
			usageCellOrDash(pm.Model),
			strconv.Itoa(pm.TotalRuns),
			strconv.Itoa(pm.SuccessRuns),
			strconv.Itoa(pm.ErrorRuns),
			strconv.Itoa(pm.PromptTokens),
			strconv.Itoa(pm.CompletionTokens),
			strconv.Itoa(pm.TotalTokens),
			usageCostCell(pm.TotalCostUSD),
		}
	}
	writeUsageTable(b, "\nBy Provider / Model:\n", usageProviderModelHeaders, cells)
}

func writeUsageRecentTable(b *strings.Builder, rows []swarm.UsageRecord) {
	if len(rows) == 0 {
		return
	}
	cells := make([][]string, len(rows))
	for i, rec := range rows {
		tokens := rec.TotalTokens
		if tokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
			tokens = rec.PromptTokens + rec.CompletionTokens
		}
		cells[i] = []string{
			usageCellOrDash(rec.Timestamp),
			usageCellOrDash(rec.TaskID),
			usageCellOrDash(rec.Provider),
			usageCellOrDash(rec.Model),
			strconv.Itoa(tokens),
			usageCostCell(rec.CostUSD),
			usageCellOrDash(rec.Status),
			truncateUsagePreview(rec.Error, usageMaxErrorPreviewLen),
		}
	}
	writeUsageTable(b, "\nRecent Executions:\n", usageRecentHeaders, cells)
}

var (
	usagePlanHeaders           = []string{"PLAN_ID", "CALLS", "ERR", "TOTAL_TOKENS", "COST_USD", "SHARE"}
	usageTokenBreakdownHeaders = []string{"RUNS", "INPUT", "OUTPUT", "CACHE_CREATE", "CACHE_READ", "TOTAL_TOKENS", "COST_USD"}
	usageModelTierHeaders      = []string{"MODEL_TIER", "RUNS", "ROUTED", "HIT_RATE", "P50_MS", "P95_MS", "INPUT", "OUTPUT", "TOTAL_TOKENS", "COST_USD", "SHARE"}
	usageProviderModelHeaders  = []string{"PROVIDER", "MODEL", "RUNS", "OK", "ERR", "PROMPT", "COMPLETION", "TOTAL_TOKENS", "COST_USD"}
	usageRecentHeaders         = []string{"TIMESTAMP", "TASK_ID", "PROVIDER", "MODEL", "TOKENS", "COST_USD", "STATUS", "ERROR"}
)

func usageCellOrDash(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "-"
	}
	return trimmed
}

func formatLatencyMSValue(ms float64, samples int) string {
	if samples <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2f", ms)
}

func formatLatencyMSCell(ms float64, samples int) string {
	if samples <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2fms", ms)
}

var usagePreviewTruncation = strutil.Truncation{Marker: strutil.EllipsisASCII, MarkerWithinLimit: true, KeepWhenUnlimited: true, TrimSpace: true}

func truncateUsagePreview(s string, maxLen int) string {
	return strutil.OrDefault(usagePreviewTruncation.Apply(s, maxLen), "-")
}

// requireUsageProjectRoot resolves the project root used by usage commands.
func requireUsageProjectRoot(cmd *cobra.Command) (string, error) {
	return resolveUsageProjectRoot(cmd)
}

func withUsageProjectRoot(cmd *cobra.Command, fn func(projectRoot string) error) error {
	projectRoot, err := requireUsageProjectRoot(cmd)
	if err != nil {
		return err
	}
	return fn(projectRoot)
}
