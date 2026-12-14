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

	root := t.TempDir()
	now := time.Now().UTC()

	// 1. Empty ledger writes header-only CSV to stdout when target is '-'.
	emptyCSV, err := execUsageCmd(t, root, "--export-csv", "-")
	require.NoError(t, err)
	emptyRows, err := csv.NewReader(strings.NewReader(emptyCSV)).ReadAll()
	require.NoError(t, err)
	require.Len(t, emptyRows, 1)
	assert.Equal(t, swarm.UsageCSVHeader(), emptyRows[0])

	// Seed records across time windows, providers, models, and statuses.
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-72 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-stale",
		SessionID:        "sess-stale",
		TaskID:           "ATK-STALE",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     500,
		CompletionTokens: 250,
		TotalTokens:      750,
		CostUSD:          0.015,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-1",
		SessionID:        "sess-1",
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
		SessionID:        "sess-2",
		TaskID:           "ATK-2",
		Provider:         "openai",
		Model:            "gpt-4o-mini",
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
		CostUSD:          0.001,
		Status:           "failed",
		Error:            `upstream timeout, "retry" later`,
	}))

	// 2. Stdout export ('-') respects --since filter and preserves CSV escaping.
	stdoutCSV, err := execUsageCmd(t, root, "--since", "24h", "--export-csv", "-")
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(stdoutCSV)).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, swarm.UsageCSVHeader(), rows[0])
	assert.Equal(t, "exec-1", rows[1][1])
	assert.Equal(t, "ATK-1", rows[1][3])
	assert.Equal(t, "0.005000", rows[1][9])
	assert.Equal(t, "exec-2", rows[2][1])
	assert.Equal(t, `upstream timeout, "retry" later`, rows[2][11])

	// 3. File export writes atomically to nested path and respects --model filter.
	outFile := filepath.Join(t.TempDir(), "reports", "usage_export.csv")
	fileOut, err := execUsageCmd(t, root, "--model", "claude-3-7-sonnet", "--export-csv", outFile)
	require.NoError(t, err)
	assert.Contains(t, fileOut, "Exported 1 usage record(s)")
	assert.Contains(t, fileOut, outFile)

	rawCSV, err := fileutil.ReadFile(outFile)
	require.NoError(t, err)
	fileRows, err := csv.NewReader(bytes.NewReader(rawCSV)).ReadAll()
	require.NoError(t, err)
	require.Len(t, fileRows, 2)
	assert.Equal(t, "claude-3-7-sonnet", fileRows[1][5])

	// 4. File export with -f json still outputs valid JSON summary to stdout.
	jsonOutFile := filepath.Join(t.TempDir(), "usage_json.csv")
	jsonOut, err := execUsageCmd(t, root, "--since", "24h", "--export-csv", jsonOutFile, "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	assert.Equal(t, 2, summary.TotalRuns)
	rawJSONCSV, err := fileutil.ReadFile(jsonOutFile)
	require.NoError(t, err)
	jsonCSVRows, err := csv.NewReader(bytes.NewReader(rawJSONCSV)).ReadAll()
	require.NoError(t, err)
	require.Len(t, jsonCSVRows, 3)

	// 5. Budget exceeded still exports CSV first and returns budget error.
	budgetCSVFile := filepath.Join(t.TempDir(), "budget.csv")
	_, err = execUsageCmd(t, root, "--since", "24h", "--max-cost-usd", "0.002", "--export-csv", budgetCSVFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "budget exceeded")
	budgetRaw, readErr := fileutil.ReadFile(budgetCSVFile)
	require.NoError(t, readErr)
	budgetRows, parseErr := csv.NewReader(bytes.NewReader(budgetRaw)).ReadAll()
	require.NoError(t, parseErr)
	require.Len(t, budgetRows, 3)

	// 6. Negative boundary: exporting to an existing directory fails closed.
	existingDir := t.TempDir()
	_, err = execUsageCmd(t, root, "--export-csv", existingDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "export usage CSV")
}

func TestAgentUsageCmd_ExportCSV_FormulaInjectionNeutralization(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))

	nowStr := time.Now().UTC().Format(time.RFC3339)
	reproLines := strings.Join([]string{
		`{"timestamp":"` + nowStr + `","execution_id":"=HYPERLINK(\"http://evil.example/\",\"x\")","session_id":"\t=1+1","task_id":"+SUM(1+1)","provider":"@cmd","model":"-2+3","prompt_tokens":7,"completion_tokens":3,"total_tokens":10,"cost_usd":0,"status":"success","error":"\r=1+1"}`,
		`{"timestamp":"` + nowStr + `","execution_id":"exec-ok","session_id":"sess-ok","task_id":"BLI-123","provider":"anthropic","model":"gpt-4o","prompt_tokens":12,"completion_tokens":8,"total_tokens":20,"cost_usd":0.0025,"status":"success"}`,
	}, "\n") + "\n"
	require.NoError(t, fileutil.WriteSecureFile(ledgerPath, []byte(reproLines)))

	// Verify stdout CSV export neutralizes formula cells and preserves numeric columns.
	stdoutCSV, err := execUsageCmd(t, root, "--export-csv", "-")
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(stdoutCSV)).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, swarm.UsageCSVHeader(), rows[0])

	// Repro row: every dangerous text cell starts with `'`, numeric columns stay numeric.
	assert.Equal(t, nowStr, rows[1][0])
	assert.Equal(t, `'=HYPERLINK("http://evil.example/","x")`, rows[1][1])
	assert.Equal(t, "'\t=1+1", rows[1][2])
	assert.Equal(t, "'+SUM(1+1)", rows[1][3])
	assert.Equal(t, "'@cmd", rows[1][4])
	assert.Equal(t, "'-2+3", rows[1][5])
	assert.Equal(t, "7", rows[1][6])
	assert.Equal(t, "3", rows[1][7])
	assert.Equal(t, "10", rows[1][8])
	assert.Equal(t, "0.000000", rows[1][9])
	assert.Equal(t, "success", rows[1][10])
	assert.Equal(t, "'\r=1+1", rows[1][11])

	// Benign row: normal text cells are NOT prefixed with `'`.
	assert.Equal(t, []string{
		nowStr,
		"exec-ok",
		"sess-ok",
		"BLI-123",
		"anthropic",
		"gpt-4o",
		"12",
		"8",
		"20",
		"0.002500",
		"success",
		"",
	}, rows[2])

	// Verify file export produces identical neutralized CSV output.
	outFile := filepath.Join(t.TempDir(), "usage_neutralized.csv")
	_, err = execUsageCmd(t, root, "--export-csv", outFile)
	require.NoError(t, err)
	rawFile, err := fileutil.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, stdoutCSV, string(rawFile))
}

func TestAgentUsageCmd_ByPlan(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()

	// Stale record outside 24h window.
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-48 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-stale",
		PlanID:           "PRI-STALE",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     500,
		CompletionTokens: 500,
		TotalTokens:      1000,
		CostUSD:          2.00,
		Status:           "success",
	}))
	// Recent records inside 24h window ($2.00 total, 4000 tokens).
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-6 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-plan-a-1",
		PlanID:           "PRI-PLAN-A",
		TaskID:           "ATK-1",
		Provider:         "anthropic",
		Model:            "claude-3-7-sonnet",
		PromptTokens:     1000,
		CompletionTokens: 500,
		TotalTokens:      1500,
		CostUSD:          1.00,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-3 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-plan-a-2",
		PlanID:           "PRI-PLAN-A",
		TaskID:           "ATK-2",
		Provider:         "anthropic",
		Model:            "claude-3-7-sonnet",
		PromptTokens:     500,
		CompletionTokens: 500,
		TotalTokens:      1000,
		CostUSD:          0.50,
		Status:           "failed",
		Error:            "rate limited",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-1 * time.Hour).Format(time.RFC3339),
		ExecutionID:      "exec-unassigned",
		TaskID:           "ATK-3",
		Provider:         "openai",
		Model:            "gpt-4o-mini",
		PromptTokens:     1000,
		CompletionTokens: 500,
		TotalTokens:      1500,
		CostUSD:          0.50,
		Status:           "success",
	}))

	// 1. Without --by-plan, by_plan and burn_rate are omitted from JSON and table.
	defaultJSON, err := execUsageCmd(t, root, "--since", "24h", "-f", "json")
	require.NoError(t, err)
	assert.NotContains(t, defaultJSON, `"by_plan"`)
	assert.NotContains(t, defaultJSON, `"burn_rate"`)

	defaultTable, err := execUsageCmd(t, root, "--since", "24h")
	require.NoError(t, err)
	assert.NotContains(t, defaultTable, "By Plan:")
	assert.NotContains(t, defaultTable, "Burn Rate Projection")

	// 2. Table output with --since 24h --by-plan renders plan rollup and burn-rate section.
	tableOut, err := execUsageCmd(t, root, "--since", "24h", "--by-plan")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Burn Rate Projection (window: 24.00h):")
	assert.Contains(t, tableOut, "Daily:   $2.000000/day (4000 tokens/day)")
	assert.Contains(t, tableOut, "Weekly:  $14.000000/week")
	assert.Contains(t, tableOut, "30-Day:  $60.000000/30d")
	assert.Contains(t, tableOut, "By Plan:")
	assert.Contains(t, tableOut, "PRI-PLAN-A")
	assert.Contains(t, tableOut, "75.00%")
	assert.Contains(t, tableOut, swarm.UnassignedPlanLabel)
	assert.Contains(t, tableOut, "25.00%")
	assert.NotContains(t, tableOut, "PRI-STALE")

	// 3. JSON output with --since 24h --by-plan contains structured by_plan and burn_rate.
	jsonOut, err := execUsageCmd(t, root, "--since", "24h", "--by-plan", "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	require.Len(t, summary.ByPlan, 2)
	assert.Equal(t, "PRI-PLAN-A", summary.ByPlan[0].PlanID)
	assert.Equal(t, 2, summary.ByPlan[0].Calls)
	assert.Equal(t, 1, summary.ByPlan[0].ErrorCalls)
	assert.Equal(t, int64(2500), summary.ByPlan[0].TotalTokens)
	assert.InDelta(t, 1.50, summary.ByPlan[0].CostUSD, 1e-9)
	assert.InDelta(t, 75.0, summary.ByPlan[0].SharePct, 1e-9)

	assert.Equal(t, swarm.UnassignedPlanLabel, summary.ByPlan[1].PlanID)
	assert.Equal(t, 1, summary.ByPlan[1].Calls)
	assert.Equal(t, int64(1500), summary.ByPlan[1].TotalTokens)
	assert.InDelta(t, 0.50, summary.ByPlan[1].CostUSD, 1e-9)
	assert.InDelta(t, 25.0, summary.ByPlan[1].SharePct, 1e-9)

	require.NotNil(t, summary.BurnRate)
	assert.InDelta(t, 24.0, summary.BurnRate.WindowHours, 1e-9)
	assert.InDelta(t, 2.00, summary.BurnRate.DailyCostUSD, 1e-9)
	assert.InDelta(t, 14.00, summary.BurnRate.WeeklyCostUSD, 1e-9)
	assert.InDelta(t, 60.00, summary.BurnRate.MonthlyCostUSD, 1e-9)
	assert.Equal(t, int64(4000), summary.BurnRate.DailyTokens)
}

func TestAgentUsageCmd_ModelRoutingTelemetry(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()

	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:            now.Add(-3 * time.Hour).Format(time.RFC3339),
		ExecutionID:          "exec-heavy-1",
		TaskID:               "ATK-H1",
		Provider:             "anthropic",
		Model:                "claude-opus-4-6",
		ModelTier:            "heavy",
		ResolvedModelRouting: "Model Routing: tier=heavy, model=opus, source=task_field (host: claude_code)",
		LatencyMS:            620.5,
		PromptTokens:         1000,
		CompletionTokens:     500,
		TotalTokens:          1500,
		CostUSD:              0.50,
		Status:               "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:            now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExecutionID:          "exec-std-1",
		TaskID:               "ATK-S1",
		Provider:             "anthropic",
		Model:                "claude-sonnet-4-6",
		ModelTier:            "standard",
		ResolvedModelRouting: "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)",
		LatencyMS:            240.0,
		PromptTokens:         600,
		CompletionTokens:     400,
		TotalTokens:          1000,
		CostUSD:              0.25,
		Status:               "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-90 * time.Minute).Format(time.RFC3339),
		ExecutionID:      "exec-std-2",
		TaskID:           "ATK-S2",
		Provider:         "anthropic",
		Model:            "claude-sonnet-4-6",
		ModelTier:        "standard",
		LatencyMS:        480.0,
		PromptTokens:     300,
		CompletionTokens: 200,
		TotalTokens:      500,
		CostUSD:          0.10,
		Status:           "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:            now.Add(-45 * time.Minute).Format(time.RFC3339),
		ExecutionID:          "exec-fast-1",
		TaskID:               "ATK-F1",
		Provider:             "anthropic",
		Model:                "claude-haiku-4-5",
		ResolvedModelRouting: "Model Routing: tier=fast, model=haiku, source=cli_tier (host: claude_code)",
		LatencyMS:            85.25,
		PromptTokens:         200,
		CompletionTokens:     100,
		TotalTokens:          300,
		CostUSD:              0.05,
		Status:               "success",
	}))
	require.NoError(t, swarm.AppendUsageRecord(root, swarm.UsageRecord{
		Timestamp:        now.Add(-15 * time.Minute).Format(time.RFC3339),
		ExecutionID:      "exec-unspec-1",
		TaskID:           "ATK-U1",
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     400,
		CompletionTokens: 100,
		TotalTokens:      500,
		CostUSD:          0.10,
		Status:           "success",
	}))

	// 1. Table output on `zqk agent usage` renders Model Routing header and By Model Tier section.
	tableOut, err := execUsageCmd(t, root)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Model Routing:  3/5 resolved (60.00%) | latency p50=240.00ms p95=620.50ms")
	assert.Contains(t, tableOut, "By Model Tier:")
	assert.Contains(t, tableOut, "MODEL_TIER")
	assert.Contains(t, tableOut, "HIT_RATE")
	assert.Contains(t, tableOut, "P50_MS")
	assert.Contains(t, tableOut, "P95_MS")
	heavyIdx := strings.Index(tableOut, "\nheavy")
	stdIdx := strings.Index(tableOut, "\nstandard")
	fastIdx := strings.Index(tableOut, "\nfast")
	unspecIdx := strings.Index(tableOut, "\nunspecified")
	require.True(t, heavyIdx > 0 && stdIdx > heavyIdx && fastIdx > stdIdx && unspecIdx > fastIdx,
		"expected canonical tier order heavy -> standard -> fast -> unspecified in table:\n%s", tableOut)

	// 2. JSON output on `zqk agent usage -f json` includes model_routing and by_model_tier.
	jsonOut, err := execUsageCmd(t, root, "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &summary))
	require.NotNil(t, summary.ModelRouting)
	assert.Equal(t, 5, summary.ModelRouting.TotalRuns)
	assert.Equal(t, 3, summary.ModelRouting.ResolvedRoutingCount)
	assert.InDelta(t, 60.0, summary.ModelRouting.RoutingHitRatePct, 0.01)
	assert.Equal(t, 4, summary.ModelRouting.LatencySamples)
	assert.InDelta(t, 240.0, summary.ModelRouting.P50LatencyMS, 0.01)
	assert.InDelta(t, 620.5, summary.ModelRouting.P95LatencyMS, 0.01)

	require.Len(t, summary.ByModelTier, 4)
	assert.Equal(t, swarm.UsageModelTierHeavy, summary.ByModelTier[0].ModelTier)
	assert.InDelta(t, 100.0, summary.ByModelTier[0].RoutingHitRatePct, 0.01)
	assert.InDelta(t, 50.0, summary.ByModelTier[0].SharePct, 0.01)
	assert.Equal(t, swarm.UsageModelTierStandard, summary.ByModelTier[1].ModelTier)
	assert.InDelta(t, 50.0, summary.ByModelTier[1].RoutingHitRatePct, 0.01)
	assert.InDelta(t, 240.0, summary.ByModelTier[1].P50LatencyMS, 0.01)
	assert.InDelta(t, 480.0, summary.ByModelTier[1].P95LatencyMS, 0.01)
	assert.Equal(t, swarm.UsageModelTierFast, summary.ByModelTier[2].ModelTier)
	assert.InDelta(t, 100.0, summary.ByModelTier[2].RoutingHitRatePct, 0.01)
	assert.InDelta(t, 85.25, summary.ByModelTier[2].P50LatencyMS, 0.01)
	assert.Equal(t, swarm.UsageModelTierUnspecified, summary.ByModelTier[3].ModelTier)
	assert.Equal(t, 0, summary.ByModelTier[3].LatencySamples)

	// 3. `zqk agent usage report` renders the same telemetry in table and YAML formats.
	reportTable, err := execUsageCmd(t, root, "report")
	require.NoError(t, err)
	assert.Contains(t, reportTable, "Model Routing:  3/5 resolved (60.00%)")
	assert.Contains(t, reportTable, "By Model Tier:")

	reportYAML, err := execUsageCmd(t, root, "report", "-f", "yaml")
	require.NoError(t, err)
	var yamlSummary swarm.UsageSummary
	require.NoError(t, yaml.Unmarshal([]byte(reportYAML), &yamlSummary))
	require.NotNil(t, yamlSummary.ModelRouting)
	assert.Equal(t, 3, yamlSummary.ModelRouting.ResolvedRoutingCount)
	require.Len(t, yamlSummary.ByModelTier, 4)
	assert.Equal(t, swarm.UsageModelTierHeavy, yamlSummary.ByModelTier[0].ModelTier)
	assert.Equal(t, swarm.UsageModelTierUnspecified, yamlSummary.ByModelTier[3].ModelTier)

	// 4. Records with no latency samples render "-" for p50/p95 in header and tier table.
	noLatRoot := t.TempDir()
	require.NoError(t, swarm.AppendUsageRecord(noLatRoot, swarm.UsageRecord{
		Timestamp:        now.Format(time.RFC3339),
		Provider:         "openai",
		Model:            "gpt-4o",
		PromptTokens:     10,
		CompletionTokens: 5,
		TotalTokens:      15,
		Status:           "success",
	}))
	noLatTable, err := execUsageCmd(t, noLatRoot)
	require.NoError(t, err)
	assert.Contains(t, noLatTable, "Model Routing:  0/1 resolved (0.00%) | latency p50=- p95=-")
}
