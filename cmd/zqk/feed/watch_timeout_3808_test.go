package feed

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFeedWatch_TimeoutExitCodeDistinctFromCommandCap(t *testing.T) {
	root, provider := setupTailProject(t)

	_, err := executeFeedCommand(
		t, root, provider,
		"watch", "--no-daemon",
		"--agent-id", "worker-timeout-3808",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--once",
		"--timeout", "40ms",
		"--auto-ack",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")

	var exitCoder interface{ ExitCode() int }
	require.ErrorAs(t, err, &exitCoder, "watch timeout error must implement ExitCode() int")
	assert.Equal(t, 1, exitCoder.ExitCode(), "requested timeout elapsing must exit 1 (distinct from command cap 124)")
	assert.NotEqual(t, 124, exitCoder.ExitCode())
}

func TestFeedWatch_HelpDocumentsTimeoutAndExitCodes(t *testing.T) {
	cmd := NewWatchCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())

	helpText := out.String()
	assert.Contains(t, helpText, "124", "help should document exit code 124 for command cap")
	assert.True(t, strings.Contains(helpText, "default_max") || strings.Contains(helpText, "4h"), "help should document command_timeouts ceiling")
}
