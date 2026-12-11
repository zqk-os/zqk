package llmtranscript_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/telemetry/llmtranscript"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const sampleClaudeCodeTranscriptJSONL = `
{"type":"user","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:00Z","message":{"role":"user","content":"Run tests"}}
{"type":"assistant","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:01Z","message":{"id":"msg_cc_1","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./..."}}],"usage":{"input_tokens":200,"output_tokens":10,"cache_creation_input_tokens":1000,"cache_read_input_tokens":5000}}}
{"type":"assistant","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:02Z","message":{"id":"msg_cc_1","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./..."}}],"usage":{"input_tokens":200,"output_tokens":80,"cache_creation_input_tokens":1000,"cache_read_input_tokens":5000}}}
{"type":"user","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:05Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"Command exited with code 1.\nError: syntax error in foo.go"}]}}
{"type":"assistant","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:08Z","message":{"id":"msg_cc_2","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"go test ./pkg/swarm"}}],"usage":{"input_tokens":150,"output_tokens":70,"cache_creation_input_tokens":0,"cache_read_input_tokens":6000}}}
{"type":"user","sessionId":"sess-cc-1","timestamp":"2026-12-10T10:00:12Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","is_error":false,"content":"ok github.com/zqk-os/zqk/pkg/swarm"}]}}
`

func TestParseTranscript_ClaudeCodeFormat(t *testing.T) {
	t.Parallel()

	steps, err := llmtranscript.ParseTranscript(strings.NewReader(sampleClaudeCodeTranscriptJSONL))
	require.NoError(t, err)
	// user + deduplicated assistant msg_cc_1 + tool_result + assistant msg_cc_2 + tool_result = 5 steps
	require.Len(t, steps, 5)

	turns := llmtranscript.ExtractTurns(steps, "")
	require.Len(t, turns, 2)

	// Turn 0: deduplicated msg_cc_1 with final output_tokens=80 and failed tool_result
	assert.Equal(t, "claude-opus-4-6", turns[0].Model)
	assert.Equal(t, int64(200), turns[0].InputTokens)
	assert.Equal(t, int64(80), turns[0].OutputTokens)
	assert.Equal(t, int64(1000), turns[0].CacheCreationTokens)
	assert.Equal(t, int64(5000), turns[0].CacheReadTokens)
	assert.False(t, turns[0].IsSuccess)

	// Turn 1: self-correction success
	assert.Equal(t, "claude-opus-4-6", turns[1].Model)
	assert.True(t, turns[1].IsSuccess)
	assert.True(t, turns[1].IsSelfCorrection)
	assert.True(t, turns[1].CorrectedPrevious)

	rankings := llmtranscript.EvaluateTurns(turns)
	require.Len(t, rankings, 1)
	assert.Equal(t, "claude-opus-4-6", rankings[0].Model)
	assert.Equal(t, 2, rankings[0].TotalTurns)
	assert.Equal(t, int64(350), rankings[0].TotalInputTokens)
	assert.Equal(t, int64(150), rankings[0].TotalOutputTokens)
	assert.Equal(t, int64(1000), rankings[0].TotalCacheCreationTokens)
	assert.Equal(t, int64(11000), rankings[0].TotalCacheReadTokens)
	assert.Equal(t, 0.5, rankings[0].ToolAccuracy)
	assert.Equal(t, 1.0, rankings[0].SelfCorrectionRate)
}

func TestAnalyzeDirectory_ClaudeCodeMainAndSubagents(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmpDir, "sess-1.jsonl"), []byte(sampleClaudeCodeTranscriptJSONL), 0o600))

	subDir := filepath.Join(tmpDir, "sess-1", "subagents")
	require.NoError(t, fileutil.EnsureDir(subDir))
	subContent := `{"type":"assistant","sessionId":"sess-1","timestamp":"2026-12-10T10:05:00Z","message":{"id":"msg_sub_cc_1","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"Done"}],"usage":{"input_tokens":50,"output_tokens":25,"cache_creation_input_tokens":100,"cache_read_input_tokens":400}}}` + "\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "agent-1.jsonl"), []byte(subContent), 0o600))

	report, err := llmtranscript.AnalyzeDirectory(tmpDir, "")
	require.NoError(t, err)
	assert.Equal(t, 2, report.ConversationsAnalyzed)
	assert.Equal(t, 6, report.TotalSteps)
	assert.Equal(t, 3, report.TotalTurns)
	assert.Len(t, report.ModelRankings, 2)
}

func TestAnalyzeDirectory_UnrecognizedJSONLReturnsDiagnosticError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmpDir, "random.jsonl"), []byte(`{"unrelated":"data"}`+"\n"), 0o600))

	_, err := llmtranscript.AnalyzeDirectory(tmpDir, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "none matched recognized ZQK or Claude Code transcript formats")
}
