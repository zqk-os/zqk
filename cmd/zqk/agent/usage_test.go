package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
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

	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	err := cmd.Execute()
	return buf.String(), err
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
}
