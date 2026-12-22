package swarm

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
)

func writeClaudeCodeFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	// Main session transcript with:
	// - duplicate message.id (streaming partial chunk followed by final chunk)
	// - separate input, output, cache_creation_input_tokens, cache_read_input_tokens
	// - two different days across two months
	mainPath := filepath.Join(dir, "sess-main-1.jsonl")
	mainLines := `{"type":"user","sessionId":"sess-main-1","timestamp":"2026-11-30T22:00:00Z","message":{"role":"user","content":"Implement feature for PRI-2719"}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-main-1","timestamp":"2026-11-30T22:00:05Z","message":{"id":"msg_main_001","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":100,"output_tokens":5,"cache_creation_input_tokens":500,"cache_read_input_tokens":2000}}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-main-1","timestamp":"2026-11-30T22:00:09Z","message":{"id":"msg_main_001","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":100,"output_tokens":250,"cache_creation_input_tokens":500,"cache_read_input_tokens":2000}}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-main-1","timestamp":"2026-12-01T10:15:00Z","message":{"id":"msg_main_002","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":80,"output_tokens":120,"cache_creation_input_tokens":0,"cache_read_input_tokens":1000}}}` + "\n" +
		"{corrupted-json-line\n"
	require.NoError(t, fileutil.WriteFile(mainPath, []byte(mainLines), 0o600))

	// Subagent transcript with sibling .meta.json and embedded ZQK kernel context
	subDir := filepath.Join(dir, "sess-main-1", "subagents")
	require.NoError(t, fileutil.EnsureDir(subDir))

	subPath := filepath.Join(subDir, "agent-a1b2.jsonl")
	subLines := `{"type":"user","sessionId":"sess-main-1","isSidechain":true,"agentId":"agent-a1b2","timestamp":"2026-12-01T10:20:00Z","message":{"role":"user","content":"zqk_context_hash: deadbeef1234\nTarget Agent/Pod: PER-COMMUNITY-SOFTWARE-ENGINEER\nWork on BLI-999"}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-main-1","isSidechain":true,"agentId":"agent-a1b2","timestamp":"2026-12-01T10:20:10Z","message":{"id":"msg_sub_001","role":"assistant","model":"claude-haiku-4-5","usage":{"input_tokens":40,"output_tokens":60,"cache_creation_input_tokens":300,"cache_read_input_tokens":600}}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-main-1","isSidechain":true,"agentId":"agent-a1b2","timestamp":"2026-12-01T10:20:10Z","message":{"id":"msg_sub_001","role":"assistant","model":"claude-haiku-4-5","usage":{"input_tokens":40,"output_tokens":60,"cache_creation_input_tokens":300,"cache_read_input_tokens":600}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(subPath, []byte(subLines), 0o600))

	metaPath := filepath.Join(subDir, "agent-a1b2.meta.json")
	require.NoError(t, fileutil.WriteFile(metaPath, []byte(`{"agentType":"Explore","description":"Inspect usage ledger"}`), 0o600))

	return dir
}

func TestIngestHostUsage_ClaudeCodeIdempotentAndRichDimensions(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	transcriptDir := writeClaudeCodeFixtureDir(t)

	// First ingest pass.
	res1, err := IngestHostUsage(UsageIngestOptions{
		ProjectRoot:   projectRoot,
		Vendor:        UsageVendorClaudeCode,
		TranscriptDir: transcriptDir,
	})
	require.NoError(t, err)
	assert.Equal(t, UsageVendorClaudeCode, res1.Vendor)
	assert.Equal(t, 2, res1.FilesScanned)
	assert.Equal(t, 1, res1.MainFilesScanned)
	assert.Equal(t, 1, res1.SubagentFilesScanned)
	assert.Equal(t, 3, res1.RecordsParsed)
	assert.Equal(t, 3, res1.RecordsIngested)
	assert.Equal(t, 0, res1.SkippedDuplicates)
	assert.Equal(t, 1, res1.MalformedLines)
	assert.GreaterOrEqual(t, res1.AttributedRecords, 1)

	// Token accounting keeps plain input/output separate from cache_creation and cache_read.
	// msg_main_001 (final): in=100, out=250, cc=500, cr=2000 (total 2850)
	// msg_main_002:         in=80,  out=120, cc=0,   cr=1000 (total 1200)
	// msg_sub_001:          in=40,  out=60,  cc=300, cr=600  (total 1000)
	assert.Equal(t, int64(220), res1.IngestedPromptTokens)
	assert.Equal(t, int64(430), res1.IngestedCompletionTokens)
	assert.Equal(t, int64(800), res1.IngestedCacheCreationTokens)
	assert.Equal(t, int64(3600), res1.IngestedCacheReadTokens)
	assert.Equal(t, int64(5050), res1.IngestedTotalTokens)

	// Second ingest pass must be 100% idempotent.
	res2, err := IngestHostUsage(UsageIngestOptions{
		ProjectRoot:   projectRoot,
		Vendor:        UsageVendorClaudeCode,
		TranscriptDir: transcriptDir,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res2.RecordsParsed)
	assert.Equal(t, 0, res2.RecordsIngested)
	assert.Equal(t, 3, res2.SkippedDuplicates)
	assert.Equal(t, int64(0), res2.IngestedTotalTokens)

	// Simulate host retention pruning by removing the transcript directory; ledger retains all records.
	require.NoError(t, fileutil.RemoveAll(transcriptDir))

	records, err := ReadUsageRecords(projectRoot)
	require.NoError(t, err)
	require.Len(t, records, 3)

	// Verify dimensions on subagent record.
	var subRec UsageRecord
	for _, r := range records {
		if r.MessageID == "msg_sub_001" {
			subRec = r
		}
	}
	assert.Equal(t, UsageScopeSubagent, subRec.Scope)
	assert.Equal(t, "Explore", subRec.AgentType)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", subRec.Persona)
	assert.Equal(t, "deadbeef1234", subRec.ContextHash)
	assert.Equal(t, "BLI-999", subRec.BLIID)
	assert.Equal(t, "2026-12-01", subRec.Day)
	assert.Equal(t, "sess-main-1", subRec.SessionID)
	assert.Equal(t, 40, subRec.PromptTokens)
	assert.Equal(t, 60, subRec.CompletionTokens)
	assert.Equal(t, 300, subRec.CacheCreationTokens)
	assert.Equal(t, 600, subRec.CacheReadTokens)
	assert.Equal(t, 1000, subRec.TotalTokens)

	// Verify rollups: daily, monthly, project-to-date, scope, persona.
	summary := SummarizeUsage(records)
	assert.Equal(t, 3, summary.TotalRuns)
	assert.Equal(t, 220, summary.PromptTokens)
	assert.Equal(t, 430, summary.CompletionTokens)
	assert.Equal(t, 800, summary.CacheCreationTokens)
	assert.Equal(t, 3600, summary.CacheReadTokens)
	assert.Equal(t, 5050, summary.TotalTokens)

	require.NotNil(t, summary.ProjectToDate)
	assert.Equal(t, "2026-11-30", summary.ProjectToDate.FirstDay)
	assert.Equal(t, "2026-12-01", summary.ProjectToDate.LastDay)
	assert.Equal(t, 2, summary.ProjectToDate.Days)
	assert.Equal(t, int64(5050), summary.ProjectToDate.TotalTokens)

	require.Len(t, summary.ByDay, 2)
	assert.Equal(t, "2026-12-01", summary.ByDay[0].Period)
	assert.Equal(t, int64(2200), summary.ByDay[0].TotalTokens)
	assert.Equal(t, "2026-11-30", summary.ByDay[1].Period)
	assert.Equal(t, int64(2850), summary.ByDay[1].TotalTokens)

	require.Len(t, summary.ByMonth, 2)
	assert.Equal(t, "2026-12", summary.ByMonth[0].Period)
	assert.Equal(t, "2026-11", summary.ByMonth[1].Period)

	require.Len(t, summary.ByScope, 2)
	assert.Equal(t, UsageScopeMain, summary.ByScope[0].Key)
	assert.Equal(t, int64(4050), summary.ByScope[0].TotalTokens)
	assert.Equal(t, UsageScopeSubagent, summary.ByScope[1].Key)
	assert.Equal(t, int64(1000), summary.ByScope[1].TotalTokens)

	require.NotEmpty(t, summary.ByPersona)
}

func TestIngestHostUsage_PreSubagentHookAttributionCorrelation(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	transcriptDir := t.TempDir()

	// Record a pre-subagent hook attribution event (simulating `zqk agent hook pre-subagent`).
	launchTS := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	require.NoError(t, AppendSubagentAttribution(projectRoot, SubagentAttributionRecord{
		Timestamp:      launchTS.Format(time.RFC3339),
		Vendor:         UsageVendorClaudeCode,
		SessionID:      "sess-hook-42",
		SubagentType:   "general-purpose",
		Persona:        "PER-COMMUNITY-QA-ENGINEER",
		ContextHash:    "a58224cb2b29",
		KernelObjectID: "PRI-777",
		PlanID:         "PRI-777",
	}))

	// Subagent transcript WITHOUT inline zqk_context_hash (because Claude Code delivers
	// additionalContext outside tool_input.prompt).
	subDir := filepath.Join(transcriptDir, "sess-hook-42", "subagents")
	require.NoError(t, fileutil.EnsureDir(subDir))
	subFile := filepath.Join(subDir, "agent-hook1.jsonl")
	subContent := `{"type":"user","sessionId":"sess-hook-42","timestamp":"2026-12-10T15:00:05Z","message":{"role":"user","content":"Run test suite"}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-hook-42","timestamp":"2026-12-10T15:00:12Z","message":{"id":"msg_hook_001","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":50,"output_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":400}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(subFile, []byte(subContent), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "agent-hook1.meta.json"), []byte(`{"agentType":"general-purpose"}`), 0o600))

	res, err := IngestHostUsage(UsageIngestOptions{
		ProjectRoot:   projectRoot,
		Vendor:        UsageVendorClaudeCode,
		TranscriptDir: transcriptDir,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.RecordsIngested)
	assert.Equal(t, 1, res.AttributedRecords)

	records, err := ReadUsageRecords(projectRoot)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "PER-COMMUNITY-QA-ENGINEER", records[0].Persona)
	assert.Equal(t, "a58224cb2b29", records[0].ContextHash)
	assert.Equal(t, "PRI-777", records[0].KernelObjectID)
	assert.Equal(t, "PRI-777", records[0].PlanID)
}

func TestEvaluateUsageTokenBudget(t *testing.T) {
	t.Parallel()

	// Disabled when both 0.
	eval, err := EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 1000}, 0, 0)
	require.NoError(t, err)
	assert.Nil(t, eval)

	// Within limit.
	eval, err = EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 5000}, 10000, 8000)
	require.NoError(t, err)
	require.NotNil(t, eval)
	assert.Equal(t, BudgetStatusOK, eval.Status)
	assert.False(t, eval.Exceeded)
	assert.False(t, eval.Warning)
	assert.InDelta(t, 50.0, eval.PercentOfMax, 0.01)

	// Warning threshold reached.
	eval, err = EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 8500}, 10000, 8000)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusWarn, eval.Status)
	assert.True(t, eval.Warning)
	assert.False(t, eval.Exceeded)

	// Exceeded.
	eval, err = EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 12000}, 10000, 8000)
	require.NoError(t, err)
	assert.Equal(t, BudgetStatusExceeded, eval.Status)
	assert.True(t, eval.Exceeded)
	assert.InDelta(t, 120.0, eval.PercentOfMax, 0.01)

	// Negative fails closed.
	_, err = EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 100}, -1, 0)
	require.Error(t, err)
	_, err = EvaluateUsageTokenBudget(UsageSummary{TotalTokens: 100}, 0, -5)
	require.Error(t, err)
}

func TestNormalizeUsageVendor(t *testing.T) {
	t.Parallel()

	assert.Equal(t, vendorregistry.VendorCursor, UsageVendorCursor)
	assert.Equal(t, vendorregistry.VendorGrokBuild, UsageVendorGrokBuild)
	assert.Equal(t, UsageVendorCursor, vendorregistry.Normalize("cursor"))
	assert.Equal(t, UsageVendorCursor, vendorregistry.Normalize(" CURSOR "))
	for _, alias := range []string{"grok", "grok-build", "grok_build", " GROK-BUILD "} {
		assert.Equal(t, UsageVendorGrokBuild, vendorregistry.Normalize(alias))
	}

	v, err := NormalizeUsageVendor("claude_code")
	require.NoError(t, err)
	assert.Equal(t, UsageVendorClaudeCode, v)

	v, err = NormalizeUsageVendor("claude-code")
	require.NoError(t, err)
	assert.Equal(t, UsageVendorClaudeCode, v)

	for _, unsupported := range []string{"", "cursor", "grok", "grok-build", "grok_build", "unknown_vendor"} {
		_, err = NormalizeUsageVendor(unsupported)
		require.Error(t, err, "NormalizeUsageVendor(%q) should fail closed because transcript ingest is unsupported", unsupported)
	}
}

func TestExtractKernelAttributionFromText_ModelRouting(t *testing.T) {
	t.Parallel()

	text := "zqk_context_hash: deadbeef1234\nTarget Agent/Pod: PER-COMMUNITY-SOFTWARE-ENGINEER\nModel Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)\nWork on BLI-42"
	attr := ExtractKernelAttributionFromText(text)
	assert.Equal(t, "standard", attr.ModelTier)
	assert.Equal(t, "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)", attr.ResolvedModelRouting)
	assert.True(t, hasAttribution(attr))

	var dst SubagentAttributionRecord
	mergeAttribution(&dst, attr)
	assert.Equal(t, "standard", dst.ModelTier)
	assert.Equal(t, attr.ResolvedModelRouting, dst.ResolvedModelRouting)

	var rec UsageRecord
	applyAttributionToRecord(&rec, dst)
	assert.Equal(t, "standard", rec.ModelTier)
	assert.Equal(t, attr.ResolvedModelRouting, rec.ResolvedModelRouting)

	// Verify mergeClaudeCodeUsageRecord preserves ModelTier and ResolvedModelRouting on finalized chunk.
	dedup := map[string]UsageRecord{
		"msg-1": {
			MessageID:            "msg-1",
			CompletionTokens:     10,
			TotalTokens:          20,
			ModelTier:            "fast",
			ResolvedModelRouting: "Model Routing: tier=fast, model=haiku, source=cli_tier (host: claude_code)",
		},
	}
	mergeClaudeCodeUsageRecord(dedup, UsageRecord{
		MessageID:        "msg-1",
		CompletionTokens: 50,
		TotalTokens:      80,
	})
	assert.Equal(t, "fast", dedup["msg-1"].ModelTier)
	assert.Equal(t, "Model Routing: tier=fast, model=haiku, source=cli_tier (host: claude_code)", dedup["msg-1"].ResolvedModelRouting)
}
