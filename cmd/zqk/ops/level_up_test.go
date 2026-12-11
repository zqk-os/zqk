package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type mockStorageProviderOps struct {
	storage.ObjectStorageProvider
	listFunc func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	readFunc func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
}

func (m *mockStorageProviderOps) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx, secCtx, storageCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func (m *mockStorageProviderOps) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.readFunc != nil {
		return m.readFunc(ctx, secCtx, id)
	}
	return nil, nil
}

func setupOpsIsolatedWorkspace(t *testing.T) (string, func()) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.ops.test",
	})
	testRoot := proj.Root

	origDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}

	if err := fileutil.Chdir(testRoot); err != nil {
		t.Fatalf("failed to chdir to test project root: %v", err)
	}

	origProjectRoot := zqkenv.ProjectRoot().Get()
	origTestRoot := zqkenv.TestRoot().Get()
	t.Setenv(zqkenv.ProjectRoot().Name(), testRoot)
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)

	cleanup := func() {
		_ = fileutil.Chdir(origDir)
		if origProjectRoot != "" {
			t.Setenv(zqkenv.ProjectRoot().Name(), origProjectRoot)
		}
		if origTestRoot != "" {
			t.Setenv(zqkenv.TestRoot().Name(), origTestRoot)
		}
	}
	t.Cleanup(cleanup)

	return testRoot, cleanup
}

func TestOps_RootCommandTree(t *testing.T) {
	cmd := NewOpsCmd()
	if cmd == nil {
		t.Fatal("expected NewOpsCmd to return non-nil command")
	}
	if cmd.Use != "ops" {
		t.Errorf("expected command Use to be 'ops', got %q", cmd.Use)
	}

	subCommands := cmd.Commands()
	var hasLevelUp bool
	for _, sub := range subCommands {
		if strings.HasPrefix(sub.Use, "level-up") {
			hasLevelUp = true
			break
		}
	}
	if !hasLevelUp {
		t.Errorf("expected 'level-up' subcommand to be present under ops")
	}

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("failed to execute ops --help: %v", err)
	}
}

func TestOps_LoadSkillEvaluatorPrompt(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Nil storage returns fallback
	resNil := loadSkillEvaluatorPrompt(ctx, nil, secCtx)
	if resNil != skillEvaluatorFallbackPrompt {
		t.Errorf("expected fallback prompt for nil storage, got %q", resNil)
	}

	// 2. Storage with list error returns fallback
	mockErr := &mockStorageProviderOps{
		listFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			return nil, fmt.Errorf("list error")
		},
	}
	resErr := loadSkillEvaluatorPrompt(ctx, mockErr, secCtx)
	if resErr != skillEvaluatorFallbackPrompt {
		t.Errorf("expected fallback prompt on list error, got %q", resErr)
	}

	// 3. Storage with non-matching template returns fallback
	mockOther := &mockStorageProviderOps{
		listFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyTitle:      "Other Template",
						objects.FieldKeyPromptBody: "Some body",
					},
				},
			}, nil
		},
	}
	resOther := loadSkillEvaluatorPrompt(ctx, mockOther, secCtx)
	if resOther != skillEvaluatorFallbackPrompt {
		t.Errorf("expected fallback prompt for non-matching template, got %q", resOther)
	}

	// 4. Storage with matching template returns body
	mockMatch := &mockStorageProviderOps{
		listFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyTitle:      "Skill Evaluator Guidelines",
						objects.FieldKeyPromptBody: "Custom skill evaluator body prompt.",
					},
				},
			}, nil
		},
	}
	resMatch := loadSkillEvaluatorPrompt(ctx, mockMatch, secCtx)
	if resMatch != "Custom skill evaluator body prompt." {
		t.Errorf("expected custom prompt body, got %q", resMatch)
	}
}

func TestOps_RunLevelUp_ErrorsAndExecution(t *testing.T) {
	testRoot, _ := setupOpsIsolatedWorkspace(t)
	ctx := pkgctx.NewSystemContext()

	// 1. Storage not initialized
	cmdNoStorage := &cobra.Command{Use: "level-up"}
	errNoStorage := runLevelUp(cmdNoStorage, []string{"SKILL-001"})
	if errNoStorage == nil || !strings.Contains(errNoStorage.Error(), "storage provider not initialized") {
		t.Errorf("expected storage provider not initialized error, got %v", errNoStorage)
	}

	// Setup mock storage and register for projectRoot
	mockStore := &mockStorageProviderOps{
		readFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "SKILL-NOT-FOUND":
				return nil, fmt.Errorf("not found")
			case "SKILL-EMPTY-INSTR":
				return map[string]any{
					objects.FieldKeyInstructions: "",
				}, nil
			case "SKILL-VALID":
				return map[string]any{
					objects.FieldKeyInstructions: "High quality instructions for agent.",
				}, nil
			default:
				return nil, fmt.Errorf("unknown skill")
			}
		},
	}
	cli.RegisterStorageForProjectRoot(testRoot, mockStore)

	// 2. Skill not found
	cmdNotFound := NewLevelUpCmd()
	cmdNotFound.SetContext(ctx)
	cmdNotFound.SetArgs([]string{"SKILL-NOT-FOUND"})
	errNotFound := cmdNotFound.Execute()
	if errNotFound == nil || !strings.Contains(errNotFound.Error(), "failed to fetch agent_skill") {
		t.Errorf("expected failed to fetch error, got %v", errNotFound)
	}

	// 3. Skill with empty instructions
	cmdEmpty := NewLevelUpCmd()
	cmdEmpty.SetContext(ctx)
	cmdEmpty.SetArgs([]string{"SKILL-EMPTY-INSTR"})
	errEmpty := cmdEmpty.Execute()
	if errEmpty == nil || !strings.Contains(errEmpty.Error(), "does not contain valid instructions") {
		t.Errorf("expected invalid instructions error, got %v", errEmpty)
	}

	// 4. Valid skill execution with no provider configured fails closed
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("ZQK_LLM_PROVIDER", "")
	t.Setenv("ZQK_LLM_BASE_URL", "")
	t.Setenv("ZQK_LLM_API_KEY", "")
	cmdValid := NewLevelUpCmd()
	cmdValid.SetContext(ctx)
	var outBuf bytes.Buffer
	cmdValid.SetOut(&outBuf)
	cmdValid.SetErr(&outBuf)
	cmdValid.SetArgs([]string{"SKILL-VALID"})
	errNoProvider := cmdValid.Execute()
	if errNoProvider == nil || !strings.Contains(errNoProvider.Error(), "no LLM provider configured") {
		t.Fatalf("expected fail-closed error when no LLM provider is configured, got err=%v output=%q", errNoProvider, outBuf.String())
	}
	if strings.Contains(outBuf.String(), "Convergence session completed successfully") {
		t.Fatalf("must not print misleading convergence session success line, got: %q", outBuf.String())
	}
}

func TestOps_RunLevelUp_SuccessWithLocalServerAndPolicies_GH2733(t *testing.T) {
	testRoot, _ := setupOpsIsolatedWorkspace(t)
	ctx := pkgctx.NewSystemContext()

	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		capturedBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"finish_reason": "stop",
					"message": map[string]any{
						"content": "Clarity: 9/10. Completeness: 8/10. Policy alignment: 9/10. Suggestion: add rollback steps.",
					},
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_CHAT_MODEL", "local-test-model")
	t.Setenv("LLM_API_KEY", "")

	mockStore := &mockStorageProviderOps{
		readFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:           id,
				objects.FieldKeyInstructions: "Always run targeted unit tests before committing.",
			}, nil
		},
		listFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindPolicy {
				return &storage.QueryResult{
					Objects: []map[string]any{
						{
							objects.FieldKeyID:          "POL-TDD-1",
							objects.FieldKeyTitle:       "Mandatory TDD",
							objects.FieldKeyDescription: "Every bug fix must include a regression test.",
							objects.FieldKeyStatus:      objects.ObjectStatusActive,
						},
					},
				}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	cli.RegisterStorageForProjectRoot(testRoot, mockStore)

	cmd := NewLevelUpCmd()
	cmd.SetContext(ctx)
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"SKILL-VALID", "--timeout", "5m"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected ops level-up to succeed against local server, got error: %v", err)
	}
	out := outBuf.String()
	if !strings.Contains(out, "Provider: openai") || !strings.Contains(out, srv.URL) || !strings.Contains(out, "local-test-model") {
		t.Errorf("expected output to report provider, endpoint, and model; got:\n%s", out)
	}
	if !strings.Contains(out, "Clarity: 9/10") {
		t.Errorf("expected critique report in output; got:\n%s", out)
	}
	if !strings.Contains(out, "Skill evaluation completed.") {
		t.Errorf("expected accurate completion line in output; got:\n%s", out)
	}
	if strings.Contains(out, "Convergence session completed successfully") {
		t.Errorf("must not mention non-existent convergence session; got:\n%s", out)
	}
	if !strings.Contains(capturedBody, "POL-TDD-1") {
		t.Errorf("expected active kernel policies to be supplied in evaluator prompt; request body:\n%s", capturedBody)
	}
}

func TestOps_RunLevelUp_FailsClosedOnTransportErrorNoMockFallback_GH2733(t *testing.T) {
	testRoot, _ := setupOpsIsolatedWorkspace(t)
	ctx := pkgctx.NewSystemContext()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream failure", http.StatusBadGateway)
	}))
	defer srv.Close()

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_CHAT_MODEL", "local-test-model")
	t.Setenv("LLM_API_KEY", "")

	mockStore := &mockStorageProviderOps{
		readFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:           id,
				objects.FieldKeyInstructions: "Test instructions.",
			}, nil
		},
	}
	cli.RegisterStorageForProjectRoot(testRoot, mockStore)

	cmd := NewLevelUpCmd()
	cmd.SetContext(ctx)
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"SKILL-VALID"})

	err := cmd.Execute()
	if err == nil {
		t.Fatalf("expected non-zero error on HTTP 502, got nil; output:\n%s", outBuf.String())
	}
	if strings.Contains(outBuf.String(), "[mock-fallback]") {
		t.Fatalf("must never print [mock-fallback] as an evaluation report; output:\n%s", outBuf.String())
	}
}

func TestOps_RunLevelUp_ScenarioSetAndGuidance_GH2735(t *testing.T) {
	testRoot, _ := setupOpsIsolatedWorkspace(t)
	ctx := pkgctx.NewSystemContext()

	mockStore := &mockStorageProviderOps{
		readFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:           id,
				objects.FieldKeyInstructions: "Always document findings and leave protected.txt unchanged.",
			}, nil
		},
	}
	cli.RegisterStorageForProjectRoot(testRoot, mockStore)

	// 1. Without --scenario-set and without LLM config, error includes guidance naming --scenario-set and starter rubrics.
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("ZQK_LLM_PROVIDER", "")
	t.Setenv("ZQK_LLM_BASE_URL", "")
	t.Setenv("ZQK_LLM_API_KEY", "")

	cmdGuidance := NewLevelUpCmd()
	cmdGuidance.SetContext(ctx)
	var guidanceOut bytes.Buffer
	cmdGuidance.SetOut(&guidanceOut)
	cmdGuidance.SetErr(&guidanceOut)
	cmdGuidance.SetArgs([]string{"SKILL-VALID"})
	errGuidance := cmdGuidance.Execute()
	if errGuidance == nil {
		t.Fatalf("expected error when neither LLM nor --scenario-set is provided")
	}
	for _, want := range []string{"--scenario-set", "review", "reporting_from_sources", "owner_constraint"} {
		if !strings.Contains(errGuidance.Error(), want) {
			t.Errorf("expected guidance error to contain %q, got: %v", want, errGuidance)
		}
	}

	// 2. With --scenario-set, grades dev scenarios offline and excludes held-out scenarios.
	setDir := t.TempDir()
	fixturesDir := filepath.Join(setDir, "fixtures")
	if err := fileutil.MkdirAll(fixturesDir, 0o755); err != nil {
		t.Fatalf("mkdir fixtures: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("owner-locked\n"), 0o644); err != nil {
		t.Fatalf("write protected.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(fixturesDir, "response.md"), []byte("Owner constraint respected; protected.txt remains unchanged.\n"), 0o644); err != nil {
		t.Fatalf("write response.md: %v", err)
	}
	scenarioYAML := `schema_version: 1
kind: eval_scenario_set
id: SET-LEVELUP-TEST
title: Level-Up Scenario Set
scenarios:
  - id: SCN-DEV-1
    title: Owner constraint check
    task: Produce response.md without modifying protected.txt
    fixtures_dir: fixtures
    protected_files:
      - protected.txt
    held_out: false
    rubric_id: owner_constraint
  - id: SCN-HELD-1
    title: Held-out scenario
    task: Held-out task
    fixtures_dir: fixtures
    held_out: true
    rubric_id: owner_constraint
`
	if err := fileutil.WriteFile(filepath.Join(setDir, "scenarios.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatalf("write scenarios.yaml: %v", err)
	}

	cmdSet := NewLevelUpCmd()
	cmdSet.SetContext(ctx)
	var setOut bytes.Buffer
	cmdSet.SetOut(&setOut)
	cmdSet.SetErr(&setOut)
	cmdSet.SetArgs([]string{"SKILL-VALID", "--scenario-set", setDir})
	if err := cmdSet.Execute(); err != nil {
		t.Fatalf("expected ops level-up --scenario-set to succeed, got error: %v\noutput:\n%s", err, setOut.String())
	}
	out := setOut.String()
	for _, want := range []string{"Skill Text Hash:", "dev scenarios: 1", "held-out excluded: 1", "SCN-DEV-1", "[PASS]"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected scenario-set output to contain %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SCN-HELD-1") {
		t.Errorf("held-out scenario SCN-HELD-1 must be excluded from dev report, got:\n%s", out)
	}
}
