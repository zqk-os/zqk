package swarm

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestModelPricingTable_BuiltinsPrefixAndOverrides(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Missing config file yields built-in defaults without error.
	table, err := LoadModelPricingTable(root)
	require.NoError(t, err)

	// Exact and dated prefix matches for built-in Claude, OpenAI, Gemini models.
	sonnetRate, ok := table.Lookup("claude-sonnet-4-6")
	require.True(t, ok)
	assert.InDelta(t, 3.00, sonnetRate.InputPerMillion, 1e-9)
	assert.InDelta(t, 15.00, sonnetRate.OutputPerMillion, 1e-9)
	assert.InDelta(t, 3.75, sonnetRate.CacheWritePerMillion, 1e-9)
	assert.InDelta(t, 0.30, sonnetRate.CacheReadPerMillion, 1e-9)

	datedSonnet, ok := table.Lookup("claude-sonnet-4-5-20250929")
	require.True(t, ok)
	assert.Equal(t, sonnetRate, datedSonnet)

	prefixedSonnet, ok := table.Lookup("anthropic/claude-sonnet-4-6")
	require.True(t, ok)
	assert.Equal(t, sonnetRate, prefixedSonnet)

	opusRate, ok := table.Lookup("claude-opus-4-6")
	require.True(t, ok)
	assert.InDelta(t, 5.00, opusRate.InputPerMillion, 1e-9)
	assert.InDelta(t, 25.00, opusRate.OutputPerMillion, 1e-9)

	gptMini, ok := table.Lookup("gpt-4o-mini-2024-07-18")
	require.True(t, ok)
	assert.InDelta(t, 0.15, gptMini.InputPerMillion, 1e-9)

	geminiRate, ok := table.Lookup("gemini-2.5-pro-preview-06-05")
	require.True(t, ok)
	assert.InDelta(t, 1.25, geminiRate.InputPerMillion, 1e-9)

	// Unknown / future model does not falsely match a sibling prefix.
	_, ok = table.Lookup("claude-sonnet-5-5")
	assert.False(t, ok)
	_, ok = table.Lookup("gpt-40")
	assert.False(t, ok)

	// Workspace config overrides built-ins and adds custom models.
	cfgPath := paths.ModelPricingConfigPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	cfgYAML := `
models:
  claude-sonnet-5-5:
    input_per_million: 4.00
    output_per_million: 20.00
    cache_write_per_million: 5.00
    cache_read_per_million: 0.40
  claude-sonnet-4:
    input_per_million: 2.50
    output_per_million: 12.50
    cache_write_per_million: 3.00
    cache_read_per_million: 0.25
`
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(cfgYAML), 0o600))

	customTable, err := LoadModelPricingTable(root)
	require.NoError(t, err)

	rate55, ok := customTable.Lookup("claude-sonnet-5-5")
	require.True(t, ok)
	assert.InDelta(t, 4.00, rate55.InputPerMillion, 1e-9)
	assert.InDelta(t, 20.00, rate55.OutputPerMillion, 1e-9)

	// Workspace prefix override takes precedence over built-in defaults.
	overrideRate, ok := customTable.Lookup("claude-sonnet-4-6")
	require.True(t, ok)
	assert.InDelta(t, 2.50, overrideRate.InputPerMillion, 1e-9)

	// Built-in defaults still work for models not overridden in workspace config.
	haikuRate, ok := customTable.Lookup("claude-haiku-4-5")
	require.True(t, ok)
	assert.InDelta(t, 1.00, haikuRate.InputPerMillion, 1e-9)
}

func TestModelPricingTable_DisableBuiltinsAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("disable_builtin_defaults", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := paths.ModelPricingConfigPath(root)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("disable_builtin_defaults: true\nmodels:\n  custom-model:\n    input_per_million: 1.0\n    output_per_million: 2.0\n"), 0o600))

		table, err := LoadModelPricingTable(root)
		require.NoError(t, err)
		_, ok := table.Lookup("claude-sonnet-4-6")
		assert.False(t, ok)
		_, ok = table.Lookup("custom-model")
		assert.True(t, ok)
	})

	t.Run("negative_rate_rejected", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := paths.ModelPricingConfigPath(root)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("models:\n  bad-model:\n    input_per_million: -1.0\n"), 0o600))

		_, err := LoadModelPricingTable(root)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be a finite number >= 0")
	})

	t.Run("malformed_yaml_rejected", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := paths.ModelPricingConfigPath(root)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("models:\n  - [not valid\n"), 0o600))

		_, err := LoadModelPricingTable(root)
		require.Error(t, err)
	})

	t.Run("validate_nan_inf_rejected", func(t *testing.T) {
		require.Error(t, ValidateModelPricingRate("m", ModelPricingRate{InputPerMillion: math.NaN()}))
		require.Error(t, ValidateModelPricingRate("m", ModelPricingRate{OutputPerMillion: math.Inf(1)}))
		require.Error(t, ValidateModelPricingRate("m", ModelPricingRate{CacheWritePerMillion: -0.1}))
		require.Error(t, ValidateModelPricingRate("m", ModelPricingRate{CacheReadPerMillion: math.Inf(-1)}))
	})
}

func TestIssue2891_IngestPricingAndUnpricedBudgetStatus(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := t.TempDir()

	// Exact Issue #2891 repro transcript line with unknown future model claude-sonnet-5-5.
	line := `{"type":"assistant","sessionId":"s1","timestamp":"2026-12-14T08:00:00.000Z","message":{"id":"msg_1","model":"claude-sonnet-5-5","role":"assistant","usage":{"input_tokens":1000,"output_tokens":2000,"cache_creation_input_tokens":5000,"cache_read_input_tokens":100000}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(transcriptDir, "s1.jsonl"), []byte(line), 0o600))

	ingestRes, err := IngestHostUsage(UsageIngestOptions{
		ProjectRoot:   root,
		Vendor:        UsageVendorClaudeCode,
		TranscriptDir: transcriptDir,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, ingestRes.RecordsIngested)
	assert.Equal(t, int64(108000), ingestRes.IngestedTotalTokens)
	assert.Equal(t, 0.0, ingestRes.IngestedCostUSD)
	assert.Equal(t, 1, ingestRes.UnpricedRecords)

	// Without pricing config, summary tracks unpriced runs/tokens and budget NEVER reports OK.
	records, err := ReadUsageRecords(root)
	require.NoError(t, err)
	summary := SummarizeUsage(records)
	assert.Equal(t, 108000, summary.TotalTokens)
	assert.Equal(t, 0.0, summary.TotalCostUSD)
	assert.Equal(t, 1, summary.UnpricedRuns)
	assert.Equal(t, int64(108000), summary.UnpricedTokens)

	budgetEval, err := EvaluateUsageBudget(summary, 0.01, 0.001)
	require.NoError(t, err)
	require.NotNil(t, budgetEval)
	assert.Equal(t, BudgetStatusUnpriced, budgetEval.Status)
	assert.NotEqual(t, BudgetStatusOK, budgetEval.Status)
	assert.False(t, budgetEval.Exceeded)
	assert.Equal(t, 1, budgetEval.UnpricedRuns)
	assert.Equal(t, int64(108000), budgetEval.UnpricedTokens)
	assert.Contains(t, budgetEval.Message, "unpriced: 108000 tokens across 1 run(s)")
	assert.Contains(t, budgetEval.Message, paths.ModelPricingConfigRel())
	assert.Contains(t, budgetEval.Message, "--max-tokens")

	// Configure .zqk/config/model_pricing.yaml and apply pricing at report time without re-ingesting.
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

	pricedRecords, err := ApplyPricingToUsageRecords(root, records)
	require.NoError(t, err)
	pricedSummary := SummarizeUsage(pricedRecords)
	// Expected: (1000*3 + 2000*15 + 5000*3.75 + 100000*0.30) / 1e6 = 0.08175
	assert.InDelta(t, 0.08175, pricedSummary.TotalCostUSD, 1e-9)
	assert.Equal(t, 0, pricedSummary.UnpricedRuns)
	assert.Equal(t, int64(0), pricedSummary.UnpricedTokens)

	pricedBudget, err := EvaluateUsageBudget(pricedSummary, 0.01, 0.001)
	require.NoError(t, err)
	require.NotNil(t, pricedBudget)
	assert.Equal(t, BudgetStatusExceeded, pricedBudget.Status)
	assert.True(t, pricedBudget.Exceeded)
	assert.True(t, pricedBudget.Warning)
}

func TestEvaluateUsageBudget_MixedPricedAndUnpricedSpend(t *testing.T) {
	t.Parallel()

	t.Run("partial_unpriced_below_threshold_reports_unpriced_not_ok", func(t *testing.T) {
		summary := SummarizeUsage([]UsageRecord{
			{Model: "claude-sonnet-4-6", TotalTokens: 1000, CostUSD: 0.25, Status: "success"},
			{Model: "custom-unpriced", TotalTokens: 50000, CostUSD: 0, Status: "success"},
		})
		eval, err := EvaluateUsageBudget(summary, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusUnpriced, eval.Status)
		assert.Equal(t, 1, eval.UnpricedRuns)
		assert.Equal(t, int64(50000), eval.UnpricedTokens)
		assert.Contains(t, eval.Message, "50000 tokens across 1 run(s)")
		assert.Contains(t, eval.Message, "$0.250000")
	})

	t.Run("partial_unpriced_already_exceeded_stays_exceeded", func(t *testing.T) {
		summary := SummarizeUsage([]UsageRecord{
			{Model: "claude-sonnet-4-6", TotalTokens: 1000, CostUSD: 2.50, Status: "success"},
			{Model: "custom-unpriced", TotalTokens: 50000, CostUSD: 0, Status: "success"},
		})
		eval, err := EvaluateUsageBudget(summary, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusExceeded, eval.Status)
		assert.True(t, eval.Exceeded)
		assert.Contains(t, eval.Message, "plus 50000 unpriced tokens across 1 run(s)")
	})

	t.Run("partial_unpriced_already_warn_stays_warn", func(t *testing.T) {
		summary := SummarizeUsage([]UsageRecord{
			{Model: "claude-sonnet-4-6", TotalTokens: 1000, CostUSD: 1.50, Status: "success"},
			{Model: "custom-unpriced", TotalTokens: 50000, CostUSD: 0, Status: "success"},
		})
		eval, err := EvaluateUsageBudget(summary, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusWarn, eval.Status)
		assert.True(t, eval.Warning)
		assert.False(t, eval.Exceeded)
		assert.Contains(t, eval.Message, "plus 50000 unpriced tokens across 1 run(s)")
	})

	t.Run("direct_summary_with_zero_cost_and_positive_tokens_reports_unpriced", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalRuns: 2, TotalTokens: 25000, TotalCostUSD: 0}, 1.00, 0.50)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusUnpriced, eval.Status)
		assert.Equal(t, 2, eval.UnpricedRuns)
		assert.Equal(t, int64(25000), eval.UnpricedTokens)
	})
}

func TestIngestHostUsage_PricesKnownClaudeModelsOutOfTheBox(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := writeClaudeCodeFixtureDir(t)

	res, err := IngestHostUsage(UsageIngestOptions{
		ProjectRoot:   root,
		Vendor:        UsageVendorClaudeCode,
		TranscriptDir: transcriptDir,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.RecordsIngested)
	assert.Equal(t, 0, res.UnpricedRecords)
	assert.Greater(t, res.IngestedCostUSD, 0.0)

	records, err := ReadUsageRecords(root)
	require.NoError(t, err)
	require.Len(t, records, 3)
	for _, rec := range records {
		assert.Greater(t, rec.CostUSD, 0.0, "expected built-in pricing for model %s", rec.Model)
	}
}
