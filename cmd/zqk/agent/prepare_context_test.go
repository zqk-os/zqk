package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewPrepareContextCmd(t *testing.T) {
	cmd := NewPrepareContextCmd()
	if cmd == nil {
		t.Fatalf("expected non-nil prepare context command")
	}
	if cmd.Flags().Lookup("persona-ref") == nil {
		t.Errorf("expected --persona-ref flag")
	}
	if cmd.Flags().Lookup("description") == nil {
		t.Errorf("expected --description flag")
	}
	if cmd.Flags().Lookup("task") == nil {
		t.Errorf("expected --task flag")
	}
	if cmd.Flags().Lookup("task-id") == nil {
		t.Errorf("expected --task-id flag")
	}
	if cmd.Flags().Lookup("host") == nil {
		t.Errorf("expected --host flag")
	}
	if cmd.Flags().Lookup("tier") == nil {
		t.Errorf("expected --tier flag")
	}
	if cmd.Flags().Lookup("model") == nil {
		t.Errorf("expected --model flag")
	}
}

func TestPrepareContextCmd_Execution(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--persona-ref", "PER-TESTER",
		"--description", "Sample test task description",
		"--format", "json",
	)
	if err != nil {
		t.Fatalf("unexpected error executing prepare-context: %v (out: %s)", err, out)
	}

	if !strings.Contains(out, "prompt") {
		t.Errorf("expected output to contain prompt key, got: %s", out)
	}
}

func TestPrepareContextCmd_PositionalAndFlagAliases(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	taskObj := map[string]any{
		objects.FieldKeyID:                 "ATK-TEST-PREPARE-100",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Test Prepare Context Task",
		objects.FieldKeyDescription:        "TASK_ENVELOPE\nDetailed task description for testing context hydration",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, taskObj))

	// 1. Positional invocation: zqk agent prepare-context <ATK>
	outPos, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"ATK-TEST-PREPARE-100",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, outPos, "ATK-TEST-PREPARE-100")
	assert.Contains(t, outPos, "prompt")

	// 2. Flag invocation with --task-id: zqk agent prepare-context --task-id <ATK>
	outTaskID, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task-id", "ATK-TEST-PREPARE-100",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, outTaskID, "ATK-TEST-PREPARE-100")
	assert.Equal(t, outPos, outTaskID)

	// 3. Flag invocation with --task: zqk agent prepare-context --task <ATK>
	outTask, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task", "ATK-TEST-PREPARE-100",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, outTask, "ATK-TEST-PREPARE-100")
	assert.Equal(t, outPos, outTask)

	// 4. Positional and matching flag: zqk agent prepare-context <ATK> --task <ATK>
	outMatch, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"ATK-TEST-PREPARE-100",
		"--task", "ATK-TEST-PREPARE-100",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Equal(t, outPos, outMatch)

	// 5. Positional takes precedence when flag differs
	taskObj2 := map[string]any{
		objects.FieldKeyID:                 "ATK-TEST-PREPARE-200",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Second Task for Precedence Check",
		objects.FieldKeyDescription:        "TASK_ENVELOPE\nSecond task description",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, taskObj2))

	outPrecedence, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"ATK-TEST-PREPARE-100",
		"--task", "ATK-TEST-PREPARE-200",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, outPrecedence, "ATK-TEST-PREPARE-100")
	assert.NotContains(t, outPrecedence, "ATK-TEST-PREPARE-200")

	// 6. Matching --task and --task-id flags work identically
	outBothMatching, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task", "ATK-TEST-PREPARE-100",
		"--task-id", "ATK-TEST-PREPARE-100",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Equal(t, outPos, outBothMatching)

	// 7. Format agent-prompt works identically with flags
	outPromptPos, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"ATK-TEST-PREPARE-100",
		"--format", "agent-prompt",
	)
	require.NoError(t, err)

	outPromptFlag, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task-id", "ATK-TEST-PREPARE-100",
		"--format", "agent-prompt",
	)
	require.NoError(t, err)
	assert.Equal(t, outPromptPos, outPromptFlag)

	// 8. Negative Adversarial Boundary: Conflicting flags --task and --task-id
	_, errConflict := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task", "ATK-TEST-PREPARE-100",
		"--task-id", "ATK-TEST-PREPARE-200",
		"--format", "json",
	)
	require.Error(t, errConflict)
	assert.Contains(t, errConflict.Error(), "conflicting flags")
	assert.Contains(t, errConflict.Error(), "--task")
	assert.Contains(t, errConflict.Error(), "--task-id")

	// 9. Negative Adversarial Boundary: Malformed task identifiers with whitespace
	_, errWhitespacePos := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"ATK TEST BAD",
		"--format", "json",
	)
	require.Error(t, errWhitespacePos)
	assert.Contains(t, errWhitespacePos.Error(), "malformed task identifier")
	assert.Contains(t, errWhitespacePos.Error(), "whitespace")

	_, errWhitespaceTask := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task", "ATK BAD TASK",
		"--format", "json",
	)
	require.Error(t, errWhitespaceTask)
	assert.Contains(t, errWhitespaceTask.Error(), "malformed task identifier")
	assert.Contains(t, errWhitespaceTask.Error(), "whitespace")

	_, errWhitespaceTaskID := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task-id", "ATK BAD TASKID",
		"--format", "json",
	)
	require.Error(t, errWhitespaceTaskID)
	assert.Contains(t, errWhitespaceTaskID.Error(), "malformed task identifier")
	assert.Contains(t, errWhitespaceTaskID.Error(), "whitespace")

	// 10. Negative Adversarial Boundary: Malformed task identifiers with invalid characters
	_, errInvalidCharPos := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"../ATK-TRAVERSAL",
		"--format", "json",
	)
	require.Error(t, errInvalidCharPos)
	assert.Contains(t, errInvalidCharPos.Error(), "malformed task identifier")
	assert.Contains(t, errInvalidCharPos.Error(), "invalid characters")

	_, errInvalidCharFlag := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--task", "ATK/INVALID",
		"--format", "json",
	)
	require.Error(t, errInvalidCharFlag)
	assert.Contains(t, errInvalidCharFlag.Error(), "malformed task identifier")
	assert.Contains(t, errInvalidCharFlag.Error(), "invalid characters")
}

func TestPreparedContext_HasSemanticPayload(t *testing.T) {
	// Empty context
	pEmpty := &PreparedContext{}
	assert.False(t, pEmpty.HasSemanticContext())

	// Context with problem_statement
	pProblem := &PreparedContext{
		Task: map[string]any{"problem_statement": "A serious issue"},
	}
	assert.True(t, pProblem.HasSemanticContext())

	// Context with acceptance_criteria
	pCrit := &PreparedContext{
		Task: map[string]any{objects.FieldKeyAcceptanceCriteria: []any{"Criteria 1"}},
	}
	assert.True(t, pCrit.HasSemanticContext())

	// Context with semantic dep
	pDep := &PreparedContext{
		Deps: []map[string]any{
			{objects.FieldKeyDescription: "Dependency description"},
		},
	}
	assert.True(t, pDep.HasSemanticContext())
}

func TestAssemblePreparedContext_WithUpstreamArtifacts(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Upstream task 1: string slice of artifacts
	up1 := map[string]any{
		objects.FieldKeyID:            "ATK-UP-001",
		objects.FieldKeyKind:          objects.KindAgentTask,
		objects.FieldKeyTitle:         "Upstream Task 1",
		objects.FieldKeyDescription:   "Description for up 1",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeyArtifacts:     []any{"path/to/art1.go", "path/to/art2.go"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, up1))

	// Upstream task 2: artifact slice
	up2 := map[string]any{
		objects.FieldKeyID:            "ATK-UP-002",
		objects.FieldKeyKind:          objects.KindAgentTask,
		objects.FieldKeyTitle:         "Upstream Task 2",
		objects.FieldKeyDescription:   "Description for up 2",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeyArtifacts:     []any{"path/to/single_art.go"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, up2))

	// Downstream task referencing both
	down := map[string]any{
		objects.FieldKeyID:                 "ATK-DOWN-001",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Downstream Integration Task",
		objects.FieldKeyDescription:        "TASK_ENVELOPE\nDownstream description that is longer to pass check",
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		"context_refs":                     []any{"ATK-UP-001", "ATK-UP-002"},
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, down))

	prep, err := AssemblePreparedContext(ctx, secCtx, provider, PreparedContextInput{
		ProjectRoot: tempDir,
		TaskID:      "ATK-DOWN-001",
		IncludeTDD:  true,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, prep.Prompt)
	assert.Contains(t, prep.Prompt, "Upstream Verified Deliverables")
	assert.Contains(t, prep.Prompt, "path/to/art1.go")
	assert.Contains(t, prep.Prompt, "path/to/single_art.go")
}

func TestPrepareContextCmd_ClaudeCodeHostBriefing(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// 1. Explicit --host claude_code on a non-Go project
	out, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--description", "Implement TypeScript parser with unit tests",
		"--host", "claude_code",
		"--format", "json",
	)
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, "claude_code", payload["host"])
	prompt, _ := payload["prompt"].(string)
	assert.NotEmpty(t, prompt)
	assert.NotContains(t, prompt, "Flywheel (Anti-Idleness Protocol)")
	assert.NotContains(t, prompt, "never a stopping condition")
	assert.NotContains(t, prompt, "write_code")
	assert.NotContains(t, prompt, "write_file")
	assert.NotContains(t, prompt, "go test")
	assert.NotContains(t, prompt, "golangci-lint")
	assert.Contains(t, prompt, "native file-edit tools")
	assert.Contains(t, prompt, "project's test and lint suite")

	// 2. Explicit --host antigravity preserves default behavior
	outAG, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--description", "Implement Go handler with unit tests",
		"--host", "antigravity",
		"--format", "json",
	)
	require.NoError(t, err)
	var payloadAG map[string]any
	require.NoError(t, json.Unmarshal([]byte(outAG), &payloadAG))
	assert.Equal(t, "antigravity", payloadAG["host"])
	promptAG, _ := payloadAG["prompt"].(string)
	assert.Contains(t, promptAG, "Flywheel (Anti-Idleness Protocol)")
	assert.Contains(t, promptAG, "write_code or write_file")

	// 3. Auto-detection via .mcp.json without Antigravity/Cursor markers
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tempDir, ".mcp.json"), []byte(`{"mcpServers":{}}`)))
	outAuto, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--description", "Implement feature with tests",
		"--format", "json",
	)
	require.NoError(t, err)
	var payloadAuto map[string]any
	require.NoError(t, json.Unmarshal([]byte(outAuto), &payloadAuto))
	assert.Equal(t, "claude_code", payloadAuto["host"])
	promptAuto, _ := payloadAuto["prompt"].(string)
	assert.NotContains(t, promptAuto, "Flywheel (Anti-Idleness Protocol)")

	// 4. Invalid --host returns an error
	_, errInvalid := executeAgentCommand(t, tempDir, provider, "prepare-context",
		"--description", "Test invalid host",
		"--host", "bogus_host",
		"--format", "json",
	)
	require.Error(t, errInvalid)
	assert.Contains(t, errInvalid.Error(), "unsupported --host")
}

func TestPrepareContextCmd_ReadOnlyPersonaDerivesReadOnlyWorkClass(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Create a coding BLI that a QA auditor or reviewer might inspect.
	codingBLI := map[string]any{
		objects.FieldKeyID:            "BLI-TEST-RO-1407",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Implement authentication middleware",
		objects.FieldKeyDescription:   "Implement JWT verification in pkg/auth and add unit tests.",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, codingBLI))

	// Create a custom persona with opaque ID but read-only role/tools in storage.
	customROPersona := map[string]any{
		objects.FieldKeyID:            "PER-CUSTOM-VERIFY-1407",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Release Gate Verifier",
		objects.FieldKeyDescription:   "Read-only release gate verifier persona for audit checks.",
		objects.FieldKeyRole:          "qa_auditor",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"tools":                       []string{"Read", "Grep", "Glob", "Bash"},
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, customROPersona))

	// 1. Read-only personas must resolve to WorkClassReadOnly even on a coding BLI.
	readOnlyPersonas := []string{
		"PER-COMMUNITY-QA-AUDITOR",
		"PER-SYSTEM-CODE-REVIEWER",
		"PER-SYSTEM-SECURITY-LINTER",
		"PER-CUSTOM-VERIFY-1407",
	}
	for _, personaRef := range readOnlyPersonas {
		out, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
			"BLI-TEST-RO-1407",
			"--host", "claude_code",
			"--persona-ref", personaRef,
			"--tdd",
			"--format", "json",
		)
		require.NoError(t, err, "persona=%s", personaRef)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload), "persona=%s", personaRef)
		assert.Equal(t, "read_only", payload["work_class"], "persona=%s", personaRef)

		prompt, _ := payload["prompt"].(string)
		assert.Contains(t, prompt, "## Read-Only Verification Mode", "persona=%s", personaRef)
		assert.Contains(t, prompt, "Do not modify files, kernel objects, or repository state", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "Mutation Evidence Required", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "Code Implementation & Mutation", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "Apply necessary edits", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "- TDD:", "persona=%s", personaRef)
	}

	// 1b. TPM persona must resolve to WorkClassProcessAdmin with Process-Admin Mandate
	// rather than contradictory Read-Only Verification Mode (#1445).
	for _, personaRef := range []string{"PER-COMMUNITY-TPM", "zqk-tpm"} {
		out, err := executeAgentCommand(t, tempDir, provider, "prepare-context",
			"BLI-TEST-RO-1407",
			"--host", "claude_code",
			"--persona-ref", personaRef,
			"--tdd",
			"--format", "json",
		)
		require.NoError(t, err, "persona=%s", personaRef)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload), "persona=%s", personaRef)
		assert.Equal(t, "process_admin", payload["work_class"], "persona=%s", personaRef)

		prompt, _ := payload["prompt"].(string)
		assert.Contains(t, prompt, "## Process-Admin Mandate (TPM Altitude)", "persona=%s", personaRef)
		assert.Contains(t, prompt, "POL-AGENT-TPM-PROCESS-ADMIN-001", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "## Read-Only Verification Mode", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "do not modify files, kernel objects, or repository state", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "Do not modify files, kernel objects, or repository state", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "Mutation Evidence Required", "persona=%s", personaRef)
		assert.NotContains(t, prompt, "- TDD:", "persona=%s", personaRef)
	}

	// 2. Coding persona and default worker on the same coding BLI preserve coding steps.
	for _, personaRef := range []string{"PER-COMMUNITY-CODE-CRAFTSMAN", "PER-COMMUNITY-SOFTWARE-ENGINEER", ""} {
		cmdArgs := []string{"prepare-context", "BLI-TEST-RO-1407", "--host", "claude_code", "--format", "json"}
		if personaRef != "" {
			cmdArgs = append(cmdArgs, "--persona-ref", personaRef)
		}
		out, err := executeAgentCommand(t, tempDir, provider, cmdArgs...)
		require.NoError(t, err, "persona=%q", personaRef)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload), "persona=%q", personaRef)
		assert.Equal(t, "coding", payload["work_class"], "persona=%q", personaRef)

		prompt, _ := payload["prompt"].(string)
		assert.Contains(t, prompt, "## Mandatory Execution Steps (Mutation Evidence Required)", "persona=%q", personaRef)
		assert.Contains(t, prompt, "Code Implementation & Mutation", "persona=%q", personaRef)
		assert.NotContains(t, prompt, "## Read-Only Verification Mode", "persona=%q", personaRef)
	}
}

func TestPrepareContextCmd_ModelRoutingRecommendations(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	cases := []struct {
		name           string
		args           []string
		expectedTier   string
		expectedModel  string
		expectedSource string
		expectedHost   string
	}{
		{
			name:           "claude_code_engineer_standard_sonnet",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "Implement API", "--host", "claude_code", "--format", "json"},
			expectedTier:   "standard",
			expectedModel:  "sonnet",
			expectedSource: "persona_default",
			expectedHost:   "claude_code",
		},
		{
			name:           "claude_code_qa_fast_haiku",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-QA-AUDITOR", "--description", "Verify criteria", "--host", "claude_code", "--format", "json"},
			expectedTier:   "fast",
			expectedModel:  "haiku",
			expectedSource: "persona_default",
			expectedHost:   "claude_code",
		},
		{
			name:           "antigravity_architect_heavy_pro",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SYSTEM-ARCHITECT", "--description", "Design ADR", "--host", "antigravity", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "pro",
			expectedSource: "persona_default",
			expectedHost:   "antigravity",
		},
		{
			name:           "generic_architect_heavy_inherit",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SYSTEM-ARCHITECT", "--description", "Design ADR", "--host", "generic", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "inherit",
			expectedSource: "persona_default",
			expectedHost:   "generic",
		},
		{
			name:           "explicit_tier_override",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "Complex migration", "--host", "claude_code", "--tier", "heavy", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "opus",
			expectedSource: "cli_tier",
			expectedHost:   "claude_code",
		},
		{
			name:           "explicit_model_override",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "Quick check", "--host", "claude_code", "--model", "haiku", "--format", "json"},
			expectedTier:   "fast",
			expectedModel:  "haiku",
			expectedSource: "cli_model",
			expectedHost:   "claude_code",
		},
		{
			name:           "complexity_trivial_downgrades_tpm_to_fast_haiku",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-TPM", "--description", "fix a typo in a README comment", "--host", "claude_code", "--format", "json"},
			expectedTier:   "fast",
			expectedModel:  "haiku",
			expectedSource: "heuristic",
			expectedHost:   "claude_code",
		},
		{
			name:           "complexity_trivial_downgrades_engineer_to_fast_haiku",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "fix a typo in a README comment", "--host", "claude_code", "--format", "json"},
			expectedTier:   "fast",
			expectedModel:  "haiku",
			expectedSource: "heuristic",
			expectedHost:   "claude_code",
		},
		{
			name:           "complexity_high_escalates_engineer_to_heavy_opus",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection", "--host", "claude_code", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "opus",
			expectedSource: "heuristic",
			expectedHost:   "claude_code",
		},
		{
			name:           "complexity_high_escalates_qa_to_heavy_opus",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-QA-AUDITOR", "--description", "redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection", "--host", "claude_code", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "opus",
			expectedSource: "heuristic",
			expectedHost:   "claude_code",
		},
		{
			name:           "explicit_tier_override_wins_over_high_complexity",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-TPM", "--description", "redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection", "--host", "claude_code", "--tier", "fast", "--format", "json"},
			expectedTier:   "fast",
			expectedModel:  "haiku",
			expectedSource: "cli_tier",
			expectedHost:   "claude_code",
		},
		{
			name:           "explicit_model_override_wins_over_trivial_complexity",
			args:           []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--description", "fix a typo in a README comment", "--host", "claude_code", "--model", "opus", "--format", "json"},
			expectedTier:   "heavy",
			expectedModel:  "opus",
			expectedSource: "cli_model",
			expectedHost:   "claude_code",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executeAgentCommand(t, tempDir, provider, tc.args...)
			require.NoError(t, err, "out: %s", out)

			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, tc.expectedTier, payload["recommended_tier"])
			assert.Equal(t, tc.expectedModel, payload["recommended_model"])
			assert.Equal(t, tc.expectedSource, payload["routing_source"])
			assert.Equal(t, tc.expectedHost, payload["host"])

			prompt, _ := payload["prompt"].(string)
			assert.Contains(t, prompt, "Model Routing: tier="+tc.expectedTier+", model="+tc.expectedModel+", source="+tc.expectedSource+" (host: "+tc.expectedHost+")")
		})
	}

	// Negative boundary: invalid --tier must be rejected
	_, err := executeAgentCommand(t, tempDir, provider,
		"prepare-context",
		"--description", "Invalid tier check",
		"--host", "claude_code",
		"--tier", "quantum",
		"--format", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --tier")
}

func TestPrepareContextCmd_ScopeBreadthBaseLayerAndContextHash1449(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	archDir := filepath.Join(tempDir, "docs", "architecture")
	require.NoError(t, fileutil.MkdirAll(archDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "ADR_0049_CONTEXT.md"), []byte("# ADR 49\n"), 0o600))

	runJSON := func(args ...string) map[string]any {
		out, err := executeAgentCommand(t, tempDir, provider, args...)
		require.NoError(t, err, "args=%v out=%s", args, out)
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		return payload
	}

	narrowPayload := runJSON("prepare-context", "--description", "Fix single flag parser", "--host", "claude_code", "--scope", "narrow", "--format", "json")
	standardPayload := runJSON("prepare-context", "--description", "Fix single flag parser", "--host", "claude_code", "--scope", "standard", "--format", "json")
	broadPayload := runJSON("prepare-context", "--description", "Fix single flag parser", "--host", "claude_code", "--scope", "broad", "--format", "json")
	broadAliasPayload := runJSON("prepare-context", "--description", "Fix single flag parser", "--host", "claude_code", "--breadth", "broad", "--format", "json")

	assert.Equal(t, "narrow", narrowPayload["scope"])
	assert.Equal(t, "standard", standardPayload["scope"])
	assert.Equal(t, "broad", broadPayload["scope"])
	assert.Equal(t, "broad", broadAliasPayload["scope"])

	narrowHash, _ := narrowPayload["context_hash"].(string)
	standardHash, _ := standardPayload["context_hash"].(string)
	broadHash, _ := broadPayload["context_hash"].(string)
	broadAliasHash, _ := broadAliasPayload["context_hash"].(string)
	assert.Len(t, narrowHash, 12)
	assert.Len(t, standardHash, 12)
	assert.Len(t, broadHash, 12)
	assert.Equal(t, broadHash, broadAliasHash, "--scope broad and --breadth broad must produce identical context_hash")
	assert.NotEqual(t, narrowHash, standardHash)
	assert.NotEqual(t, standardHash, broadHash)

	narrowPrompt, _ := narrowPayload["prompt"].(string)
	standardPrompt, _ := standardPayload["prompt"].(string)
	broadPrompt, _ := broadPayload["prompt"].(string)

	assert.Contains(t, narrowPrompt, "## Coding Standards & Architecture Base Layer (scope: narrow)")
	assert.Contains(t, narrowPrompt, "zqk_context_hash: "+narrowHash)
	assert.Contains(t, standardPrompt, "## Coding Standards & Architecture Base Layer (scope: standard)")
	assert.Contains(t, standardPrompt, "zqk_context_hash: "+standardHash)
	assert.Contains(t, broadPrompt, "## Coding Standards & Architecture Base Layer (scope: broad)")
	assert.Contains(t, broadPrompt, "zqk_context_hash: "+broadHash)
	assert.Contains(t, broadPrompt, "docs/architecture/ADR_0049_CONTEXT.md")
	assert.NotContains(t, narrowPrompt, "docs/architecture/ADR_0049_CONTEXT.md")
	assert.Less(t, len(narrowPrompt), len(broadPrompt))

	// Negative boundary: invalid --scope rejected
	_, err := executeAgentCommand(t, tempDir, provider,
		"prepare-context",
		"--description", "Invalid scope",
		"--scope", "galactic",
		"--format", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --scope")

	// Negative boundary: conflicting --scope and --breadth rejected
	_, err = executeAgentCommand(t, tempDir, provider,
		"prepare-context",
		"--description", "Conflicting scope",
		"--scope", "narrow",
		"--breadth", "broad",
		"--format", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting flags")
}
