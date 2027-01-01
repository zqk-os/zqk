package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// setupPrepareContextFixture builds an in-process agent project and creates objs promoted.
func setupPrepareContextFixture(t *testing.T, objs ...map[string]any) (string, storage.ObjectStorageProvider) {
	t.Helper()
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	t.Cleanup(cleanup)
	createCtx := pkgctx.WithPromoteOnCreate(context.Background())
	for _, obj := range objs {
		require.NoError(t, provider.Create(createCtx, pkgctx.NewSystemSecurityContext(), obj), "create %v", obj[objects.FieldKeyID])
	}
	return tempDir, provider
}

func inProgressAgentTask(id, title, description string, extra map[string]any) map[string]any {
	task := map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindAgentTask,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   description,
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	for k, v := range extra {
		task[k] = v
	}
	return task
}

// prepareContextJSON runs prepare-context with args and returns the decoded payload and prompt.
func prepareContextJSON(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, args ...string) (map[string]any, string) {
	t.Helper()
	out, err := executeAgentCommand(t, tempDir, provider, args...)
	require.NoError(t, err, "args=%v out=%s", args, out)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload), "args=%v", args)
	prompt, ok := payload["prompt"].(string)
	require.True(t, ok, "prompt missing: %s", out)
	return payload, prompt
}

func TestNewPrepareContextCmd(t *testing.T) {
	cmd := NewPrepareContextCmd()
	if cmd == nil {
		t.Fatalf("expected non-nil prepare context command")
	}
	for _, flagName := range []string{"persona-ref", "description", "task", "task-id", "host", "tier", "model"} {
		if cmd.Flags().Lookup(flagName) == nil {
			t.Errorf("expected --%s flag", flagName)
		}
	}
}

func TestPrepareContextCmd_Execution(t *testing.T) {
	tempDir, provider := setupPrepareContextFixture(t)
	seedAgentTestPersonas(t, provider, "PER-TESTER")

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

func TestPrepareContextCmd_RefusesUninitializedDir(t *testing.T) {
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")

	parent := t.TempDir()
	child := filepath.Join(parent, "one")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(child, paths.ProjectDataDir), 0o755))
	t.Chdir(parent)

	cmd := NewPrepareContextCmd()
	cmd.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(cmd, cli.ContextForProjectRoot("."))
	cmd.SetArgs([]string{"--persona-ref", "PER-DEFAULT-AGENT", "--description", "x"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kernel not initialized")
	assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)), "prepare-context must not create .zqk in non-project dir")
}

const (
	prepareTaskPrimary   = "ATK-TEST-PREPARE-100"
	prepareTaskSecondary = "ATK-TEST-PREPARE-200"
)

func prepareAliasTasks() []map[string]any {
	assignee := map[string]any{objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator}
	return []map[string]any{
		inProgressAgentTask(prepareTaskPrimary, "Test Prepare Context Task",
			"TASK_ENVELOPE\nDetailed task description for testing context hydration", assignee),
		inProgressAgentTask(prepareTaskSecondary, "Second Task for Precedence Check",
			"TASK_ENVELOPE\nSecond task description", assignee),
	}
}

func TestPrepareContextCmd_PositionalAndFlagAliases(t *testing.T) {
	tempDir, provider := setupPrepareContextFixture(t, prepareAliasTasks()...)
	run := func(args ...string) string {
		t.Helper()
		out, err := executeAgentCommand(t, tempDir, provider, append([]string{"prepare-context"}, args...)...)
		require.NoError(t, err, "args=%v", args)
		return out
	}

	// 1. Positional invocation: zqk agent prepare-context <ATK>
	outPos := run(prepareTaskPrimary, "--format", "json")
	assert.Contains(t, outPos, prepareTaskPrimary)
	assert.Contains(t, outPos, "prompt")

	// 2-4, 6. --task-id, --task, positional with matching --task, and matching --task/--task-id are identical.
	for _, args := range [][]string{
		{"--task-id", prepareTaskPrimary},
		{"--task", prepareTaskPrimary},
		{prepareTaskPrimary, "--task", prepareTaskPrimary},
		{"--task", prepareTaskPrimary, "--task-id", prepareTaskPrimary},
	} {
		assert.Equal(t, outPos, run(append(args, "--format", "json")...), "args=%v", args)
	}

	// 5. Positional takes precedence when flag differs
	outPrecedence := run(prepareTaskPrimary, "--task", prepareTaskSecondary, "--format", "json")
	assert.Contains(t, outPrecedence, prepareTaskPrimary)
	assert.NotContains(t, outPrecedence, prepareTaskSecondary)

	// 7. Format agent-prompt works identically with flags
	assert.Equal(t, run(prepareTaskPrimary, "--format", "agent-prompt"), run("--task-id", prepareTaskPrimary, "--format", "agent-prompt"))
}

func TestPrepareContextCmd_RejectsConflictingAndMalformedTaskIDs(t *testing.T) {
	tempDir, provider := setupPrepareContextFixture(t, prepareAliasTasks()...)

	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"conflicting_task_flags", []string{"--task", prepareTaskPrimary, "--task-id", prepareTaskSecondary}, []string{"conflicting flags", "--task", "--task-id"}},
		{"whitespace_positional", []string{"ATK TEST BAD"}, []string{"malformed task identifier", "whitespace"}},
		{"whitespace_task", []string{"--task", "ATK BAD TASK"}, []string{"malformed task identifier", "whitespace"}},
		{"whitespace_task_id", []string{"--task-id", "ATK BAD TASKID"}, []string{"malformed task identifier", "whitespace"}},
		{"invalid_char_positional", []string{"../ATK-TRAVERSAL"}, []string{"malformed task identifier", "invalid characters"}},
		{"invalid_char_task", []string{"--task", "ATK/INVALID"}, []string{"malformed task identifier", "invalid characters"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string{"prepare-context"}, tc.args...), "--format", "json")
			_, err := executeAgentCommand(t, tempDir, provider, args...)
			require.Error(t, err)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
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
	tempDir, provider := setupPrepareContextFixture(t,
		// Upstream task 1: string slice of artifacts
		inProgressAgentTask("ATK-UP-001", "Upstream Task 1", "Description for up 1",
			map[string]any{objects.FieldKeyArtifacts: []any{"path/to/art1.go", "path/to/art2.go"}}),
		// Upstream task 2: artifact slice
		inProgressAgentTask("ATK-UP-002", "Upstream Task 2", "Description for up 2",
			map[string]any{objects.FieldKeyArtifacts: []any{"path/to/single_art.go"}}),
		// Downstream task referencing both
		inProgressAgentTask("ATK-DOWN-001", "Downstream Integration Task",
			"TASK_ENVELOPE\nDownstream description that is longer to pass check", map[string]any{
				objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
				"context_refs":                     []any{"ATK-UP-001", "ATK-UP-002"},
			}),
	)

	prep, err := AssemblePreparedContext(context.Background(), pkgctx.NewSystemSecurityContext(), provider, PreparedContextInput{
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
	tempDir, provider := setupPrepareContextFixture(t)
	seedAgentTestPersonas(t, provider, "PER-COMMUNITY-SOFTWARE-ENGINEER")
	engineer := []string{"prepare-context", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER", "--format", "json"}

	// 1. Explicit --host claude_code on a non-Go project
	payload, prompt := prepareContextJSON(t, tempDir, provider,
		append(engineer, "--description", "Implement TypeScript parser with unit tests", "--host", "claude_code")...)
	assert.Equal(t, "claude_code", payload["host"])
	assert.NotEmpty(t, prompt)
	for _, absent := range []string{"Flywheel (Anti-Idleness Protocol)", "never a stopping condition", "write_code", "write_file", "go test", "golangci-lint"} {
		assert.NotContains(t, prompt, absent)
	}
	assert.Contains(t, prompt, "native file-edit tools")
	assert.Contains(t, prompt, "project's test and lint suite")

	// 2. Explicit --host antigravity preserves default behavior
	payloadAG, promptAG := prepareContextJSON(t, tempDir, provider,
		append(engineer, "--description", "Implement Go handler with unit tests", "--host", "antigravity")...)
	assert.Equal(t, "antigravity", payloadAG["host"])
	assert.Contains(t, promptAG, "Flywheel (Anti-Idleness Protocol)")
	assert.Contains(t, promptAG, "write_code or write_file")

	// 3. Auto-detection via .mcp.json without Antigravity/Cursor markers
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tempDir, ".mcp.json"), []byte(`{"mcpServers":{}}`)))
	payloadAuto, promptAuto := prepareContextJSON(t, tempDir, provider,
		append(engineer, "--description", "Implement feature with tests")...)
	assert.Equal(t, "claude_code", payloadAuto["host"])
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

const readOnlyCodingBLI = "BLI-TEST-RO-1407"

func readOnlyWorkClassFixtures() []map[string]any {
	return []map[string]any{
		// A coding BLI that a QA auditor or reviewer might inspect.
		{
			objects.FieldKeyID:            readOnlyCodingBLI,
			objects.FieldKeyKind:          objects.KindBacklogItem,
			objects.FieldKeyTitle:         "Implement authentication middleware",
			objects.FieldKeyDescription:   "Implement JWT verification in pkg/auth and add unit tests.",
			objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		},
		// A custom persona with opaque ID but read-only role/tools in storage.
		{
			objects.FieldKeyID:            "PER-CUSTOM-VERIFY-1407",
			objects.FieldKeyKind:          objects.KindPersona,
			objects.FieldKeyTitle:         "Release Gate Verifier",
			objects.FieldKeyDescription:   "Read-only release gate verifier persona for audit checks.",
			objects.FieldKeyRole:          "qa_auditor",
			objects.FieldKeyStatus:        objects.ObjectStatusApproved,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			"tools":                       []string{"Read", "Grep", "Glob", "Bash"},
		},
	}
}

func TestPrepareContextCmd_ReadOnlyPersonaDerivesReadOnlyWorkClass(t *testing.T) {
	tempDir, provider := setupPrepareContextFixture(t, readOnlyWorkClassFixtures()...)
	seedAgentTestPersonas(t, provider, "PER-COMMUNITY-QA-AUDITOR", "PER-SYSTEM-CODE-REVIEWER", "PER-SYSTEM-SECURITY-LINTER",
		"PER-COMMUNITY-TPM", "PER-COMMUNITY-CODE-CRAFTSMAN", "PER-COMMUNITY-SOFTWARE-ENGINEER")
	runForPersona := func(personaRef string, extra ...string) (map[string]any, string) {
		t.Helper()
		args := append([]string{"prepare-context", readOnlyCodingBLI, "--host", "claude_code", "--format", "json"}, extra...)
		if personaRef != "" {
			args = append(args, "--persona-ref", personaRef)
		}
		return prepareContextJSON(t, tempDir, provider, args...)
	}

	// 1. Read-only personas must resolve to WorkClassReadOnly even on a coding BLI.
	for _, personaRef := range []string{"PER-COMMUNITY-QA-AUDITOR", "PER-SYSTEM-CODE-REVIEWER", "PER-SYSTEM-SECURITY-LINTER", "PER-CUSTOM-VERIFY-1407"} {
		payload, prompt := runForPersona(personaRef, "--tdd")
		assert.Equal(t, "read_only", payload["work_class"], "persona=%s", personaRef)
		assert.Contains(t, prompt, "## Read-Only Verification Mode", "persona=%s", personaRef)
		assert.Contains(t, prompt, "Do not modify files, kernel objects, or repository state", "persona=%s", personaRef)
		for _, absent := range []string{"Mutation Evidence Required", "Code Implementation & Mutation", "Apply necessary edits", "- TDD:"} {
			assert.NotContains(t, prompt, absent, "persona=%s", personaRef)
		}
	}

	// 1b. TPM persona must resolve to WorkClassProcessAdmin with Process-Admin Mandate
	// rather than contradictory Read-Only Verification Mode (#1445).
	for _, personaRef := range []string{"PER-COMMUNITY-TPM", "zqk-tpm"} {
		payload, prompt := runForPersona(personaRef, "--tdd")
		assert.Equal(t, "process_admin", payload["work_class"], "persona=%s", personaRef)
		assert.Contains(t, prompt, "## Process-Admin Mandate (TPM Altitude)", "persona=%s", personaRef)
		assert.Contains(t, prompt, "POL-AGENT-TPM-PROCESS-ADMIN-001", "persona=%s", personaRef)
		for _, absent := range []string{"## Read-Only Verification Mode", "do not modify files, kernel objects, or repository state",
			"Do not modify files, kernel objects, or repository state", "Mutation Evidence Required", "- TDD:"} {
			assert.NotContains(t, prompt, absent, "persona=%s", personaRef)
		}
	}

	// 2. Coding persona and default worker on the same coding BLI preserve coding steps.
	for _, personaRef := range []string{"PER-COMMUNITY-CODE-CRAFTSMAN", "PER-COMMUNITY-SOFTWARE-ENGINEER", ""} {
		payload, prompt := runForPersona(personaRef)
		assert.Equal(t, "coding", payload["work_class"], "persona=%q", personaRef)
		assert.Contains(t, prompt, "## Mandatory Execution Steps (Mutation Evidence Required)", "persona=%q", personaRef)
		assert.Contains(t, prompt, "Code Implementation & Mutation", "persona=%q", personaRef)
		assert.NotContains(t, prompt, "## Read-Only Verification Mode", "persona=%q", personaRef)
	}
}

const highComplexityDescription = "redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection"

type prepareRoutingCase struct {
	name   string
	args   []string
	tier   string
	model  string
	source string
	host   string
}

// routingCase builds a prepare-context routing expectation for persona and description on host.
func routingCase(name, persona, description, host, tier, model, source string, extra ...string) prepareRoutingCase {
	args := append([]string{"prepare-context", "--persona-ref", persona, "--description", description, "--host", host}, extra...)
	return prepareRoutingCase{name: name, args: append(args, "--format", "json"), tier: tier, model: model, source: source, host: host}
}

func prepareRoutingCases() []prepareRoutingCase {
	const (
		engineer  = "PER-COMMUNITY-SOFTWARE-ENGINEER"
		qa        = "PER-COMMUNITY-QA-AUDITOR"
		architect = "PER-COMMUNITY-SYSTEM-ARCHITECT"
		tpm       = "PER-COMMUNITY-TPM"
		trivial   = "fix a typo in a README comment"
	)
	return []prepareRoutingCase{
		routingCase("claude_code_engineer_standard_sonnet", engineer, "Implement API", "claude_code", "standard", "sonnet", "persona_default"),
		routingCase("claude_code_qa_fast_haiku", qa, "Verify criteria", "claude_code", "fast", "haiku", "persona_default"),
		routingCase("antigravity_architect_heavy_pro", architect, "Design ADR", "antigravity", "heavy", "pro", "persona_default"),
		routingCase("generic_architect_heavy_inherit", architect, "Design ADR", "generic", "heavy", "inherit", "persona_default"),
		routingCase("explicit_tier_override", engineer, "Complex migration", "claude_code", "heavy", "opus", "cli_tier", "--tier", "heavy"),
		routingCase("explicit_model_override", engineer, "Quick check", "claude_code", "fast", "haiku", "cli_model", "--model", "haiku"),
		routingCase("complexity_trivial_downgrades_tpm_to_fast_haiku", tpm, trivial, "claude_code", "fast", "haiku", "heuristic"),
		routingCase("complexity_trivial_downgrades_engineer_to_fast_haiku", engineer, trivial, "claude_code", "fast", "haiku", "heuristic"),
		routingCase("complexity_high_escalates_engineer_to_heavy_opus", engineer, highComplexityDescription, "claude_code", "heavy", "opus", "heuristic"),
		routingCase("complexity_high_escalates_qa_to_heavy_opus", qa, highComplexityDescription, "claude_code", "heavy", "opus", "heuristic"),
		routingCase("explicit_tier_override_wins_over_high_complexity", tpm, highComplexityDescription, "claude_code", "fast", "haiku", "cli_tier", "--tier", "fast"),
		routingCase("explicit_model_override_wins_over_trivial_complexity", engineer, trivial, "claude_code", "heavy", "opus", "cli_model", "--model", "opus"),
	}
}

func TestPrepareContextCmd_ModelRoutingRecommendations(t *testing.T) {
	tempDir, provider := setupPrepareContextFixture(t)
	seedAgentTestPersonas(t, provider, "PER-COMMUNITY-SOFTWARE-ENGINEER", "PER-COMMUNITY-QA-AUDITOR",
		"PER-COMMUNITY-SYSTEM-ARCHITECT", "PER-COMMUNITY-TPM")

	for _, tc := range prepareRoutingCases() {
		t.Run(tc.name, func(t *testing.T) {
			payload, prompt := prepareContextJSON(t, tempDir, provider, tc.args...)
			assert.Equal(t, tc.tier, payload["recommended_tier"])
			assert.Equal(t, tc.model, payload["recommended_model"])
			assert.Equal(t, tc.source, payload["routing_source"])
			assert.Equal(t, tc.host, payload["host"])
			assert.Contains(t, prompt, "Model Routing: tier="+tc.tier+", model="+tc.model+", source="+tc.source+" (host: "+tc.host+")")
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
	tempDir, provider := setupPrepareContextFixture(t)

	archDir := filepath.Join(tempDir, "docs", "architecture")
	require.NoError(t, fileutil.MkdirAll(archDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "ADR_0049_CONTEXT.md"), []byte("# ADR 49\n"), 0o600))

	runJSON := func(args ...string) map[string]any {
		payload, _ := prepareContextJSON(t, tempDir, provider, args...)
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
