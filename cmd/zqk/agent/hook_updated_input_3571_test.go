package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Issue #3571: --updated-input delivers kernel context to ad-hoc Claude Code launches
// through tool_input.prompt, for setups without the SubagentStart hook.
func TestClaudeCodePreToolUse_UpdatedInputOptIn_GH3571(t *testing.T) {
	p := newGH3502Project(t)
	adHoc := map[string]any{"prompt": "Summarize how pkg/router selects models.", "subagent_type": "general-purpose", "description": "router"}

	raw, err := p.runClaudeHook(t, preSubagentHookOpts{}, agentToolPayload(adHoc))
	require.NoError(t, err)
	assert.Empty(t, raw, "default behaviour leaves ad-hoc launches untouched")

	optIn := preSubagentHookOpts{updatedInput: true}
	raw, err = p.runClaudeHook(t, optIn, agentToolPayload(adHoc))
	require.NoError(t, err)
	updated := claudeCodeUpdatedInput(t, []byte(raw))
	assert.Equal(t, adHoc["description"], updated["description"])
	assert.Equal(t, adHoc["subagent_type"], updated["subagent_type"])
	assert.Len(t, updated, len(adHoc))
	assert.Contains(t, claudeCodeTaskContext(t, []byte(raw)), "zqk_context_hash:")

	reissued, err := p.runClaudeHook(t, optIn, agentToolPayload(updated))
	require.NoError(t, err)
	assert.Empty(t, reissued, "re-sent hydrated call must be a fixed point")

	utility := map[string]any{"prompt": "How do hooks work?", "subagent_type": "claude-code-guide"}
	raw, err = p.runClaudeHook(t, optIn, agentToolPayload(utility))
	require.NoError(t, err)
	assert.Empty(t, raw, "utility subagents still pass through")
}

func TestPreSubagentHookCmdRegistersUpdatedInputFlag(t *testing.T) {
	flag := newPreSubagentHookCmd().Flags().Lookup("updated-input")
	require.NotNil(t, flag)
	assert.Equal(t, "false", flag.DefValue)
}
