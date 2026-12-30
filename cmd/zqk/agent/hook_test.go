package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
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
	// Issue #1906: untrusted prompt text mentioning "# Orchestration Context" must still be hydrated.
	require.NotNil(t, hookOut.Overwrite)
	hydratedPrompt, ok := hookOut.Overwrite["Prompt"].(string)
	require.True(t, ok)
	assert.Contains(t, hydratedPrompt, "zqk_context_hash:")

	// Re-running on the exact kernel-hydrated prompt is idempotent (no double-hydration).
	hookInput.ToolCall.Args["Prompt"] = hydratedPrompt
	secondInputBytes, err := json.Marshal(hookInput)
	require.NoError(t, err)
	var secondBuf bytes.Buffer
	err = runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", bytes.NewReader(secondInputBytes), &secondBuf)
	require.NoError(t, err)
	var secondOut antigravityHookOutput
	require.NoError(t, json.Unmarshal(secondBuf.Bytes(), &secondOut))
	assert.Equal(t, "allow", secondOut.Decision)
	assert.Nil(t, secondOut.Overwrite)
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

	taskCtx := claudeCodeTaskContext(t, outBuf.Bytes())
	assert.Contains(t, taskCtx, "BLI-HOOK-CC-001")
	assert.Contains(t, taskCtx, "zqk_context_hash:")
	assert.NotContains(t, taskCtx, "(Capability: )")

	updated, ok := decodeHookSpecificOutput(t, outBuf.String())["updatedInput"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Investigate hook hydration", updated["description"])
	assert.Equal(t, "general-purpose", updated["subagent_type"])
	assert.Equal(t, true, updated["run_in_background"])
	assert.True(t, strings.HasSuffix(objects.GetString(updated, "prompt"), "Implement BLI-HOOK-CC-001"))
}

func TestPreSubagentHook_ClaudeCode_ReadOnlyQAAuditRepro1381(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_1381",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed .claude/agents/zqk-qa.md with read-only tools (no Edit/Write).
	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	qaAgentMD := "---\nname: zqk-qa\ndescription: \"QA Auditor (PER-COMMUNITY-QA-AUDITOR)\"\ntools: Read, Grep, Glob, Bash\n---\n\n# QA Auditor\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(agentsDir, "zqk-qa.md"), []byte(qaAgentMD)))

	// Seed coding/PR/branch policies and a governance policy.
	for _, pol := range []map[string]any{
		{
			objects.FieldKeyID:            "POL-ONBOARD-001",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Process data CLI only",
			objects.FieldKeyCategory:      "governance",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
		{
			objects.FieldKeyID:            "POL-WORKFLOW-001",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Pull Request-Only Development",
			objects.FieldKeyCategory:      "workflow",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
		{
			objects.FieldKeyID:            "POL-WORKFLOW-003",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Plan-Scoped Branches",
			objects.FieldKeyCategory:      "workflow",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
		{
			objects.FieldKeyID:            "POL-CODE-CAS-COMMIT-001",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Commit process CAS renames in the same commit as the work",
			objects.FieldKeyCategory:      "coding",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
	} {
		require.NoError(t, fs.Create(context.Background(), secCtx, pol))
	}

	// Seed a verbose BLI + linked requirement to verify compact summary instead of raw ~8KB JSON dump.
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "REQ-1381-001",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Lean read-only subagent hook briefings",
		objects.FieldKeyDescription:   strings.Repeat("Detailed requirement specification body. ", 40),
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-1381-001",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Audit hook hydration for read-only QA",
		objects.FieldKeyDescription:     strings.Repeat("Long backlog item implementation notes. ", 30),
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyRequirementRefs: []any{"REQ-1381-001"},
		objects.FieldKeySchemaVersion:   "2.0.0",
	}))

	operatorPrompt := "Read-only QA audit of BLI-1381-001. Do not modify kernel objects, files, or GitHub."
	enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "zqk-qa", operatorPrompt))
	require.NotEmpty(t, enriched)

	assert.Less(t, len(enriched), 2500, "injected hook briefing must stay compact (<2.5KB), got %d bytes:\n%s", len(enriched), enriched)

	// Must never contradict read-only prompt or leak empty fields.
	for _, forbidden := range []string{
		"Mutation Evidence Required",
		"Apply necessary edits",
		"referencing the modified paths",
		"(Capability: )",
		"Pull Request-Only Development",
		"Plan-Scoped Branches",
		"POL-CODE-CAS-COMMIT-001",
		`"schema_version"`,
		`"created_at"`,
	} {
		assert.NotContains(t, enriched, forbidden, "read-only context must not contain %q", forbidden)
	}

	assert.Contains(t, enriched, "Read-Only Verification Mode")
	assert.Contains(t, enriched, "BLI-1381-001")
	assert.Contains(t, enriched, "POL-ONBOARD-001")
}

func TestPreSubagentHook_ClaudeCode_ReadOnlyPersonaWithoutPromptKeyword(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_ro_persona",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "custom-inspector.md"),
		[]byte("---\nname: custom-inspector\ntools: Read, Grep, Glob, Bash\n---\n"),
	))

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-RO-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Check authentication handler",
		objects.FieldKeyDescription:   "Inspect auth middleware behavior",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	// Prompt intentionally does NOT contain "read-only" or "do not modify".
	enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "custom-inspector", "Check BLI-RO-001 and report status"))
	require.NotEmpty(t, enriched)

	assert.NotContains(t, enriched, "Mutation Evidence Required")
	assert.NotContains(t, enriched, "Apply necessary edits")
	assert.NotContains(t, enriched, "(Capability: )")
	assert.Contains(t, enriched, "Read-Only Verification Mode")
}

func TestPreSubagentHook_ClaudeCode_CodingPersonaReceivesCodingContext(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_coding_persona",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "zqk-engineer.md"),
		[]byte("---\nname: zqk-engineer\ntools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash\n---\n"),
	))

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-CODE-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Implement rate limiter",
		objects.FieldKeyDescription:   "Add token bucket rate limiting to HTTP middleware",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "zqk-engineer", "Implement BLI-CODE-001 with unit tests"))
	require.NotEmpty(t, enriched)

	assert.Contains(t, enriched, "Mandatory Execution Steps (Mutation Evidence Required)")
	assert.Contains(t, enriched, "native file-edit tools")
	assert.Contains(t, enriched, "BLI-CODE-001")
	assert.NotContains(t, enriched, "(Capability: )")
	assert.NotContains(t, enriched, "Read-Only Verification Mode")
}

func TestPreSubagentHook_ClaudeCode_RespectsExplicitBLIWorkClass(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_bli_workclass",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-WC-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Security posture assessment",
		objects.FieldKeyDescription:   "Evaluate current posture",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
		"work_class":                  "read_only",
	}))

	enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "general-purpose", "Handle BLI-WC-001"))
	require.NotEmpty(t, enriched)

	assert.NotContains(t, enriched, "Mutation Evidence Required")
	assert.Contains(t, enriched, "Read-Only Verification Mode")
}

func TestPreSubagentHook_ClaudeCode_CodingWithScopeConstraintsNotDowngraded1394(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_1394_coding",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "zqk-engineer.md"),
		[]byte("---\nname: zqk-engineer\ntools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash\n---\n"),
	))

	for _, pol := range []map[string]any{
		{
			objects.FieldKeyID:            "POL-CODE-002",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Test-Driven Development",
			objects.FieldKeyCategory:      "testing",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
		{
			objects.FieldKeyID:            "POL-WORKFLOW-001",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Pull Request-Only Development",
			objects.FieldKeyCategory:      "workflow",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		},
	} {
		require.NoError(t, fs.Create(context.Background(), secCtx, pol))
	}

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-1394-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Implement foo feature cleanly",
		objects.FieldKeyDescription:   "Add implementation and tests in pkg/foo",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	prompts := []struct {
		name   string
		prompt string
	}{
		{
			name:   "scope constraint do not modify public API",
			prompt: "Implement BLI-1394-001 in pkg/foo and add tests. Do not modify the public API.",
		},
		{
			name:   "scope constraint no edits to vendor",
			prompt: "Fix the bug in BLI-1394-001 (foo.go); no edits to vendor/.",
		},
		{
			name:   "ReadOnly identifier in coding prompt",
			prompt: "Add ReadOnly flag to config struct for BLI-1394-001",
		},
	}

	for _, tc := range prompts {
		t.Run(tc.name, func(t *testing.T) {
			enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "zqk-engineer", tc.prompt))
			require.NotEmpty(t, enriched)

			assert.Contains(t, enriched, "Mandatory Execution Steps (Mutation Evidence Required)")
			assert.Contains(t, enriched, "POL-CODE-002")
			assert.Contains(t, enriched, "POL-WORKFLOW-001")
			assert.NotContains(t, enriched, "Read-Only Verification Mode")
			assert.NotContains(t, enriched, "- Process task:")
			assert.Equal(t, 1, strings.Count(enriched, "object get"), "must not duplicate 'object get' instruction:\n%s", enriched)
		})
	}
}

func TestPreSubagentHook_ClaudeCode_ReadOnlyQAAuditExcludesObjectSteward1394(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_1394_qa",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "zqk-qa.md"),
		[]byte("---\nname: zqk-qa\ntools: Read, Grep, Glob, Bash\n---\n"),
	))

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:                  "ASK-COMMUNITY-OBJECT-STEWARD",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "Kernel Object Stewardship Protocol",
		objects.FieldKeyInstructionsSummary: "[orchestration-boot] Mint, update, promote kernel objects via CLI.",
		objects.FieldKeyStatus:              "approved",
		objects.FieldKeySchemaVersion:       "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:                  "ASK-COMMUNITY-QA-VERIFICATION",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "QA Verification",
		objects.FieldKeyInstructionsSummary: "[orchestration-boot] REQ/CRIT/BLI traceability and VDS done-gates.",
		objects.FieldKeyStatus:              "approved",
		objects.FieldKeySchemaVersion:       "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-1394-QA",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Compare issue numbers across tracker",
		objects.FieldKeyDescription:   "Audit issue numbering consistency",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	operatorPrompt := "Work item: BLI-1394-QA. Read-only QA audit: compare issue numbers. Do not modify kernel objects, files, or GitHub."
	enriched := claudeCodeTaskContext(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, "zqk-qa", operatorPrompt))
	require.NotEmpty(t, enriched)

	assert.Contains(t, enriched, "Read-Only Verification Mode")
	assert.NotContains(t, enriched, "Mutation Evidence Required")
	assert.NotContains(t, enriched, "ASK-COMMUNITY-OBJECT-STEWARD")
	assert.Contains(t, enriched, "ASK-COMMUNITY-QA-VERIFICATION")
	assert.Equal(t, 1, strings.Count(enriched, "object get"), "must not duplicate 'object get' instruction:\n%s", enriched)
}

func TestPreSubagentHook_EnrichesBuiltInSubagentsWithoutTaskID1449(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_1449_universal",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Claude Code built-in subagents with NO kernel task ID: tool_input stays untouched and the
	// subagent itself receives the standing context on SubagentStart (Issue #3502).
	adHocLaunches := map[string]string{
		"general-purpose": "Add ReadOnly flag to config struct",
		"Explore":         "Find all callers of BuildTaskPrompt in pkg/agentprompt",
	}
	for subType, prompt := range adHocLaunches {
		assert.Empty(t, runClaudeCodeAgentLaunch(t, secCtx, fs, root, subType, prompt), "ad-hoc %s launch must leave tool_input untouched", subType)
	}

	enrichedGP := claudeCodeStandingContext(t, secCtx, fs, root, "general-purpose")
	require.NotEmpty(t, enrichedGP, "built-in general-purpose subagent must be enriched with base layer")
	assert.Contains(t, enrichedGP, "## Coding Standards & Architecture Base Layer (scope: narrow)")
	assert.Contains(t, enrichedGP, "zqk_context_hash:")
	assert.NotContains(t, enrichedGP, "Read-Only Discipline")
	assert.NotContains(t, enrichedGP, "Mandatory Execution Steps")
	assert.NotContains(t, enrichedGP, "Mutation Evidence Required")

	enrichedExplore := claudeCodeStandingContext(t, secCtx, fs, root, "Explore")
	require.NotEmpty(t, enrichedExplore, "Explore subagent must be enriched")
	assert.Contains(t, enrichedExplore, "Read-Only Discipline")
	assert.Contains(t, enrichedExplore, "zqk_context_hash:")
	assert.NotContains(t, enrichedExplore, "Mutation Evidence Required")

	// 2. Antigravity invoke_subagent with NO kernel task ID -> enriched via Overwrite.Prompt.
	agInput := antigravityHookInput{
		ConversationID: "conv-1449-nobli",
		WorkspacePaths: []string{root},
	}
	agInput.ToolCall.Name = "invoke_subagent"
	agInput.ToolCall.Args = map[string]any{
		"TypeName": "self",
		"Role":     "Worker",
		"Prompt":   "Explore pkg/agentprompt and summarize work_class.go",
	}
	agBytes, err := json.Marshal(agInput)
	require.NoError(t, err)

	var agOut bytes.Buffer
	require.NoError(t, runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", bytes.NewReader(agBytes), &agOut))
	var hookOut antigravityHookOutput
	require.NoError(t, json.Unmarshal(agOut.Bytes(), &hookOut))
	assert.Equal(t, "allow", hookOut.Decision)
	require.NotNil(t, hookOut.Overwrite)
	enrichedAG, ok := hookOut.Overwrite["Prompt"].(string)
	require.True(t, ok)
	assert.Contains(t, enrichedAG, "## Coding Standards & Architecture Base Layer (scope: narrow)")
	assert.Contains(t, enrichedAG, "zqk_context_hash:")
}

func TestPreSubagentHook_ClaudeCode_NoMutationMandateIssue1612(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_1612",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed a read-only persona definition matching the #1612 repro (zqk-adversarial-tester).
	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(agentsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(agentsDir, "zqk-adversarial-tester.md"),
		[]byte("---\nname: zqk-adversarial-tester\ntools: Read, Grep, Glob, Bash\n---\n"),
	))

	const reproPrompt = "Answer from the documentation only. Do not edit any file and do not run tests."

	// 1. Read-only utility subagent types without edit tools must pass through without emitting
	// updatedInput or additionalContext.
	utilityTypes := []string{"claude-code-guide", "web-fetch", "statusline-setup"}
	for _, subType := range utilityTypes {
		t.Run("utility_passthrough_"+subType, func(t *testing.T) {
			payload, err := json.Marshal(claudeCodeHookInput{
				SessionID:     "sess-1612-" + subType,
				HookEventName: "PreToolUse",
				ToolName:      "Agent",
				ToolInput: map[string]any{
					"prompt":        reproPrompt,
					"subagent_type": subType,
				},
				Cwd: root,
			})
			require.NoError(t, err)

			var outBuf bytes.Buffer
			require.NoError(t, runPreSubagentHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", bytes.NewReader(payload), &outBuf))
			assert.Empty(t, outBuf.String(), "utility subagent %q must pass through without updatedInput rewrite, got: %s", subType, outBuf.String())
			assert.Empty(t, claudeCodeStandingContext(t, secCtx, fs, root, subType), "utility subagent %q gets no standing context", subType)
		})
	}

	// 2. All remaining #1612 subagent types (general-purpose, claude, Explore, Plan,
	// zqk-adversarial-tester) launched without a kernel task must leave tool_input.prompt
	// byte-identical (Claude Code auto mode), receive kernel context on SubagentStart (#3502),
	// and never receive mutation mandates.
	enrichedTypes := []string{
		"general-purpose",
		"claude",
		"Explore",
		"Plan",
		"zqk-adversarial-tester",
	}
	forbiddenPhrases := []string{
		"Mandatory Execution Steps",
		"Mutation Evidence Required",
		"Apply necessary edits",
		"zqk-vet ./...",
	}
	for _, subType := range enrichedTypes {
		t.Run("tool_input_untouched_"+subType, func(t *testing.T) {
			for _, prompt := range []string{reproPrompt, "Summarize how pkg/router selects models."} {
				raw := runClaudeCodeAgentLaunch(t, secCtx, fs, root, subType, prompt)
				assert.Empty(t, raw, "subagent %q must not rewrite tool_input for %q", subType, prompt)
			}
		})

		t.Run("standing_context_no_mutation_mandate_"+subType, func(t *testing.T) {
			standing := claudeCodeStandingContext(t, secCtx, fs, root, subType)
			require.NotEmpty(t, standing, "subagent %q must receive kernel context on SubagentStart", subType)
			assert.Contains(t, standing, "zqk_context_hash:")
			for _, forbidden := range forbiddenPhrases {
				assert.NotContains(t, standing, forbidden, "subagent %q must not receive %q:\n%s", subType, forbidden, standing)
			}
		})
	}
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

func TestAgentHookCmd_RegistersSessionStartAndPreEdit(t *testing.T) {
	parent := NewAgentHookCmd()
	names := make(map[string]bool)
	for _, sub := range parent.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["session-start"], "expected session-start subcommand registered under agent hook")
	assert.True(t, names["pre-edit"], "expected pre-edit subcommand registered under agent hook")
	assert.True(t, names["pre-subagent"], "expected pre-subagent subcommand registered under agent hook")
}

func TestSessionStartHook_ClaudeCode_FactualBrief(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_session_start",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "PRI-SESS-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Wave 3 Claude Hooks",
		objects.FieldKeyDescription:   "Session start and pre-edit hook support",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-SESS-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Build session-start hook",
		objects.FieldKeyDescription:   "Factual startup brief",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-SESS-002",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Build pre-edit hook",
		objects.FieldKeyDescription:   "CAS write guard",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	// Write cached system-check.json under .zqk/logs/
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.EnsureDir(logsDir))
	sysCheckJSON := `{"summary":{"total_objects":25,"blocking_issues":0,"warnings":2,"pending_autofix_batches":0}}`
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(logsDir, sessionCheckCacheLogFile), []byte(sysCheckJSON)))

	// Seed a draft-plane item awaiting review (sharded layout: <draftRoot>/<kind>/<shard>/<id>.yaml)
	draftDir := filepath.Join(storage.ObjectDraftPlaneRoot(root), objects.KindGoal, "g-")
	require.NoError(t, fileutil.EnsureDir(draftDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(draftDir, "G-DRAFT-001.yaml"), []byte("id: G-DRAFT-001\nkind: goal\n")))

	var out bytes.Buffer
	start := time.Now()
	err := runSessionStartHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", bytes.NewReader([]byte(`{"session_id":"s1","cwd":"`+strings.ReplaceAll(root, `\`, `\\`)+`"}`)), &out)
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.Less(t, elapsed, 2*time.Second, "session-start hook must complete in under 2 seconds")

	brief := out.String()
	require.NotEmpty(t, brief)

	lines := strings.Split(strings.TrimRight(brief, "\n"), "\n")
	assert.LessOrEqual(t, len(lines), 8, "session-start brief must be <= 8 lines, got %d:\n%s", len(lines), brief)
	assert.GreaterOrEqual(t, len(lines), 4, "session-start brief should include plan/backlog/health lines:\n%s", brief)

	assert.Contains(t, brief, "PRI-SESS-001")
	assert.Contains(t, brief, "Wave 3 Claude Hooks")
	assert.Contains(t, brief, "Backlog: 2 total")
	assert.Contains(t, brief, "in_progress=1")
	assert.Contains(t, brief, "planned=1")
	assert.Contains(t, brief, "Health (cached): ok (objects=25, blocking=0, warnings=2)")
	assert.Contains(t, brief, "Draft plane: 1 item(s) awaiting review")

	// Strict constraint (#1337): zero autonomy / anti-idle / self-continuation mandates.
	lower := strings.ToLower(brief)
	for _, forbidden := range []string{
		"never yield",
		"anti-idle",
		"autonomous loop",
		"self-continuation",
		"do not stop",
		"must not stop",
		"continue autonomously",
		"keep going",
	} {
		assert.NotContains(t, lower, forbidden, "session-start brief must not contain anti-idle mandate %q", forbidden)
	}
}

func TestSessionStartHook_FailsOpenOnMissingStorage(t *testing.T) {
	var out bytes.Buffer
	err := runSessionStartHookWithDeps(context.Background(), nil, nil, "/nonexistent/uninitialized/workspace", "claude_code", bytes.NewReader(nil), &out)
	require.NoError(t, err)
	assert.Empty(t, out.String(), "session-start must fail open with empty stdout when storage is unavailable")
}

func TestPreEditHook_ClaudeCode_DeniesProcessCAS(t *testing.T) {
	root := t.TempDir()
	processDir := filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir)
	require.NoError(t, fileutil.EnsureDir(processDir))

	exe := brand.ExecutableName()
	expectedReason := "Direct edits under " + paths.ProcessDir + "/ are prohibited; use '" + exe + " object update' or '" + exe + " new <kind>' instead."

	cases := []struct {
		name      string
		toolName  string
		toolInput map[string]any
	}{
		{
			name:     "relative backlog_item yaml via Edit",
			toolName: "Edit",
			toolInput: map[string]any{
				"file_path": filepath.ToSlash(filepath.Join(paths.ProcessDir, "backlog_item", "x.yaml")),
			},
		},
		{
			name:     "absolute goal yaml via Write",
			toolName: "Write",
			toolInput: map[string]any{
				"file_path": filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir, "goal", "y.yaml"),
			},
		},
		{
			name:     "process dir itself via Edit",
			toolName: "Edit",
			toolInput: map[string]any{
				"path": paths.ProcessDir,
			},
		},
		{
			name:     "MultiEdit nested edits targeting process dir",
			toolName: "MultiEdit",
			toolInput: map[string]any{
				"edits": []any{
					map[string]any{"file_path": "pkg/foo.go"},
					map[string]any{"file_path": filepath.ToSlash(filepath.Join(paths.ProcessDir, "requirement", "req.yaml"))},
				},
			},
		},
		{
			name:     "NotebookEdit targeting process dir",
			toolName: "NotebookEdit",
			toolInput: map[string]any{
				"notebook_path": filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir, "notes.ipynb"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(claudeCodeHookInput{
				SessionID:     "sess-pre-edit",
				HookEventName: "PreToolUse",
				ToolName:      tc.toolName,
				ToolInput:     tc.toolInput,
				Cwd:           root,
			})
			require.NoError(t, err)

			var out bytes.Buffer
			err = runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(payload), &out)
			require.NoError(t, err)

			var resp map[string]any
			require.NoError(t, json.Unmarshal(out.Bytes(), &resp), "raw output: %s", out.String())
			assert.Len(t, resp, 3, "must emit hookSpecificOutput, systemMessage, and suppressOutput")
			assert.Equal(t, true, resp["suppressOutput"])
			assert.NotEmpty(t, resp["systemMessage"])

			hso, ok := resp["hookSpecificOutput"].(map[string]any)
			require.True(t, ok, "expected hookSpecificOutput object")
			assert.Equal(t, "PreToolUse", hso["hookEventName"])
			assert.Equal(t, "deny", hso["permissionDecision"])
			assert.Equal(t, expectedReason, hso["permissionDecisionReason"])
		})
	}
}

func TestPreEditHook_ClaudeCode_AllowsNormalFilesSilently(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir)))

	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "relative go file",
			input: `{"tool_name":"Edit","tool_input":{"file_path":"pkg/foo.go"},"cwd":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`,
		},
		{
			name:  "absolute go file",
			input: `{"tool_name":"Write","tool_input":{"file_path":"` + strings.ReplaceAll(filepath.Join(root, "pkg", "foo.go"), `\`, `\\`) + `"},"cwd":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`,
		},
		{
			name:  "logs file under project data dir",
			input: `{"tool_name":"Write","tool_input":{"file_path":"` + filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.LogsDir, "x.log")) + `"},"cwd":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`,
		},
		{
			name:  "sibling prefix process_other dir",
			input: `{"tool_name":"Edit","tool_input":{"file_path":"` + filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "process_other", "x.yaml")) + `"},"cwd":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`,
		},
		{
			name:  "non-edit tool",
			input: `{"tool_name":"Read","tool_input":{"file_path":"` + filepath.ToSlash(filepath.Join(paths.ProcessDir, "goal", "y.yaml")) + `"},"cwd":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := runPreEditHookWithDeps(root, "claude_code", bytes.NewReader([]byte(tc.input)), &out)
			require.NoError(t, err)
			assert.Empty(t, out.String(), "allowed/non-edit calls must produce empty stdout")
		})
	}
}
