package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newBufferedLevelUpCmd() (*cobra.Command, *bytes.Buffer) {
	cmd := NewLevelUpCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	return cmd, &out
}

func newDiscardLevelUpCmd() *cobra.Command {
	cmd, out := newBufferedLevelUpCmd()
	if out == nil {
		return cmd
	}
	return cmd
}

func TestOps_IsLLMProviderConfigured_Boundaries(t *testing.T) {
	t.Parallel()

	assert.False(t, isLLMProviderConfigured(nil))
	assert.True(t, isLLMProviderConfigured(&llm.Config{APIKey: "sk-test-token"}))
	assert.False(t, isLLMProviderConfigured(&llm.Config{BaseURL: ""}))
	assert.True(t, isLLMProviderConfigured(&llm.Config{BaseURL: "http://127.0.0.1:11434/v1"}))
}

func TestOps_RunLevelUp_DefaultSecCtxAndNilObject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testRoot, cleanup := setupOpsIsolatedWorkspace(t)
	require.NotNil(t, cleanup)

	mockStore := &mockStorageProviderOps{
		readFunc: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, nil
		},
	}
	cli.RegisterStorageForProjectRoot(testRoot, mockStore)

	// Pass context.Background() (no SecurityContext) so runLevelUp synthesizes a default SecurityContext,
	// and mock storage returns (nil, nil) to exercise the nil-object guard.
	cmd := newDiscardLevelUpCmd()
	cmd.SetContext(context.Background())
	cmd.SetArgs([]string{"SKILL-NIL-OBJ"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agent_skill SKILL-NIL-OBJ not found")
}

func TestOps_ExecuteLevelUpLLM_DefaultsAndEmptyResponseError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		encErr := json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"finish_reason": "stop",
					"message":       map[string]any{"content": "[]"},
				},
			},
		})
		if encErr != nil {
			http.Error(w, encErr.Error(), http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cmd, out := newBufferedLevelUpCmd()
	cfg := &llm.Config{
		Provider:  "",
		ChatModel: "",
		BaseURL:   srv.URL,
	}
	err := executeLevelUpLLM(cmd, context.Background(), nil, pkgctx.NewSystemSecurityContext(), cfg, "SKILL-EMPTY-RESP", "Be concise.")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LLM evaluation returned no usable report")
	assert.Contains(t, out.String(), "Provider: openai-compatible")
	assert.Contains(t, out.String(), "Model: (default)")
}

func TestOps_LoadActiveKernelPoliciesContext_EdgeCases(t *testing.T) {
	t.Parallel()

	secCtx := pkgctx.NewSystemSecurityContext()
	assert.Equal(t, "", loadActiveKernelPoliciesContext(context.Background(), nil, secCtx))

	objs := make([]map[string]any, 0, 19)
	objs = append(objs,
		map[string]any{
			objects.FieldKeyID:          "POL-DRAFT",
			objects.FieldKeyTitle:       "Draft Policy",
			objects.FieldKeyDescription: "Should be skipped",
			objects.FieldKeyStatus:      "draft",
		},
		map[string]any{
			objects.FieldKeyID:          "POL-LONG",
			objects.FieldKeyTitle:       "Long Policy",
			objects.FieldKeyDescription: strings.Repeat("a", 250),
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
		},
		map[string]any{
			objects.FieldKeyID:          "POL-NODESC",
			objects.FieldKeyTitle:       "No Desc Policy",
			objects.FieldKeyDescription: "",
			objects.FieldKeyStatus:      objects.ObjectStatusApproved,
		},
	)
	for i := 0; i < 16; i++ {
		objs = append(objs, map[string]any{
			objects.FieldKeyID:          fmt.Sprintf("POL-CAP-%02d", i),
			objects.FieldKeyTitle:       fmt.Sprintf("Policy %02d", i),
			objects.FieldKeyDescription: "Short desc",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
		})
	}

	mockStore := &mockStorageProviderOps{
		listFunc: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: objs}, nil
		},
	}

	got := loadActiveKernelPoliciesContext(nilContext, mockStore, secCtx)
	lines := strings.Split(got, "\n")
	assert.Len(t, lines, 15)
	assert.NotContains(t, got, "POL-DRAFT")
	assert.Contains(t, got, "POL-LONG (Long Policy): "+strings.Repeat("a", 200)+"...")
	assert.Contains(t, got, "- POL-NODESC (No Desc Policy)")

	prompt := loadSkillEvaluatorPrompt(nilContext, mockStore, secCtx)
	assert.Equal(t, skillEvaluatorFallbackPrompt, prompt)
}

func writeScenarioSetFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "scenarios.yaml"), []byte(content), paths.FilePerm644))
	return dir
}

func TestOps_RunLevelUpWithScenarioSet_ErrorPaths(t *testing.T) {
	t.Parallel()

	cmd := newDiscardLevelUpCmd()

	// 1. Non-existent scenario set path.
	err := runLevelUpWithScenarioSet(cmd, "SKILL-1", "instr", filepath.Join(t.TempDir(), "missing.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load scenario set")

	// 2. All scenarios held_out -> zero dev scenarios error.
	heldDir := writeScenarioSetFile(t, `schema_version: 1
kind: eval_scenario_set
id: SET-HELD-ONLY
title: Held-Out Only
scenarios:
  - id: SCN-ONLY-HELD
    title: Held Out
    task: Held out task
    held_out: true
    rubric_id: owner_constraint
`)
	err = runLevelUpWithScenarioSet(cmd, "SKILL-1", "instr", heldDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has no development scenarios")

	// 3. Unknown rubric ID.
	unkDir := writeScenarioSetFile(t, `schema_version: 1
kind: eval_scenario_set
id: SET-UNK-RUBRIC
title: Unknown Rubric
scenarios:
  - id: SCN-UNK
    title: Unknown Rubric Scenario
    task: Run check
    held_out: false
    rubric_id: nonexistent_rubric_xyz
`)
	err = runLevelUpWithScenarioSet(cmd, "SKILL-1", "instr", unkDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "references unknown rubric")
}

func TestOps_RunLevelUpWithScenarioSet_CustomRubricGradingAndHashErrors(t *testing.T) {
	t.Parallel()

	absFixtures := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(absFixtures, "note.txt"), []byte("hello\n"), paths.FilePerm644))

	// 1. Custom rubric with valid failing check_type + absolute fixtures_dir covers rubricByID, IsAbs, and FAIL mark.
	failDir := writeScenarioSetFile(t, fmt.Sprintf(`schema_version: 1
kind: eval_scenario_set
id: SET-CUSTOM-FAIL
title: Custom Rubric Fail Set
rubrics:
  - id: custom_text_check
    title: Custom Text Check
    items:
      - id: ITEM-MUST-MATCH
        description: Require missing pattern
        check_type: text_present
        target: note.txt
        pattern: REQUIRED_TOKEN_ABSENT
        critical: true
scenarios:
  - id: SCN-CUSTOM-FAIL
    title: Custom Fail Scenario
    task: Check missing pattern
    fixtures_dir: %q
    held_out: false
    rubric_id: custom_text_check
`, absFixtures))

	cmdFail, outFail := newBufferedLevelUpCmd()
	require.NoError(t, runLevelUpWithScenarioSet(cmdFail, "SKILL-1", "instr", failDir))
	assert.Contains(t, outFail.String(), "[FAIL] SCN-CUSTOM-FAIL")
	assert.Contains(t, outFail.String(), "- [FAIL] ITEM-MUST-MATCH")

	// 2. Unsupported check_type triggers GradeRunBlind error path.
	gradeErrDir := writeScenarioSetFile(t, fmt.Sprintf(`schema_version: 1
kind: eval_scenario_set
id: SET-GRADE-ERR
title: Grade Error Set
rubrics:
  - id: bad_rubric
    title: Bad Rubric
    items:
      - id: ITEM-BAD-TYPE
        description: Invalid check type
        check_type: invalid_check_type
        target: note.txt
scenarios:
  - id: SCN-GRADE-ERR
    title: Bad Rubric Scenario
    task: Check invalid rubric
    fixtures_dir: %q
    held_out: false
    rubric_id: bad_rubric
`, absFixtures))

	cmdErr := newDiscardLevelUpCmd()
	err := runLevelUpWithScenarioSet(cmdErr, "SKILL-1", "instr", gradeErrDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grading failed")

	// 3. Missing protected file triggers baseline hash error.
	hashErrDir := writeScenarioSetFile(t, fmt.Sprintf(`schema_version: 1
kind: eval_scenario_set
id: SET-HASH-ERR
title: Hash Error Set
scenarios:
  - id: SCN-HASH-ERR
    title: Missing Protected File
    task: Check missing protected file
    fixtures_dir: %q
    protected_files:
      - does_not_exist.txt
    held_out: false
    rubric_id: owner_constraint
`, absFixtures))

	err = runLevelUpWithScenarioSet(cmdErr, "SKILL-1", "instr", hashErrDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "baseline hash error")
}
