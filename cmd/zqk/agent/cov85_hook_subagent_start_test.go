package agent

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func cov85SubagentStartInput(agentType string) claudeCodeHookInput {
	return claudeCodeHookInput{HookEventName: claudeCodeSubagentStartEvent, AgentType: agentType}
}

func TestCov85SubagentStart_NilStorage(t *testing.T) {
	t.Parallel()
	sec := pkgctx.NewSystemSecurityContext()
	var out bytes.Buffer
	require.NoError(t, runClaudeCodeSubagentStartHook(context.Background(), sec, nil, t.TempDir(), preSubagentHookOpts{}, cov85SubagentStartInput("general-purpose"), &out))
	assert.Empty(t, out.String())

	err := runClaudeCodeSubagentStartHook(context.Background(), sec, nil, t.TempDir(), preSubagentHookOpts{templateID: " PROMPT-COV85 "}, cov85SubagentStartInput("general-purpose"), &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `prompt template "PROMPT-COV85" cannot be resolved: storage unavailable (fail-closed)`)
	assert.Empty(t, out.String())
}

func TestCov85SubagentStart_StrictCompositionFailuresReturnErrors(t *testing.T) {
	p := newGH3502Project(t)
	cases := []struct {
		name string
		opts preSubagentHookOpts
		want string
	}{
		{"missing template", preSubagentHookOpts{templateID: "PROMPT-COV85-MISSING"}, "not found"},
		{"token budget overflow", preSubagentHookOpts{maxTokens: 5}, "token budget overflow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := runClaudeCodeSubagentStartHook(context.Background(), p.sec, p.fs, p.root, tc.opts, cov85SubagentStartInput("general-purpose"), &out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, out.String())
		})
	}
}

func TestCov85SubagentStart_StrictBudgetComposesForUtilitySubagent(t *testing.T) {
	p := newGH3502Project(t)
	var out bytes.Buffer
	err := runClaudeCodeSubagentStartHook(context.Background(), p.sec, p.fs, p.root, preSubagentHookOpts{maxTokens: 200000}, cov85SubagentStartInput("statusline-setup"), &out)
	require.NoError(t, err)

	hso := decodeHookSpecificOutput(t, out.String())
	assert.Equal(t, claudeCodeSubagentStartEvent, hso["hookEventName"])
	standing := objects.GetString(hso, "additionalContext")
	assert.Contains(t, standing, "## Project Intent")
	assert.LessOrEqual(t, len(standing), claudeCodeAdditionalContextLimit)
}

func TestCov85StandingContextDescription(t *testing.T) {
	t.Parallel()
	assert.Contains(t, standingContextDescription(""), "for the delegated subagent")
	assert.Contains(t, standingContextDescription("Explore"), "for the Explore subagent")
}

func TestCov85ClipClaudeCodeAdditionalContext(t *testing.T) {
	t.Parallel()
	short := strings.Repeat("a", claudeCodeAdditionalContextLimit)
	assert.Equal(t, short, clipClaudeCodeAdditionalContext(short))

	clipped := clipClaudeCodeAdditionalContext(strings.Repeat("b", claudeCodeAdditionalContextLimit+500))
	assert.Len(t, clipped, claudeCodeAdditionalContextLimit)
	assert.Contains(t, clipped, "standing context truncated at the Claude Code hook limit")
	assert.Contains(t, clipped, "agent prepare-context")

	// Both alignments, so one of them puts the cut inside a two-byte rune.
	for _, prefix := range []string{"", "a"} {
		multibyte := clipClaudeCodeAdditionalContext(prefix + strings.Repeat("é", claudeCodeAdditionalContextLimit))
		assert.True(t, utf8.ValidString(multibyte), "clip must not split a UTF-8 rune (prefix %q)", prefix)
		assert.LessOrEqual(t, len(multibyte), claudeCodeAdditionalContextLimit)
		assert.Contains(t, multibyte, "standing context truncated")
	}
}
