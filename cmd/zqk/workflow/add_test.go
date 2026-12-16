package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestWorkflowAddCommand(t *testing.T) {
	t.Parallel()
	env := object.SetupTestEnvironment(t)
	cliBinary := env.CLIBinary
	tmpDir := env.TestRoot

	storageProvider, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, storageProvider)

	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Create a goal
	goalID := "GOAL-WORKFLOW-ADD"
	goal := map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        "goal",
		objects.FieldKeyTitle:       "Workflow Add Goal Test",
		objects.FieldKeyDescription: "Verify workflow add command goal requirement",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyNamespaceID: "zqk:kernel",
	}
	if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, goal); err != nil {
		t.Fatalf("failed to create goal: %v", err)
	}

	criterionID := "CRIT-WORKFLOW-ADD"
	criterion := map[string]any{
		objects.FieldKeyID:          criterionID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Workflow add acceptance criterion",
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyDescription: "Workflow add may plan a backlog item with explicit acceptance criteria",
		objects.FieldKeyStatus:      objects.ObjectStatusValidated,
		objects.FieldKeyNamespaceID: "zqk:kernel",
	}
	if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, criterion); err != nil {
		t.Fatalf("failed to create criterion: %v", err)
	}

	// 2. Create a backlog item in exploring status
	bliID := "BLI-WORKFLOW-ADD"
	bli := map[string]any{
		objects.FieldKeyID:           bliID,
		objects.FieldKeyKind:         "backlog_item",
		objects.FieldKeyTitle:        "Workflow Add BLI Test",
		objects.FieldKeyDescription:  "Verify workflow add command linkage",
		objects.FieldKeyStatus:       objects.ObjectStatusExploring,
		objects.FieldKeyGoalRefs:     []any{goalID},
		objects.FieldKeyCriteriaRefs: []any{criterionID},
		objects.FieldKeyNamespaceID:  "zqk:kernel",
	}
	if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, bli); err != nil {
		t.Fatalf("failed to create backlog item: %v", err)
	}

	// Flush per-project CAS listing indexes to make sure they are visible to the CLI subprocess
	indexQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(tmpDir)
	_ = indexQueue.FlushKind("goal", 2*time.Second)
	_ = indexQueue.FlushKind(objects.KindCriteria, 2*time.Second)
	_ = indexQueue.FlushKind("backlog_item", 2*time.Second)

	// Shutdown the in-process storage before spawning the CLI command to avoid file locks
	shutCtx, cancelShut := context.WithTimeout(context.Background(), 10*time.Second)
	if err := storageProvider.Shutdown(shutCtx); err != nil {
		t.Fatalf("failed to shutdown in-process storage: %v", err)
	}
	cancelShut()

	t.Run("Workflow add automatically scaffolds priority plan and milestone", func(t *testing.T) {
		// AllowCIOverrides removed (PRI-ENV-SIGNED-LOGIN-001): no --override in automated tests.
		cmd := testkit.ManagedCommand(t, t.Context(), cliBinary, "workflow", "add", bliID, "3")
		zqkenv.WireExecForIsolatedProjectWithExtras(cmd, tmpDir)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("workflow add command failed: %v\nOutput: %s", err, string(output))
		}

		// Verify output message shows scaffolding and successful addition
		outStr := string(output)
		if !strings.Contains(outStr, "Scaffolding new plan") {
			t.Errorf("expected output to contain 'Scaffolding new plan', got: %s", outStr)
		}
		if !strings.Contains(outStr, "added to plan") {
			t.Errorf("expected output to contain 'added to plan', got: %s", outStr)
		}

		// Invalidate process-local caches before reopening storage so cross-process
		// mutations performed by the CLI subprocess are never masked by stale entries.
		objectidcache.GetGlobalObjectIDCache().Invalidate(bliID)
		storage.InvalidateListCacheForKind("backlog_item")

		// Recreate storage to verify updates
		verifyStorage, err := storage.NewFileObjectStorageForTest(tmpDir)
		if err != nil {
			t.Fatalf("failed to recreate storage: %v", err)
		}
		defer func() {
			_ = verifyStorage.Shutdown(context.Background())
		}()
		verifyStorage.InvalidateCachesForKind("backlog_item")

		updatedBli, err := verifyStorage.Read(pkgctx.NewSystemContext(), secCtx, bliID)
		if err != nil {
			t.Fatalf("failed to read backlog item: %v", err)
		}

		// Verify plan ref starts with PRI-AUTO-
		planRef, _ := updatedBli[objects.FieldKeyPriorityPlanRef].(string)
		if !strings.HasPrefix(planRef, "PRI-AUTO-") {
			t.Errorf("expected priority_plan_ref starting with PRI-AUTO-, got %s", planRef)
		}

		// Verify milestone ref was auto-resolved and starts with MIL-AUTO-
		mRefsRaw, ok := updatedBli[objects.FieldKeyMilestoneRefs]
		if !ok || mRefsRaw == nil {
			t.Fatalf("expected milestone_refs list to be present")
		}
		mRefs, _ := mRefsRaw.([]any)
		if len(mRefs) != 1 || !strings.HasPrefix(mRefs[0].(string), "MIL-AUTO-") {
			t.Errorf("expected milestone_refs to contain auto-scaffolded milestone, got %v", mRefs)
		}

		// Verify priority was defaulted to medium
		priority, _ := updatedBli[objects.FieldKeyPriority].(string)
		if priority != "medium" {
			t.Errorf("expected priority = medium, got %s", priority)
		}
		tier, _ := updatedBli[objects.FieldKeyPriorityTier].(string)
		if tier != "P2" {
			t.Errorf("expected priority_tier = P2, got %s", tier)
		}

		// Verify status toggled to planned
		status, _ := updatedBli[objects.FieldKeyStatus].(string)
		if status != "planned" {
			t.Errorf("expected status = planned, got %s", status)
		}
	})

	t.Run("Workflow add links to existing priority plan", func(t *testing.T) {
		// 1. Re-open/recreate storage to set up a new plan and backlog item
		storageProvider, err := storage.NewFileObjectStorageForTest(tmpDir)
		if err != nil {
			t.Fatalf("failed to recreate storage: %v", err)
		}
		testkit.RegisterStorageTestCleanup(t, tmpDir, storageProvider)

		planID := "PRI-EXISTING-ADD"
		plan := map[string]any{
			objects.FieldKeyID:          planID,
			objects.FieldKeyKind:        "priority_plan",
			objects.FieldKeyTitle:       "Existing Plan Test",
			objects.FieldKeyDescription: "Verify workflow add links to existing plan",
			objects.FieldKeyStatus:      objects.ObjectStatusGrooming,
			objects.FieldKeyNamespaceID: "zqk:kernel",
		}
		if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, plan); err != nil {
			t.Fatalf("failed to create priority plan: %v", err)
		}

		milestoneID := "MIL-EXISTING-ADD"
		milestone := map[string]any{
			objects.FieldKeyID:                milestoneID,
			objects.FieldKeyKind:              "milestone",
			objects.FieldKeyTitle:             "Existing Milestone Test",
			objects.FieldKeyDescription:       "Verify milestone links",
			objects.FieldKeyStatus:            objects.ObjectStatusInProgress,
			objects.FieldKeyRelatedObjectRefs: []any{planID},
			objects.FieldKeyNamespaceID:       "zqk:kernel",
		}
		if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, milestone); err != nil {
			t.Fatalf("failed to create milestone: %v", err)
		}

		bliID2 := "BLI-WORKFLOW-ADD2"
		bli := map[string]any{
			objects.FieldKeyID:           bliID2,
			objects.FieldKeyKind:         "backlog_item",
			objects.FieldKeyTitle:        "Workflow Add BLI Test 2",
			objects.FieldKeyDescription:  "Verify linkage to existing plan",
			objects.FieldKeyStatus:       objects.ObjectStatusExploring,
			objects.FieldKeyGoalRefs:     []any{goalID},
			objects.FieldKeyCriteriaRefs: []any{criterionID},
			objects.FieldKeyNamespaceID:  "zqk:kernel",
		}
		if err := storageProvider.Create(pkgctx.NewSystemContext(), secCtx, bli); err != nil {
			t.Fatalf("failed to create backlog item: %v", err)
		}

		indexQueue2 := caspkg.GetListingIndexWriteQueueForProjectRoot(tmpDir)
		_ = indexQueue2.FlushKind("priority_plan", 2*time.Second)
		_ = indexQueue2.FlushKind("milestone", 2*time.Second)
		_ = indexQueue2.FlushKind("backlog_item", 2*time.Second)

		shutCtx, cancelShut := context.WithTimeout(context.Background(), 10*time.Second)
		if err := storageProvider.Shutdown(shutCtx); err != nil {
			t.Fatalf("failed to shutdown storage: %v", err)
		}
		cancelShut()

		// Pass --milestone explicitly: list-based discovery of priority_plan_refs can miss
		// freshly created milestones depending on listing-index timing under the CLI subprocess.
		cmd := testkit.ManagedCommand(t, t.Context(), cliBinary, "workflow", "add", bliID2, planID,
			"--milestone", milestoneID)
		zqkenv.WireExecForIsolatedProjectWithExtras(cmd, tmpDir)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("workflow add command failed: %v\nOutput: %s", err, string(output))
		}

		// Invalidate process-local caches before reopening storage so cross-process
		// mutations performed by the CLI subprocess are never masked by stale entries.
		objectidcache.GetGlobalObjectIDCache().Invalidate(bliID2)
		storage.InvalidateListCacheForKind("backlog_item")

		verifyStorage, err := storage.NewFileObjectStorageForTest(tmpDir)
		if err != nil {
			t.Fatalf("failed to recreate storage: %v", err)
		}
		defer func() {
			_ = verifyStorage.Shutdown(context.Background())
		}()
		verifyStorage.InvalidateCachesForKind("backlog_item")

		updatedBli, err := verifyStorage.Read(pkgctx.NewSystemContext(), secCtx, bliID2)
		if err != nil {
			t.Fatalf("failed to read backlog item: %v", err)
		}

		planRef, _ := updatedBli[objects.FieldKeyPriorityPlanRef].(string)
		if planRef != planID {
			t.Errorf("expected priority_plan_ref = %s, got %s", planID, planRef)
		}

		mRefsRaw, ok := updatedBli[objects.FieldKeyMilestoneRefs]
		if !ok || mRefsRaw == nil {
			t.Fatalf("expected milestone_refs list to be present")
		}
		mRefs, _ := mRefsRaw.([]any)
		if len(mRefs) != 1 || mRefs[0].(string) != milestoneID {
			t.Errorf("expected milestone_refs to contain %s, got %v", milestoneID, mRefs)
		}
	})
}

func TestWorkflowAdd_InvalidIDLeavesNoOrphansAndCleanError(t *testing.T) {
	t.Parallel()
	env := object.SetupTestEnvironment(t)
	cliBinary := env.CLIBinary
	tmpDir := env.TestRoot

	cmd := testkit.ManagedCommand(t, t.Context(), cliBinary, "workflow", "add", "BLI-NOPE-1")
	zqkenv.WireExecForIsolatedProjectWithExtras(cmd, tmpDir)
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected error for missing BLI-NOPE-1, got nil; output: %s", string(output))
	}
	outStr := string(output)
	if strings.Contains(outStr, "%!(EXTRA") {
		t.Errorf("error text must not contain malformed format directive, got: %s", outStr)
	}
	if !strings.Contains(outStr, "object not found") {
		t.Errorf("expected 'object not found' in error output, got: %s", outStr)
	}

	verifyStorage, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, verifyStorage)
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, kind := range []string{"goal", "priority_plan", "milestone"} {
		list, listErr := verifyStorage.List(pkgctx.NewSystemContext(), secCtx, pkgctx.NewStorageContext(), storage.ListFilter{Kind: kind})
		if listErr != nil {
			t.Fatalf("list %s: %v", kind, listErr)
		}
		for _, obj := range list.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			if strings.Contains(id, "-AUTO-") {
				t.Errorf("workflow add left orphan %s object behind: %s", kind, id)
			}
		}
	}
}
