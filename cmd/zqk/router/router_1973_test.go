package router

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouterEval_YAMLKeysSafeQuotingAndUnsupportedFormat_Issue1973(t *testing.T) {
	// 1. YAML output uses snake_case keys matching JSON (original_command, rewritten_command).
	cmd := NewRouterCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"eval", "-f", "yaml", "--", "grep", "-rn", "foo$(id)", "."})
	require.NoError(t, cmd.Execute())
	yamlText := out.String()
	assert.Contains(t, yamlText, "original_command:")
	assert.Contains(t, yamlText, "rewritten_command:")
	assert.NotContains(t, yamlText, "originalcommand:")
	assert.NotContains(t, yamlText, "rewrittencommand:")
	// Command substitution payload must be single-quoted, not double-quoted.
	assert.Contains(t, yamlText, "'foo$(id)'")
	assert.NotContains(t, yamlText, `"foo$(id)"`)

	// 2. Unsupported format is rejected fail-closed.
	badCmd := NewRouterCmd()
	var badOut bytes.Buffer
	badCmd.SetOut(&badOut)
	badCmd.SetErr(&badOut)
	badCmd.SetArgs([]string{"eval", "-f", "csv", "--", "grep", "foo", "."})
	err := badCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}
