package agent

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/swarm"
)

func agentTabwriterReference(t *testing.T, heading string, lines ...string) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString(heading)
	tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
	for _, line := range lines {
		fmt.Fprintln(tw, line)
	}
	require.NoError(t, tw.Flush())
	return b.String()
}

func renderUsageSection(write func(b *strings.Builder)) string {
	var b strings.Builder
	write(&b)
	return b.String()
}

func TestUsageTables_PlanAndBreakdownMatchTabwriter(t *testing.T) {
	plans := []swarm.PlanUsageRollup{
		{PlanID: "PRI-1798363097494075000-14fa5abc", Calls: 12, ErrorCalls: 1, TotalTokens: 120034, CostUSD: 1.5, SharePct: 75},
		{PlanID: "  ", Calls: 3, TotalTokens: 9, CostUSD: 0.0000004, SharePct: 25},
	}
	require.Equal(t, agentTabwriterReference(t, "\nBy Plan:\n",
		"PLAN_ID\tCALLS\tERR\tTOTAL_TOKENS\tCOST_USD\tSHARE",
		"PRI-1798363097494075000-14fa5abc\t12\t1\t120034\t$1.500000\t75.00%",
		"-\t3\t0\t9\t$0.000000\t25.00%",
	), renderUsageSection(func(b *strings.Builder) { writeUsageByPlanTable(b, plans) }))
	require.Empty(t, renderUsageSection(func(b *strings.Builder) { writeUsageByPlanTable(b, nil) }))

	days := []swarm.PeriodUsageRollup{{Period: "2026-12-27", Runs: 4, PromptTokens: 100, CompletionTokens: 20, CacheCreationTokens: 3, CacheReadTokens: 40, TotalTokens: 163, CostUSD: 0.25}}
	require.Equal(t, agentTabwriterReference(t, "\nBy Day:\n",
		"DAY\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD",
		"2026-12-27\t4\t100\t20\t3\t40\t163\t$0.250000",
	), renderUsageSection(func(b *strings.Builder) { writeUsagePeriodTable(b, "\nBy Day:\n", "DAY", days) }))

	scopes := []swarm.DimensionUsageRollup{{Key: "", Runs: 1, TotalTokens: 5}, {Key: "software_engineer", Runs: 2, PromptTokens: 7, TotalTokens: 7, CostUSD: 1}}
	require.Equal(t, agentTabwriterReference(t, "\nBy Scope:\n",
		"SCOPE\tRUNS\tINPUT\tOUTPUT\tCACHE_CREATE\tCACHE_READ\tTOTAL_TOKENS\tCOST_USD",
		"-\t1\t0\t0\t0\t0\t5\t$0.000000",
		"software_engineer\t2\t7\t0\t0\t0\t7\t$1.000000",
	), renderUsageSection(func(b *strings.Builder) { writeUsageDimensionTable(b, "\nBy Scope:\n", "SCOPE", scopes) }))
	require.Empty(t, renderUsageSection(func(b *strings.Builder) { writeUsageDimensionTable(b, "\nBy Scope:\n", "SCOPE", nil) }))
}

func TestUsageTables_TierProviderRecentMatchTabwriter(t *testing.T) {
	tiers := []swarm.ModelTierUsageRollup{
		{ModelTier: "heavy", Runs: 5, ResolvedRoutingCount: 4, RoutingHitRatePct: 80, LatencySamples: 4, P50LatencyMS: 12.345, P95LatencyMS: 99.9, PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12, CostUSD: 0.5, SharePct: 62.5},
		{Runs: 1},
	}
	require.Equal(t, agentTabwriterReference(t, "\nBy Model Tier:\n",
		"MODEL_TIER\tRUNS\tROUTED\tHIT_RATE\tP50_MS\tP95_MS\tINPUT\tOUTPUT\tTOTAL_TOKENS\tCOST_USD\tSHARE",
		"heavy\t5\t4\t80.00%\t12.35\t99.90\t10\t2\t12\t$0.500000\t62.50%",
		"-\t1\t0\t0.00%\t-\t-\t0\t0\t0\t$0.000000\t0.00%",
	), renderUsageSection(func(b *strings.Builder) { writeUsageModelTierTable(b, tiers) }))

	providers := []swarm.ProviderModelUsage{{Provider: "anthropic", Model: "claude-opus", TotalRuns: 3, SuccessRuns: 2, ErrorRuns: 1, PromptTokens: 30, CompletionTokens: 6, TotalTokens: 36, TotalCostUSD: 0.125}}
	require.Equal(t, agentTabwriterReference(t, "\nBy Provider / Model:\n",
		"PROVIDER\tMODEL\tRUNS\tOK\tERR\tPROMPT\tCOMPLETION\tTOTAL_TOKENS\tCOST_USD",
		"anthropic\tclaude-opus\t3\t2\t1\t30\t6\t36\t$0.125000",
	), renderUsageSection(func(b *strings.Builder) { writeUsageProviderModelTable(b, providers) }))

	longErr := strings.Repeat("x", usageMaxErrorPreviewLen+10)
	recent := []swarm.UsageRecord{
		{Timestamp: "2026-12-27T15:00:00Z", TaskID: "AGT-1", Provider: "ollama", Model: "qwen", PromptTokens: 4, CompletionTokens: 3, CostUSD: 0, Status: "error", Error: "dial\ttcp: refused"},
		{Timestamp: "2026-12-27T15:01:00Z", Provider: "anthropic", Model: "claude", TotalTokens: 9, Status: "success", Error: longErr},
	}
	require.Equal(t, agentTabwriterReference(t, "\nRecent Executions:\n",
		"TIMESTAMP\tTASK_ID\tPROVIDER\tMODEL\tTOKENS\tCOST_USD\tSTATUS\tERROR",
		"2026-12-27T15:00:00Z\tAGT-1\tollama\tqwen\t7\t$0.000000\terror\tdial\ttcp: refused",
		"2026-12-27T15:01:00Z\t-\tanthropic\tclaude\t9\t$0.000000\tsuccess\t"+truncateUsagePreview(longErr, usageMaxErrorPreviewLen),
	), renderUsageSection(func(b *strings.Builder) { writeUsageRecentTable(b, recent) }))
	require.Empty(t, renderUsageSection(func(b *strings.Builder) { writeUsageModelTierTable(b, nil) }))
	require.Empty(t, renderUsageSection(func(b *strings.Builder) { writeUsageProviderModelTable(b, nil) }))
	require.Empty(t, renderUsageSection(func(b *strings.Builder) { writeUsageRecentTable(b, nil) }))
}
