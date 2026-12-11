package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPreSubagentHook_Issue2718_PrecedenceConstraintsAndExplain(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_precedence_2718",
		SeedSchemaPlane: true,
	})
	sec := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	t.Run("parent brief forbidding kernel writes suppresses TPM mint mandate", func(t *testing.T) {
		payload := `{
			"tool_name": "Agent",
			"tool_input": {
				"subagent_type": "zqk-tpm",
				"prompt": "Review the draft plan and propose a regroom. You must not create, update or promote kernel objects; the parent session is the only kernel writer. Return a proposal."
			}
		}`
		var out bytes.Buffer
		err := runPreSubagentHookWithDeps(ctx, sec, proj.FileStorage, proj.Root, "claude_code", strings.NewReader(payload), &out)
		require.NoError(t, err)

		var resp claudeCodePreToolUseOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		addCtx := resp.HookSpecificOutput.AdditionalContext
		assert.Contains(t, addCtx, "## Context Precedence")
		assert.Contains(t, addCtx, "no_kernel_writes")
		assert.NotContains(t, addCtx, "You ARE authorized and expected to mint")
	})

	t.Run("structured seat_constraints suppresses TPM mint mandate independent of wording", func(t *testing.T) {
		payload := `{
			"tool_name": "Agent",
			"tool_input": {
				"subagent_type": "zqk-tpm",
				"seat_constraints": ["no_kernel_writes", "no_external_writes"],
				"prompt": "Review the roadmap and return recommendations."
			}
		}`
		var out bytes.Buffer
		err := runPreSubagentHookWithDeps(ctx, sec, proj.FileStorage, proj.Root, "claude_code", strings.NewReader(payload), &out)
		require.NoError(t, err)

		var resp claudeCodePreToolUseOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		addCtx := resp.HookSpecificOutput.AdditionalContext
		assert.Contains(t, addCtx, "## Context Precedence")
		assert.Contains(t, addCtx, "no_kernel_writes")
		assert.Contains(t, addCtx, "no_external_writes")
		assert.NotContains(t, addCtx, "You ARE authorized and expected to mint")
	})

	t.Run("explain mode prints contributing blocks, precedence, and context size", func(t *testing.T) {
		payload := `{
			"tool_name": "Agent",
			"tool_input": {
				"subagent_type": "zqk-tpm",
				"seat_constraints": ["no_kernel_writes"],
				"prompt": "Review the roadmap and return recommendations."
			}
		}`
		var out bytes.Buffer
		err := runPreSubagentHookExplain(ctx, sec, proj.FileStorage, proj.Root, "claude_code", strings.NewReader(payload), &out)
		require.NoError(t, err)

		var explain preSubagentExplainOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &explain))
		assert.Equal(t, "claude_code", explain.Vendor)
		assert.Equal(t, "zqk-tpm", explain.SubagentType)
		assert.True(t, explain.SeatConstraints.NoKernelWrites)
		assert.Greater(t, explain.ContextSize.TotalChars, 0)
		assert.NotEmpty(t, explain.Blocks)

		foundPrecedence := false
		for _, b := range explain.Blocks {
			if b.ID == "precedence" {
				foundPrecedence = true
				assert.Equal(t, "override", string(b.Precedence))
				assert.True(t, b.Included)
			}
		}
		assert.True(t, foundPrecedence, "expected precedence block in explain output")
	})
}
