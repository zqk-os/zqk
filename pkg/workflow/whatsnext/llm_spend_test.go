package whatsnext

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeLLMUsageLedgerLines(t *testing.T, root string, lines ...string) {
	t.Helper()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))
	var content string
	for _, line := range lines {
		content += line + "\n"
	}
	require.NoError(t, fileutil.WriteFile(ledgerPath, []byte(content), 0o600))
}

func TestEvaluateLLMSpendWindow_AbsentOrEmptyLedger(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	assert.Nil(t, EvaluateLLMSpendWindow("", DefaultLLMSpendWindow, now))

	rootAbsent := t.TempDir()
	assert.Nil(t, EvaluateLLMSpendWindow(rootAbsent, DefaultLLMSpendWindow, now))

	rootEmpty := t.TempDir()
	writeLLMUsageLedgerLines(t, rootEmpty, "", "   ", "{not-json")
	assert.Nil(t, EvaluateLLMSpendWindow(rootEmpty, DefaultLLMSpendWindow, now))
}

func TestEvaluateLLMSpendWindow_OnlyExpiredRecordsReturnsNil(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()

	old1 := now.Add(-25 * time.Hour).Format(time.RFC3339)
	old2 := now.Add(-72 * time.Hour).Format(time.RFC3339)
	writeLLMUsageLedgerLines(t, root,
		`{"timestamp":"`+old1+`","provider":"anthropic","model":"claude-3-7-sonnet","total_tokens":4000,"cost_usd":0.05,"status":"success"}`,
		`{"timestamp":"`+old2+`","provider":"openai","model":"gpt-4o","total_tokens":2000,"cost_usd":0.02,"status":"success"}`,
	)

	assert.Nil(t, EvaluateLLMSpendWindow(root, DefaultLLMSpendWindow, now))
}

func TestEvaluateLLMSpendWindow_AggregatesRecentRecordsAndTopModel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()

	oldTS := now.Add(-26 * time.Hour).Format(time.RFC3339)
	recent1 := now.Add(-2 * time.Hour).Format(time.RFC3339)
	recent2 := now.Add(-1 * time.Hour).Format(time.RFC3339)
	recent3 := now.Add(-10 * time.Minute).Format(time.RFC3339)

	writeLLMUsageLedgerLines(t, root,
		`{"timestamp":"`+oldTS+`","provider":"anthropic","model":"old-model","total_tokens":99999,"cost_usd":9.99,"status":"success"}`,
		`not-valid-json`,
		`{"timestamp":"`+recent1+`","provider":"anthropic","model":"claude-3-7-sonnet","prompt_tokens":1000,"completion_tokens":500,"total_tokens":0,"cost_usd":0.015,"status":"success"}`,
		`{"timestamp":"`+recent2+`","provider":"anthropic","model":"claude-3-7-sonnet","total_tokens":3500,"cost_usd":0.035,"status":"failed","error":"rate limit"}`,
		`{"timestamp":"`+recent3+`","provider":"openai","model":"gpt-4o-mini","total_tokens":1200,"cost_usd":0.002,"status":"ok"}`,
	)

	got := EvaluateLLMSpendWindow(root, DefaultLLMSpendWindow, now)
	require.NotNil(t, got)
	assert.Equal(t, "24h", got.Window)
	assert.Equal(t, 3, got.Runs)
	assert.Equal(t, 1, got.ErrorRuns)
	assert.Equal(t, 6200, got.TotalTokens)
	assert.InDelta(t, 0.052, got.TotalCostUSD, 1e-9)
	assert.Equal(t, "claude-3-7-sonnet", got.TopModel)

	raw, err := json.Marshal(WhatsNextOut{Schema: WhatsNextSchema, LLMSpend: got})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"llm_spend"`)
	assert.Contains(t, string(raw), `"top_model":"claude-3-7-sonnet"`)

	rawOmitted, err := json.Marshal(WhatsNextOut{Schema: WhatsNextSchema})
	require.NoError(t, err)
	assert.NotContains(t, string(rawOmitted), `"llm_spend"`)
}
