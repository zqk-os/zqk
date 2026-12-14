package agent_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentUsage_Issue2891_UnpricedBudgetAndWorkspacePricingConfig(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := t.TempDir()

	// Exact Issue #2891 repro transcript line.
	line := `{"type":"assistant","sessionId":"s1","timestamp":"2026-12-14T08:00:00.000Z","message":{"id":"msg_1","model":"claude-sonnet-5-5","role":"assistant","usage":{"input_tokens":1000,"output_tokens":2000,"cache_creation_input_tokens":5000,"cache_read_input_tokens":100000}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(transcriptDir, "s1.jsonl"), []byte(line), 0o600))

	// 1. Ingest unpriced model transcript.
	ingestJSON, err := execUsageCmd(t, root, "ingest", "--vendor", "claude_code", "--dir", transcriptDir, "-f", "json")
	require.NoError(t, err)
	var ingestRes swarm.UsageIngestResult
	require.NoError(t, json.Unmarshal([]byte(ingestJSON), &ingestRes))
	assert.Equal(t, 1, ingestRes.RecordsIngested)
	assert.Equal(t, int64(108000), ingestRes.IngestedTotalTokens)
	assert.Equal(t, 1, ingestRes.UnpricedRecords)

	// 2. Report surfaces unpriced_runs and unpriced_tokens in JSON.
	reportJSON, err := execUsageCmd(t, root, "report", "-f", "json")
	require.NoError(t, err)
	var reportSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(reportJSON), &reportSummary))
	assert.Equal(t, 108000, reportSummary.TotalTokens)
	assert.Equal(t, 0.0, reportSummary.TotalCostUSD)
	assert.Equal(t, 1, reportSummary.UnpricedRuns)
	assert.Equal(t, int64(108000), reportSummary.UnpricedTokens)

	// 3. Cost budget flags NEVER report OK on unpriced spend (table + JSON).
	budgetTable, err := execUsageCmd(t, root, "--max-cost-usd", "0.01", "--budget-warn", "0.001")
	require.NoError(t, err)
	assert.Contains(t, budgetTable, "Budget Status:  UNPRICED")
	assert.NotContains(t, budgetTable, "Budget Status:  OK")
	assert.Contains(t, budgetTable, "108000 tokens across 1 run(s)")
	assert.Contains(t, budgetTable, paths.ModelPricingConfigRel())
	assert.Contains(t, budgetTable, "--max-tokens")

	budgetJSON, err := execUsageCmd(t, root, "--max-cost-usd", "0.01", "--budget-warn", "0.001", "-f", "json")
	require.NoError(t, err)
	var unpricedSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(budgetJSON), &unpricedSummary))
	require.NotNil(t, unpricedSummary.Budget)
	assert.Equal(t, swarm.BudgetStatusUnpriced, unpricedSummary.Budget.Status)
	assert.Equal(t, 1, unpricedSummary.Budget.UnpricedRuns)
	assert.Equal(t, int64(108000), unpricedSummary.Budget.UnpricedTokens)
	assert.False(t, unpricedSummary.Budget.Exceeded)

	// 4. Configure .zqk/config/model_pricing.yaml; report-time pricing immediately evaluates budget without re-ingesting.
	cfgPath := paths.ModelPricingConfigPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	cfgYAML := `
models:
  claude-sonnet-5-5:
    input_per_million: 3.00
    output_per_million: 15.00
    cache_write_per_million: 3.75
    cache_read_per_million: 0.30
`
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(cfgYAML), 0o600))

	pricedJSON, err := execUsageCmd(t, root, "--max-cost-usd", "0.01", "--budget-warn", "0.001", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LLM usage budget exceeded")
	var pricedSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(pricedJSON), &pricedSummary))
	assert.InDelta(t, 0.08175, pricedSummary.TotalCostUSD, 1e-9)
	assert.Equal(t, 0, pricedSummary.UnpricedRuns)
	require.NotNil(t, pricedSummary.Budget)
	assert.Equal(t, swarm.BudgetStatusExceeded, pricedSummary.Budget.Status)
	assert.True(t, pricedSummary.Budget.Exceeded)
}

func TestAgentUsage_BuiltinClaudeCodePricingTriggersCostBudget(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := t.TempDir()

	// Known Claude model (claude-sonnet-4-6) is priced out-of-the-box without needing a config file.
	line := `{"type":"assistant","sessionId":"s2","timestamp":"2026-12-14T08:00:00.000Z","message":{"id":"msg_known_1","model":"claude-sonnet-4-6","role":"assistant","usage":{"input_tokens":1000,"output_tokens":2000,"cache_creation_input_tokens":5000,"cache_read_input_tokens":100000}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(transcriptDir, "s2.jsonl"), []byte(line), 0o600))

	ingestTable, err := execUsageCmd(t, root, "ingest", "--vendor", "claude_code", "--dir", transcriptDir)
	require.NoError(t, err)
	assert.Contains(t, ingestTable, "Ingested Cost:")
	assert.Contains(t, ingestTable, "$0.081750")

	out, err := execUsageCmd(t, root, "--max-cost-usd", "0.01", "--budget-warn", "0.001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LLM usage budget exceeded")
	assert.Contains(t, out, "Total Cost USD: $0.081750")
	assert.Contains(t, out, "Budget Status:  EXCEEDED")
}
