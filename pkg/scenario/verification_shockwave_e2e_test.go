package scenario

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestVerificationShockwaveE2E validates the "Red TDD phase" constraint:
// A backlog_item cannot be shovel-ready (planned) unless it links to a
// criteria object which is linked to a test_case that is draft, active, or error.
func TestVerificationShockwaveE2E(t *testing.T) {
	// Sequential: setupAppliedConvergenceLifecycleBundle mutates process-global ZQK_TEST_ROOT and storage globals.
	runVerificationShockwaveE2E(t, nil)
}

// TestVerificationShockwaveE2E_WithoutCachedReverseIndex deterministically verifies the
// fast-execution / cold-cache path where reverse-reference-index.json has not yet been
// persisted and the in-memory reverse-reference indexes are not ready before BLI promotion.
func TestVerificationShockwaveE2E_WithoutCachedReverseIndex(t *testing.T) {
	runVerificationShockwaveE2E(t, func(projectRoot string) {
		storage.GetGlobalReverseReferenceIndex().Clear()
		storage.GetReverseReferenceIndexForProject(projectRoot).Clear()
		cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "reverse-reference-index.json")
		_ = fileutil.Remove(cachePath)
	})
}

func runVerificationShockwaveE2E(t *testing.T, beforePromoteWithTest func(projectRoot string)) {
	t.Helper()
	ctx, secCtx, provider, _, projectRoot := setupAppliedConvergenceLifecycleBundle(t)

	// Create a requirement, criteria, and backlog_item via a scenario bundle.
	// Omit the test_case first to prove the promotion is blocked!
	bundleYAML := `
api_version: "zqk.io/v2"
kind: "Bundle"
metadata:
  name: "shockwave-e2e-no-test"
objects:
  goals:
    - id_hint: "GOAL-SHOCK-1"
      title: "Test Goal"
      status: "active"
      authority: "PM"
      target: "Q1"
  requirements:
    - id_hint: "REQ-SHOCK-1"
      title: "Test Requirement"
      status: "active"
      goal_refs: ["GOAL-SHOCK-1"]
      criteria_refs: ["CRIT-SHOCK-1"]
  criteria:
    - id_hint: "CRIT-SHOCK-1"
      title: "Test Criteria"
      status: "awaiting_verification"
      category: "acceptance"
  backlog_items:
    - id_hint: "BLI-SHOCK-1"
      title: "Test Backlog"
      status: "testing"
      priority: "p3"
      criteria_refs: ["CRIT-SHOCK-1"]
`
	summary, err := ApplyScenarioBundle(ctx, projectRoot, bytes.NewBufferString(bundleYAML), ApplyObjectsOnly, &ApplyOptions{Storage: provider})
	if err != nil {
		t.Fatalf("Failed to apply initial bundle: %v", err)
	}

	bliID := summary.HintToID["BLI-SHOCK-1"]
	if bliID == "" {
		t.Fatalf("Failed to extract BLI ID from summary")
	}
	critID := summary.HintToID["CRIT-SHOCK-1"]
	if critID == "" {
		t.Fatalf("Failed to extract CRIT ID from summary")
	}

	// Create an active priority_plan and link BLI-SHOCK-1 to it so the Plan 345 grooming
	// drift guard allows testing->in_progress once the red TDD test_case is added.
	planID := "PRI-SHOCK-1"
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     planID,
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Shockwave E2E Plan",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}, objects.ObjectStatusActive)

	// Try to promote the BLI to "in_progress". It should FAIL because there is no red test case!
	obj, err := provider.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("Failed to read BLI: %v", err)
	}
	obj[objects.FieldKeyPriorityPlanRef] = planID
	if err := provider.Update(ctx, secCtx, bliID, obj); err != nil {
		t.Fatalf("Failed to link BLI to priority_plan: %v", err)
	}

	obj, err = provider.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("Failed to re-read BLI: %v", err)
	}
	obj[objects.FieldKeyStatus] = "in_progress"
	err = provider.Update(ctx, secCtx, bliID, obj)
	if err == nil {
		t.Fatalf("Expected BLI promotion to 'in_progress' to fail due to missing red TDD test, but it succeeded!")
	}
	if !strings.Contains(err.Error(), "tdd red phase") && !strings.Contains(err.Error(), "Must link to a criteria object which is linked to an active but failing test_case") {
		t.Fatalf("Expected red TDD test validation error, got: %v", err)
	}

	// Bind test_case with the remapped criteria ID. Use status=active so the object
	// materializes on the CAS plane with the criteria/BLI (draft-plane TST refs are
	// invisible to DependentsLookup / tdd-red-phase from CAS objects).
	bundleTestYAML := fmt.Sprintf(`
api_version: "zqk.io/v2"
kind: "Bundle"
metadata:
  name: "shockwave-e2e-with-test"
objects:
  test_cases:
    - id_hint: "TST-SHOCK-1"
      title: "Integration Test"
      status: "active"
      criteria_refs: [%q]
`, critID)
	testSummary, err := ApplyScenarioBundle(ctx, projectRoot, bytes.NewBufferString(bundleTestYAML), ApplyObjectsOnly, &ApplyOptions{Storage: provider})
	if err != nil {
		t.Fatalf("Failed to apply test bundle: %v", err)
	}
	tcID := testSummary.HintToID["TST-SHOCK-1"]
	if tcID == "" && len(testSummary.CreatedTestCaseIDs) > 0 {
		tcID = testSummary.CreatedTestCaseIDs[0]
	}
	if tcID == "" {
		t.Fatalf("Failed to extract TST ID from test bundle summary")
	}

	if beforePromoteWithTest != nil {
		beforePromoteWithTest(projectRoot)
	}

	// Flush reverse-reference index so DependentsLookup sees the new criteria_refs edge.
	storage.BindReverseReferenceIndexProjectRoot(projectRoot)
	deps := storage.DependentsForID(ctx, provider, critID)
	found := false
	for _, d := range deps {
		if d == tcID || strings.HasPrefix(d, "TST-") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected DependentsForID(%s) to include %s after active test_case bind; got %v", critID, tcID, deps)
	}

	if beforePromoteWithTest != nil {
		beforePromoteWithTest(projectRoot)
	}

	obj, err = provider.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("Failed to re-read BLI before promotion: %v", err)
	}

	// Try to promote the BLI again!
	obj[objects.FieldKeyStatus] = "in_progress"
	err = provider.Update(ctx, secCtx, bliID, obj)
	if err != nil {
		t.Fatalf("Expected BLI promotion to succeed after test_case was added, but failed: %v", err)
	}
}
