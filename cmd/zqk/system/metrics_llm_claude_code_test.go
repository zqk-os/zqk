package system_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/telemetry/llmtranscript"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunLLMMetrics_ClaudeCodeTranscriptDir(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	mainFile := filepath.Join(tmpDir, "sess-metrics-1.jsonl")
	mainBody := `{"type":"assistant","sessionId":"sess-metrics-1","timestamp":"2026-12-10T11:00:00Z","message":{"id":"msg_m_1","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"path":"a.go"}}],"usage":{"input_tokens":300,"output_tokens":90,"cache_creation_input_tokens":500,"cache_read_input_tokens":2000}}}` + "\n" +
		`{"type":"user","sessionId":"sess-metrics-1","timestamp":"2026-12-10T11:00:01Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":false,"content":"package main"}]}}` + "\n"
	require.NoError(t, fileutil.WriteFile(mainFile, []byte(mainBody), 0o600))

	// JSON output verifies non-zero conversations, turns, and model rankings.
	cmd := system.NewLLMMetricsCmd()
	var jsonBuf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &jsonBuf))
	cmd.SetOut(&jsonBuf)
	cmd.SetErr(&jsonBuf)
	cmd.SetArgs([]string{"--dir", tmpDir, "--format", "json"})

	require.NoError(t, cmd.Execute())

	var report llmtranscript.EvaluationReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &report))
	assert.Equal(t, 1, report.ConversationsAnalyzed)
	assert.Equal(t, 1, report.TotalTurns)
	require.Len(t, report.ModelRankings, 1)
	assert.Equal(t, "claude-opus-4-6", report.ModelRankings[0].Model)
	assert.Equal(t, int64(300), report.ModelRankings[0].TotalInputTokens)
	assert.Equal(t, int64(90), report.ModelRankings[0].TotalOutputTokens)
	assert.Equal(t, int64(2000), report.ModelRankings[0].TotalCacheReadTokens)

	// Table output renders model ranking cleanly.
	tableCmd := system.NewLLMMetricsCmd()
	var tableBuf bytes.Buffer
	tableCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &tableBuf))
	tableCmd.SetOut(&tableBuf)
	tableCmd.SetErr(&tableBuf)
	tableCmd.SetArgs([]string{"--dir", tmpDir, "--format", "table"})

	require.NoError(t, tableCmd.Execute())
	assert.Contains(t, tableBuf.String(), "Conversations Analyzed: 1")
	assert.Contains(t, tableBuf.String(), "claude-opus-4-6")
}
