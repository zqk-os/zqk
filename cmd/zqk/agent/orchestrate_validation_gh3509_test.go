package agent

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	gh3509PersonaID   = "PER-GH3509-ENGINEER"
	gh3509ItemID      = "BLI-GH3509-ITEM"
	gh3509CriterionID = "CRIT-GH3509-ADD"
	gh3509TestCaseID  = "TST-GH3509-UNITTEST"
	gh3509Script      = "scripts/run_tests.sh"
)

type gh3509RepoFixture struct {
	goRepo bool
	// boundPathOrID, when set, binds a test case with this path_or_id to the item.
	boundPathOrID string
	// boundStatus overrides the bound test case status (default originated).
	boundStatus    string
	projectSetting string
}

func writeGH3509Files(t *testing.T, root string, files map[string]string) []string {
	t.Helper()
	names := make([]string, 0, len(files))
	for name, body := range files {
		full := filepath.Join(root, name)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(full, []byte(body), paths.DirPerm755))
		names = append(names, name)
	}
	return names
}

func writeGH3509RepoFiles(t *testing.T, root string, goRepo bool) []string {
	t.Helper()
	if goRepo {
		return writeGH3509Files(t, root, map[string]string{
			"go.mod":  "module example.com/gh3509\n\ngo 1.22\n",
			"main.go": "package main\n\nfunc main() {}\n",
		})
	}
	return writeGH3509Files(t, root, map[string]string{
		"README.md":         "# Sample\n\nPython and Markdown project.\n",
		"app.py":            "def add(a, b):\n    return a + b\n",
		"tests/__init__.py": "",
		"tests/test_app.py": "import unittest\nfrom app import add\n\n\nclass T(unittest.TestCase):\n    def test_add(self):\n        self.assertEqual(add(1, 2), 3)\n",
		"docs/guide/use.md": "# Usage\n\nCall add.\n",
		gh3509Script:        "#!/bin/sh\nexec python3 -m unittest discover -s tests\n",
	})
}

func commitGH3509Repo(t *testing.T, root string, files []string) {
	t.Helper()
	runTestGit(t, root, "init", "-b", "main")
	runTestGit(t, root, "config", "user.email", "gh3509@example.com")
	runTestGit(t, root, "config", "user.name", "GH3509 Test")
	runTestGit(t, root, append([]string{"add", "--"}, files...)...)
	runTestGit(t, root, "commit", "-m", "committed work")
}

func writeGH3509ProjectSetting(t *testing.T, root, command string) {
	t.Helper()
	if command == "" {
		return
	}
	body := "agent:\n  validation_command: " + command + "\n"
	cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkLocalConfigFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteSecureFile(cfgPath, []byte(body)))
}

func seedGH3509Kernel(t *testing.T, ctx context.Context, state *orchestratorState, fx gh3509RepoFixture) map[string]any {
	t.Helper()
	require.NoError(t, state.sp.Create(ctx, state.secCtx, map[string]any{
		objects.FieldKeyID: state.planID, objects.FieldKeyKind: objects.KindPriorityPlan,
		objects.FieldKeyTitle: state.title, objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyDescription:   "Priority plan for the GH3509 regression",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, state.sp.Create(ctx, state.secCtx, map[string]any{
		objects.FieldKeyID: gh3509PersonaID, objects.FieldKeyKind: objects.KindPersona,
		objects.FieldKeyTitle: "GH3509 Engineer", objects.FieldKeyName: "GH3509 Engineer",
		objects.FieldKeyRole: "software_engineer", objects.FieldKeyStatus: objects.ObjectStatusApproved,
		objects.FieldKeyDescription: "Engineer persona for the GH3509 regression",
	}))
	item := map[string]any{
		objects.FieldKeyID: gh3509ItemID, objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle:              "GH3509 add helper",
		objects.FieldKeyDescription:        "Implement the add helper in app.py and document it in docs/guide/use.md",
		objects.FieldKeyStatus:             objects.ObjectStatusPlanned,
		objects.FieldKeyAssigneePersonaRef: gh3509PersonaID,
	}
	require.NoError(t, state.sp.Create(ctx, state.secCtx, item))
	if fx.boundPathOrID == "" {
		return item
	}
	status := fx.boundStatus
	if status == "" {
		status = objects.ObjectStatusOriginated
	}
	require.NoError(t, state.sp.Create(ctx, state.secCtx, gh3509Criterion(gh3509CriterionID)))
	require.NoError(t, state.sp.Create(ctx, state.secCtx, gh3509TestCase(gh3509TestCaseID, status, "", fx.boundPathOrID, map[string][]string{
		objects.FieldKeyBacklogItemRefs: {gh3509ItemID},
		objects.FieldKeyCriteriaRefs:    {gh3509CriterionID},
	})))
	return item
}

type gh3509Mint struct {
	// step is the Validation Phase step, nil when absent.
	step    map[string]any
	stdout  string
	notices []map[string]any
}

// mintGH3509Task mints the orchestrated task for one fixture under the given
// --format ("" for the default) and returns its Validation Phase step and output.
func mintGH3509Task(t *testing.T, fx gh3509RepoFixture, format string) (gh3509Mint, error) {
	t.Helper()
	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)
	commitGH3509Repo(t, root, writeGH3509RepoFiles(t, root, fx.goRepo))
	writeGH3509ProjectSetting(t, root, fx.projectSetting)

	var out bytes.Buffer
	cmd := NewOrchestrateCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &out))
	if format != "" {
		require.NoError(t, cmd.Flags().Set(cli.FlagFormat, format))
	}
	state := &orchestratorState{
		cmd: cmd, proc: proc, sp: provider, secCtx: secCtx,
		planID: "PRI-GH3509", title: "GH3509 plan",
		opts:      OrchestrateOptions{SessionID: "SES-GH3509", NoExecute: true},
		testCases: &orchestrationTestCaseIndex{},
	}
	item := seedGH3509Kernel(t, ctx, state, fx)

	taskID, err := mintOrchestratedTaskEnvelope(ctx, state, item)
	minted := gh3509Mint{stdout: out.String(), notices: state.validationNotices.snapshot()}
	if err != nil {
		return minted, err
	}
	task, readErr := provider.Read(ctx, secCtx, taskID)
	require.NoError(t, readErr)
	minted.step = gh3509ValidationStep(task)
	return minted, nil
}

func gh3509ValidationStep(task map[string]any) map[string]any {
	steps, _ := task[objects.FieldKeyTaskSteps].([]any)
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if ok && objects.GetString(step, objects.FieldKeyTitle) == "Validation Phase" {
			return step
		}
	}
	return nil
}

// TestOrchestrateValidationStep_GH3509 reproduces GH #3509: orchestrate attached
// `zqk agent validate` (Go-only) to every technical task, so tasks in non-Go
// repositories always failed validation.
func TestOrchestrateValidationStep_GH3509(t *testing.T) {
	cases := []struct {
		name        string
		fixture     gh3509RepoFixture
		wantCommand string
		wantOutput  []string
	}{
		{
			name:        "python and markdown repo with committed work and a bound test case",
			fixture:     gh3509RepoFixture{boundPathOrID: gh3509Script},
			wantCommand: "test run " + gh3509TestCaseID,
		},
		{
			name:        "python and markdown repo with a project validation setting",
			fixture:     gh3509RepoFixture{projectSetting: gh3509Script},
			wantCommand: gh3509Script,
		},
		{
			name:        "go repository without bound tests keeps agent validate",
			fixture:     gh3509RepoFixture{goRepo: true},
			wantCommand: "agent validate",
		},
		{
			name:       "non-go repository with no validation configured",
			fixture:    gh3509RepoFixture{},
			wantOutput: []string{"No validation configured", gh3509ItemID},
		},
		{
			name:       "non-go repository whose bound test case names a missing go test file",
			fixture:    gh3509RepoFixture{boundPathOrID: "cmd/zqk/system/init_starter_graph_test.go:TestInit"},
			wantOutput: []string{"No validation configured", gh3509TestCaseID + " (missing test file for " + gh3509CriterionID + ")"},
		},
		{
			name:       "non-go repository whose bound test case is still on the draft plane",
			fixture:    gh3509RepoFixture{boundPathOrID: gh3509Script, boundStatus: objects.ObjectStatusConceptual},
			wantOutput: []string{"No validation configured", gh3509TestCaseID + " (draft plane; promote it with"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			minted, err := mintGH3509Task(t, tc.fixture, "")
			require.NoError(t, err)
			if tc.wantCommand == "" {
				require.Nil(t, minted.step, "no Validation Phase step may be attached when none is configured")
				for _, want := range tc.wantOutput {
					require.Contains(t, minted.stdout, want)
				}
				return
			}
			require.NotNil(t, minted.step, "expected a Validation Phase step")
			command := objects.GetString(minted.step, objects.FieldKeyCommand)
			require.True(t, strings.HasSuffix(command, tc.wantCommand), "command=%q want suffix %q", command, tc.wantCommand)
			require.Equal(t, "command_exit_code", objects.GetString(minted.step, "verification_strategy"))
			require.NotContains(t, minted.stdout, "No validation configured")
		})
	}
}

func gh3509Criterion(id string) map[string]any {
	return map[string]any{
		objects.FieldKeyID: id, objects.FieldKeyKind: objects.KindCriteria,
		objects.FieldKeyTitle: "Criterion " + id, objects.FieldKeyCategory: "functional",
		objects.FieldKeyDescription: "The add helper returns the sum of its arguments",
		objects.FieldKeyStatus:      objects.ObjectStatusOriginated, objects.FieldKeySchemaVersion: "2.0.0",
	}
}

func gh3509TestCase(id, status, scope, pathOrID string, refs map[string][]string) map[string]any {
	tc := map[string]any{
		objects.FieldKeyID: id, objects.FieldKeyKind: objects.KindTestCase,
		objects.FieldKeyTitle: "Test case " + id, objects.FieldKeyDescription: "Binding fixture " + id,
		objects.FieldKeyStatus: status,
	}
	if scope != "" {
		tc[objects.FieldKeyScope] = scope
	}
	if pathOrID != "" {
		tc[objects.FieldKeyPathOrID] = pathOrID
	}
	for field, ids := range refs {
		tc[field] = ids
	}
	return tc
}

func TestBoundValidationTestCases_GH3509(t *testing.T) {
	root, provider, secCtx, _, ctx := newBoundaryAgentProcEnv(t)
	writeGH3509RepoFiles(t, root, false)
	const critID = "CRIT-GH3509-BIND"
	originated := objects.ObjectStatusOriginated
	crit := map[string][]string{objects.FieldKeyCriteriaRefs: {critID}}
	require.NoError(t, provider.Create(ctx, secCtx, gh3509Criterion(critID)))
	for _, id := range []string{"TST-GH3509-ITEMREF", "TST-GH3509-CRITREF"} {
		require.NoError(t, provider.Create(ctx, secCtx, gh3509TestCase(id, originated, "", gh3509Script, crit)))
	}
	fwdCrit := gh3509Criterion("CRIT-GH3509-FWD")
	fwdCrit[objects.FieldKeyTestCaseRefs] = []string{"TST-GH3509-CRITREF"}
	require.NoError(t, provider.Create(ctx, secCtx, fwdCrit))
	item := map[string]any{
		objects.FieldKeyID:           gh3509ItemID,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-GH3509-FWD"},
		objects.FieldKeyTestCaseRefs: []any{"TST-GH3509-ITEMREF", "TST-GH3509-MISSING"},
	}
	bindItem := map[string][]string{objects.FieldKeyBacklogItemRefs: {gh3509ItemID}, objects.FieldKeyCriteriaRefs: {critID}}
	listed := []map[string]any{
		gh3509TestCase("TST-GH3509-BOUND", originated, "unit", gh3509Script, bindItem),
		gh3509TestCase("TST-GH3509-CRITBOUND", objects.ObjectStatusActive, "", gh3509Script, map[string][]string{objects.FieldKeyCriteriaRefs: {"CRIT-GH3509-FWD"}}),
		gh3509TestCase("TST-GH3509-ARCHIVED", objects.ObjectStatusArchived, "", gh3509Script, bindItem),
		gh3509TestCase("TST-GH3509-MANUAL", originated, "manual", gh3509Script, bindItem),
		gh3509TestCase("TST-GH3509-NOCRIT", originated, "", gh3509Script, map[string][]string{objects.FieldKeyBacklogItemRefs: {gh3509ItemID}}),
		gh3509TestCase("TST-GH3509-OTHER", originated, "", gh3509Script, map[string][]string{objects.FieldKeyBacklogItemRefs: {"BLI-OTHER"}}),
	}

	conceptual := objects.ObjectStatusConceptual
	drafts := []map[string]any{
		gh3509TestCase("TST-GH3509-DRAFT", conceptual, "", gh3509Script, bindItem),
		gh3509TestCase("TST-GH3509-BOUND", conceptual, "", gh3509Script, bindItem),
		gh3509TestCase("TST-GH3509-DRAFTOTHER", conceptual, "", gh3509Script, map[string][]string{objects.FieldKeyBacklogItemRefs: {"BLI-OTHER"}}),
	}
	set := validationTestCaseSet{listed: listed, drafts: drafts}

	ids, skipped := boundValidationTestCases(ctx, provider, secCtx, root, item, set)
	require.Equal(t, []string{"TST-GH3509-BOUND", "TST-GH3509-CRITBOUND", "TST-GH3509-CRITREF", "TST-GH3509-ITEMREF"}, ids)
	require.Equal(t, []string{
		"TST-GH3509-ARCHIVED (status archived)",
		"TST-GH3509-DRAFT (draft plane; promote it with `" + paths.CLIInvocation("object promote TST-GH3509-DRAFT") + "`)",
		"TST-GH3509-MANUAL (manual scope)",
		"TST-GH3509-MISSING (not found)",
		"TST-GH3509-NOCRIT (no linked criteria to run)",
	}, skipped)
	unboundIDs, unboundSkipped := boundValidationTestCases(ctx, provider, secCtx, root, map[string]any{objects.FieldKeyID: "BLI-UNBOUND"}, set)
	require.Empty(t, unboundIDs)
	require.Empty(t, unboundSkipped)
}

func TestOrchestrateValidationStep_GH3509_PersonaWithoutValidationIsSilent(t *testing.T) {
	steps := buildOrchestratedTaskSteps("PER-COMMUNITY-TPM", orchestrationValidation{command: gh3509Script, source: validationSourceProjectSetting})
	for _, step := range steps {
		require.NotEqual(t, "Validation Phase", objects.GetString(step, objects.FieldKeyTitle))
	}
	steps = buildOrchestratedTaskSteps(gh3509PersonaID, orchestrationValidation{})
	require.Len(t, steps, 1, "an unconfigured validation must not attach a Validation Phase step")
}

func TestOrchestrateValidationStep_GH3509_RejectsShellSyntaxSetting(t *testing.T) {
	for _, setting := range []string{"'pytest && rm -rf build'", "'pytest | tee out.log'", "'pytest; echo ok'"} {
		t.Run(setting, func(t *testing.T) {
			_, err := mintGH3509Task(t, gh3509RepoFixture{projectSetting: setting}, "")
			require.Error(t, err, "setting %s must fail closed", setting)
			require.ErrorIs(t, err, ErrInvalidValidationCommand)
		})
	}
}

func TestOrchestrateValidationStep_GH3509_StructuredFormatCarriesNoticeInResult(t *testing.T) {
	minted, err := mintGH3509Task(t, gh3509RepoFixture{boundPathOrID: "missing/run.sh"}, string(cli.FormatJSON))
	require.NoError(t, err)
	require.Nil(t, minted.step)
	require.NotContains(t, minted.stdout, "No validation configured", "--format json output must stay parseable")
	require.Len(t, minted.notices, 1)
	require.Equal(t, gh3509ItemID, objects.GetString(minted.notices[0], objects.FieldKeyID))
	skipped, _ := minted.notices[0][validationNoticeSkippedKey].([]string)
	require.Len(t, skipped, 1)
	require.True(t, strings.HasPrefix(skipped[0], gh3509TestCaseID+" ("), "skipped=%v", skipped)

	result := map[string]any{objects.FieldKeyStatus: "routed"}
	notices := orchestrationValidationNotices{entries: minted.notices}
	notices.attachTo(result)
	require.Equal(t, minted.notices, result[validationNoticesKey])
	empty := map[string]any{}
	(&orchestrationValidationNotices{}).attachTo(empty)
	require.NotContains(t, empty, validationNoticesKey)
}
