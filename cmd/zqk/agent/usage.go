package agent

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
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

func runAgentUsage(cmd *cobra.Command, _ []string) error {
	return withUsageProjectRoot(cmd, func(projectRoot string) error {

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
			return err
		}
		tokenBudgetWarn, err := cmd.Flags().GetInt64(usageFlagTokenBudgetWarn)
		if err != nil {
			return err
		}
		exportCSV := strings.TrimSpace(flags.String(cmd, usageFlagExportCSV))
		byPlan := flags.Bool(cmd, usageFlagByPlan)
		if err := flags.Err(); err != nil {
			return err
		}

		if !cmd.Flags().Changed(usageFlagMaxTokens) && maxTokens == 0 {
			if envVal, envErr := parseOptionalPositiveEnvInt64(usageEnvMaxTokens); envErr != nil {
				return envErr
			} else if envVal > 0 {
				maxTokens = envVal
			}
		}
		if !cmd.Flags().Changed(usageFlagTokenBudgetWarn) && tokenBudgetWarn == 0 {
			if envVal, envErr := parseOptionalPositiveEnvInt64(usageEnvTokenBudgetWarn); envErr != nil {
				return envErr
			} else if envVal > 0 {
				tokenBudgetWarn = envVal
			}
		}

		if limit < 0 {
			return errfmt.Errorf("--%s must be >= 0, got %d", usageFlagLimit, limit)
		}
		if err := swarm.ValidateUsageBudgetThresholds(maxCostUSD, budgetWarn); err != nil {
			return err
		}
		if err := swarm.ValidateUsageTokenBudgetThresholds(maxTokens, tokenBudgetWarn); err != nil {
			return err
		}

		sinceDur, err := swarm.ParseUsageDuration(sinceRaw)
		if err != nil {
			return errfmt.Newf("invalid --%s value", usageFlagSince).Wrap(err)
		}

		filter := swarm.UsageFilter{
			Since:    sinceDur,
			TaskID:   strings.TrimSpace(taskID),
			Provider: strings.TrimSpace(provider),
			Model:    strings.TrimSpace(model),
			Status:   strings.TrimSpace(status),
			Scope:    strings.TrimSpace(scope),
			Persona:  strings.TrimSpace(persona),
			Day:      strings.TrimSpace(day),
		}

		queryRes, err := swarm.QueryUsageLedger(projectRoot, filter)
		if err != nil {
			return err
		}

		pricedRecords, err := swarm.ApplyPricingToUsageRecords(projectRoot, queryRes.Records)
		if err != nil {
			return err
		}
		queryRes.Records = pricedRecords

		summary := swarm.SummarizeUsageWithLimit(queryRes.Records, limit)
		summary.MalformedLines = queryRes.MalformedLines

		budgetEval, err := swarm.EvaluateUsageBudget(summary, maxCostUSD, budgetWarn)
		if err != nil {
			return err
		}
		summary.Budget = budgetEval

		tokenBudgetEval, err := swarm.EvaluateUsageTokenBudget(summary, maxTokens, tokenBudgetWarn)
		if err != nil {
			return err
		}
		summary.TokenBudget = tokenBudgetEval

		if byPlan {
			summary.ByPlan = swarm.SummarizeUsageByPlan(queryRes.Records)
			burnWindow := sinceDur
			if burnWindow <= 0 {
				burnWindow = swarm.InferUsageWindow(queryRes.Records)
			}
			burnRate := swarm.ComputeBurnRate(summary, burnWindow)
			summary.BurnRate = &burnRate
		}

		if exportCSV != "" {
			if err := exportUsageCSVOutput(cmd, exportCSV, queryRes.Records, summary); err != nil {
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
	b.WriteString("LLM Usage Analytics\n")
	b.WriteString("===================\n\n")
	fmt.Fprintf(&b, "Runs:           %d total (%d success, %d errors)\n", summary.TotalRuns, summary.SuccessRuns, summary.ErrorRuns)
	fmt.Fprintf(&b, "Tokens:         %d total (%d prompt, %d completion)\n", summary.TotalTokens, summary.PromptTokens, summary.CompletionTokens)
	if summary.CacheCreationTokens > 0 || summary.CacheReadTokens > 0 {
		fmt.Fprintf(&b, "Cache Tokens:   %d cache_read, %d cache_creation\n", summary.CacheReadTokens, summary.CacheCreationTokens)
	}
	fmt.Fprintf(&b, "Total Cost USD: $%.6f\n", summary.TotalCostUSD)
	if summary.UnpricedRuns > 0 {
		fmt.Fprintf(&b, "Unpriced Usage: %d tokens across %d run(s) (configure %s)\n",
			summary.UnpricedTokens, summary.UnpricedRuns, paths.ModelPricingConfigRel())
	}
	if summary.ModelRouting != nil {
		fmt.Fprintf(&b, "Model Routing:  %d/%d resolved (%.2f%%) | latency p50=%s p95=%s\n",
			summary.ModelRouting.ResolvedRoutingCount,
			summary.ModelRouting.TotalRuns,
			summary.ModelRouting.RoutingHitRatePct,
			formatLatencyMSCell(summary.ModelRouting.P50LatencyMS, summary.ModelRouting.LatencySamples),
			formatLatencyMSCell(summary.ModelRouting.P95LatencyMS, summary.ModelRouting.LatencySamples),
		)
	}
	if summary.Budget != nil {
		fmt.Fprintf(&b, "Budget Status:  %s (%s)\n", strings.ToUpper(summary.Budget.Status), summary.Budget.Message)
	}
	if summary.TokenBudget != nil {
		fmt.Fprintf(&b, "Token Budget:   %s (%s)\n", strings.ToUpper(summary.TokenBudget.Status), summary.TokenBudget.Message)
	}
	if summary.MalformedLines > 0 {
		fmt.Fprintf(&b, "Skipped Lines:  %d malformed JSONL line(s)\n", summary.MalformedLines)
	}

	if summary.TotalRuns == 0 {
		fmt.Fprintf(&b, "\nNo LLM usage records found. Run `%s` or `%s` to record usage telemetry.\n",
			paths.CLIUsage("agent", "execute"),
			paths.CLIUsage("agent", "usage", "ingest", "--vendor", swarm.UsageVendorClaudeCode),
		)
		return b.String()
	}

	if summary.ProjectToDate != nil && summary.ProjectToDate.Days > 0 {
		fmt.Fprintf(&b, "\nProject to Date (%s .. %s, %d day(s)): %d runs, %d tokens\n",
			summary.ProjectToDate.FirstDay,
			summary.ProjectToDate.LastDay,
			summary.ProjectToDate.Days,
			summary.ProjectToDate.Runs,
			summary.ProjectToDate.TotalTokens,
		)
	}

	if summary.BurnRate != nil {
		if summary.BurnRate.WindowHours > 0 {
			fmt.Fprintf(&b, "\nBurn Rate Projection (window: %.2fh):\n", summary.BurnRate.WindowHours)
			fmt.Fprintf(&b, "  Daily:   $%.6f/day (%d tokens/day)\n", summary.BurnRate.DailyCostUSD, summary.BurnRate.DailyTokens)
			fmt.Fprintf(&b, "  Weekly:  $%.6f/week\n", summary.BurnRate.WeeklyCostUSD)
			fmt.Fprintf(&b, "  30-Day:  $%.6f/30d\n", summary.BurnRate.MonthlyCostUSD)
		} else {
			b.WriteString("\nBurn Rate Projection: insufficient window (pass --since, e.g. --since 24h)\n")
		}
	}

	if len(summary.ByPlan) > 0 {
		b.WriteString("\nBy Plan:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PLAN_ID\tCALLS\tERR\tTOTAL_TOKENS\tCOST_USD\tSHARE")
		for _, plan := range summary.ByPlan {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t$%.6f\t%.2f%%\n",
				usageCellOrDash(plan.PlanID),
				plan.Calls,
				plan.ErrorCalls,
				plan.TotalTokens,
				plan.CostUSD,
				plan.SharePct,
			)
		}
		_ = tw.Flush()
	}

	if len(summary.ByDay) > 0 {
		b.WriteString("\nBy Day:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "DAY\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD")
		for _, d := range summary.ByDay {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t$%.6f\n",
				d.Period, d.Runs, d.PromptTokens, d.CompletionTokens, d.CacheCreationTokens, d.CacheReadTokens, d.TotalTokens, d.CostUSD)
		}
		_ = tw.Flush()
	}

	if len(summary.ByMonth) > 0 {
		b.WriteString("\nBy Month:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "MONTH\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD")
		for _, m := range summary.ByMonth {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t$%.6f\n",
				m.Period, m.Runs, m.PromptTokens, m.CompletionTokens, m.CacheCreationTokens, m.CacheReadTokens, m.TotalTokens, m.CostUSD)
		}
		_ = tw.Flush()
	}

	if len(summary.ByScope) > 0 {
		b.WriteString("\nBy Scope:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "SCOPE\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD")
		for _, s := range summary.ByScope {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t$%.6f\n",
				usageCellOrDash(s.Key), s.Runs, s.PromptTokens, s.CompletionTokens, s.CacheCreationTokens, s.CacheReadTokens, s.TotalTokens, s.CostUSD)
		}
		_ = tw.Flush()
	}

	if len(summary.ByPersona) > 0 {
		b.WriteString("\nBy Persona / Agent Type:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PERSONA\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD")
		for _, p := range summary.ByPersona {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t$%.6f\n",
				usageCellOrDash(p.Key), p.Runs, p.PromptTokens, p.CompletionTokens, p.CacheCreationTokens, p.CacheReadTokens, p.TotalTokens, p.CostUSD)
		}
		_ = tw.Flush()
	}

	if len(summary.ByModelTier) > 0 {
		b.WriteString("\nBy Model Tier:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "MODEL_TIER\tRUNS\tROUTED\tHIT_RATE\tP50_MS\tP95_MS\tINPUT\tOUTPUT\tTOTAL_TOKENS\tCOST_USD\tSHARE")
		for _, mt := range summary.ByModelTier {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%.2f%%\t%s\t%s\t%d\t%d\t%d\t$%.6f\t%.2f%%\n",
				usageCellOrDash(mt.ModelTier),
				mt.Runs,
				mt.ResolvedRoutingCount,
				mt.RoutingHitRatePct,
				formatLatencyMSValue(mt.P50LatencyMS, mt.LatencySamples),
				formatLatencyMSValue(mt.P95LatencyMS, mt.LatencySamples),
				mt.PromptTokens,
				mt.CompletionTokens,
				mt.TotalTokens,
				mt.CostUSD,
				mt.SharePct,
			)
		}
		_ = tw.Flush()
	}

	if len(summary.ByProviderModel) > 0 {
		b.WriteString("\nBy Provider / Model:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PROVIDER\tMODEL\tRUNS\tOK\tERR\tPROMPT\tCOMPLETION\tTOTAL_TOKENS\tCOST_USD")
		for _, pm := range summary.ByProviderModel {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t$%.6f\n",
				usageCellOrDash(pm.Provider),
				usageCellOrDash(pm.Model),
				pm.TotalRuns,
				pm.SuccessRuns,
				pm.ErrorRuns,
				pm.PromptTokens,
				pm.CompletionTokens,
				pm.TotalTokens,
				pm.TotalCostUSD,
			)
		}
		_ = tw.Flush()
	}

	if len(summary.Recent) > 0 {
		b.WriteString("\nRecent Executions:\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "TIMESTAMP\tTASK_ID\tPROVIDER\tMODEL\tTOKENS\tCOST_USD\tSTATUS\tERROR")
		for _, rec := range summary.Recent {
			tokens := rec.TotalTokens
			if tokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
				tokens = rec.PromptTokens + rec.CompletionTokens
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t$%.6f\t%s\t%s\n",
				usageCellOrDash(rec.Timestamp),
				usageCellOrDash(rec.TaskID),
				usageCellOrDash(rec.Provider),
				usageCellOrDash(rec.Model),
				tokens,
				rec.CostUSD,
				usageCellOrDash(rec.Status),
				truncateUsagePreview(rec.Error, usageMaxErrorPreviewLen),
			)
		}
		_ = tw.Flush()
	}

	return b.String()
}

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

func truncateUsagePreview(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "-"
	}
	if maxLen <= 0 {
		return trimmed
	}
	runes := []rune(trimmed)
	if len(runes) <= maxLen {
		return trimmed
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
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
