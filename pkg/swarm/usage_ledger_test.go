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

func TestFormatUsageCSV(t *testing.T) {
	t.Parallel()

	t.Run("nil writer fails closed", func(t *testing.T) {
		err := FormatUsageCSV(nil, nil)
		require.Error(t, err)
	})

	t.Run("empty ledger still emits header row", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, FormatUsageCSV(&buf, nil))

		rows, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, UsageCSVHeader(), rows[0])
	})

	t.Run("formats rows derives total tokens and escapes special characters", func(t *testing.T) {
		records := []UsageRecord{
			{
				Timestamp:        "2026-12-05T10:00:00Z",
				ExecutionID:      "exec-1",
				SessionID:        "sess-1",
				TaskID:           "ATK-1",
				Provider:         "anthropic",
				Model:            "claude-3-7-sonnet",
				PromptTokens:     120,
				CompletionTokens: 80,
				// TotalTokens intentionally 0 to verify derived sum.
				CostUSD: 0.0123456,
				Status:  "success",
			},
			{
				Timestamp:        "2026-12-05T10:05:00Z",
				ExecutionID:      "exec-2",
				SessionID:        "sess-2",
				TaskID:           "ATK-2",
				Provider:         "openai",
				Model:            "gpt-4o",
				PromptTokens:     50,
				CompletionTokens: 0,
				TotalTokens:      50,
				CostUSD:          0.0005,
				Status:           "failed",
				Error:            "rate limit, \"retry\" after\n5s",
			},
		}

		var buf bytes.Buffer
		require.NoError(t, FormatUsageCSV(&buf, records))

		rows, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 3)
		assert.Equal(t, UsageCSVHeader(), rows[0])
		assert.Equal(t, []string{
			"2026-12-05T10:00:00Z",
			"exec-1",
			"sess-1",
			"ATK-1",
			"anthropic",
			"claude-3-7-sonnet",
			"120",
			"80",
			"200",
			"0.012346",
			"success",
			"",
		}, rows[1])
		assert.Equal(t, []string{
			"2026-12-05T10:05:00Z",
			"exec-2",
			"sess-2",
			"ATK-2",
			"openai",
			"gpt-4o",
			"50",
			"0",
			"50",
			"0.000500",
			"failed",
			"rate limit, \"retry\" after\n5s",
		}, rows[2])
	})

	t.Run("neutralizes CSV formula injection in text cells while keeping numeric columns plain", func(t *testing.T) {
		records := []UsageRecord{
			{
				Timestamp:        "2026-12-05T10:10:00Z",
				ExecutionID:      `=HYPERLINK("http://evil.example/","x")`,
				SessionID:        "\t=1+1",
				TaskID:           "+SUM(1+1)",
				Provider:         "@cmd",
				Model:            "-2+3",
				PromptTokens:     7,
				CompletionTokens: 3,
				TotalTokens:      10,
				CostUSD:          0,
				Status:           "success",
				Error:            "\r=1+1",
			},
			{
				Timestamp:        "2026-12-05T10:11:00Z",
				ExecutionID:      "  =CMD|' /C calc'!A0",
				SessionID:        "sess-clean",
				TaskID:           "BLI-123",
				Provider:         "anthropic",
				Model:            "gpt-4o",
				PromptTokens:     42,
				CompletionTokens: 8,
				TotalTokens:      50,
				CostUSD:          0.00125,
				Status:           "success",
				Error:            "",
			},
		}

		var buf bytes.Buffer
		require.NoError(t, FormatUsageCSV(&buf, records))

		rows, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 3)
		assert.Equal(t, UsageCSVHeader(), rows[0])

		assert.Equal(t, []string{
			"2026-12-05T10:10:00Z",
			`'=HYPERLINK("http://evil.example/","x")`,
			"'\t=1+1",
			"'+SUM(1+1)",
			"'@cmd",
			"'-2+3",
			"7",
			"3",
			"10",
			"0.000000",
			"success",
			"'\r=1+1",
		}, rows[1])

		assert.Equal(t, []string{
			"2026-12-05T10:11:00Z",
			"'  =CMD|' /C calc'!A0",
			"sess-clean",
			"BLI-123",
			"anthropic",
			"gpt-4o",
			"42",
			"8",
			"50",
			"0.001250",
			"success",
			"",
		}, rows[2])
	})
}

func TestNeutralizeCSVFormulaCell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty string", in: "", want: ""},
		{name: "equals formula", in: `=HYPERLINK("http://evil.example/","x")`, want: `'=HYPERLINK("http://evil.example/","x")`},
		{name: "plus formula", in: "+SUM(1+1)", want: "'+SUM(1+1)"},
		{name: "minus formula", in: "-2+3", want: "'-2+3"},
		{name: "at formula", in: "@cmd", want: "'@cmd"},
		{name: "tab formula", in: "\t=1+1", want: "'\t=1+1"},
		{name: "cr formula", in: "\r=1+1", want: "'\r=1+1"},
		{name: "leading spaces before equals", in: "  =1+1", want: "'  =1+1"},
		{name: "leading newline before plus", in: "\n+1+1", want: "'\n+1+1"},
		{name: "benign model", in: "gpt-4o", want: "gpt-4o"},
		{name: "benign provider", in: "anthropic", want: "anthropic"},
		{name: "benign status", in: "success", want: "success"},
		{name: "benign task id", in: "BLI-123", want: "BLI-123"},
		{name: "benign leading space text", in: "  hello", want: "  hello"},
		{name: "spaces only", in: "   ", want: "   "},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, neutralizeCSVFormulaCell(tc.in))
		})
	}
}

func TestSummarizeUsageByPlan(t *testing.T) {
	t.Parallel()

	t.Run("empty records returns empty slice", func(t *testing.T) {
		rollups := SummarizeUsageByPlan(nil)
		assert.NotNil(t, rollups)
		assert.Empty(t, rollups)
	})

	t.Run("unassigned fallback and deterministic multi-plan sort with share pct", func(t *testing.T) {
		records := []UsageRecord{
			// PRI-BETA: $0.50, 2000 tokens, 2 calls (1 error)
			{
				PlanID:           "PRI-BETA",
				TaskID:           "ATK-1",
				PromptTokens:     700,
				CompletionTokens: 300,
				CostUSD:          0.30,
				Status:           "success",
			},
			{
				PlanID:      "PRI-BETA",
				TaskID:      "ATK-2",
				TotalTokens: 1000,
				CostUSD:     0.20,
				Status:      "failed",
				Error:       "timeout",
			},
			// PRI-ALPHA: $0.50, 2000 tokens (ties CostUSD & TotalTokens with PRI-BETA -> PRI-ALPHA < PRI-BETA)
			{
				TaskID:      "PRI-ALPHA/ATK-9",
				TotalTokens: 2000,
				CostUSD:     0.50,
				Status:      "success",
			},
			// PRI-TOP: $1.00, 1500 tokens (highest CostUSD -> first)
			{
				PlanID:      "PRI-TOP",
				TotalTokens: 1500,
				CostUSD:     1.00,
				Status:      "success",
			},
			// BLI-ONLY: $0.50, 3000 tokens (same CostUSD as PRI-ALPHA/BETA, higher TotalTokens -> second)
			{
				BLIID:       "BLI-ONLY",
				TotalTokens: 3000,
				CostUSD:     0.50,
				Status:      "success",
			},
			// Unassigned (regular ATK task with no PlanID or BLIID): $0.00, 500 tokens -> last
			{
				TaskID:      "ATK-UNASSIGNED",
				TotalTokens: 500,
				CostUSD:     0.00,
				Status:      "success",
			},
		}

		// Total cost = 1.00 + 0.50 + 0.50 + 0.50 + 0.00 = 2.50
		rollups := SummarizeUsageByPlan(records)
		require.Len(t, rollups, 5)

		assert.Equal(t, "PRI-TOP", rollups[0].PlanID)
		assert.Equal(t, 1, rollups[0].Calls)
		assert.Equal(t, 0, rollups[0].ErrorCalls)
		assert.Equal(t, int64(1500), rollups[0].TotalTokens)
		assert.InDelta(t, 1.00, rollups[0].CostUSD, 1e-9)
		assert.InDelta(t, 40.0, rollups[0].SharePct, 1e-9)

		assert.Equal(t, "BLI-ONLY", rollups[1].PlanID)
		assert.Equal(t, int64(3000), rollups[1].TotalTokens)
		assert.InDelta(t, 0.50, rollups[1].CostUSD, 1e-9)
		assert.InDelta(t, 20.0, rollups[1].SharePct, 1e-9)

		assert.Equal(t, "PRI-ALPHA", rollups[2].PlanID)
		assert.Equal(t, int64(2000), rollups[2].TotalTokens)
		assert.InDelta(t, 0.50, rollups[2].CostUSD, 1e-9)
		assert.InDelta(t, 20.0, rollups[2].SharePct, 1e-9)

		assert.Equal(t, "PRI-BETA", rollups[3].PlanID)
		assert.Equal(t, 2, rollups[3].Calls)
		assert.Equal(t, 1, rollups[3].ErrorCalls)
		assert.Equal(t, int64(2000), rollups[3].TotalTokens)
		assert.InDelta(t, 0.50, rollups[3].CostUSD, 1e-9)
		assert.InDelta(t, 20.0, rollups[3].SharePct, 1e-9)

		assert.Equal(t, UnassignedPlanLabel, rollups[4].PlanID)
		assert.Equal(t, 1, rollups[4].Calls)
		assert.Equal(t, int64(500), rollups[4].TotalTokens)
		assert.InDelta(t, 0.0, rollups[4].CostUSD, 1e-9)
		assert.InDelta(t, 0.0, rollups[4].SharePct, 1e-9)
	})

	t.Run("zero-cost local models fall back to token share", func(t *testing.T) {
		records := []UsageRecord{
			{PlanID: "PRI-LOCAL-A", TotalTokens: 750, CostUSD: 0, Status: "success"},
			{TotalTokens: 250, CostUSD: 0, Status: "success"},
		}
		rollups := SummarizeUsageByPlan(records)
		require.Len(t, rollups, 2)
		assert.Equal(t, "PRI-LOCAL-A", rollups[0].PlanID)
		assert.InDelta(t, 75.0, rollups[0].SharePct, 1e-9)
		assert.Equal(t, UnassignedPlanLabel, rollups[1].PlanID)
		assert.InDelta(t, 25.0, rollups[1].SharePct, 1e-9)
	})
}

func TestComputeBurnRate(t *testing.T) {
	t.Parallel()

	t.Run("24h window", func(t *testing.T) {
		proj := ComputeBurnRate(UsageSummary{
			TotalRuns:    10,
			TotalTokens:  50000,
			TotalCostUSD: 2.00,
		}, 24*time.Hour)

		assert.InDelta(t, 24.0, proj.WindowHours, 1e-9)
		assert.InDelta(t, 2.00, proj.DailyCostUSD, 1e-9)
		assert.InDelta(t, 14.00, proj.WeeklyCostUSD, 1e-9)
		assert.InDelta(t, 60.00, proj.MonthlyCostUSD, 1e-9)
		assert.Equal(t, int64(50000), proj.DailyTokens)
	})

	t.Run("6h window extrapolation", func(t *testing.T) {
		proj := ComputeBurnRate(UsageSummary{
			TotalRuns:    4,
			TotalTokens:  12500,
			TotalCostUSD: 1.50,
		}, 6*time.Hour)

		assert.InDelta(t, 6.0, proj.WindowHours, 1e-9)
		assert.InDelta(t, 6.00, proj.DailyCostUSD, 1e-9)
		assert.InDelta(t, 42.00, proj.WeeklyCostUSD, 1e-9)
		assert.InDelta(t, 180.00, proj.MonthlyCostUSD, 1e-9)
		assert.Equal(t, int64(50000), proj.DailyTokens)
	})

	t.Run("zero window negative window and zero runs are safe without NaN or Inf", func(t *testing.T) {
		cases := []struct {
			name    string
			summary UsageSummary
			window  time.Duration
		}{
			{"zero window", UsageSummary{TotalRuns: 3, TotalTokens: 1000, TotalCostUSD: 1.0}, 0},
			{"negative window", UsageSummary{TotalRuns: 3, TotalTokens: 1000, TotalCostUSD: 1.0}, -1 * time.Hour},
			{"zero runs", UsageSummary{TotalRuns: 0, TotalTokens: 0, TotalCostUSD: 0}, 24 * time.Hour},
			{"nan cost", UsageSummary{TotalRuns: 1, TotalTokens: 100, TotalCostUSD: math.NaN()}, 24 * time.Hour},
			{"inf cost", UsageSummary{TotalRuns: 1, TotalTokens: 100, TotalCostUSD: math.Inf(1)}, 24 * time.Hour},
		}

		for _, tc := range cases {
			proj := ComputeBurnRate(tc.summary, tc.window)
			assert.False(t, math.IsNaN(proj.WindowHours) || math.IsInf(proj.WindowHours, 0), tc.name)
			assert.False(t, math.IsNaN(proj.DailyCostUSD) || math.IsInf(proj.DailyCostUSD, 0), tc.name)
			assert.False(t, math.IsNaN(proj.WeeklyCostUSD) || math.IsInf(proj.WeeklyCostUSD, 0), tc.name)
			assert.False(t, math.IsNaN(proj.MonthlyCostUSD) || math.IsInf(proj.MonthlyCostUSD, 0), tc.name)
			assert.GreaterOrEqual(t, proj.DailyTokens, int64(0), tc.name)
			if tc.window <= 0 || tc.summary.TotalRuns == 0 {
				assert.Equal(t, BurnRateProjection{}, proj, tc.name)
			}
		}
	})

	t.Run("infer usage window from timestamps", func(t *testing.T) {
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		assert.Equal(t, time.Duration(0), InferUsageWindow(nil))
		assert.Equal(t, time.Duration(0), InferUsageWindow([]UsageRecord{
			{Timestamp: now.Format(time.RFC3339)},
		}))
		assert.Equal(t, 6*time.Hour, InferUsageWindow([]UsageRecord{
			{Timestamp: now.Add(-6 * time.Hour).Format(time.RFC3339)},
			{Timestamp: "invalid-ts"},
			{Timestamp: now.Format(time.RFC3339)},
		}))
	})
}

func TestSummarizeUsageByModelTier(t *testing.T) {
	t.Parallel()

	t.Run("empty input returns empty slice and nil model routing summary", func(t *testing.T) {
		assert.Empty(t, SummarizeUsageByModelTier(nil))
		assert.Empty(t, SummarizeUsageByModelTier([]UsageRecord{}))
		assert.Nil(t, SummarizeModelRouting(nil))
		assert.Nil(t, SummarizeModelRouting([]UsageRecord{}))
	})

	t.Run("aggregates hit rates p50 p95 latency tokens cost and canonical tier order", func(t *testing.T) {
		records := []UsageRecord{
			// Unspecified (no model_tier, no resolved_model_routing, no latency)
			{
				Provider:         "openai",
				Model:            "gpt-4o",
				PromptTokens:     100,
				CompletionTokens: 50,
				TotalTokens:      150,
				CostUSD:          0.10,
				Status:           "success",
			},
			// Fast via resolved_model_routing parsing (model_tier omitted)
			{
				Provider:             "anthropic",
				Model:                "claude-haiku-4-5",
				ResolvedModelRouting: "Model Routing: tier=fast, model=haiku, source=task_field (host: claude_code)",
				LatencyMS:            50.0,
				PromptTokens:         200,
				CompletionTokens:     100,
				TotalTokens:          300,
				CostUSD:              0.05,
				Status:               "success",
			},
			{
				Provider:             "anthropic",
				Model:                "claude-haiku-4-5",
				ModelTier:            "tier_3_light",
				ResolvedModelRouting: "Model Routing: tier=fast, model=haiku, source=cli_tier (host: claude_code)",
				LatencyMS:            150.0,
				PromptTokens:         100,
				CompletionTokens:     50,
				TotalTokens:          150,
				CostUSD:              0.05,
				Status:               "failed",
				Error:                "rate limit",
			},
			// Standard: 2 runs, 1 resolved routing hit, 1 miss; 4 latency values tested separately
			{
				Provider:             "anthropic",
				Model:                "claude-sonnet-4-6",
				ModelTier:            "standard",
				ResolvedModelRouting: "Model Routing (advisory; host dispatch model=haiku): tier=standard, model=sonnet, source=task_field (host: claude_code)",
				LatencyMS:            200.0,
				PromptTokens:         400,
				CompletionTokens:     200,
				CacheCreationTokens:  50,
				CacheReadTokens:      100,
				TotalTokens:          750,
				CostUSD:              0.20,
				Status:               "success",
			},
			{
				Provider:         "anthropic",
				Model:            "claude-sonnet-4-6",
				ModelTier:        "tier_2_simple",
				LatencyMS:        400.0,
				PromptTokens:     300,
				CompletionTokens: 100,
				TotalTokens:      400,
				CostUSD:          0.10,
				Status:           "success",
			},
			// Heavy: 1 run via legacy alias + resolved routing + NaN cost sanitized safely
			{
				Provider:             "anthropic",
				Model:                "claude-opus-4-6",
				ModelTier:            "tier_1_complex",
				ResolvedModelRouting: "Model Routing: tier=heavy, model=opus, source=cli_model (host: claude_code)",
				LatencyMS:            850.556,
				PromptTokens:         500,
				CompletionTokens:     500,
				TotalTokens:          1000,
				CostUSD:              0.50,
				Status:               "success",
			},
		}

		summary := SummarizeUsage(records)
		require.NotNil(t, summary.ModelRouting)
		assert.Equal(t, 6, summary.ModelRouting.TotalRuns)
		assert.Equal(t, 4, summary.ModelRouting.ResolvedRoutingCount)
		assert.InDelta(t, 66.67, summary.ModelRouting.RoutingHitRatePct, 0.01)
		assert.Equal(t, 5, summary.ModelRouting.LatencySamples)
		// Sorted latencies: [50, 150, 200, 400, 850.556] -> p50 = idx 2 (200), p95 = idx 4 (850.56)
		assert.InDelta(t, 200.0, summary.ModelRouting.P50LatencyMS, 0.01)
		assert.InDelta(t, 850.56, summary.ModelRouting.P95LatencyMS, 0.01)

		// Canonical order: heavy, standard, fast, unspecified
		require.Len(t, summary.ByModelTier, 4)
		assert.Equal(t, UsageModelTierHeavy, summary.ByModelTier[0].ModelTier)
		assert.Equal(t, UsageModelTierStandard, summary.ByModelTier[1].ModelTier)
		assert.Equal(t, UsageModelTierFast, summary.ByModelTier[2].ModelTier)
		assert.Equal(t, UsageModelTierUnspecified, summary.ByModelTier[3].ModelTier)

		// Heavy assertions
		heavy := summary.ByModelTier[0]
		assert.Equal(t, 1, heavy.Runs)
		assert.Equal(t, 1, heavy.SuccessRuns)
		assert.Equal(t, 0, heavy.ErrorRuns)
		assert.Equal(t, 1, heavy.ResolvedRoutingCount)
		assert.InDelta(t, 100.0, heavy.RoutingHitRatePct, 0.01)
		assert.Equal(t, 1, heavy.LatencySamples)
		assert.InDelta(t, 850.56, heavy.P50LatencyMS, 0.01)
		assert.InDelta(t, 850.56, heavy.P95LatencyMS, 0.01)
		assert.Equal(t, int64(500), heavy.PromptTokens)
		assert.Equal(t, int64(500), heavy.CompletionTokens)
		assert.Equal(t, int64(1000), heavy.TotalTokens)
		assert.InDelta(t, 0.50, heavy.CostUSD, 1e-9)
		assert.InDelta(t, 50.0, heavy.SharePct, 0.01)

		// Standard assertions
		std := summary.ByModelTier[1]
		assert.Equal(t, 2, std.Runs)
		assert.Equal(t, 1, std.ResolvedRoutingCount)
		assert.InDelta(t, 50.0, std.RoutingHitRatePct, 0.01)
		assert.Equal(t, 2, std.LatencySamples)
		assert.InDelta(t, 200.0, std.P50LatencyMS, 0.01)
		assert.InDelta(t, 400.0, std.P95LatencyMS, 0.01)
		assert.Equal(t, int64(700), std.PromptTokens)
		assert.Equal(t, int64(300), std.CompletionTokens)
		assert.Equal(t, int64(50), std.CacheCreationTokens)
		assert.Equal(t, int64(100), std.CacheReadTokens)
		assert.Equal(t, int64(1150), std.TotalTokens)
		assert.InDelta(t, 0.30, std.CostUSD, 1e-9)
		assert.InDelta(t, 30.0, std.SharePct, 0.01)

		// Fast assertions
		fast := summary.ByModelTier[2]
		assert.Equal(t, 2, fast.Runs)
		assert.Equal(t, 1, fast.SuccessRuns)
		assert.Equal(t, 1, fast.ErrorRuns)
		assert.Equal(t, 2, fast.ResolvedRoutingCount)
		assert.InDelta(t, 100.0, fast.RoutingHitRatePct, 0.01)
		assert.Equal(t, 2, fast.LatencySamples)
		assert.InDelta(t, 50.0, fast.P50LatencyMS, 0.01)
		assert.InDelta(t, 150.0, fast.P95LatencyMS, 0.01)
		assert.InDelta(t, 0.10, fast.CostUSD, 1e-9)
		assert.InDelta(t, 10.0, fast.SharePct, 0.01)

		// Unspecified assertions
		unspec := summary.ByModelTier[3]
		assert.Equal(t, 1, unspec.Runs)
		assert.Equal(t, 0, unspec.ResolvedRoutingCount)
		assert.InDelta(t, 0.0, unspec.RoutingHitRatePct, 0.01)
		assert.Equal(t, 0, unspec.LatencySamples)
		assert.Equal(t, 0.0, unspec.P50LatencyMS)
		assert.Equal(t, 0.0, unspec.P95LatencyMS)
		assert.InDelta(t, 0.10, unspec.CostUSD, 1e-9)
		assert.InDelta(t, 10.0, unspec.SharePct, 0.01)
	})

	t.Run("zero cost falls back to token share and ignores invalid latency and cost values", func(t *testing.T) {
		records := []UsageRecord{
			{ModelTier: "heavy", TotalTokens: 300, CostUSD: math.NaN(), LatencyMS: math.NaN(), Status: "success"},
			{ModelTier: "fast", TotalTokens: 100, CostUSD: math.Inf(1), LatencyMS: -50, Status: "success"},
			{ModelTier: "unknown_custom", ResolvedModelRouting: "no-tier-key", TotalTokens: 0, CostUSD: 0, LatencyMS: math.Inf(1), Status: "success"},
		}
		rollups := SummarizeUsageByModelTier(records)
		require.Len(t, rollups, 3)
		assert.Equal(t, UsageModelTierHeavy, rollups[0].ModelTier)
		assert.InDelta(t, 75.0, rollups[0].SharePct, 0.01)
		assert.Equal(t, 0, rollups[0].LatencySamples)
		assert.Equal(t, UsageModelTierFast, rollups[1].ModelTier)
		assert.InDelta(t, 25.0, rollups[1].SharePct, 0.01)
		assert.Equal(t, UsageModelTierUnspecified, rollups[2].ModelTier)
		assert.Equal(t, 1, rollups[2].ResolvedRoutingCount)
		assert.InDelta(t, 100.0, rollups[2].RoutingHitRatePct, 0.01)
		assert.InDelta(t, 0.0, rollups[2].SharePct, 0.01)

		// Zero cost and zero tokens -> 0 share without NaN
		zeroRollups := SummarizeUsageByModelTier([]UsageRecord{{ModelTier: "standard", Status: "success"}})
		require.Len(t, zeroRollups, 1)
		assert.Equal(t, 0.0, zeroRollups[0].SharePct)
	})

	t.Run("percentile edge cases and sort rank", func(t *testing.T) {
		assert.Equal(t, 0.0, computePercentileMS(nil, 50))
		assert.Equal(t, 0.0, computePercentileMS([]float64{10, 20}, 0))
		assert.Equal(t, 10.0, computePercentileMS([]float64{10, 20}, 1))
		assert.Equal(t, 20.0, computePercentileMS([]float64{10, 20}, 200))
		assert.Equal(t, 4, modelTierSortRank("custom-other"))

		// 20 samples: 10..200 -> p50 = 100, p95 = 190
		samples := make([]float64, 20)
		for i := range samples {
			samples[i] = float64((i + 1) * 10)
		}
		assert.Equal(t, 100.0, computePercentileMS(samples, 50))
		assert.Equal(t, 190.0, computePercentileMS(samples, 95))
	})

	t.Run("UsageFilter ModelTier matches canonical aliases and unspecified", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, AppendUsageRecord(root, UsageRecord{
			Provider:             "anthropic",
			Model:                "claude-opus-4-6",
			ModelTier:            "heavy",
			ResolvedModelRouting: "Model Routing: tier=heavy, model=opus, source=task_field (host: claude_code)",
			Status:               "success",
		}))
		require.NoError(t, AppendUsageRecord(root, UsageRecord{
			Provider: "openai",
			Model:    "gpt-4o",
			Status:   "success",
		}))

		heavyRecs, err := ReadUsageLedger(root, UsageFilter{ModelTier: "tier_1_complex"})
		require.NoError(t, err)
		require.Len(t, heavyRecs, 1)
		assert.Equal(t, "heavy", heavyRecs[0].ModelTier)

		unspecRecs, err := ReadUsageLedger(root, UsageFilter{ModelTier: UsageModelTierUnspecified})
		require.NoError(t, err)
		require.Len(t, unspecRecs, 1)
		assert.Equal(t, "gpt-4o", unspecRecs[0].Model)

		noneRecs, err := ReadUsageLedger(root, UsageFilter{ModelTier: "nonexistent"})
		require.NoError(t, err)
		assert.Empty(t, noneRecs)
	})
}
