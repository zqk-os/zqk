package testrunner_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/rollback"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestRunTestCase_DoubleHookPartialPassNeverCompletesTestCaseReqOrGoal reproduces the real CLI
// hook environment (cmd/zqk/app/root.go) where storage.LifecycleHookHandler triggers
// TryEmitForTestCasesContainingCriterion in addition to RunTestCase's post-loop emission.
// Passing 1 of 3 criteria must NOT drain remaining_open_count or complete test_case, requirement, or goal.
func TestRunTestCase_DoubleHookPartialPassNeverCompletesTestCaseReqOrGoal(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "1")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	sp := proj.FileStorage
	tempDir := proj.Root
	t.Setenv(zqkenv.ProjectRoot().Key, tempDir)

	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Mirror cmd/zqk/app/root.go LifecycleHookHandler behavior.
	storage.SetLifecycleHookHandler(func(hCtx context.Context, kind, fromState, toState string, objectData map[string]any) error {
		pRoot := pkgctx.GetLifecycleProjectRoot(hCtx)
		if pRoot == "" {
			pRoot = tempDir
		}
		getStorage := func(string) (storage.ObjectStorageProvider, bool) { return sp, true }
		if id, _ := objectData[objects.FieldKeyID].(string); id != "" && pRoot != "" {
			lifecycle.ApplyDependencyRefEvents(hCtx, logging.NewEventLogger(hCtx), sp, pRoot, kind, id, fromState, toState, objectData)
		}
		if kind == objects.KindCriteria && pRoot != "" && lifecycle.CriterionStatusMeetsMilestoneGateForMilestone(toState) {
			if critID, _ := objectData[objects.FieldKeyID].(string); critID != "" {
				lifecycle.TryEmitForRequirementsContainingCriterion(hCtx, pRoot, critID, getStorage)
				if toState == objects.ObjectStatusComplete {
					lifecycle.TryEmitForTestCasesContainingCriterion(hCtx, pRoot, critID, getStorage)
				}
			}
		}
		if kind == objects.KindTestCase && toState == objects.ObjectStatusComplete && pRoot != "" {
			for _, reqID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyRequirementRefs]) {
				lifecycle.TryEmitAllCriteriaCompleteForRequirement(hCtx, pRoot, reqID, getStorage)
			}
		}
		return nil
	})
	t.Cleanup(func() { storage.SetLifecycleHookHandler(nil) })

	goalID := "GOAL-3007-PARTIAL"
	reqID := "REQ-3007-PARTIAL"
	tcID := "TST-3007-PARTIAL"
	critIDs := []string{"CRIT-3007-P1", "CRIT-3007-P2", "CRIT-3007-P3"}

	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Goal 3007 Partial",
		objects.FieldKeyDescription: "Goal 3007 Partial Description",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("create goal: %v", err)
	}
	for _, cid := range critIDs {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       "Criterion " + cid,
			objects.FieldKeyDescription: "Criterion description",
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
			objects.FieldKeyCategory:    "test",
		}); err != nil {
			t.Fatalf("create %s: %v", cid, err)
		}
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           reqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Req 3007 Partial",
		objects.FieldKeyDescription:  "Req 3007 Partial Description",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyGoalRefs:     []string{goalID},
		objects.FieldKeyCriteriaRefs: critIDs,
	}); err != nil {
		t.Fatalf("create req: %v", err)
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              tcID,
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyTitle:           "Test 3007 Partial",
		objects.FieldKeyDescription:     "Test 3007 Partial Description",
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
		objects.FieldKeyRequirementRefs: []string{reqID},
		objects.FieldKeyCriteriaRefs:    critIDs,
		objects.FieldKeyVerificationSuites: []string{
			"CRIT-3007-P1: exit 0",
			"CRIT-3007-P2: exit 1",
			"CRIT-3007-P3: exit 1",
		},
	}); err != nil {
		t.Fatalf("create test_case: %v", err)
	}
	if err := lifecycle.SeedRemainingOpenCountFromMembers(ctx, sp, tcID, true); err != nil {
		t.Fatalf("seed remaining_open_count: %v", err)
	}

	res, err := testrunner.RunTestCase(ctx, sp, tempDir, tcID, testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.PassedCriteria != 1 || res.FailedCriteria != 2 || res.Status != "partial" {
		t.Fatalf("expected 1 pass / 2 fail / partial, got %+v", res)
	}
	if res.TestCaseCompleted || res.RequirementCompleted {
		t.Fatalf("partial pass must NOT complete test_case or requirement, got %+v", res)
	}
	if res.RemainingOpenCount != 2 {
		t.Fatalf("expected remaining_open_count=2 after 1/3 pass (even with double hook), got %d", res.RemainingOpenCount)
	}

	tcObj, _ := sp.Read(ctx, secCtx, tcID)
	if tcObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Errorf("test_case status = %v, want active", tcObj[objects.FieldKeyStatus])
	}
	if rem, ok := lifecycle.CoerceNonNegInt(tcObj[objects.FieldKeyRemainingOpenCount]); !ok || rem != 2 {
		t.Errorf("stored remaining_open_count = %v (%T), want 2", tcObj[objects.FieldKeyRemainingOpenCount], tcObj[objects.FieldKeyRemainingOpenCount])
	}
	reqObj, _ := sp.Read(ctx, secCtx, reqID)
	if reqObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Errorf("requirement status = %v, want active", reqObj[objects.FieldKeyStatus])
	}
	goalObj, _ := sp.Read(ctx, secCtx, goalID)
	if goalObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Errorf("goal status = %v, want active", goalObj[objects.FieldKeyStatus])
	}

	// Verify rollback snapshot was captured before mutations.
	metas, listErr := rollback.List(tempDir, 10, 0)
	if listErr != nil {
		t.Fatalf("rollback.List: %v", listErr)
	}
	if len(metas) == 0 {
		t.Fatalf("expected RunTestCase to capture a rollback snapshot before mutating criteria")
	}
}

// TestRunTestCase_CriteriaFilterSubsetAndInt64RemainingCount verifies that running with
// --criteria on a subset of criteria does NOT complete the test_case while other criteria
// remain open, and handles int64/float64 remaining_open_count values cleanly.
func TestRunTestCase_CriteriaFilterSubsetAndInt64RemainingCount(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "1")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	sp := proj.FileStorage
	tempDir := proj.Root
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, cid := range []string{"CRIT-SUB-1", "CRIT-SUB-2"} {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       cid,
			objects.FieldKeyDescription: cid + " desc",
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
			objects.FieldKeyCategory:    "test",
		}); err != nil {
			t.Fatalf("create %s: %v", cid, err)
		}
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           "REQ-SUB-1",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Req Subset",
		objects.FieldKeyDescription:  "Req Subset desc",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs: []string{"CRIT-SUB-1", "CRIT-SUB-2"},
	}); err != nil {
		t.Fatalf("create req: %v", err)
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                 "TST-SUB-1",
		objects.FieldKeyKind:               objects.KindTestCase,
		objects.FieldKeyTitle:              "Test Subset",
		objects.FieldKeyDescription:        "Test Subset desc",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyRequirementRefs:    []string{"REQ-SUB-1"},
		objects.FieldKeyCriteriaRefs:       []string{"CRIT-SUB-1", "CRIT-SUB-2"},
		objects.FieldKeyRemainingOpenCount: int64(2),
		objects.FieldKeyVerificationSuites: []string{
			"CRIT-SUB-1: exit 0",
			"CRIT-SUB-2: exit 0",
		},
	}); err != nil {
		t.Fatalf("create test_case: %v", err)
	}

	res, err := testrunner.RunTestCase(ctx, sp, tempDir, "TST-SUB-1", testrunner.RunOptions{
		CriteriaFilter: []string{"CRIT-SUB-1"},
	})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.PassedCriteria != 1 || res.TotalCriteria != 1 {
		t.Fatalf("expected 1/1 filtered criterion passed, got %d/%d", res.PassedCriteria, res.TotalCriteria)
	}
	if res.TestCaseCompleted || res.RequirementCompleted {
		t.Fatalf("filtered subset pass must NOT complete test_case or requirement, got %+v", res)
	}
	if res.RemainingOpenCount != 1 {
		t.Fatalf("expected RemainingOpenCount=1, got %d", res.RemainingOpenCount)
	}

	tcObj, _ := sp.Read(ctx, secCtx, "TST-SUB-1")
	if tcObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Errorf("test_case status = %v, want active", tcObj[objects.FieldKeyStatus])
	}
}

func TestRunTestCase_DemotedCriterionBeforeReRun_ReSeedsAndGates(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "1")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	sp := proj.FileStorage
	tempDir := proj.Root
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, cid := range []string{"CRIT-DEM-1", "CRIT-DEM-2"} {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       cid,
			objects.FieldKeyDescription: cid + " desc",
			objects.FieldKeyStatus:      objects.ObjectStatusComplete,
			objects.FieldKeyCategory:    "test",
		}); err != nil {
			t.Fatalf("create %s: %v", cid, err)
		}
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                 "TST-DEM-1",
		objects.FieldKeyKind:               objects.KindTestCase,
		objects.FieldKeyTitle:              "Test Demoted Criterion",
		objects.FieldKeyDescription:        "Test Demoted Criterion desc",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs:       []string{"CRIT-DEM-1", "CRIT-DEM-2"},
		objects.FieldKeyRemainingOpenCount: 0, // stale count before demote re-run
		objects.FieldKeyVerificationSuites: []string{
			"CRIT-DEM-1: exit 0",
			"CRIT-DEM-2: exit 1",
		},
	}); err != nil {
		t.Fatalf("create test_case: %v", err)
	}

	// Simulate demoting CRIT-DEM-2 back to awaiting_verification while TST-DEM-1 still had stale remaining_open_count=0.
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "demote CRIT-DEM-2")
	if err := sp.Update(bgCtx, secCtx, "CRIT-DEM-2", map[string]any{objects.FieldKeyStatus: objects.ObjectStatusAwaitingVerification}); err != nil {
		t.Fatalf("demote CRIT-DEM-2: %v", err)
	}

	res, err := testrunner.RunTestCase(ctx, sp, tempDir, "TST-DEM-1", testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.TestCaseCompleted {
		t.Fatalf("test_case must NOT report complete when demoted criterion fails, got %+v", res)
	}
	if res.RemainingOpenCount != 1 {
		t.Fatalf("expected RemainingOpenCount to be re-seeded to 1, got %d", res.RemainingOpenCount)
	}
}

func TestTestRunnerShockwave_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))

	// Full-file clean targets + commit-scoped function targets in legacy files.
	targets := map[string]map[string]bool{
		filepath.Join(repoRoot, "cmd", "zqk", "test", "run.go"):          nil,
		filepath.Join(repoRoot, "pkg", "validation", "qa", "helpers.go"): nil,
		filepath.Join(repoRoot, "pkg", "lifecycle", "remaining_open_count.go"): {
			"remainingOpenCountFrom": true,
			"CoerceNonNegInt":        true,
		},
		filepath.Join(repoRoot, "pkg", "lifecycle", "criterion.go"): {
			"EvaluateTestCaseCriteriaProgress":         true,
			"collectTestCasesForCriterion":             true,
			"TryEmitForTestCasesContainingCriterion":   true,
			"hasCompleteLinkedMilestoneForRequirement": true,
			"collectTestCaseIDsForRequirement":         true,
			"isTestCaseStatusCompleteOrArchived":       true,
			"EvaluateRequirementCompletionReady":       true,
			"TryEmitAllCriteriaCompleteForRequirement": true,
		},
		filepath.Join(repoRoot, "pkg", "lifecycle", "dependency_propagation.go"): {
			"applyDependencyRefEvent":                  true,
			"statusReactiveCompletionPreconditionsMet": true,
			"goalLinkedRequirementsComplete":           true,
		},
		filepath.Join(repoRoot, "pkg", "testrunner", "testrunner.go"): {
			"markCriterionComplete":             true,
			"emitCriterionCompletionShockwaves": true,
			"captureTestRunRollbackSnapshot":    true,
			"RunTestCase":                       true,
			"filterInvocationsByCriteria":       true,
			"buildDryRunResult":                 true,
			"executeTestBatches":                true,
			"runBatchInvocation":                true,
			"finalizeTestCaseCompletion":        true,
		},
		filepath.Join(repoRoot, "pkg", "validation", "go_validator.go"): {
			"validateLifecycleState": true,
		},
	}

	auditor := qa.NewASTAuditor()
	for filePath, scopedFuncs := range targets {
		violations, err := auditor.AuditFile(filePath)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", filePath, err)
		}
		funcRanges := collectFuncLineRanges(t, filePath)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev != "high" && sev != "medium" && sev != "error" {
				continue
			}
			if !lineInScopedFuncs(v.Pos.Line, scopedFuncs, funcRanges) {
				continue
			}
			t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", filePath, v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}
}

type lineRange struct {
	start int
	end   int
}

func collectFuncLineRanges(t *testing.T, filePath string) map[string]lineRange {
	t.Helper()
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		t.Fatalf("ParseFile(%s): %v", filePath, err)
	}
	ranges := make(map[string]lineRange)
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}
		ranges[fn.Name.Name] = lineRange{
			start: fset.Position(fn.Pos()).Line,
			end:   fset.Position(fn.End()).Line,
		}
	}
	return ranges
}

func lineInScopedFuncs(line int, scopedFuncs map[string]bool, ranges map[string]lineRange) bool {
	if scopedFuncs == nil {
		return true
	}
	for fnName := range scopedFuncs {
		if r, ok := ranges[fnName]; ok && line >= r.start && line <= r.end {
			return true
		}
	}
	return false
}
