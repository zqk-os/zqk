package object

import (
	stdctx "context"
	"slices"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedBaselineReverseRefCache(t *testing.T, root string) {
	t.Helper()
	storage.BindReverseReferenceIndexProjectRoot(root)
	baseline := storage.NewReverseReferenceIndexForProject(root)
	baseline.AddReference("BLI-SEED-OTHER", "PRI-SEED-OTHER")
	if err := baseline.SaveCache(root); err != nil {
		t.Fatalf("seed baseline reverse-ref cache: %v", err)
	}
	storage.GetGlobalReverseReferenceIndex().Clear()
	storage.EvictReverseReferenceIndexForProject(root)
	storage.BindReverseReferenceIndexProjectRoot(root)
	if seedDeps := loadFreshDiskDependents(t, root, "PRI-SEED-OTHER"); !slices.Contains(seedDeps, "BLI-SEED-OTHER") {
		t.Fatalf("seeded baseline reverse-ref cache missing BLI-SEED-OTHER for PRI-SEED-OTHER: %v", seedDeps)
	}
}

func loadFreshDiskDependents(t *testing.T, root, targetID string) []string {
	t.Helper()
	fresh := storage.NewReverseReferenceIndexForProject(root)
	loaded, err := fresh.LoadCache(root)
	if err != nil {
		t.Fatalf("LoadCache(%s): %v", root, err)
	}
	if !loaded {
		t.Fatalf("expected persisted reverse-reference-index.json under %s", root)
	}
	return fresh.GetDependents(targetID)
}

func assertFreshStorageSeesRelatedBLI(t *testing.T, root, planID, bliID string, wantPresent bool) {
	t.Helper()
	storage.GetGlobalReverseReferenceIndex().Clear()
	storage.EvictReverseReferenceIndexForProject(root)

	freshStore, err := storage.GetFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("GetFileObjectStorageForTest(%s): %v", root, err)
	}
	t.Cleanup(func() {
		if closeErr := freshStore.Close(); closeErr != nil {
			t.Logf("freshStore.Close: %v", closeErr)
		}
	})
	ctx := stdctx.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	deps := storage.DependentsForID(ctx, freshStore, planID)
	if slices.Contains(deps, bliID) != wantPresent {
		t.Fatalf("fresh DependentsForID(%s) = %v; want %s present=%v", planID, deps, bliID, wantPresent)
	}
	related, err := freshStore.GetRelated(ctx, secCtx, planID, "", 1)
	if err != nil {
		t.Fatalf("fresh GetRelated(%s): %v", planID, err)
	}
	foundRelated := false
	for _, obj := range related {
		if objects.GetString(obj, objects.FieldKeyID) == bliID {
			foundRelated = true
			break
		}
	}
	if foundRelated != wantPresent {
		t.Fatalf("fresh GetRelated(%s) found %s=%v; want %v", planID, bliID, foundRelated, wantPresent)
	}
}

func seedGroomingPlanFixture(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, planID, title string) {
	t.Helper()
	plan := map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   "Plan fixture verifying reverse-reference index persistence.",
		objects.FieldKeyStatus:        objects.ObjectStatusGrooming,
		objects.FieldKeyEpicRefs:      []string{},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plan, objects.ObjectStatusGrooming)
}

func TestRefAdd_DirectAndInvertedPersistReverseReferenceIndexImmediately(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	seedGroomingPlanFixture(t, provider, secCtx, "PRI-REV-PERSIST-001", "Direct Persist Plan")
	seedGroomingPlanFixture(t, provider, secCtx, "PRI-REV-PERSIST-002", "Inverted Persist Plan")

	bliDirect := plannedBLI("BLI-REV-PERSIST-001", "Direct Persist BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "",
	})
	bliInverted := plannedBLI("BLI-REV-PERSIST-002", "Inverted Persist BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "",
	})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliDirect, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliInverted, objectStatusPlanned)

	storage.FlushReverseReferenceIndexPersist()
	seedBaselineReverseRefCache(t, tempDir)

	// 1. Direct ref add: BLI -> PRI
	out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-REV-PERSIST-001", "PRI-REV-PERSIST-001")
	if err != nil {
		t.Fatalf("ref add direct failed: %v\noutput: %s", err, out)
	}
	if deps := loadFreshDiskDependents(t, tempDir, "PRI-REV-PERSIST-001"); !slices.Contains(deps, "BLI-REV-PERSIST-001") {
		t.Fatalf("fresh disk reverse-ref index for PRI-REV-PERSIST-001 = %v; want BLI-REV-PERSIST-001", deps)
	}
	assertFreshStorageSeesRelatedBLI(t, tempDir, "PRI-REV-PERSIST-001", "BLI-REV-PERSIST-001", true)

	// 2. Inverted ref add: PRI -> BLI
	outInv, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "PRI-REV-PERSIST-002", "BLI-REV-PERSIST-002")
	if err != nil {
		t.Fatalf("ref add inverted failed: %v\noutput: %s", err, outInv)
	}
	if deps := loadFreshDiskDependents(t, tempDir, "PRI-REV-PERSIST-002"); !slices.Contains(deps, "BLI-REV-PERSIST-002") {
		t.Fatalf("fresh disk reverse-ref index for PRI-REV-PERSIST-002 = %v; want BLI-REV-PERSIST-002", deps)
	}
	assertFreshStorageSeesRelatedBLI(t, tempDir, "PRI-REV-PERSIST-002", "BLI-REV-PERSIST-002", true)

	// Baseline unrelated edge must remain intact across both mutations.
	if seedDeps := loadFreshDiskDependents(t, tempDir, "PRI-SEED-OTHER"); !slices.Contains(seedDeps, "BLI-SEED-OTHER") {
		t.Fatalf("baseline edge lost after ref add: PRI-SEED-OTHER deps = %v", seedDeps)
	}
}

func TestRefRemove_DirectAndInvertedClearPersistedReverseReferenceIndex(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	seedGroomingPlanFixture(t, provider, secCtx, "PRI-REV-RM-001", "Remove Persist Plan")
	seedBaselineReverseRefCache(t, tempDir)

	bli1 := plannedBLI("BLI-REV-RM-001", "Remove Direct BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "PRI-REV-RM-001",
	})
	bli2 := plannedBLI("BLI-REV-RM-002", "Remove Inverted BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "PRI-REV-RM-001",
	})
	bliKeep := plannedBLI("BLI-REV-RM-KEEP", "Sibling Kept BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "PRI-REV-RM-001",
	})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bli1, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bli2, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliKeep, objectStatusPlanned)
	storage.FlushReverseReferenceIndexPersist()

	// 1. Direct ref remove: BLI -> PRI
	outDirect, err := executeObjectCommand(t, tempDir, provider, "ref", "remove", "BLI-REV-RM-001", "PRI-REV-RM-001")
	if err != nil {
		t.Fatalf("ref remove direct failed: %v\noutput: %s", err, outDirect)
	}
	depsAfterDirect := loadFreshDiskDependents(t, tempDir, "PRI-REV-RM-001")
	if slices.Contains(depsAfterDirect, "BLI-REV-RM-001") {
		t.Fatalf("BLI-REV-RM-001 still present in disk reverse-ref index after direct remove: %v", depsAfterDirect)
	}
	if !slices.Contains(depsAfterDirect, "BLI-REV-RM-002") || !slices.Contains(depsAfterDirect, "BLI-REV-RM-KEEP") {
		t.Fatalf("sibling edges lost after direct remove: %v", depsAfterDirect)
	}
	assertFreshStorageSeesRelatedBLI(t, tempDir, "PRI-REV-RM-001", "BLI-REV-RM-001", false)

	// 2. Inverted ref remove: PRI -> BLI
	outInv, err := executeObjectCommand(t, tempDir, provider, "ref", "remove", "PRI-REV-RM-001", "BLI-REV-RM-002")
	if err != nil {
		t.Fatalf("ref remove inverted failed: %v\noutput: %s", err, outInv)
	}
	depsAfterInv := loadFreshDiskDependents(t, tempDir, "PRI-REV-RM-001")
	if slices.Contains(depsAfterInv, "BLI-REV-RM-002") {
		t.Fatalf("BLI-REV-RM-002 still present in disk reverse-ref index after inverted remove: %v", depsAfterInv)
	}
	if !slices.Contains(depsAfterInv, "BLI-REV-RM-KEEP") {
		t.Fatalf("sibling edge BLI-REV-RM-KEEP lost after inverted remove: %v", depsAfterInv)
	}
	assertFreshStorageSeesRelatedBLI(t, tempDir, "PRI-REV-RM-001", "BLI-REV-RM-KEEP", true)
}

func TestRefAddRemove_IdempotentAndRejectedPreservePersistedIndexIntegrity(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	seedGroomingPlanFixture(t, provider, secCtx, "PRI-REV-NEG-001", "Grooming Plan Negative Boundary")
	sealedPlan := map[string]any{
		objects.FieldKeyID:            "PRI-REV-NEG-SEALED",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Sealed Plan Negative Boundary",
		objects.FieldKeyDescription:   "Sealed plan rejecting un-overridden ref add.",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeyEpicRefs:      []string{},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, sealedPlan, objects.ObjectStatusInProgress)

	bli := plannedBLI("BLI-REV-NEG-001", "Negative Boundary BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "",
	})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bli, objectStatusPlanned)
	storage.FlushReverseReferenceIndexPersist()
	seedBaselineReverseRefCache(t, tempDir)

	if out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-REV-NEG-001", "PRI-REV-NEG-001"); err != nil {
		t.Fatalf("initial ref add failed: %v\n%s", err, out)
	}

	// Idempotent repeat add must preserve both the new edge and baseline edges.
	if out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-REV-NEG-001", "PRI-REV-NEG-001"); err != nil {
		t.Fatalf("idempotent ref add failed: %v\n%s", err, out)
	}

	// Rejected self-reference and sealed-plan reference must fail closed without corrupting disk index.
	if _, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-REV-NEG-001", "BLI-REV-NEG-001"); err == nil {
		t.Fatal("expected self-reference ref add to fail")
	}
	if _, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-REV-NEG-001", "PRI-REV-NEG-SEALED"); err == nil {
		t.Fatal("expected sealed plan ref add without --override to fail")
	}

	// No-op ref remove for an unlinked plan must not remove valid edges.
	if out, err := executeObjectCommand(t, tempDir, provider, "ref", "remove", "BLI-REV-NEG-001", "PRI-REV-NEG-SEALED"); err != nil {
		t.Fatalf("no-op ref remove failed: %v\n%s", err, out)
	}

	if deps := loadFreshDiskDependents(t, tempDir, "PRI-REV-NEG-001"); !slices.Contains(deps, "BLI-REV-NEG-001") {
		t.Fatalf("expected BLI-REV-NEG-001 preserved in PRI-REV-NEG-001 deps, got %v", deps)
	}
	if deps := loadFreshDiskDependents(t, tempDir, "PRI-REV-NEG-SEALED"); slices.Contains(deps, "BLI-REV-NEG-001") {
		t.Fatalf("rejected sealed-plan edge leaked into disk index: %v", deps)
	}
	if seedDeps := loadFreshDiskDependents(t, tempDir, "PRI-SEED-OTHER"); !slices.Contains(seedDeps, "BLI-SEED-OTHER") {
		t.Fatalf("baseline edge corrupted after rejected/idempotent ops: %v", seedDeps)
	}
}

type subprocessFixture struct {
	obj    map[string]any
	status string
}

func subprocessPlanFixtures() []subprocessFixture {
	return []subprocessFixture{
		{
			obj: map[string]any{
				objects.FieldKeyID:            "ACC-REV-SUB-001",
				objects.FieldKeyKind:          objects.KindAccount,
				objects.FieldKeyTitle:         "Subprocess Reverse Ref Account",
				objects.FieldKeyDescription:   "Owner account for workstream fixture.",
				"username":                    "rev-sub-user",
				"account_type":                "human",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			},
			status: objects.ObjectStatusActive,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            "WS-REV-SUB-001",
				objects.FieldKeyKind:          objects.KindWorkstream,
				objects.FieldKeyTitle:         "Subprocess Reverse Ref Workstream",
				objects.FieldKeyDescription:   "Workstream for subprocess reverse-ref persistence test.",
				"entry_point":                 "pkg/storage",
				objects.FieldKeyOwnerRef:      "ACC-REV-SUB-001",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			},
			status: objects.ObjectStatusActive,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            "PER-REV-SUB-001",
				objects.FieldKeyKind:          objects.KindPersona,
				objects.FieldKeyTitle:         "Subprocess Reverse Ref Persona",
				objects.FieldKeyDescription:   "Persona for priority plan activation fixture.",
				"role":                        "Software Engineer",
				objects.FieldKeyStatus:        objects.ObjectStatusProposed,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			},
			status: objects.ObjectStatusProposed,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:             "PRI-REV-SUB-001",
				objects.FieldKeyKind:           objects.KindPriorityPlan,
				objects.FieldKeyTitle:          "Subprocess Reverse Ref Plan",
				objects.FieldKeyDescription:    "Plan for subprocess reverse-ref persistence test.",
				objects.FieldKeyStatus:         objects.ObjectStatusGrooming,
				objects.FieldKeyWorkstreamRefs: []string{"WS-REV-SUB-001"},
				objects.FieldKeyPersonaRefs:    []string{"PER-REV-SUB-001"},
				objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
			},
			status: objects.ObjectStatusGrooming,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            bulkFixtureMilestoneRef,
				objects.FieldKeyKind:          objects.KindMilestone,
				objects.FieldKeyTitle:         "Bulk Fixture Milestone",
				objects.FieldKeyDescription:   "Milestone fixture for subprocess reverse-ref persistence test.",
				objects.FieldKeyStatus:        objects.ObjectStatusNotStarted,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			},
			status: objects.ObjectStatusNotStarted,
		},
	}
}

func seedSubprocessPlanAndBLIFixtures(t *testing.T, root string) {
	t.Helper()
	storage.SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return nil })
	fs, err := storage.GetFileObjectStorage(root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	for _, f := range subprocessPlanFixtures() {
		storage.CreateCASVisible(t, fs, cliCtx, secCtx, f.obj, f.status)
	}

	seedBulkUpdateSupportObjects(t, fs)
	reqObj := map[string]any{
		objects.FieldKeyID:            "REQ-REV-SUB-001",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Subprocess Reverse Ref Requirement",
		objects.FieldKeyDescription:   "Requirement satisfying Hierarchical Chain of Integrity for BLI.",
		objects.FieldKeyPriority:      "p1",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs:  []string{bulkFixtureCriteriaID},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, reqObj, objects.ObjectStatusActive)

	bli := plannedBLI("BLI-REV-SUB-001", "Subprocess Reverse Ref BLI", map[string]any{
		objects.FieldKeyPriorityPlanRef: "",
		objects.FieldKeyRequirementRefs: []string{"REQ-REV-SUB-001"},
	})
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, bli, objectStatusPlanned)

	storage.FlushAllOrFail(t, root)
	if err := fs.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown setup storage: %v", err)
	}
	seedBaselineReverseRefCache(t, root)
}

func TestRefAdd_SubprocessPersistsReverseReferenceIndexForRelatedAndPromote(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()
	seedSubprocessPlanAndBLIFixtures(t, root)

	// Subprocess 1: zqk object ref add BLI-REV-SUB-001 PRI-REV-SUB-001
	cmdAdd := testEnv.CreateCLICommand("object", "ref", "add", "BLI-REV-SUB-001", "PRI-REV-SUB-001", "--allow-degraded")
	outAdd, err := cmdAdd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess ref add failed: %v\noutput: %s", err, string(outAdd))
	}

	diskDeps := loadFreshDiskDependents(t, root, "PRI-REV-SUB-001")
	if !slices.Contains(diskDeps, "BLI-REV-SUB-001") {
		t.Fatalf("disk dependents after subprocess ref add = %v; want BLI-REV-SUB-001", diskDeps)
	}

	// Subprocess 2: zqk object related PRI-REV-SUB-001
	cmdRel := testEnv.CreateCLICommand("object", "related", "PRI-REV-SUB-001", "--format", "json", "--allow-degraded")
	outRel, err := cmdRel.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess object related failed: %v\noutput: %s", err, string(outRel))
	}
	if !strings.Contains(string(outRel), "BLI-REV-SUB-001") {
		t.Errorf("subprocess object related omitted BLI-REV-SUB-001!\ndiskDeps=%v\noutput=%s", diskDeps, string(outRel))
	}

	// Subprocess 3: zqk object promote PRI-REV-SUB-001 --to active
	cmdPromote := testEnv.CreateCLICommand("object", "promote", "PRI-REV-SUB-001", "--to", "active", "--allow-degraded")
	outPromote, err := cmdPromote.CombinedOutput()
	if err != nil {
		t.Errorf("subprocess object promote failed: %v\noutput: %s", err, string(outPromote))
	}
}
