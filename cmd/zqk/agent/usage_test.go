package agent_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/agent"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func execUsageCmd(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	cmd := agent.NewUsageCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs(args)

	var outBuf, errBuf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)

	err := cmd.Execute()
	return outBuf.String(), err
}

func TestAgentUsageCmd_RegisteredOnAgentRoot(t *testing.T) {
	t.Parallel()

	rootCmd := agent.NewAgentCmd()
	found := false
	for _, sub := range rootCmd.Commands() {
		if sub.Name() == "usage" {
			found = true
			break
		}
	}
	assert.True(t, found, "expected `usage` subcommand registered on `agent` command")
}

func TestAgentUsageCmd_MissingLedgerGraceful(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	out, err := execUsageCmd(t, root)
	require.NoError(t, err)
	assert.Contains(t, out, "LLM Usage Analytics")
	assert.Contains(t, out, "0 total (0 success, 0 errors)")
	assert.Contains(t, out, "No LLM usage records found")

	jsonOut, err := execUsageCmd(t, root, "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	assert.Equal(t, 0, summary.TotalRuns)
	assert.Empty(t, summary.ByProviderModel)
	assert.Empty(t, summary.Recent)
}

func TestAgentUsageCmd_FiltersAndFormats(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()

	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-72 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-stale",
		TaskID:           "ATK-STALE",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     1000,
		CompletionTokens: 500,
		TotalTokens:      1500,
		CostUSD:          0.02,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-1",
		TaskID:           "ATK-1",
		Provider:         "anthropic",
		Model:            "claude-3-7-sonnet",
		PromptTokens:     200,
		CompletionTokens: 100,
		TotalTokens:      300,
		CostUSD:          0.005,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-30 * time.Minute).Format(time.RFC3339),
		ExecutionID:      "exec-2",
		TaskID:           "ATK-2",
		Provider:         "openai",
		Model:            "gpt-4o-mini",
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
		CostUSD:          0.001,
		Status:           "failed",
		Error:            "upstream timeout",
	}))

	// Table output with --since 24h excludes exec-stale.
	tableOut, err := execUsageCmd(t, root, "--since", "24h")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "2 total (1 success, 1 errors)")
	assert.Contains(t, tableOut, "450 total (300 prompt, 150 completion)")
	assert.Contains(t, tableOut, "anthropic")
	assert.Contains(t, tableOut, "claude-3-7-sonnet")
	assert.Contains(t, tableOut, "openai")
	assert.Contains(t, tableOut, "gpt-4o-mini")
	assert.Contains(t, tableOut, "upstream timeout")
	assert.NotContains(t, tableOut, "ATK-STALE")

	// JSON output with --provider and --status.
	jsonOut, err := execUsageCmd(t, root, "--provider", "openai", "--status", "failed", "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	assert.Equal(t, 1, summary.TotalRuns)
	assert.Equal(t, 0, summary.SuccessRuns)
	assert.Equal(t, 1, summary.ErrorRuns)
	assert.Equal(t, 150, summary.TotalTokens)
	assert.InDelta(t, 0.001, summary.TotalCostUSD, 1e-9)
	require.Len(t, summary.ByProviderModel, 1)
	assert.Equal(t, "gpt-4o-mini", summary.ByProviderModel[0].Model)
	require.Len(t, summary.Recent, 1)
	assert.Equal(t, "ATK-2", summary.Recent[0].TaskID)

	// YAML output with --task-id and --limit 0.
	yamlOut, err := execUsageCmd(t, root, "--task-id", "ATK-1", "--limit", "0", "-f", "yaml")
	require.NoError(t, err)
	var yamlSummary swarm.UsageSummary
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlSummary))
	assert.Equal(t, 1, yamlSummary.TotalRuns)
	assert.Equal(t, 300, yamlSummary.TotalTokens)
	assert.Empty(t, yamlSummary.Recent)

	// Filter by --model.
	modelOut, err := execUsageCmd(t, root, "--model", "claude-3-7-sonnet", "-f", "json")
	require.NoError(t, err)
	var modelSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(modelOut), &modelSummary))
	assert.Equal(t, 1, modelSummary.TotalRuns)
	assert.Equal(t, "ATK-1", modelSummary.Recent[0].TaskID)
}

func TestAgentUsageCmd_MalformedLinesAndInvalidFlags(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))

	raw := `{"timestamp":"2026-12-05T10:00:00Z","task_id":"ATK-OK","provider":"openai","model":"gpt-4o","prompt_tokens":50,"completion_tokens":25,"total_tokens":75,"cost_usd":0.002,"status":"success"}` + "\n" +
		"{corrupted-json-line\n"
	require.NoError(t, fileutil.WriteSecureFile(ledgerPath, []byte(raw)))

	tableOut, err := execUsageCmd(t, root)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "1 total (1 success, 0 errors)")
	assert.Contains(t, tableOut, "1 malformed JSONL line(s)")

	jsonOut, err := execUsageCmd(t, root, "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	assert.Equal(t, 1, summary.TotalRuns)
	assert.Equal(t, 1, summary.MalformedLines)

	// Negative boundaries: invalid --since and negative --limit.
	_, err = execUsageCmd(t, root, "--since", "bad-dur")
	require.Error(t, err)

	_, err = execUsageCmd(t, root, "--limit", "-1")
	require.Error(t, err)

	_, err = execUsageCmd(t, root, "--max-cost-usd", "-0.5")
	require.Error(t, err)

	_, err = execUsageCmd(t, root, "--budget-warn", "-1")
	require.Error(t, err)
}

func TestAgentUsageCmd_BudgetAlerts(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()

	// Stale record outside 24h window ($5.00).
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-48 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-old",
		TaskID:           "ATK-OLD",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     1000,
		CompletionTokens: 500,
		TotalTokens:      1500,
		CostUSD:          5.00,
		Status:           "success",
	}))
	// Recent records inside 24h window ($1.25 total).
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-recent-1",
		TaskID:           "ATK-NEW-1",
		Provider:         "anthropic",
		Model:            "claude-3-7-sonnet",
		PromptTokens:     500,
		CompletionTokens: 250,
		TotalTokens:      750,
		CostUSD:          0.75,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-30 * time.Minute).Format(time.RFC3339),
		ExecutionID:      "exec-recent-2",
		TaskID:           "ATK-NEW-2",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     300,
		CompletionTokens: 200,
		TotalTokens:      500,
		CostUSD:          0.50,
		Status:           "success",
	}))

	// 1. Disabled thresholds omit budget field and budget status line.
	noBudgetJSON, err := execUsageCmd(t, root, "--since", "24h", "-f", "json")
	require.NoError(t, err)
	assert.NotContains(t, noBudgetJSON, `"budget"`)

	noBudgetTable, err := execUsageCmd(t, root, "--since", "24h")
	require.NoError(t, err)
	assert.NotContains(t, noBudgetTable, "Budget Status:")

	// 2. Combined --since 24h + --max-cost-usd 2.00 is OK (ignores $5.00 stale record).
	okTable, err := execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "2.00", "--budget-warn", "1.50")
	require.NoError(t, err)
	assert.Contains(t, okTable, "Budget Status:  OK")

	okJSON, err := execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "2.00", "--budget-warn", "1.50", "-f", "json")
	require.NoError(t, err)
	var okSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(okJSON), &okSummary))
	require.NotNil(t, okSummary.Budget)
	assert.Equal(t, swarm.BudgetStatusOK, okSummary.Budget.Status)
	assert.False(t, okSummary.Budget.Exceeded)
	assert.False(t, okSummary.Budget.Warning)
	assert.InDelta(t, 62.5, okSummary.Budget.PercentOfMax, 1e-9)

	// 3. Warn-only threshold met returns exit 0 with structured warning in JSON, YAML, and table.
	warnTable, err := execUsageCmd(t, root, "--since", "24h", "--budget-warn", "1.00")
	require.NoError(t, err)
	assert.Contains(t, warnTable, "Budget Status:  WARN")

	warnYAML, err := execUsageCmd(t, root, "--since", "24h", "--budget-warn", "1.25", "-f", "yaml")
	require.NoError(t, err)
	var warnSummary swarm.UsageSummary
	require.NoError(t, yaml.Unmarshal([]byte(warnYAML), &warnSummary))
	require.NotNil(t, warnSummary.Budget)
	assert.Equal(t, swarm.BudgetStatusWarn, warnSummary.Budget.Status)
	assert.True(t, warnSummary.Budget.Warning)
	assert.False(t, warnSummary.Budget.Exceeded)

	// 4. Exceeded --max-cost-usd renders JSON/YAML/table output FIRST AND returns a non-zero error.
	exceededJSON, err := execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "1.00", "--budget-warn", "0.50", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "budget exceeded")
	var exceededSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(exceededJSON), &exceededSummary))
	require.NotNil(t, exceededSummary.Budget)
	assert.Equal(t, swarm.BudgetStatusExceeded, exceededSummary.Budget.Status)
	assert.True(t, exceededSummary.Budget.Exceeded)
	assert.True(t, exceededSummary.Budget.Warning)
	assert.InDelta(t, 125.0, exceededSummary.Budget.PercentOfMax, 1e-9)

	exceededTable, err := execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "1.00")
	require.Error(t, err)
	assert.Contains(t, exceededTable, "LLM Usage Analytics")
	assert.Contains(t, exceededTable, "Budget Status:  EXCEEDED")

	// 5. Without --since, full window ($6.25) exceeds --max-cost-usd 2.00.
	fullExceededYAML, err := execUsageCmd(t, root, "--max-cost-usd", "2.00", "-f", "yaml")
	require.Error(t, err)
	var fullSummary swarm.UsageSummary
	require.NoError(t, yaml.Unmarshal([]byte(fullExceededYAML), &fullSummary))
	require.NotNil(t, fullSummary.Budget)
	assert.True(t, fullSummary.Budget.Exceeded)
	assert.InDelta(t, 6.25, fullSummary.Budget.ActualCostUSD, 1e-9)
}

func TestAgentUsageCmd_ExportCSV(t *testing.T) {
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

	t.Run("empty ledger emits header-only CSV to stdout", func(t *testing.T) {
		root := t.TempDir()
		out, err := execUsageCmd(t, root, "--export-csv", "-")
		require.NoError(t, err)

		rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, wantHeader, rows[0])
	})

	root := t.TempDir()
	now := time.Now().UTC()
	tsStale := now.Add(-72 * time.Hour).Format(time.RFC3339)
	tsRecent1 := now.Add(-2 * time.Hour).Format(time.RFC3339)
	tsRecent2 := now.Add(-20 * time.Minute).Format(time.RFC3339)

	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        tsStale,
		TaskID:           "ATK-STALE",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     1000,
		CompletionTokens: 500,
		TotalTokens:      1500,
		CostUSD:          2.50,
		DurationMs:       3200,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        tsRecent1,
		TaskID:           "ATK-RECENT-1",
		Provider:         "anthropic",
		Model:            "claude-3-7-sonnet",
		PromptTokens:     200,
		CompletionTokens: 100,
		TotalTokens:      300,
		CostUSD:          0.75,
		DurationMs:       950,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        tsRecent2,
		TaskID:           "ATK-RECENT-2",
		Provider:         "openai",
		Model:            "gpt-4o-mini",
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
		CostUSD:          0.50,
		DurationMs:       410,
		Status:           "failed",
		Error:            "timeout, retry",
	}))

	t.Run("stdout export with --since filter", func(t *testing.T) {
		out, err := execUsageCmd(t, root, "--since", "24h", "--export-csv", "-")
		require.NoError(t, err)

		rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 3)
		assert.Equal(t, wantHeader, rows[0])
		assert.Equal(t, []string{
			tsRecent1, "ATK-RECENT-1", "anthropic", "claude-3-7-sonnet", "success",
			"200", "100", "300", "0.750000", "950", "",
		}, rows[1])
		assert.Equal(t, []string{
			tsRecent2, "ATK-RECENT-2", "openai", "gpt-4o-mini", "failed",
			"100", "50", "150", "0.500000", "410", "timeout, retry",
		}, rows[2])
	})

	t.Run("file export creates parent directories and writes valid CSV", func(t *testing.T) {
		exportPath := filepath.Join(t.TempDir(), "reports", "nested", "usage.csv")
		out, err := execUsageCmd(t, root, "--export-csv", exportPath)
		require.NoError(t, err)
		assert.Contains(t, out, "Exported 3 LLM usage record(s)")
		assert.Contains(t, out, exportPath)

		raw, err := fileutil.ReadFile(exportPath)
		require.NoError(t, err)
		rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 4)
		assert.Equal(t, wantHeader, rows[0])
		assert.Equal(t, "ATK-STALE", rows[1][1])
		assert.Equal(t, "ATK-RECENT-1", rows[2][1])
		assert.Equal(t, "ATK-RECENT-2", rows[3][1])
	})

	t.Run("file export still enforces --max-cost-usd exit status", func(t *testing.T) {
		exportPath := filepath.Join(t.TempDir(), "audit.csv")
		out, err := execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "1.00", "--export-csv", exportPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "budget exceeded")
		assert.Contains(t, out, "Exported 2 LLM usage record(s)")

		raw, readErr := fileutil.ReadFile(exportPath)
		require.NoError(t, readErr)
		rows, parseErr := csv.NewReader(bytes.NewReader(raw)).ReadAll()
		require.NoError(t, parseErr)
		require.Len(t, rows, 3)
	})
}
