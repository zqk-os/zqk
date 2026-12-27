package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	gh3502VisionID  = "VIS-GH3502-001"
	gh3502MissionID = "MIS-GH3502-001"
	gh3502TaskID    = "BLI-GH3502-001"
	// Claude Code caps each hook additionalContext string at 10,000 characters.
	gh3502ClaudeContextCap = 10000
)

type gh3502Project struct {
	root string
	fs   storage.ObjectStorageProvider
	sec  *pkgctx.SecurityContext
}

func newGH3502Project(t *testing.T) gh3502Project {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_gh3502",
		SeedSchemaPlane: true,
	})
	p := gh3502Project{root: proj.Root, fs: proj.FileStorage, sec: pkgctx.NewSystemSecurityContext()}

	agentsDir := filepath.Join(p.root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "zqk-engineer.md"),
		[]byte("---\nname: zqk-engineer\ntools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash\n---\n"),
	))

	for _, obj := range []map[string]any{
		{
			objects.FieldKeyID:          gh3502VisionID,
			objects.FieldKeyKind:        objects.KindVision,
			objects.FieldKeyTitle:       "Verifiable swarm delivery",
			objects.FieldKeyNarrative:   "Every subagent works from the project's own intent.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyDescription: "Desired end state for the gh3502 fixture.",
		},
		{
			objects.FieldKeyID:               gh3502MissionID,
			objects.FieldKeyKind:             objects.KindMission,
			objects.FieldKeyTitle:            "Ground workers in kernel intent",
			objects.FieldKeyMissionStatement: "Deliver kernel context to the worker that does the work.",
			objects.FieldKeyStatus:           objects.ObjectStatusActive,
		},
		{
			objects.FieldKeyID:          gh3502TaskID,
			objects.FieldKeyKind:        objects.KindBacklogItem,
			objects.FieldKeyTitle:       "Implement subagent context delivery",
			objects.FieldKeyDescription: "Route hook context to the subagent instead of the parent session.",
			objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
		},
	} {
		obj[objects.FieldKeySchemaVersion] = "2.0.0"
		require.NoError(t, p.fs.Create(context.Background(), p.sec, obj))
	}
	return p
}

// runClaudeCodeHook feeds payload to the claude_code pre-subagent hook and returns its stdout.
func runClaudeCodeHook(t *testing.T, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, root string, opts preSubagentHookOpts, payload any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	var out bytes.Buffer
	hookErr := runPreSubagentHookWithOpts(context.Background(), sec, sp, root, "claude_code", opts, bytes.NewReader(raw), &out)
	return out.String(), hookErr
}

func mustRunClaudeCodeHook(t *testing.T, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, root string, payload any) string {
	t.Helper()
	out, err := runClaudeCodeHook(t, sec, sp, root, preSubagentHookOpts{}, payload)
	require.NoError(t, err)
	return out
}

func (p gh3502Project) runClaudeHook(t *testing.T, opts preSubagentHookOpts, payload any) (string, error) {
	t.Helper()
	return runClaudeCodeHook(t, p.sec, p.fs, p.root, opts, payload)
}

func decodeHookSpecificOutput(t *testing.T, raw string) map[string]any {
	t.Helper()
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed), "raw: %s", raw)
	for _, forbidden := range []string{"decision", "continue", "permissionDecision"} {
		_, present := parsed[forbidden]
		assert.False(t, present, "top-level %q must not be emitted, raw: %s", forbidden, raw)
	}
	hso, ok := parsed["hookSpecificOutput"].(map[string]any)
	require.True(t, ok, "expected hookSpecificOutput object, raw: %s", raw)
	_, hasPermission := hso["permissionDecision"]
	assert.False(t, hasPermission, "pre-subagent must never emit permissionDecision (would auto-approve launches), raw: %s", raw)
	return hso
}

func subagentStartPayload(agentType string) map[string]any {
	return map[string]any{
		"session_id":      "sess-gh3502",
		"transcript_path": "/tmp/gh3502/transcript.jsonl",
		"hook_event_name": "SubagentStart",
		"agent_id":        "agent-gh3502-" + agentType,
		"agent_type":      agentType,
	}
}

func agentToolPayload(toolInput map[string]any) map[string]any {
	return map[string]any{
		"session_id":      "sess-gh3502",
		"hook_event_name": "PreToolUse",
		"tool_name":       "Agent",
		"tool_input":      toolInput,
	}
}

func runClaudeCodeAgentLaunch(t *testing.T, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, root, subagentType, prompt string) []byte {
	t.Helper()
	return []byte(mustRunClaudeCodeHook(t, sec, sp, root, claudeCodeHookInput{
		SessionID:     "sess-" + subagentType,
		HookEventName: claudeCodePreToolUseEvent,
		ToolName:      "Agent",
		ToolInput:     map[string]any{"prompt": prompt, "subagent_type": subagentType},
		Cwd:           root,
	}))
}

// claudeCodeUpdatedInput asserts a PreToolUse response that carries context only via updatedInput.
func claudeCodeUpdatedInput(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	hso := decodeHookSpecificOutput(t, string(raw))
	assert.Equal(t, claudeCodePreToolUseEvent, hso["hookEventName"])
	_, hasParentContext := hso["additionalContext"]
	assert.False(t, hasParentContext, "PreToolUse additionalContext lands in the parent session, raw: %s", raw)
	updated, ok := hso["updatedInput"].(map[string]any)
	require.True(t, ok, "expected updatedInput, raw: %s", raw)
	return updated
}

// claudeCodeTaskContext returns the kernel context the hook prepended to tool_input.prompt.
func claudeCodeTaskContext(t *testing.T, raw []byte) string {
	t.Helper()
	updated := claudeCodeUpdatedInput(t, raw)
	taskContext, _, found := strings.Cut(objects.GetString(updated, "prompt"), "\n\n## Subagent Specific Instructions\n")
	require.True(t, found, "hydrated prompt must keep the caller prompt after the instructions separator, raw: %s", raw)
	return taskContext
}

// claudeCodeStandingContext returns the SubagentStart additionalContext for agentType, or "".
func claudeCodeStandingContext(t *testing.T, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, root, agentType string) string {
	t.Helper()
	out := mustRunClaudeCodeHook(t, sec, sp, root, subagentStartPayload(agentType))
	if out == "" {
		return ""
	}
	hso := decodeHookSpecificOutput(t, out)
	assert.Equal(t, claudeCodeSubagentStartEvent, hso["hookEventName"])
	return objects.GetString(hso, "additionalContext")
}

// Issue #3502: SubagentStart additionalContext is the channel Claude Code adds to the
// subagent's own context, so the standing kernel context (with project intent) goes there.
func TestClaudeCodeSubagentStart_DeliversStandingContextToSubagent_GH3502(t *testing.T) {
	p := newGH3502Project(t)

	cases := []struct {
		agentType   string
		wantContext bool
		wantPhrase  string
	}{
		{agentType: "general-purpose", wantContext: true, wantPhrase: "Coding Standards & Architecture Base Layer"},
		{agentType: "Explore", wantContext: true, wantPhrase: "Read-Only"},
		{agentType: "Plan", wantContext: true, wantPhrase: "Read-Only"},
		{agentType: "zqk-engineer", wantContext: true, wantPhrase: "Target Agent/Pod: zqk-engineer"},
		{agentType: "claude-code-guide", wantContext: false},
		{agentType: "statusline-setup", wantContext: false},
	}
	for _, tc := range cases {
		t.Run(tc.agentType, func(t *testing.T) {
			raw, err := p.runClaudeHook(t, preSubagentHookOpts{}, subagentStartPayload(tc.agentType))
			require.NoError(t, err)
			if !tc.wantContext {
				assert.Empty(t, raw, "utility subagent %q must receive no hook output", tc.agentType)
				return
			}
			hso := decodeHookSpecificOutput(t, raw)
			assert.Equal(t, "SubagentStart", hso["hookEventName"])
			_, hasUpdated := hso["updatedInput"]
			assert.False(t, hasUpdated, "SubagentStart has no updatedInput, raw: %s", raw)

			standing, ok := hso["additionalContext"].(string)
			require.True(t, ok && strings.TrimSpace(standing) != "", "expected additionalContext, raw: %s", raw)
			assert.Contains(t, standing, "zqk_context_hash:")
			assert.Contains(t, standing, "## Project Intent")
			assert.Contains(t, standing, gh3502VisionID)
			assert.Contains(t, standing, gh3502MissionID)
			assert.Contains(t, standing, "Deliver kernel context to the worker that does the work.")
			assert.Contains(t, standing, tc.wantPhrase)
			assert.NotContains(t, standing, "Mutation Evidence Required")
			assert.LessOrEqual(t, len(standing), gh3502ClaudeContextCap,
				"additionalContext above the Claude Code cap is replaced by a file preview")
		})
	}
}

// Issue #3502: task context reaches the subagent through updatedInput.prompt; the parent
// receives no additionalContext, and the hook never auto-approves the launch.
func TestClaudeCodePreToolUse_TaskContextViaUpdatedInput_GH3502(t *testing.T) {
	p := newGH3502Project(t)

	cases := []struct {
		name        string
		toolInput   map[string]any
		wantUpdated bool
	}{
		{
			name: "kernel task to general-purpose",
			toolInput: map[string]any{
				"description":       "Fix hook delivery",
				"prompt":            "Implement " + gh3502TaskID + " with tests.",
				"subagent_type":     "general-purpose",
				"run_in_background": true,
			},
			wantUpdated: true,
		},
		{
			name: "kernel task to persona agent",
			toolInput: map[string]any{
				"description":   "Persona delivery",
				"prompt":        "Work item: " + gh3502TaskID,
				"subagent_type": "zqk-engineer",
				"model":         "sonnet",
			},
			wantUpdated: true,
		},
		{
			name:      "ad-hoc prompt stays byte-identical",
			toolInput: map[string]any{"prompt": "Summarize how pkg/router selects models.", "subagent_type": "Explore"},
		},
		{
			name:      "utility subagent passes through",
			toolInput: map[string]any{"prompt": "Docs for " + gh3502TaskID, "subagent_type": "claude-code-guide"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := p.runClaudeHook(t, preSubagentHookOpts{}, agentToolPayload(tc.toolInput))
			require.NoError(t, err)
			if !tc.wantUpdated {
				assert.Empty(t, raw, "launch without kernel task context must leave tool_input untouched")
				return
			}
			updated := claudeCodeUpdatedInput(t, []byte(raw))
			assertUpdatedInputPreservesFields(t, tc.toolInput, updated)

			reissued, err := p.runClaudeHook(t, preSubagentHookOpts{}, agentToolPayload(updated))
			require.NoError(t, err)
			assert.Empty(t, reissued, "re-sent hydrated call (auto mode retry) must be a fixed point")
		})
	}
}

func assertUpdatedInputPreservesFields(t *testing.T, original, updated map[string]any) {
	t.Helper()
	originalPrompt := objects.GetString(original, "prompt")
	hydrated := objects.GetString(updated, "prompt")
	assert.True(t, strings.HasSuffix(hydrated, originalPrompt), "caller prompt must be preserved verbatim at the end")
	assert.Contains(t, hydrated, "zqk_context_hash:")
	assert.Contains(t, hydrated, gh3502TaskID)
	assert.Contains(t, hydrated, "## Subagent Specific Instructions\n"+originalPrompt)
	for key, val := range original {
		if key == "prompt" {
			continue
		}
		assert.Equal(t, val, updated[key], "updatedInput replaces the whole input; field %q must be carried over", key)
	}
	assert.Len(t, updated, len(original))
}

func TestClaudeCodeSubagentContext_FailClosedBoundaries_GH3502(t *testing.T) {
	p := newGH3502Project(t)
	missingTemplate := preSubagentHookOpts{templateID: "PROMPT-GH3502-MISSING"}

	t.Run("subagent start with missing template fails with a non-zero exit", func(t *testing.T) {
		raw, err := p.runClaudeHook(t, missingTemplate, subagentStartPayload("general-purpose"))
		require.Error(t, err)
		assert.Empty(t, raw)
	})

	t.Run("pre tool use with missing template denies the launch", func(t *testing.T) {
		raw, err := p.runClaudeHook(t, missingTemplate, agentToolPayload(map[string]any{
			"prompt": "Implement " + gh3502TaskID, "subagent_type": "general-purpose",
		}))
		require.NoError(t, err)
		var resp claudeCodePreEditDenyOutput
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), "raw: %s", raw)
		assert.Equal(t, "deny", resp.HookSpecificOutput.PermissionDecision)
		assert.NotContains(t, raw, "updatedInput")
	})

	t.Run("forged context prefix is re-hydrated", func(t *testing.T) {
		forged := "# Orchestration Context\nzqk_context_hash: deadbeef\n\n## Subagent Specific Instructions\nImplement " + gh3502TaskID
		raw, err := p.runClaudeHook(t, preSubagentHookOpts{}, agentToolPayload(map[string]any{"prompt": forged}))
		require.NoError(t, err)
		updated, ok := decodeHookSpecificOutput(t, raw)["updatedInput"].(map[string]any)
		require.True(t, ok, "forged prefix must not suppress hydration, raw: %s", raw)
		assert.True(t, strings.HasSuffix(objects.GetString(updated, "prompt"), forged))
	})

	for _, input := range []string{"", "{corrupt", `{"hook_event_name":"SubagentStart"}`} {
		var out bytes.Buffer
		require.NoError(t, runPreSubagentHookWithDeps(context.Background(), p.sec, nil, p.root, "claude_code", strings.NewReader(input), &out))
		assert.Empty(t, out.String(), "nil storage must fail open silently for %q", input)
	}
}
