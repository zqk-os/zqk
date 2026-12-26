package llmtranscript

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingTranscriptReader struct {
	err error
}

func (r failingTranscriptReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

func TestClaudeCodeTranscript_DetectionAndStreamingMergeBoundaries(t *testing.T) {
	t.Parallel()

	// SessionID + Type without a message field still identifies Claude Code format.
	assert.True(t, isClaudeCodeTranscriptLines([]string{`{"type":"system","sessionId":"sess-detect-1"}`}))

	// Streaming assistant chunks with same message.id fill model, append new tool_use, text, and thinking.
	lines := strings.Join([]string{
		`{"type":"system","sessionId":"sess-merge"}`,
		`{malformed-json-line-skipped`,
		`{"type":"assistant","sessionId":"sess-merge"}`,
		`{"type":"user","sessionId":"sess-merge"}`,
		`{"type":"assistant","sessionId":"sess-merge","timestamp":"2026-12-26T00:00:01Z","message":{"id":"msg_1","role":"assistant","model":"","content":[{"type":"tool_use","id":"tu_1","name":"Read","input":{"path":"a.go"}}],"usage":{"input_tokens":100,"output_tokens":10}}}`,
		`{"type":"assistant","sessionId":"sess-merge","timestamp":"2026-12-26T00:00:02Z","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"Inspecting file"},{"type":"text","text":"Opening a.go"},{"type":"tool_use","id":"tu_2","name":"Bash","input":{"cmd":"go test"}}],"usage":{"input_tokens":100,"output_tokens":45}}}`,
	}, "\n")

	steps, err := ParseTranscript(strings.NewReader(lines))
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, "claude-sonnet-4", steps[0].Model)
	assert.Equal(t, "Inspecting file", steps[0].Thinking)
	assert.Equal(t, "Opening a.go", steps[0].Content)
	assert.Equal(t, int64(45), steps[0].OutputTokens)
	require.Len(t, steps[0].ToolCalls, 2)
	assert.Equal(t, "Read", steps[0].ToolCalls[0].Name)
	assert.Equal(t, "Bash", steps[0].ToolCalls[1].Name)
}

func TestClaudeCodeTranscript_UserBlocksAndRawContentBoundaries(t *testing.T) {
	t.Parallel()

	// Empty raw content and structured block content decoding.
	assert.Nil(t, decodeCCContentBlocks(nil))
	assert.Equal(t, "", decodeCCRawContent(nil))
	assert.Equal(t, "alpha\nbeta", decodeCCRawContent(json.RawMessage(`[{"type":"text","text":"alpha"},{"type":"text","text":"beta"}]`)))
	assert.Equal(t, "", decodeCCRawContent(json.RawMessage(`12345`)))

	lines := strings.Join([]string{
		`{"type":"user","sessionId":"sess-user","timestamp":"2026-12-26T00:00:03Z","message":{"role":"user","content":[{"type":"text","text":"plain user block"}]}}`,
		`{"type":"user","sessionId":"sess-user","timestamp":"2026-12-26T00:00:04Z","message":{"role":"user","content":[{"type":"text","text":"ignored sibling"},{"type":"tool_result","tool_use_id":"tu_err","is_error":true,"content":""}]}}`,
	}, "\n")

	steps, err := ParseTranscript(strings.NewReader(lines))
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, "USER_INPUT", steps[0].Type)
	assert.Equal(t, "plain user block", steps[0].Content)
	assert.Equal(t, "ERROR", steps[1].Status)
	assert.Equal(t, "tool_result error", steps[1].Error)
}

func TestParser_ScannerErrorMissingFileAndToolEvalBoundaries(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("simulated io failure")
	_, err := ParseTranscript(failingTranscriptReader{err: sentinel})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scanner error")

	_, err = ParseTranscriptFile(filepath.Join(t.TempDir(), "does-not-exist.jsonl"))
	require.Error(t, err)

	// Empty defaultModel and step.Model falls back to UnlabeledModel;
	// empty tool result step is ignored; tool result without ToolCalls uses "generic";
	// ERROR status without Error text falls back to default message.
	steps := []TranscriptStep{
		{StepIndex: 0, Source: "MODEL", Type: "PLANNER_RESPONSE", Status: "DONE"},
		{StepIndex: 1, Source: "MODEL", Type: "GENERIC", Status: "", Content: "", Error: ""},
		{StepIndex: 2, Source: "MODEL", Type: "GENERIC", Status: "ERROR", Content: "", Error: ""},
	}
	turns := ExtractTurns(steps, "")
	require.Len(t, turns, 1)
	assert.Equal(t, UnlabeledModel, turns[0].Model)
	assert.False(t, turns[0].IsSuccess)
	require.Len(t, turns[0].Executions, 1)
	assert.Equal(t, "generic", turns[0].Executions[0].ToolName)
	assert.Equal(t, "step status marked ERROR", turns[0].Executions[0].ErrorMessage)
}

func TestEvaluator_DefaultModelHighTokensTopFivePatternsAndNonJSONLSkip(t *testing.T) {
	t.Parallel()

	// Empty model defaults to "Default Model"; >15000 tokens/success hits ratio <= 1.0 branch;
	// >5 distinct failure patterns triggers top-5 cap.
	turns := []Turn{
		{
			StepIndex:    1,
			Model:        "",
			InputTokens:  30000,
			OutputTokens: 10000,
			Executions: []ToolExecution{
				{ToolName: "t1", Success: false, ErrorMessage: "syntax error"},
				{ToolName: "t2", Success: false, ErrorMessage: "target not found"},
				{ToolName: "t3", Success: false, ErrorMessage: "no such file"},
				{ToolName: "t4", Success: false, ErrorMessage: "permission denied"},
				{ToolName: "t5", Success: false, ExitCode: 2},
				{ToolName: "t6", Success: false, ErrorMessage: "other runtime fault"},
			},
		},
	}
	rankings := EvaluateTurns(turns)
	require.Len(t, rankings, 1)
	assert.Equal(t, "Default Model", rankings[0].Model)
	assert.Len(t, rankings[0].TopFailurePatterns, 5)
	assert.Greater(t, rankings[0].TokensPerSuccess, 15000.0)
	assert.Less(t, rankings[0].CompositeScore, 100.0)

	// Non-.jsonl regular files are skipped cleanly by AnalyzeDirectory.
	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "readme.txt"), []byte("ignore me"), paths.FilePerm644))
	report, err := AnalyzeDirectory(dir, "model-a")
	require.NoError(t, err)
	assert.Equal(t, 0, report.ConversationsAnalyzed)
}
