package router

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExtractCommandWord_StripsArgumentsAndEnv(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{"grep -rn 'secret-token' docs/", "grep"},
		{"/usr/bin/rg -i password pkg/", "rg"},
		{"FOO=bar BAZ=qux grep foo bar", "grep"},
		{"env git status --short", "git"},
		{"   ", ""},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, ExtractCommandWord(tc.in), "input=%q", tc.in)
	}
}

func TestRecordAndSummarizeDecisions_CommandWordOnly(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, RecordDecision(root, DecisionLogEntry{
		CommandWord: "grep -rn 'super-secret-arg' docs/",
		Action:      ActionIntercept,
		TargetTool:  "zqk grep",
		Reason:      ReasonSpecializedToolSelected,
	}))
	require.NoError(t, RecordDecision(root, DecisionLogEntry{
		CommandWord: "git status --porcelain",
		Action:      ActionFallback,
		TargetTool:  "system",
		Reason:      ReasonPassthroughFallback,
	}))

	// Verify raw log file never persists arguments.
	raw, err := fileutil.ReadFile(DecisionLogPath(root))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "super-secret-arg")
	assert.NotContains(t, string(raw), "--porcelain")
	assert.True(t, strings.Contains(string(raw), `"command_word":"grep"`))
	assert.True(t, strings.Contains(string(raw), `"command_word":"git"`))

	stats, err := SummarizeDecisions(root)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), stats.RouteRequestsTotal)
	assert.Equal(t, uint64(2), stats.ToolCallsTotal)
	assert.Equal(t, uint64(1), stats.ToolCallsIntercepted)
	assert.Equal(t, uint64(1), stats.ToolCallsPassthrough)
	assert.Equal(t, uint64(1), stats.FallbackEventsTotal)
	assert.Equal(t, uint64(1), stats.RoutesChosen["zqk grep"])
	assert.Equal(t, uint64(1), stats.BypassReasons[ReasonPassthroughFallback])
	assert.Equal(t, uint64(1), stats.CommandWords["grep"])
	assert.Equal(t, uint64(1), stats.CommandWords["git"])
}
