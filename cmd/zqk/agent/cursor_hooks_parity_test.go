package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func seedCursorHookTestProject(t *testing.T) (testkit.IsolatedTempProject, *pkgctx.SecurityContext) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cursor_hooks_parity",
		SeedSchemaPlane: true,
	})
	sec := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:            "BLI-CURSOR-HOOK-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Bring Cursor hooks to PreToolUse parity",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyDescription:   "Wire Cursor preToolUse hooks through prepare-context and record SubagentAttributionRecord.",
	}))
	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:            "PROMPT-CURSOR-ACTIVE-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Cursor Fan-Out Contract",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "CURSOR_TEMPLATE_SENTINEL: Always verify PreToolUse attribution.",
	}))
	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:            "PROMPT-CURSOR-ARCHIVED-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Archived Cursor Template",
		objects.FieldKeyStatus:        "archived",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "SHOULD_NOT_LOAD",
	}))
	return proj, sec
}

func TestCursorPreSubagentHook_HydratesRecordsAttributionAndComposesTemplate(t *testing.T) {
	proj, sec := seedCursorHookTestProject(t)
	ctx := context.Background()

	payload := `{
		"conversation_id": "cursor-conv-99",
		"hook_event_name": "preToolUse",
		"tool_name": "Task",
		"tool_input": {
			"prompt": "Implement BLI-CURSOR-HOOK-001 with strict TDD.",
			"subagent_type": "PER-COMMUNITY-SOFTWARE-ENGINEER",
			"model": "sonnet"
		},
		"workspace_roots": [` + string(mustJSONBytes(t, proj.Root)) + `]
	}`

	var out bytes.Buffer
	err := runPreSubagentHookWithOpts(
		ctx, sec, proj.FileStorage, proj.Root, "cursor",
		preSubagentHookOpts{templateID: "PROMPT-CURSOR-ACTIVE-001"},
		strings.NewReader(payload), &out,
	)
	require.NoError(t, err)

	var resp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp), "raw output: %s", out.String())
	assert.Equal(t, "allow", resp.Decision)
	assert.Contains(t, resp.AdditionalContext, "BLI-CURSOR-HOOK-001")
	assert.Contains(t, resp.AdditionalContext, "CURSOR_TEMPLATE_SENTINEL: Always verify PreToolUse attribution.")
	require.NotNil(t, resp.UpdatedInput)
	hydratedPrompt, _ := resp.UpdatedInput["prompt"].(string)
	assert.Contains(t, hydratedPrompt, "CURSOR_TEMPLATE_SENTINEL")
	assert.Contains(t, hydratedPrompt, "## Subagent Specific Instructions")
	assert.Contains(t, hydratedPrompt, "Implement BLI-CURSOR-HOOK-001 with strict TDD.")

	// Verify SubagentAttributionRecord was persisted with vendor=cursor and session_id=cursor-conv-99.
	recs, rerr := swarm.ReadSubagentAttributions(proj.Root)
	require.NoError(t, rerr)
	require.NotEmpty(t, recs)
	last := recs[len(recs)-1]
	assert.Equal(t, swarm.UsageVendorCursor, last.Vendor)
	assert.Equal(t, "cursor-conv-99", last.SessionID)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", last.SubagentType)
	assert.NotEmpty(t, last.ContextHash)
	assert.Equal(t, "BLI-CURSOR-HOOK-001", last.KernelObjectID)

	// Non-subagent tools pass through cleanly without updated_input.
	var nonSubOut bytes.Buffer
	err = runPreSubagentHookWithOpts(
		ctx, sec, proj.FileStorage, proj.Root, "cursor",
		preSubagentHookOpts{},
		strings.NewReader(`{"tool_name":"Read","tool_input":{"path":"README.md"}}`), &nonSubOut,
	)
	require.NoError(t, err)
	var nonSubResp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(nonSubOut.Bytes(), &nonSubResp))
	assert.Equal(t, "allow", nonSubResp.Decision)
	assert.Empty(t, nonSubResp.AdditionalContext)
	assert.Nil(t, nonSubResp.UpdatedInput)
}

func TestPreSubagentHook_FailClosedTemplateAndTokenOverflowAcrossVendors(t *testing.T) {
	proj, sec := seedCursorHookTestProject(t)
	ctx := context.Background()

	t.Run("cursor_missing_and_archived_template_deny", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			opts preSubagentHookOpts
			want string
		}{
			{"missing", preSubagentHookOpts{templateID: "PROMPT-NOPE-404"}, "not found"},
			{"archived", preSubagentHookOpts{templateID: "PROMPT-CURSOR-ARCHIVED-001"}, "not active"},
			{"token_overflow", preSubagentHookOpts{templateID: "PROMPT-CURSOR-ACTIVE-001", maxTokens: 5}, "token budget overflow"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var out bytes.Buffer
				in := `{"tool_name":"Subagent","tool_input":{"prompt":"Work on BLI-CURSOR-HOOK-001"}}`
				err := runPreSubagentHookWithOpts(ctx, sec, proj.FileStorage, proj.Root, "cursor", tc.opts, strings.NewReader(in), &out)
				require.NoError(t, err)
				var resp cursorPreToolUseOutput
				require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
				assert.Equal(t, "deny", resp.Decision)
				assert.Contains(t, resp.Reason, tc.want)
			})
		}
	})

	t.Run("claude_code_missing_template_denies_fail_closed", func(t *testing.T) {
		var out bytes.Buffer
		in := `{"tool_name":"Agent","tool_input":{"prompt":"Work on BLI-CURSOR-HOOK-001"}}`
		err := runPreSubagentHookWithOpts(ctx, sec, proj.FileStorage, proj.Root, "claude_code", preSubagentHookOpts{templateID: "PROMPT-MISSING-CC"}, strings.NewReader(in), &out)
		require.NoError(t, err)
		var resp claudeCodePreEditDenyOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		assert.Equal(t, "deny", resp.HookSpecificOutput.PermissionDecision)
		assert.Contains(t, resp.HookSpecificOutput.PermissionDecisionReason, "not found")
	})

	t.Run("antigravity_archived_template_denies_fail_closed", func(t *testing.T) {
		var out bytes.Buffer
		in := `{"toolCall":{"name":"invoke_subagent","args":{"Prompt":"Work on BLI-CURSOR-HOOK-001","Role":"Software Engineer"}}}`
		err := runPreSubagentHookWithOpts(ctx, sec, proj.FileStorage, proj.Root, "antigravity", preSubagentHookOpts{templateID: "PROMPT-CURSOR-ARCHIVED-001"}, strings.NewReader(in), &out)
		require.NoError(t, err)
		var resp antigravityHookOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		assert.Equal(t, "deny", resp.Decision)
		assert.Contains(t, resp.Reason, "not active")
	})

	t.Run("cursor_nil_storage_with_template_fails_closed", func(t *testing.T) {
		var out bytes.Buffer
		err := runPreSubagentHookWithOpts(ctx, sec, nil, proj.Root, "cursor", preSubagentHookOpts{templateID: "PROMPT-CURSOR-ACTIVE-001"}, strings.NewReader(`{}`), &out)
		require.NoError(t, err)
		var resp cursorPreToolUseOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
		assert.Equal(t, "deny", resp.Decision)
		assert.Contains(t, resp.Reason, "storage unavailable")
	})
}

func TestCursorPreSubagentHookExplain_IncludesTemplateAttribution(t *testing.T) {
	proj, sec := seedCursorHookTestProject(t)
	ctx := context.Background()

	var out bytes.Buffer
	in := `{"tool_name":"Task","tool_input":{"prompt":"Work on BLI-CURSOR-HOOK-001","subagent_type":"PER-COMMUNITY-SOFTWARE-ENGINEER"}}`
	err := runPreSubagentHookExplainWithOpts(
		ctx, sec, proj.FileStorage, proj.Root, "cursor",
		preSubagentHookOpts{templateID: "PROMPT-CURSOR-ACTIVE-001"},
		strings.NewReader(in), &out,
	)
	require.NoError(t, err)

	var explain preSubagentExplainOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &explain))
	assert.Equal(t, "cursor", explain.Vendor)
	assert.NotEmpty(t, explain.ContextHash)
	var foundTpl bool
	for _, b := range explain.Blocks {
		if b.ID == "prompt_template" && b.Included && strings.Contains(b.Source, "PROMPT-CURSOR-ACTIVE-001") {
			foundTpl = true
		}
	}
	assert.True(t, foundTpl, "expected prompt_template block in explain output")
}

func TestCursorPreEditHook_DeniesProtectedAndAllowsNormal(t *testing.T) {
	proj, _ := seedCursorHookTestProject(t)

	// 1. StrReplace targeting .zqk/process/ must be denied with Cursor JSON decision=deny.
	var denyOut bytes.Buffer
	denyIn := `{"conversation_id":"c1","tool_name":"StrReplace","tool_input":{"file_path":".zqk/process/backlog_items/BLI-1.yaml"},"workspace_roots":[` + string(mustJSONBytes(t, proj.Root)) + `]}`
	require.NoError(t, runPreEditHookWithDeps(proj.Root, "cursor", strings.NewReader(denyIn), &denyOut))
	var denyResp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(denyOut.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.Decision)
	assert.Contains(t, denyResp.Reason, "prohibited")

	// 2. Write targeting normal Go source file must be allowed with Cursor JSON decision=allow.
	var allowOut bytes.Buffer
	allowIn := `{"conversation_id":"c1","tool_name":"Write","tool_input":{"file_path":"pkg/foo/bar.go"},"workspace_roots":[` + string(mustJSONBytes(t, proj.Root)) + `]}`
	require.NoError(t, runPreEditHookWithDeps(proj.Root, "cursor", strings.NewReader(allowIn), &allowOut))
	var allowResp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(allowOut.Bytes(), &allowResp))
	assert.Equal(t, "allow", allowResp.Decision)
}

func TestCursorPreCommandHook_DeniesProtectedShellWriteAndAllowsSafe(t *testing.T) {
	proj, _ := seedCursorHookTestProject(t)
	ctx := context.Background()

	// 1. Shell write into .zqk/process/ denies with Cursor JSON + exit code 2.
	var denyOut, denyErr bytes.Buffer
	denyIn := `{"tool_name":"Shell","tool_input":{"command":"echo hack > .zqk/process/backlog_items/BLI-1.yaml"},"workspace_roots":[` + string(mustJSONBytes(t, proj.Root)) + `]}`
	err := runCursorPreCommandHookWithOpts(ctx, proj.Root, 0, false, strings.NewReader(denyIn), &denyOut, &denyErr, nil)
	require.Error(t, err)
	var denyResp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(denyOut.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.Decision)
	assert.Contains(t, denyResp.Reason, "prohibited")

	// 2. Safe read-only command returns decision=allow and nil error.
	var allowOut, allowErr bytes.Buffer
	allowIn := `{"tool_name":"Shell","tool_input":{"command":"zqk grep -f compact foo"},"workspace_roots":[` + string(mustJSONBytes(t, proj.Root)) + `]}`
	err = runCursorPreCommandHookWithOpts(ctx, proj.Root, 0, false, strings.NewReader(allowIn), &allowOut, &allowErr, nil)
	require.NoError(t, err)
	var allowResp cursorPreToolUseOutput
	require.NoError(t, json.Unmarshal(allowOut.Bytes(), &allowResp))
	assert.Equal(t, "allow", allowResp.Decision)
}

func TestAssemblePreparedContext_TemplateAndFailClosedGuard(t *testing.T) {
	proj, sec := seedCursorHookTestProject(t)
	ctx := context.Background()

	prepared, err := AssemblePreparedContext(ctx, sec, proj.FileStorage, PreparedContextInput{
		TaskID:      "BLI-CURSOR-HOOK-001",
		ProjectRoot: proj.Root,
		Host:        agentprompt.HostCursor,
		TemplateID:  "PROMPT-CURSOR-ACTIVE-001",
	})
	require.NoError(t, err)
	assert.Equal(t, "PROMPT-CURSOR-ACTIVE-001", prepared.TemplateID)
	assert.Equal(t, agentprompt.HostCursor, prepared.Host)
	assert.Contains(t, prepared.Prompt, "CURSOR_TEMPLATE_SENTINEL")

	// Missing template fails closed.
	_, err = AssemblePreparedContext(ctx, sec, proj.FileStorage, PreparedContextInput{
		TaskID:      "BLI-CURSOR-HOOK-001",
		ProjectRoot: proj.Root,
		Host:        agentprompt.HostCursor,
		TemplateID:  "PROMPT-DOES-NOT-EXIST",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// Token budget overflow fails closed.
	_, err = AssemblePreparedContext(ctx, sec, proj.FileStorage, PreparedContextInput{
		TaskID:      "BLI-CURSOR-HOOK-001",
		ProjectRoot: proj.Root,
		Host:        agentprompt.HostCursor,
		TemplateID:  "PROMPT-CURSOR-ACTIVE-001",
		MaxTokens:   5,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token budget overflow")
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
