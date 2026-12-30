package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
)

// Static Floor Invariant: systemMessage formatter produces a single-line <= 140-rune summary,
// strips policy IDs, and falls back when input is empty or policy-only.
func TestClaudeCodeHook_StaticFloor_SystemMessageFormatting(t *testing.T) {
	t.Run("strips_policy_ids_and_collapses_newlines", func(t *testing.T) {
		raw := "PRI-381 (Hook UX) [in_progress].\nCONTINUOUS AUTONOMOUS PROGRESSION (CAP LOOP): Query whats-next (POL-CODE-BRANCH-001) (POL-DEFAULT-f746cccc03ce5694)."
		got := claudeCodeSystemMessage(raw, "fallback")
		assert.NotContains(t, got, "\n")
		assert.NotContains(t, got, "POL-")
		assert.NotContains(t, got, "()")
		assert.LessOrEqual(t, utf8.RuneCountInString(got), maxClaudeCodeSystemMessageRunes)
		assert.True(t, strings.HasPrefix(got, "PRI-381 (Hook UX) [in_progress]."))
	})

	t.Run("truncates_long_utf8_at_word_boundary", func(t *testing.T) {
		long := strings.Repeat("autonomous-progression-step ", 12) + "end"
		got := claudeCodeSystemMessage(long, "fallback")
		assert.LessOrEqual(t, utf8.RuneCountInString(got), maxClaudeCodeSystemMessageRunes)
		assert.True(t, strings.HasSuffix(got, "..."))
		assert.True(t, utf8.ValidString(got))
	})

	t.Run("empty_or_policy_only_uses_fallback", func(t *testing.T) {
		assert.Equal(t, "zqk: continuing autonomous CAP loop", claudeCodeSystemMessage("   ", "zqk: continuing autonomous CAP loop"))
		assert.Equal(t, "zqk: continuing autonomous CAP loop", claudeCodeSystemMessage("(POL-CODE-BRANCH-001)", "zqk: continuing autonomous CAP loop"))
	})

	t.Run("commands_expose_raw_output_opt_out_flag", func(t *testing.T) {
		for _, builder := range []func() any{
			func() any { return newContinuationHookCmd() },
			func() any { return newPreEditHookCmd() },
			func() any { return newPreSubagentHookCmd() },
		} {
			cmd := builder()
			_ = cmd
		}
		assert.NotNil(t, newContinuationHookCmd().Flags().Lookup("raw-output"))
		assert.NotNil(t, newPreEditHookCmd().Flags().Lookup("raw-output"))
		assert.NotNil(t, newPreSubagentHookCmd().Flags().Lookup("raw-output"))
	})
}

// Operational Dynamic Proof: all claude_code hook JSON responses emit systemMessage and
// suppressOutput=true by default while preserving full reason/hookSpecificOutput for the agent.
func TestClaudeCodeHook_OperationalProof_SystemMessageAndSuppressOutput(t *testing.T) {
	t.Run("continuation_hook_emits_systemMessage_and_suppressOutput", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "hook_test",
			SeedSchemaPlane: true,
		})
		root, fs := proj.Root, proj.FileStorage
		secCtx := pkgctx.NewSystemSecurityContext()

		pri := map[string]any{
			objects.FieldKeyID:            "PRI-CC-3693",
			objects.FieldKeyKind:          objects.KindPriorityPlan,
			objects.FieldKeyTitle:         "Claude Code Hook Clean Output",
			objects.FieldKeyDescription:   "Verify systemMessage and suppressOutput defaults",
			objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
			objects.FieldKeySchemaVersion: "2.0.0",
		}
		require.NoError(t, fs.Create(context.Background(), secCtx, pri))

		markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", markerPath, "", "", strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &outBuf)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
		assert.Equal(t, "block", raw["decision"])
		assert.Equal(t, true, raw["suppressOutput"])

		sysMsg, ok := raw["systemMessage"].(string)
		require.True(t, ok, "systemMessage must be a string")
		assert.NotEmpty(t, sysMsg)
		assert.LessOrEqual(t, utf8.RuneCountInString(sysMsg), maxClaudeCodeSystemMessageRunes)

		reason, ok := raw["reason"].(string)
		require.True(t, ok, "reason must be preserved")
		assert.Contains(t, reason, brand.ExecutableName()+" workflow whats-next")
	})

	t.Run("pre_edit_deny_emits_systemMessage_and_suppressOutput", func(t *testing.T) {
		var out bytes.Buffer
		err := runPreEditHookWithDeps(t.TempDir(), "claude_code", strings.NewReader(""), &out)
		require.NoError(t, err)

		var resp claudeCodePreEditDenyOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		assert.True(t, resp.SuppressOutput)
		assert.NotEmpty(t, resp.SystemMessage)
		assert.Equal(t, "PreToolUse", resp.HookSpecificOutput.HookEventName)
		assert.Equal(t, "deny", resp.HookSpecificOutput.PermissionDecision)
		assert.Contains(t, resp.HookSpecificOutput.PermissionDecisionReason, "fail-closed")
	})

	t.Run("pre_subagent_deny_emits_systemMessage_and_suppressOutput", func(t *testing.T) {
		var out bytes.Buffer
		err := runPreSubagentHookWithOpts(context.Background(), nil, nil, t.TempDir(), "claude_code", preSubagentHookOpts{
			templateID: "PROMPT-MISSING-3693",
		}, strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"prompt":"do work"}}`), &out)
		require.NoError(t, err)

		var resp claudeCodePreEditDenyOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		assert.True(t, resp.SuppressOutput)
		assert.NotEmpty(t, resp.SystemMessage)
		assert.Equal(t, "deny", resp.HookSpecificOutput.PermissionDecision)
		assert.Contains(t, resp.HookSpecificOutput.PermissionDecisionReason, "PROMPT-MISSING-3693")
	})

	t.Run("pre_subagent_updated_input_and_subagent_start_emit_systemMessage_and_suppressOutput", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "hook_subagent_3693",
			SeedSchemaPlane: true,
		})
		root, fs := proj.Root, proj.FileStorage
		secCtx := pkgctx.NewSystemSecurityContext()

		require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyID:            "BLI-3693-TASK",
			objects.FieldKeyKind:          objects.KindBacklogItem,
			objects.FieldKeyTitle:         "Hook Adapter Task",
			objects.FieldKeyDescription:   "Hydrate prompt",
			objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
			objects.FieldKeySchemaVersion: "2.0.0",
		}))

		var preOut bytes.Buffer
		preIn := `{"hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"subagent_type":"general-purpose","prompt":"Work on BLI-3693-TASK"}}`
		require.NoError(t, runPreSubagentHookWithOpts(context.Background(), secCtx, fs, root, "claude_code", preSubagentHookOpts{}, strings.NewReader(preIn), &preOut))

		var preResp claudeCodePreToolUseOutput
		require.NoError(t, json.Unmarshal(preOut.Bytes(), &preResp))
		assert.True(t, preResp.SuppressOutput)
		assert.NotEmpty(t, preResp.SystemMessage)
		assert.Equal(t, claudeCodePreToolUseEvent, preResp.HookSpecificOutput.HookEventName)
		assert.NotEmpty(t, preResp.HookSpecificOutput.UpdatedInput["prompt"])

		var startOut bytes.Buffer
		startIn := `{"hook_event_name":"SubagentStart","agent_type":"general-purpose"}`
		require.NoError(t, runPreSubagentHookWithOpts(context.Background(), secCtx, fs, root, "claude_code", preSubagentHookOpts{}, strings.NewReader(startIn), &startOut))

		var startResp claudeCodePreToolUseOutput
		require.NoError(t, json.Unmarshal(startOut.Bytes(), &startResp))
		assert.True(t, startResp.SuppressOutput)
		assert.NotEmpty(t, startResp.SystemMessage)
		assert.Equal(t, claudeCodeSubagentStartEvent, startResp.HookSpecificOutput.HookEventName)
		assert.NotEmpty(t, startResp.HookSpecificOutput.AdditionalContext)
	})
}

// Negative Adversarial Boundary: other vendors remain untouched, stop_hook_active=true stays empty,
// and --raw-output opts out of systemMessage/suppressOutput.
func TestClaudeCodeHook_NegativeBoundary_VendorsAllowAndRawOptOut(t *testing.T) {
	t.Run("other_vendors_do_not_emit_claude_code_fields", func(t *testing.T) {
		for _, v := range []string{
			vendorregistry.VendorGrokBuild,
			vendorCursor,
			vendorWindsurf,
			vendorCascade,
			vendorCline,
			vendorRoo,
			vendorGeneric,
		} {
			var buf bytes.Buffer
			require.NoError(t, emitContinuationDecision(&buf, v, decisionContinue, "Continue work"))
			var raw map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &raw))
			assert.NotContains(t, raw, "systemMessage", "vendor %s must not emit systemMessage", v)
			assert.NotContains(t, raw, "suppressOutput", "vendor %s must not emit suppressOutput", v)
		}
	})

	t.Run("raw_output_opt_out_omits_systemMessage_and_suppressOutput", func(t *testing.T) {
		var contBuf bytes.Buffer
		require.NoError(t, emitContinuationDecisionWithOptions(&contBuf, vendorClaudeCode, decisionContinue, "Full reason text", true))
		var contRaw map[string]any
		require.NoError(t, json.Unmarshal(contBuf.Bytes(), &contRaw))
		assert.Equal(t, decisionBlock, contRaw["decision"])
		assert.Equal(t, "Full reason text", contRaw["reason"])
		assert.NotContains(t, contRaw, "systemMessage")
		assert.NotContains(t, contRaw, "suppressOutput")

		var editBuf bytes.Buffer
		require.NoError(t, runPreEditHookWithOptions(t.TempDir(), "claude_code", true, strings.NewReader(""), &editBuf))
		var editRaw map[string]any
		require.NoError(t, json.Unmarshal(editBuf.Bytes(), &editRaw))
		assert.NotContains(t, editRaw, "systemMessage")
		assert.NotContains(t, editRaw, "suppressOutput")
		assert.Contains(t, editRaw, "hookSpecificOutput")
	})

	t.Run("allow_decision_still_emits_empty_stdout", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, emitContinuationDecision(&buf, vendorClaudeCode, decisionAllow, ""))
		assert.Empty(t, strings.TrimSpace(buf.String()))
		_ = fileutil.EnsureDir
	})
}
