package llmtranscript

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDetectModelFromSettings_AllPaths(t *testing.T) {
	t.Run("missing file returns empty", func(t *testing.T) {
		assert.Equal(t, "", DetectModelFromSettings(t.TempDir()))
	})

	t.Run("invalid json returns empty", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "settings.json"), []byte("{not-json"), 0600))
		assert.Equal(t, "", DetectModelFromSettings(dir))
	})

	t.Run("empty model returns empty", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":""}`), 0600))
		assert.Equal(t, "", DetectModelFromSettings(dir))
	})

	t.Run("valid model returned", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":"gemini-3-pro"}`), 0600))
		assert.Equal(t, "gemini-3-pro", DetectModelFromSettings(dir))
	})
}

func TestSortAndRankModels_CompositeAndTieBreaker(t *testing.T) {
	results := []ModelMetrics{
		{Model: "low", CompositeScore: 70.0, ToolAccuracy: 0.90},
		{Model: "tie-lower-acc", CompositeScore: 90.0, ToolAccuracy: 0.80},
		{Model: "tie-higher-acc", CompositeScore: 90.0, ToolAccuracy: 0.95},
		{Model: "top", CompositeScore: 95.0, ToolAccuracy: 0.85},
	}

	sortAndRankModels(results)

	require.Len(t, results, 4)
	assert.Equal(t, "top", results[0].Model)
	assert.Equal(t, 1, results[0].Rank)
	assert.Equal(t, "tie-higher-acc", results[1].Model)
	assert.Equal(t, 2, results[1].Rank)
	assert.Equal(t, "tie-lower-acc", results[2].Model)
	assert.Equal(t, 3, results[2].Rank)
	assert.Equal(t, "low", results[3].Model)
	assert.Equal(t, 4, results[3].Rank)
}

func TestCategorizeFailure_AllArchetypesAndAggregation(t *testing.T) {
	patterns := make(map[string]*FailurePattern)

	cases := []ToolExecution{
		{ToolName: "run_command", ErrorMessage: "bash: syntax error near unexpected token"},
		{ToolName: "edit_file", ErrorMessage: "Target must exactly match existing file text"},
		{ToolName: "read_file", ErrorMessage: "open /missing: no such file or directory"},
		{ToolName: "run_command", ErrorMessage: "exec: permission denied"},
		{ToolName: "run_command", ExitCode: 2, ErrorMessage: ""},
		{ToolName: "run_command", ExitCode: 2, ErrorMessage: "test suite exited 2"},
		{ToolName: "custom_tool", ErrorMessage: "unexpected timeout"},
	}

	for _, tc := range cases {
		categorizeFailure(tc, patterns)
	}

	require.Contains(t, patterns, "run_command:syntax_error")
	assert.Equal(t, "Command Syntax Error", patterns["run_command:syntax_error"].Pattern)

	require.Contains(t, patterns, "edit_file:target_not_found")
	assert.Equal(t, "Target Not Found in Edit", patterns["edit_file:target_not_found"].Pattern)

	require.Contains(t, patterns, "read_file:file_not_found")
	assert.Equal(t, "File or Path Not Found", patterns["read_file:file_not_found"].Pattern)

	require.Contains(t, patterns, "run_command:permission_denied")
	assert.Equal(t, "Permission Denied", patterns["run_command:permission_denied"].Pattern)

	require.Contains(t, patterns, "run_command:exit_2")
	assert.Equal(t, 2, patterns["run_command:exit_2"].Count)
	assert.Equal(t, "test suite exited 2", patterns["run_command:exit_2"].Sample)

	require.Contains(t, patterns, "custom_tool:generic_error")
	assert.Equal(t, "Runtime or Tool Error", patterns["custom_tool:generic_error"].Pattern)
}

func TestGeneratePromptHoningTips_EmptyAndDeduplication(t *testing.T) {
	emptyTips := generatePromptHoningTips(nil)
	require.Len(t, emptyTips, 1)
	assert.True(t, strings.Contains(emptyTips[0], "optimal"))

	duped := []FailurePattern{
		{Tool: "edit_file", Pattern: "Target Not Found", Recommendation: "Read exact lines first."},
		{Tool: "edit_file", Pattern: "Target Not Found", Recommendation: "Read exact lines first."},
		{Tool: "run_command", Pattern: "Syntax Error", Recommendation: "Simplify shell quoting."},
	}
	tips := generatePromptHoningTips(duped)
	require.Len(t, tips, 2)
}
