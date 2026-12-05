package swarm

import (
	"bytes"
	"encoding/csv"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestUsageLedger_AppendAndRead(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Empty project returns nil, nil before any records are written.
	empty, err := ReadUsageRecords(root)
	require.NoError(t, err)
	assert.Empty(t, empty)

	// Record with explicit token counts.
	require.NoError(t, AppendUsageRecord(root, UsageRecord{
		ExecutionID:      "exec-1",
		TaskID:           "ATK-USAGE-1",
		Provider:         "openai",
		Model:            "qwen3.8:latest",
		BaseURL:          "http://127.0.0.1:11434/v1",
		PromptTokens:     120,
		CompletionTokens: 45,
		CostUSD:          0,
		Status:           "success",
	}))

	// Record when provider omits token counts (zeros must still be serialized).
	require.NoError(t, AppendUsageRecord(root, UsageRecord{
		ExecutionID: "exec-2",
		TaskID:      "ATK-USAGE-2",
		Provider:    "openai",
		Model:       "local-model",
		Status:      "failed",
		Error:       "connection refused",
	}))

	// Verify raw JSONL contains explicit 0 token and cost_usd keys.
	raw, err := fileutil.ReadFile(paths.LLMUsageLedgerPath(root))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"prompt_tokens":0`)
	assert.Contains(t, string(raw), `"completion_tokens":0`)
	assert.Contains(t, string(raw), `"total_tokens":0`)
	assert.Contains(t, string(raw), `"cost_usd":0`)

	records, err := ReadUsageRecords(root)
	require.NoError(t, err)
	require.Len(t, records, 2)

	assert.Equal(t, "ATK-USAGE-1", records[0].TaskID)
	assert.Equal(t, "openai", records[0].Provider)
	assert.Equal(t, "qwen3.8:latest", records[0].Model)
	assert.Equal(t, 120, records[0].PromptTokens)
	assert.Equal(t, 45, records[0].CompletionTokens)
	assert.Equal(t, 165, records[0].TotalTokens)
	assert.Equal(t, 0.0, records[0].CostUSD)
	assert.NotEmpty(t, records[0].Timestamp)

	assert.Equal(t, "ATK-USAGE-2", records[1].TaskID)
	assert.Equal(t, 0, records[1].TotalTokens)
	assert.Equal(t, "failed", records[1].Status)
	assert.Equal(t, "connection refused", records[1].Error)
}

func TestParseUsageDuration(t *testing.T) {
	t.Parallel()

	d, err := ParseUsageDuration("")
	require.NoError(t, err)
	assert.Equal(t, time.Duration(0), d)

	d, err = ParseUsageDuration("24h")
	require.NoError(t, err)
	assert.Equal(t, 24*time.Hour, d)

	d, err = ParseUsageDuration("7d")
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour, d)

	d, err = ParseUsageDuration("1d12h")
	require.NoError(t, err)
	assert.Equal(t, 36*time.Hour, d)

	for _, bad := range []string{"0s", "-5h", "-2d", "0d", "notaduration", "999999999999d"} {
		_, err := ParseUsageDuration(bad)
		assert.Error(t, err, "expected error for duration %q", bad)
	}
}

func TestUsageLedger_QueryFilterAndSummarize(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// Missing ledger returns empty result and zero summary without error.
	missingRes, err := QueryUsageLedger(root, UsageFilter{Now: now})
	require.NoError(t, err)
	assert.False(t, missingRes.LedgerExists)
	assert.Empty(t, missingRes.Records)
	assert.Equal(t, 0, missingRes.MalformedLines)
	emptySummary := SummarizeUsage(missingRes.Records)
	assert.Equal(t, 0, emptySummary.TotalRuns)
	assert.Empty(t, emptySummary.ByProviderModel)
	assert.Empty(t, emptySummary.Recent)

	recordsToWrite := []UsageRecord{
		{
			Timestamp:        now.Add(-48 * time.Hour).Format(time.RFC3339),
			ExecutionID:      "exec-old",
			TaskID:           "ATK-OLD",
			Provider:         "openai",
			Model:            "gpt-4o",
			PromptTokens:     500,
			CompletionTokens: 200,
			TotalTokens:      700,
			CostUSD:          0.015,
			Status:           "success",
		},
		{
			Timestamp:        now.Add(-2 * time.Hour).Format(time.RFC3339),
			ExecutionID:      "exec-1",
			TaskID:           "ATK-100",
			Provider:         "anthropic",
			Model:            "claude-3-7-sonnet",
			PromptTokens:     1000,
			CompletionTokens: 500,
			TotalTokens:      1500,
			CostUSD:          0.0105,
			Status:           "success",
		},
		{
			Timestamp:        now.Add(-1 * time.Hour).Format(time.RFC3339),
			ExecutionID:      "exec-2",
			TaskID:           "ATK-100",
			Provider:         "openai",
			Model:            "gpt-4o-mini",
			PromptTokens:     400,
			CompletionTokens: 100,
			TotalTokens:      500,
			CostUSD:          0.002,
			Status:           "failed",
			Error:            "rate limit exceeded",
		},
		{
			Timestamp:        now.Add(-30 * time.Minute).Format(time.RFC3339),
			ExecutionID:      "exec-3",
			TaskID:           "ATK-200",
			Provider:         "anthropic",
			Model:            "claude-3-7-sonnet",
			PromptTokens:     300,
			CompletionTokens: 200,
			TotalTokens:      500,
			CostUSD:          0.0045,
			Status:           "success",
		},
		{
			Timestamp:        now.Add(-10 * time.Minute).Format(time.RFC3339),
			ExecutionID:      "exec-4",
			TaskID:           "ATK-200",
			Provider:         "google",
			Model:            "gemini-2.5-pro",
			PromptTokens:     300,
			CompletionTokens: 200,
			TotalTokens:      500,
			CostUSD:          0.003,
			Status:           "success",
		},
	}
	for _, rec := range recordsToWrite {
		require.NoError(t, AppendUsageRecord(root, rec))
	}

	// Filter by --since 24h excludes exec-old.
	recent24h, err := ReadUsageLedger(root, UsageFilter{Since: 24 * time.Hour, Now: now})
	require.NoError(t, err)
	require.Len(t, recent24h, 4)

	summary := SummarizeUsageWithLimit(recent24h, 2)
	assert.Equal(t, 4, summary.TotalRuns)
	assert.Equal(t, 3, summary.SuccessRuns)
	assert.Equal(t, 1, summary.ErrorRuns)
	assert.Equal(t, 2000, summary.PromptTokens)
	assert.Equal(t, 1000, summary.CompletionTokens)
	assert.Equal(t, 3000, summary.TotalTokens)
	assert.InDelta(t, 0.02, summary.TotalCostUSD, 1e-9)

	// Deterministic ByProviderModel ordering: TotalTokens desc, then Provider asc, then Model asc.
	// anthropic/claude-3-7-sonnet: 2000 tokens
	// google/gemini-2.5-pro: 500 tokens (google < openai)
	// openai/gpt-4o-mini: 500 tokens
	require.Len(t, summary.ByProviderModel, 3)
	assert.Equal(t, "anthropic", summary.ByProviderModel[0].Provider)
	assert.Equal(t, "claude-3-7-sonnet", summary.ByProviderModel[0].Model)
	assert.Equal(t, 2000, summary.ByProviderModel[0].TotalTokens)
	assert.Equal(t, 2, summary.ByProviderModel[0].SuccessRuns)
	assert.Equal(t, 0, summary.ByProviderModel[0].ErrorRuns)

	assert.Equal(t, "google", summary.ByProviderModel[1].Provider)
	assert.Equal(t, 500, summary.ByProviderModel[1].TotalTokens)

	assert.Equal(t, "openai", summary.ByProviderModel[2].Provider)
	assert.Equal(t, "gpt-4o-mini", summary.ByProviderModel[2].Model)
	assert.Equal(t, 500, summary.ByProviderModel[2].TotalTokens)
	assert.Equal(t, 1, summary.ByProviderModel[2].ErrorRuns)

	// Recent is capped at 2 and ordered newest-first.
	require.Len(t, summary.Recent, 2)
	assert.Equal(t, "exec-4", summary.Recent[0].ExecutionID)
	assert.Equal(t, "exec-3", summary.Recent[1].ExecutionID)

	// Filter by TaskID, Provider, Model, Status.
	byTask, err := ReadUsageLedger(root, UsageFilter{TaskID: "atk-100"})
	require.NoError(t, err)
	assert.Len(t, byTask, 2)

	byProvider, err := ReadUsageLedger(root, UsageFilter{Provider: "OPENAI"})
	require.NoError(t, err)
	assert.Len(t, byProvider, 2)

	byModel, err := ReadUsageLedger(root, UsageFilter{Model: "gpt-4o-mini"})
	require.NoError(t, err)
	assert.Len(t, byModel, 1)

	byStatus, err := ReadUsageLedger(root, UsageFilter{Status: "failed"})
	require.NoError(t, err)
	require.Len(t, byStatus, 1)
	assert.Equal(t, "exec-2", byStatus[0].ExecutionID)
}

func TestUsageLedger_MalformedJSONLResilience(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))

	content := "\n" +
		`{"timestamp":"2026-12-05T10:00:00Z","task_id":"ATK-1","provider":"openai","model":"gpt-4o","prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost_usd":0.001,"status":"success"}` + "\n" +
		"   \n" +
		"{not valid json\n" +
		`{"timestamp":"2026-12-05T11:00:00Z","task_id":"ATK-2","provider":"anthropic","model":"claude","prompt_tokens":20,"completion_tokens":10,"total_tokens":30,"cost_usd":0.002,"status":"failed","error":"boom"}` + "\n" +
		"truncated-garbage\n"

	require.NoError(t, fileutil.WriteSecureFile(ledgerPath, []byte(content)))

	res, err := QueryUsageLedger(root, UsageFilter{})
	require.NoError(t, err)
	assert.True(t, res.LedgerExists)
	assert.Equal(t, 2, res.MalformedLines)
	require.Len(t, res.Records, 2)

	summary := SummarizeUsage(res.Records)
	assert.Equal(t, 2, summary.TotalRuns)
	assert.Equal(t, 1, summary.SuccessRuns)
	assert.Equal(t, 1, summary.ErrorRuns)
	assert.Equal(t, 45, summary.TotalTokens)
	assert.InDelta(t, 0.003, summary.TotalCostUSD, 1e-9)
}

func TestEvaluateUsageBudget(t *testing.T) {
	t.Parallel()

	t.Run("disabled when both thresholds are zero", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 1.50}, 0, 0)
		require.NoError(t, err)
		assert.Nil(t, eval)
	})

	t.Run("ok within max and below warn", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 0.50}, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusOK, eval.Status)
		assert.False(t, eval.Exceeded)
		assert.False(t, eval.Warning)
		assert.InDelta(t, 0.50, eval.ActualCostUSD, 1e-9)
		assert.InDelta(t, 2.00, eval.MaxCostUSD, 1e-9)
		assert.InDelta(t, 1.00, eval.WarnCostUSD, 1e-9)
		assert.InDelta(t, 25.0, eval.PercentOfMax, 1e-9)
		assert.Contains(t, eval.Message, "within budget limit")
	})

	t.Run("exact equality to max is not exceeded", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 2.00}, 2.00, 0)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusOK, eval.Status)
		assert.False(t, eval.Exceeded)
		assert.InDelta(t, 100.0, eval.PercentOfMax, 1e-9)
	})

	t.Run("warn-only threshold met", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 1.00}, 0, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusWarn, eval.Status)
		assert.False(t, eval.Exceeded)
		assert.True(t, eval.Warning)
		assert.Equal(t, 0.0, eval.PercentOfMax)
		assert.Contains(t, eval.Message, "reached warning threshold")
	})

	t.Run("warn triggered with max configured", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 1.50}, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusWarn, eval.Status)
		assert.False(t, eval.Exceeded)
		assert.True(t, eval.Warning)
		assert.InDelta(t, 75.0, eval.PercentOfMax, 1e-9)
		assert.Contains(t, eval.Message, "reached warning threshold")
	})

	t.Run("exceeded max cost", func(t *testing.T) {
		eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 2.50}, 2.00, 1.00)
		require.NoError(t, err)
		require.NotNil(t, eval)
		assert.Equal(t, BudgetStatusExceeded, eval.Status)
		assert.True(t, eval.Exceeded)
		assert.True(t, eval.Warning)
		assert.InDelta(t, 125.0, eval.PercentOfMax, 1e-9)
		assert.Contains(t, eval.Message, "exceeded max budget")
	})

	t.Run("negative NaN and infinite thresholds fail closed", func(t *testing.T) {
		cases := []struct {
			name string
			max  float64
			warn float64
		}{
			{"negative max", -0.01, 0},
			{"negative warn", 0, -1.0},
			{"nan max", math.NaN(), 0},
			{"inf warn", 0, math.Inf(1)},
			{"neg inf max", math.Inf(-1), 0},
		}
		for _, tc := range cases {
			eval, err := EvaluateUsageBudget(UsageSummary{TotalCostUSD: 0.1}, tc.max, tc.warn)
			assert.Error(t, err, tc.name)
			assert.Nil(t, eval, tc.name)
		}
	})
}

func TestWriteUsageRecordsCSV(t *testing.T) {
	t.Parallel()

	wantHeader := []string{
		"timestamp",
		"task_id",
		"provider",
		"model",
		"status",
		"prompt_tokens",
		"completion_tokens",
		"total_tokens",
		"cost_usd",
		"duration_ms",
		"error",
	}

	t.Run("nil writer fails closed", func(t *testing.T) {
		err := WriteUsageRecordsCSV(nil, nil)
		require.Error(t, err)
	})

	t.Run("empty records emits header only", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, WriteUsageRecordsCSV(&buf, nil))

		rows, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, wantHeader, rows[0])
	})

	t.Run("encodes rows with escaping and computed total tokens", func(t *testing.T) {
		var buf bytes.Buffer
		records := []UsageRecord{
			{
				Timestamp:        "2026-12-05T10:00:00Z",
				TaskID:           "ATK-1",
				Provider:         "anthropic",
				Model:            "claude-3-7-sonnet",
				Status:           "success",
				PromptTokens:     200,
				CompletionTokens: 100,
				TotalTokens:      0, // should fall back to prompt + completion
				CostUSD:          0.00525,
				DurationMs:       1420,
			},
			{
				Timestamp:        "2026-12-05T10:05:00Z",
				TaskID:           "ATK-2",
				Provider:         "openai",
				Model:            "gpt-4o-mini",
				Status:           "failed",
				PromptTokens:     50,
				CompletionTokens: 0,
				TotalTokens:      50,
				CostUSD:          0.0001,
				DurationMs:       350,
				Error:            `rate limit, retry "later"`,
			},
		}

		require.NoError(t, WriteUsageRecordsCSV(&buf, records))
		rows, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 3)
		assert.Equal(t, wantHeader, rows[0])
		assert.Equal(t, []string{
			"2026-12-05T10:00:00Z", "ATK-1", "anthropic", "claude-3-7-sonnet", "success",
			"200", "100", "300", "0.005250", "1420", "",
		}, rows[1])
		assert.Equal(t, []string{
			"2026-12-05T10:05:00Z", "ATK-2", "openai", "gpt-4o-mini", "failed",
			"50", "0", "50", "0.000100", "350", `rate limit, retry "later"`,
		}, rows[2])
	})
}
