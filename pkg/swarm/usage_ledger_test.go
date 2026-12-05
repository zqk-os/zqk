package swarm

import (
	"testing"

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
