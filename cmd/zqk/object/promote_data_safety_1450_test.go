package object

import (
	"slices"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPromoteForwardProbeOrder_ProposedDropsCompleteWhenActiveExists(t *testing.T) {
	got := promoteForwardProbeOrder(objects.ObjectStatusProposed, []string{
		objects.ObjectStatusActive,
		objects.ObjectStatusComplete,
	})
	want := []string{objects.ObjectStatusActive}
	if !slices.Equal(got, want) {
		t.Fatalf("promoteForwardProbeOrder(proposed, [active, complete]) = %#v, want %#v", got, want)
	}
}

func TestGoalLifecycle_ProposedDefaultTargetIsActiveNotComplete(t *testing.T) {
	loader := objects.GetGlobalLifecycleLoader()
	lc, err := loader.LoadLifecycle(objects.KindGoal)
	if err != nil {
		t.Fatalf("load goal lifecycle: %v", err)
	}
	targets := objects.PromoteTransitionTargets(lc, objects.ObjectStatusProposed)
	if _, ok := targets[objects.ObjectStatusActive]; !ok {
		t.Fatalf("expected goal proposed -> active to be promote-reachable, got targets=%v", targets)
	}
	if _, ok := targets[objects.ObjectStatusComplete]; ok {
		t.Fatalf("goal proposed -> complete must NOT be manually promote-reachable (auto-only shockwave), got targets=%v", targets)
	}
}

func TestArchiveRecoveryEdges_CriteriaRequirementPriorityPlan(t *testing.T) {
	loader := objects.GetGlobalLifecycleLoader()
	cases := []struct {
		kind        string
		wantTargets []string
	}{
		{kind: objects.KindCriteria, wantTargets: []string{objects.ObjectStatusComplete, "awaiting_verification"}},
		{kind: objects.KindRequirement, wantTargets: []string{objects.ObjectStatusComplete, objects.ObjectStatusActive}},
		{kind: objects.KindPriorityPlan, wantTargets: []string{objects.ObjectStatusComplete, objects.ObjectStatusGrooming, objects.ObjectStatusInProgress}},
	}
	for _, tc := range cases {
		for _, target := range tc.wantTargets {
			valid, err := loader.IsValidTransition(tc.kind, objects.ObjectStatusArchived, target)
			if err != nil || !valid {
				t.Errorf("expected %s to allow recovery transition archived -> %s (valid=%v, err=%v)", tc.kind, target, valid, err)
			}
		}
	}
}

func TestPromoteDataSafety1450_GoalNoAutoArchiveAndImmutableCreatedAt(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()

	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("load field registry: %v", err)
	}
	goalFields, err := fieldRegistry.GetFieldsForKind(objects.KindGoal)
	if err != nil {
		t.Fatalf("get goal fields: %v", err)
	}

	fs, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	const origCreatedAt = "2025-06-15T08:51:43Z"

	// 1. Proposed goal WITHOUT metric/target: bare promote must fail (never fall through to complete).
	incompleteGoalID := "GOAL-SAFE-INCOMPLETE"
	incompleteGoal := createTestObject(objects.KindGoal, incompleteGoalID, goalFields, 0)
	incompleteGoal[objects.FieldKeyStatus] = objects.ObjectStatusProposed
	incompleteGoal[objects.FieldKeyTitle] = "Goal Without Metric Or Target"
	incompleteGoal[objects.FieldKeyDescription] = "A proposed goal that lacks metric and target should not jump to complete."
	incompleteGoal[objects.FieldKeyCreatedAt] = origCreatedAt
	delete(incompleteGoal, objects.FieldKeyMetric)
	delete(incompleteGoal, objects.FieldKeyTarget)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, incompleteGoal, objects.ObjectStatusProposed)

	// 2. Proposed goal WITH metric/target: bare promote advances to active (not complete) and preserves created_at.
	validGoalID := "GOAL-SAFE-VALID"
	validGoal := createTestObject(objects.KindGoal, validGoalID, goalFields, 1)
	validGoal[objects.FieldKeyStatus] = objects.ObjectStatusProposed
	validGoal[objects.FieldKeyTitle] = "Goal With Metric And Target"
	validGoal[objects.FieldKeyDescription] = "A proposed goal with metric and target advances to active on bare promote."
	validGoal[objects.FieldKeyMetric] = "test-metric"
	validGoal[objects.FieldKeyTarget] = "100%"
	validGoal[objects.FieldKeyCreatedAt] = origCreatedAt
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, validGoal, objects.ObjectStatusActive)

	// 3. Complete goal: bare promote must REFUSE to auto-archive and instruct --to archived.
	completeGoalID := "GOAL-SAFE-COMPLETE"
	completeGoal := createTestObject(objects.KindGoal, completeGoalID, goalFields, 2)
	completeGoal[objects.FieldKeyStatus] = objects.ObjectStatusComplete
	completeGoal[objects.FieldKeyTitle] = "Completed Goal Must Not Auto-Archive"
	completeGoal[objects.FieldKeyDescription] = "A completed goal must refuse bare promote and require explicit --to archived."
	completeGoal[objects.FieldKeyMetric] = "test-metric"
	completeGoal[objects.FieldKeyTarget] = "100%"
	completeGoal[objects.FieldKeyCreatedAt] = origCreatedAt
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, completeGoal, objects.ObjectStatusComplete)

	// Stamp known historical created_at on CAS-materialized goals (with validGoal at proposed) before running promote.
	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(cliCtx, "test seed historical created_at"))
	if err := fs.Update(bgCtx, secCtx, validGoalID, map[string]any{
		objects.FieldKeyStatus:    objects.ObjectStatusProposed,
		objects.FieldKeyCreatedAt: origCreatedAt,
	}); err != nil {
		t.Fatalf("seed historical created_at on %s: %v", validGoalID, err)
	}
	if err := fs.Update(bgCtx, secCtx, completeGoalID, map[string]any{
		objects.FieldKeyCreatedAt: origCreatedAt,
	}); err != nil {
		t.Fatalf("seed historical created_at on %s: %v", completeGoalID, err)
	}
	for _, gid := range []string{validGoalID, completeGoalID} {
		preObj, err := fs.Read(cliCtx, secCtx, gid)
		if err != nil {
			t.Fatalf("read pre-promote %s: %v", gid, err)
		}
		if ca, _ := preObj[objects.FieldKeyCreatedAt].(string); ca != origCreatedAt {
			t.Fatalf("pre-promote created_at on %s: got %q, want %q", gid, ca, origCreatedAt)
		}
	}

	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if err := fs.EnsureCLIObjectMutationVisible(flushCtx, []string{objects.KindGoal}); err != nil {
		t.Fatalf("ensure visible: %v", err)
	}

	// Assert 1: incomplete proposed goal fails promote rather than jumping to complete.
	cmdIncomplete := testEnv.CreateCLICommand("object", "promote", incompleteGoalID)
	outIncomplete, errIncomplete := cmdIncomplete.CombinedOutput()
	if errIncomplete == nil {
		t.Fatalf("expected bare promote on incomplete proposed goal to fail, but it succeeded:\n%s", string(outIncomplete))
	}

	// Assert 2: valid proposed goal advances to active (NOT complete) and preserves created_at.
	cmdValid := testEnv.CreateCLICommand("object", "promote", validGoalID)
	outValid, errValid := cmdValid.CombinedOutput()
	if errValid != nil {
		t.Fatalf("expected bare promote on valid proposed goal to succeed, err=%v, out:\n%s", errValid, string(outValid))
	}
	fsCheck, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fsCheck)
	gotValid, err := fsCheck.Read(cliCtx, secCtx, validGoalID)
	if err != nil {
		t.Fatalf("read valid goal: %v", err)
	}
	if st, _ := gotValid[objects.FieldKeyStatus].(string); st != objects.ObjectStatusActive {
		t.Fatalf("expected valid proposed goal to promote to 'active', got %q", st)
	}
	if ca, _ := gotValid[objects.FieldKeyCreatedAt].(string); ca != origCreatedAt {
		t.Fatalf("created_at was rewritten on promote: got %q, want %q", ca, origCreatedAt)
	}

	// Assert 3: bare promote on complete goal refuses to auto-archive and guides to --to archived.
	cmdBareComplete := testEnv.CreateCLICommand("object", "promote", completeGoalID)
	outBareComplete, errBareComplete := cmdBareComplete.CombinedOutput()
	if errBareComplete == nil {
		t.Fatalf("bare promote on complete goal MUST refuse auto-archive, but succeeded:\n%s", string(outBareComplete))
	}
	if !strings.Contains(string(outBareComplete), "--to archived") {
		t.Fatalf("expected bare promote error to instruct '--to archived', got:\n%s", string(outBareComplete))
	}
	gotComplete, err := fsCheck.Read(cliCtx, secCtx, completeGoalID)
	if err != nil {
		t.Fatalf("read complete goal: %v", err)
	}
	if st, _ := gotComplete[objects.FieldKeyStatus].(string); st != objects.ObjectStatusComplete {
		t.Fatalf("complete goal should remain 'complete' after refused bare promote, got %q", st)
	}

	// Assert 4: explicit --to archived succeeds.
	cmdExplicitArchive := testEnv.CreateCLICommand("object", "promote", completeGoalID, "--to", objects.ObjectStatusArchived)
	outExplicitArchive, errExplicitArchive := cmdExplicitArchive.CombinedOutput()
	if errExplicitArchive != nil {
		t.Fatalf("explicit promote --to archived failed: %v, out:\n%s", errExplicitArchive, string(outExplicitArchive))
	}
	fsAfterArchive, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("reopen storage after archive: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fsAfterArchive)
	gotArchived, err := fsAfterArchive.Read(cliCtx, secCtx, completeGoalID)
	if err != nil {
		t.Fatalf("read archived goal: %v", err)
	}
	if st, _ := gotArchived[objects.FieldKeyStatus].(string); st != objects.ObjectStatusArchived {
		t.Fatalf("expected goal status 'archived' after explicit --to archived, got %q", st)
	}
	if ca, _ := gotArchived[objects.FieldKeyCreatedAt].(string); ca != origCreatedAt {
		t.Fatalf("created_at was rewritten on explicit archive promote: got %q, want %q", ca, origCreatedAt)
	}
}
