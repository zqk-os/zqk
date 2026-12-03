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
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPreSubagentHook_EnrichesSubagentPrompt(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed a backlog item
	bli := map[string]any{
		objects.FieldKeyID:            "BLI-HOOK-TEST-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Implement High Throughput Worker",
		objects.FieldKeyDescription:   "Scale up worker throughput using off-host execution",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, bli))

	// Build mock Antigravity hook input
	hookInput := antigravityHookInput{
		ConversationID: "conv-123",
		WorkspacePaths: []string{root},
	}
	hookInput.ToolCall.Name = "invoke_subagent"
	hookInput.ToolCall.Args = map[string]any{
		"Subagents": []any{
			map[string]any{
				"TypeName": "self",
				"Role":     "Worker",
				"Prompt":   "Work on BLI-HOOK-TEST-001",
			},
		},
	}

	inputBytes, err := json.Marshal(hookInput)
	if err != nil {
		t.Fatalf("failed to marshal input: %v", err)
	}

	inReader := bytes.NewReader(inputBytes)
	var outBuf bytes.Buffer

	err = runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", inReader, &outBuf)
	if err != nil {
		t.Fatalf("hook returned error: %v", err)
	}

	var hookOut antigravityHookOutput
	if err := json.Unmarshal(outBuf.Bytes(), &hookOut); err != nil {
		t.Fatalf("failed to unmarshal hook output: %v, raw: %s", err, outBuf.String())
	}

	if hookOut.Decision != "allow" {
		t.Fatalf("expected decision allow, got %s", hookOut.Decision)
	}

	subagentsAny, ok := hookOut.Overwrite["Subagents"]
	if !ok {
		t.Fatal("expected Subagents in overwrite")
	}

	subagentsSlice, ok := subagentsAny.([]any)
	if !ok || len(subagentsSlice) == 0 {
		t.Fatalf("invalid Subagents structure: %v", subagentsAny)
	}

	firstSub, ok := subagentsSlice[0].(map[string]any)
	if !ok {
		t.Fatalf("invalid first subagent: %v", subagentsSlice[0])
	}

	enrichedPrompt, _ := firstSub["Prompt"].(string)
	if !strings.Contains(enrichedPrompt, "BLI-HOOK-TEST-001") {
		t.Fatalf("expected enriched prompt to contain task context, got: %s", enrichedPrompt)
	}
	if !strings.Contains(enrichedPrompt, "Standing mandates") && !strings.Contains(enrichedPrompt, "Orchestration Context") {
		t.Fatalf("expected enriched prompt to contain standing mandates, got: %s", enrichedPrompt)
	}
}

func TestPreSubagentHook_EdgeCases(t *testing.T) {
	var out bytes.Buffer

	// 1. Nil storage
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, nil, "/tmp", "antigravity", bytes.NewReader(nil), &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)

	// 2. Empty input
	out.Reset()
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, newMockHelperStore(), "/tmp", "antigravity", bytes.NewReader([]byte("")), &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)

	// 3. Corrupt JSON
	out.Reset()
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, newMockHelperStore(), "/tmp", "antigravity", bytes.NewReader([]byte("{corrupt")), &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)

	// 4. Non-matching tool call name
	out.Reset()
	inputOtherTool := []byte(`{"tool_call":{"name":"read_file"}}`)
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, newMockHelperStore(), "/tmp", "antigravity", bytes.NewReader(inputOtherTool), &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)

	// 5. Missing Subagents arg
	out.Reset()
	inputNoSubagents := []byte(`{"tool_call":{"name":"invoke_subagent","args":{}}}`)
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, newMockHelperStore(), "/tmp", "antigravity", bytes.NewReader(inputNoSubagents), &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)

	// 6. Nil input reader
	out.Reset()
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), nil, newMockHelperStore(), "/tmp", "antigravity", nil, &out))
	assert.Contains(t, out.String(), `"decision": "allow"`)
}

func TestPreSubagentHook_AntigravityDirectPrompt(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_direct",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	bli := map[string]any{
		objects.FieldKeyID:            "BLI-HOOK-TEST-002",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Support Native Antigravity Subagent Hooks",
		objects.FieldKeyDescription:   "Direct prompt enrichment for invoke_subagent",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, bli))

	hookInput := antigravityHookInput{
		ConversationID: "conv-456",
		WorkspacePaths: []string{root},
	}
	hookInput.ToolCall.Name = "invoke_subagent"
	hookInput.ToolCall.Args = map[string]any{
		"TypeName": "self",
		"Role":     "Worker",
		"Prompt":   "Execute work on BLI-HOOK-TEST-002",
	}

	inputBytes, err := json.Marshal(hookInput)
	require.NoError(t, err)

	var outBuf bytes.Buffer
	err = runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", bytes.NewReader(inputBytes), &outBuf)
	require.NoError(t, err)

	var hookOut antigravityHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
	assert.Equal(t, "allow", hookOut.Decision)
	require.NotNil(t, hookOut.Overwrite)

	enrichedPrompt, ok := hookOut.Overwrite["Prompt"].(string)
	require.True(t, ok, "expected Overwrite.Prompt string")
	assert.Contains(t, enrichedPrompt, "BLI-HOOK-TEST-002")
	assert.Contains(t, enrichedPrompt, "Subagent Specific Instructions")
}

func TestPreSubagentHook_AntigravityDirectPrompt_AlreadyHydrated(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_hydrated",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	hookInput := antigravityHookInput{
		ConversationID: "conv-789",
		WorkspacePaths: []string{root},
	}
	hookInput.ToolCall.Name = "invoke_subagent"
	hookInput.ToolCall.Args = map[string]any{
		"TypeName": "self",
		"Role":     "Worker",
		"Prompt":   "# Orchestration Context\nAlready fully hydrated\n",
	}

	inputBytes, err := json.Marshal(hookInput)
	require.NoError(t, err)

	var outBuf bytes.Buffer
	err = runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", bytes.NewReader(inputBytes), &outBuf)
	require.NoError(t, err)

	var hookOut antigravityHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
	assert.Equal(t, "allow", hookOut.Decision)
	assert.Nil(t, hookOut.Overwrite)
}

func TestPreSubagentHook_ClaudeCode_HydratesAgentPrompt(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_claude_code",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	bli := map[string]any{
		objects.FieldKeyID:            "BLI-HOOK-CC-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Claude Code PreToolUse Hydration",
		objects.FieldKeyDescription:   "Hydrate Agent tool prompts with kernel context",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, bli))

	// Recorded Claude Code PreToolUse payload
	payload := `{
		"session_id": "sess-cc-001",
		"hook_event_name": "PreToolUse",
		"tool_name": "Agent",
		"tool_input": {
			"description": "Investigate hook hydration",
			"prompt": "Implement BLI-HOOK-CC-001",
			"subagent_type": "general-purpose",
			"run_in_background": true
		},
		"cwd": "` + strings.ReplaceAll(root, `\`, `\\`) + `"
	}`

	var outBuf bytes.Buffer
	err := runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, " Claude_Code ", bytes.NewReader([]byte(payload)), &outBuf)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw), "raw output: %s", outBuf.String())

	// Must NOT emit Antigravity decision or Claude Code permissionDecision
	_, hasDecision := raw["decision"]
	assert.False(t, hasDecision, "claude_code hook must not emit Antigravity decision key")

	hso, ok := raw["hookSpecificOutput"].(map[string]any)
	require.True(t, ok, "expected hookSpecificOutput object, got: %s", outBuf.String())
	assert.Equal(t, "PreToolUse", hso["hookEventName"])
	_, hasPermDecision := hso["permissionDecision"]
	assert.False(t, hasPermDecision, "claude_code hook must not emit permissionDecision")

	updatedInput, ok := hso["updatedInput"].(map[string]any)
	require.True(t, ok, "expected updatedInput object")
	assert.Equal(t, "Investigate hook hydration", updatedInput["description"])
	assert.Equal(t, "general-purpose", updatedInput["subagent_type"])
	assert.Equal(t, true, updatedInput["run_in_background"])

	enrichedPrompt, ok := updatedInput["prompt"].(string)
	require.True(t, ok, "expected updatedInput.prompt string")
	assert.Contains(t, enrichedPrompt, "BLI-HOOK-CC-001")
	assert.Contains(t, enrichedPrompt, "Subagent Specific Instructions")
	assert.Contains(t, enrichedPrompt, "Implement BLI-HOOK-CC-001")
}

func TestPreSubagentHook_ClaudeCode_NoOpExitsEmpty(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_claude_code_noop",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	cases := []struct {
		name  string
		store bool
		input string
	}{
		{
			name:  "non-Agent tool",
			store: true,
			input: `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`,
		},
		{
			name:  "already hydrated prompt",
			store: true,
			input: `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"description":"d","prompt":"# Orchestration Context\nalready hydrated","subagent_type":"general-purpose"}}`,
		},
		{
			name:  "missing prompt",
			store: true,
			input: `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"description":"d"}}`,
		},
		{
			name:  "empty prompt",
			store: true,
			input: `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"prompt":"   "}}`,
		},
		{
			name:  "empty input",
			store: true,
			input: "",
		},
		{
			name:  "invalid json",
			store: true,
			input: "{corrupt",
		},
		{
			name:  "nil storage",
			store: false,
			input: `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"prompt":"Work on BLI-1"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			var sp storage.ObjectStorageProvider
			if tc.store {
				sp = fs
			}
			err := runPreSubagentHookWithDeps(context.Background(), secCtx, sp, root, "claude_code", bytes.NewReader([]byte(tc.input)), &out)
			require.NoError(t, err)
			assert.Empty(t, out.String(), "claude_code no-op must exit 0 with empty stdout")
		})
	}
}
