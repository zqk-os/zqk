package workflow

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

func writeWorkflowLLMUsageLines(t *testing.T, root string, lines ...string) {
	t.Helper()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))
	var content string
	for _, line := range lines {
		content += line + "\n"
	}
	require.NoError(t, fileutil.WriteFile(ledgerPath, []byte(content), 0o600))
}

func TestApplyLLMSpendSummary_AbsentAndExpiredOmitted(t *testing.T) {
	t.Parallel()

	// Absent ledger -> nil and omitted from JSON and table output.
	rootAbsent := t.TempDir()
	outAbsent := whatsNextOut{Schema: whatsNextSchema}
	applyLLMSpendSummary(&outAbsent, rootAbsent)
	assert.Nil(t, outAbsent.LLMSpend)
	rawAbsent, err := json.Marshal(outAbsent)
	require.NoError(t, err)
	assert.NotContains(t, string(rawAbsent), `"llm_spend"`)
	assert.NotContains(t, formatWhatsNextTable(outAbsent), "LLM Spend")

	// Only >24h old records -> nil and omitted.
	rootExpired := t.TempDir()
	expiredTS := time.Now().UTC().Add(-30 * time.Hour).Format(time.RFC3339)
	writeWorkflowLLMUsageLines(t, rootExpired,
		`{"timestamp":"`+expiredTS+`","provider":"anthropic","model":"claude-3-7-sonnet","total_tokens":5000,"cost_usd":0.08,"status":"success"}`,
	)
	outExpired := whatsNextOut{Schema: whatsNextSchema}
	applyLLMSpendSummary(&outExpired, rootExpired)
	assert.Nil(t, outExpired.LLMSpend)
	assert.NotContains(t, formatWhatsNextTable(outExpired), "LLM Spend")
}

func TestApplyLLMSpendSummary_RecentRecordsRenderedInJSONAndTable(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()
	recent1 := now.Add(-2 * time.Hour).Format(time.RFC3339)
	recent2 := now.Add(-15 * time.Minute).Format(time.RFC3339)
	expired := now.Add(-36 * time.Hour).Format(time.RFC3339)

	writeWorkflowLLMUsageLines(t, root,
		`{"timestamp":"`+expired+`","provider":"openai","model":"gpt-4o","total_tokens":9999,"cost_usd":1.50,"status":"success"}`,
		`{"timestamp":"`+recent1+`","provider":"anthropic","model":"claude-3-7-sonnet","total_tokens":12000,"cost_usd":0.045,"status":"success"}`,
		`{"timestamp":"`+recent2+`","provider":"anthropic","model":"claude-3-7-sonnet","total_tokens":3000,"cost_usd":0.015,"status":"error","error":"timeout"}`,
	)

	out := whatsNextOut{Schema: whatsNextSchema}
	applyLLMSpendSummary(&out, root)
	require.NotNil(t, out.LLMSpend)
	assert.Equal(t, "24h", out.LLMSpend.Window)
	assert.Equal(t, 2, out.LLMSpend.Runs)
	assert.Equal(t, 1, out.LLMSpend.ErrorRuns)
	assert.Equal(t, 15000, out.LLMSpend.TotalTokens)
	assert.InDelta(t, 0.06, out.LLMSpend.TotalCostUSD, 1e-9)
	assert.Equal(t, "claude-3-7-sonnet", out.LLMSpend.TopModel)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"llm_spend"`)
	assert.Contains(t, string(raw), `"window":"24h"`)
	assert.Contains(t, string(raw), `"total_tokens":15000`)

	txt := formatWhatsNextTable(out)
	expectedHint := paths.CLIUsage("agent", "usage", "--since", "24h")
	assert.Contains(t, txt, "LLM Spend (24h): $0.0600 across 2 runs (1 error), 15000 tokens, top model: claude-3-7-sonnet (see: "+expectedHint+")")
}
