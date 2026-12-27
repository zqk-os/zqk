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
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPreSubagentHook_Issue2718_PrecedenceConstraintsAndExplain(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_precedence_2718",
		SeedSchemaPlane: true,
	})
	sec := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()
	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:            "BLI-2718-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Regroom the draft plan",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	taskCases := []struct {
		name      string
		toolInput string
		want      []string
	}{
		{
			name:      "parent brief forbidding kernel writes suppresses TPM mint mandate",
			toolInput: `{"subagent_type": "zqk-tpm", "prompt": "Review BLI-2718-001 and propose a regroom. You must not create, update or promote kernel objects; the parent session is the only kernel writer. Return a proposal."}`,
			want:      []string{"no_kernel_writes"},
		},
		{
			name:      "structured seat_constraints suppresses TPM mint mandate independent of wording",
			toolInput: `{"subagent_type": "zqk-tpm", "seat_constraints": ["no_kernel_writes", "no_external_writes"], "prompt": "Review BLI-2718-001 and return recommendations."}`,
			want:      []string{"no_kernel_writes", "no_external_writes"},
		},
	}
	for _, tc := range taskCases {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"tool_name": "Agent", "tool_input": ` + tc.toolInput + `}`
			var out bytes.Buffer
			require.NoError(t, runPreSubagentHookWithDeps(ctx, sec, proj.FileStorage, proj.Root, "claude_code", strings.NewReader(payload), &out))

			taskCtx := claudeCodeTaskContext(t, out.Bytes())
			assert.Contains(t, taskCtx, "## Context Precedence")
			for _, constraint := range tc.want {
				assert.Contains(t, taskCtx, constraint)
			}
			assert.NotContains(t, taskCtx, "You ARE authorized and expected to mint")
		})
	}

	t.Run("ad-hoc TPM brief keeps tool_input and standing context carries no mint mandate", func(t *testing.T) {
		prompt := "Review the draft plan and propose a regroom. You must not create, update or promote kernel objects; the parent session is the only kernel writer."
		assert.Empty(t, runClaudeCodeAgentLaunch(t, sec, proj.FileStorage, proj.Root, "zqk-tpm", prompt))

		standing := claudeCodeStandingContext(t, sec, proj.FileStorage, proj.Root, "zqk-tpm")
		assert.Contains(t, standing, "## Context Precedence")
		assert.NotContains(t, standing, "You ARE authorized and expected to mint")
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
