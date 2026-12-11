package agent_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func createClaudeTranscriptFixturesForCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	mainFile := filepath.Join(dir, "sess-cli-1.jsonl")
	mainBody := `{"type":"assistant","sessionId":"sess-cli-1","timestamp":"2026-12-09T14:00:00Z","message":{"id":"msg_cli_1","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":100,"output_tokens":200,"cache_creation_input_tokens":500,"cache_read_input_tokens":1200}}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-cli-1","timestamp":"2026-12-09T14:00:01Z","message":{"id":"msg_cli_1","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":100,"output_tokens":200,"cache_creation_input_tokens":500,"cache_read_input_tokens":1200}}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-cli-1","timestamp":"2026-12-10T09:00:00Z","message":{"id":"msg_cli_2","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":50,"output_tokens":150,"cache_creation_input_tokens":0,"cache_read_input_tokens":800}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(mainFile, []byte(mainBody), 0o600))

	subDir := filepath.Join(dir, "sess-cli-1", "subagents")
	require.NoError(t, fileutil.EnsureDir(subDir))
	subFile := filepath.Join(subDir, "agent-sub1.jsonl")
	subBody := `{"type":"user","sessionId":"sess-cli-1","isSidechain":true,"timestamp":"2026-12-10T09:05:00Z","message":{"role":"user","content":"zqk_context_hash: a58224cb2b29\nTarget Agent/Pod: PER-COMMUNITY-SOFTWARE-ENGINEER"}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-cli-1","isSidechain":true,"timestamp":"2026-12-10T09:05:10Z","message":{"id":"msg_cli_sub_1","role":"assistant","model":"claude-haiku-4-5","usage":{"input_tokens":25,"output_tokens":75,"cache_creation_input_tokens":100,"cache_read_input_tokens":300}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(subFile, []byte(subBody), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "agent-sub1.meta.json"), []byte(`{"agentType":"Explore"}`), 0o600))

	return dir
}

func TestAgentUsageIngest_EndToEndAndRollups(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := createClaudeTranscriptFixturesForCLI(t)

	// Ingest in JSON format.
	ingestJSON, err := execUsageCmd(t, root, "ingest", "--vendor", "claude_code", "--dir", transcriptDir, "-f", "json")
	require.NoError(t, err)

	var ingestRes swarm.UsageIngestResult
	require.NoError(t, json.Unmarshal([]byte(ingestJSON), &ingestRes))
	assert.Equal(t, 3, ingestRes.RecordsIngested)
	assert.Equal(t, 0, ingestRes.SkippedDuplicates)
	assert.Equal(t, int64(3500), ingestRes.IngestedTotalTokens)

	// Second ingest in table format reports 0 ingested and 3 skipped duplicates.
	ingestTable, err := execUsageCmd(t, root, "ingest", "--vendor", "claude_code", "--dir", transcriptDir)
	require.NoError(t, err)
	assert.Contains(t, ingestTable, "Host LLM Usage Ingest")
	assert.Contains(t, ingestTable, "0 (3 skipped duplicates)")

	// Query `zqk agent usage` in JSON and verify rollups + separate cache token accounting.
	usageJSON, err := execUsageCmd(t, root, "-f", "json")
	require.NoError(t, err)
	var summary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(usageJSON), &summary))
	assert.Equal(t, 3, summary.TotalRuns)
	assert.Equal(t, 175, summary.PromptTokens)
	assert.Equal(t, 425, summary.CompletionTokens)
	assert.Equal(t, 600, summary.CacheCreationTokens)
	assert.Equal(t, 2300, summary.CacheReadTokens)
	assert.Equal(t, 3500, summary.TotalTokens)
	require.NotNil(t, summary.ProjectToDate)
	assert.Equal(t, 2, summary.ProjectToDate.Days)
	require.Len(t, summary.ByDay, 2)
	require.Len(t, summary.ByMonth, 1)
	require.Len(t, summary.ByScope, 2)
	require.NotEmpty(t, summary.ByPersona)

	// Query `zqk agent usage report` in table and YAML formats.
	reportTable, err := execUsageCmd(t, root, "report")
	require.NoError(t, err)
	assert.Contains(t, reportTable, "Cache Tokens:")
	assert.Contains(t, reportTable, "Project to Date")
	assert.Contains(t, reportTable, "By Day:")
	assert.Contains(t, reportTable, "By Month:")
	assert.Contains(t, reportTable, "By Scope:")
	assert.Contains(t, reportTable, "By Persona / Agent Type:")
	assert.Contains(t, reportTable, "PER-COMMUNITY-SOFTWARE-ENGINEER")

	reportYAML, err := execUsageCmd(t, root, "report", "-f", "yaml")
	require.NoError(t, err)
	var yamlSummary swarm.UsageSummary
	require.NoError(t, yaml.Unmarshal([]byte(reportYAML), &yamlSummary))
	assert.Equal(t, 3500, yamlSummary.TotalTokens)

	// Filter by --scope subagent and --day 2026-12-10.
	subJSON, err := execUsageCmd(t, root, "--scope", "subagent", "--day", "2026-12-10", "-f", "json")
	require.NoError(t, err)
	var subSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(subJSON), &subSummary))
	assert.Equal(t, 1, subSummary.TotalRuns)
	assert.Equal(t, 500, subSummary.TotalTokens)
}

func TestAgentUsage_TokenBudgetThresholds(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	transcriptDir := createClaudeTranscriptFixturesForCLI(t)
	_, err := execUsageCmd(t, root, "ingest", "--vendor", "claude_code", "--dir", transcriptDir)
	require.NoError(t, err)

	// Within token budget.
	okOut, err := execUsageCmd(t, root, "--max-tokens", "5000", "--token-budget-warn", "4000", "-f", "json")
	require.NoError(t, err)
	var okSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(okOut), &okSummary))
	require.NotNil(t, okSummary.TokenBudget)
	assert.Equal(t, swarm.BudgetStatusOK, okSummary.TokenBudget.Status)
	assert.False(t, okSummary.TokenBudget.Exceeded)

	// Exceeded token budget returns clean error while still writing summary output.
	exceededOut, err := execUsageCmd(t, root, "--max-tokens", "3000", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LLM token budget exceeded")
	var exSummary swarm.UsageSummary
	require.NoError(t, json.Unmarshal([]byte(exceededOut), &exSummary))
	require.NotNil(t, exSummary.TokenBudget)
	assert.Equal(t, swarm.BudgetStatusExceeded, exSummary.TokenBudget.Status)
	assert.True(t, exSummary.TokenBudget.Exceeded)
}
