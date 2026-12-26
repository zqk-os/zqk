package storage

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedDiskReverseRefSnapshot(t *testing.T, root string, edges [][2]string) {
	t.Helper()
	snapshot := NewReverseReferenceIndexForProject(root)
	for _, edge := range edges {
		snapshot.AddReference(edge[0], edge[1])
	}
	if err := snapshot.SaveCache(root); err != nil {
		t.Fatalf("SaveCache(%s): %v", root, err)
	}
	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(root)
	revRefBoundRoot.Store(emptyValue)
}

func loadFreshReverseRefDependents(t *testing.T, root, targetID string) []string {
	t.Helper()
	fresh := NewReverseReferenceIndexForProject(root)
	loaded, err := fresh.LoadCache(root)
	if err != nil {
		t.Fatalf("LoadCache(%s): %v", root, err)
	}
	if !loaded {
		t.Fatalf("expected persisted reverse-reference cache under %s", root)
	}
	return fresh.GetDependents(targetID)
}

func setupIsolatedReverseRefTempRoot(t *testing.T) string {
	t.Helper()
	resetReverseReferenceIndexSyncForTest(t)
	tmpDir := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(tmpDir)
		StopHighVolumeEventCachePersistForTest(tmpDir)
		EvictReverseReferenceIndexForProject(tmpDir)
		resetReverseReferenceIndexSyncForTest(t)
	})
	return tmpDir
}

func TestUpdateReverseReferenceIndex_LoadsBeforeRemoveAndPersistsImmediately(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)

	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-KEEP-001", "PRI-PERSIST-001"},
		{"BLI-DROP-001", "PRI-PERSIST-001"},
	})
	// Leave global index unloaded (deferredLoad=false, isReady=false) while binding root.
	revRefBoundRoot.Store(tmpDir)
	GetGlobalReverseReferenceIndex().setProjectRoot(tmpDir)

	oldObj := map[string]any{
		objects.FieldKeyID:              "BLI-DROP-001",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: "PRI-PERSIST-001",
	}
	newObj := map[string]any{
		objects.FieldKeyID:   "BLI-DROP-001",
		objects.FieldKeyKind: objects.KindBacklogItem,
	}
	updateReverseReferenceIndexOnUpdateForProject(tmpDir, "BLI-DROP-001", oldObj, newObj)
	if err := FlushPendingReverseReferenceIndexPersistForProject(tmpDir); err != nil {
		t.Fatalf("FlushPendingReverseReferenceIndexPersistForProject: %v", err)
	}

	deps := loadFreshReverseRefDependents(t, tmpDir, "PRI-PERSIST-001")
	if slices.Contains(deps, "BLI-DROP-001") {
		t.Fatalf("removed edge BLI-DROP-001 was resurrected in persisted index: %v", deps)
	}
	if !slices.Contains(deps, "BLI-KEEP-001") {
		t.Fatalf("unrelated sibling edge BLI-KEEP-001 was lost: %v", deps)
	}
}

func TestEnsureCLIObjectMutationVisible_FlushesReverseRefAddAndRemove(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	fs, err := NewFileObjectStorageForTesting(t, tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTesting: %v", err)
	}

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	plan := map[string]any{
		objects.FieldKeyID:            "PRI-VIS-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Durability Reverse Ref Plan",
		objects.FieldKeyDescription:   "Plan verifying reverse-ref persistence during durability flush.",
		objects.FieldKeyStatus:        objects.ObjectStatusGrooming,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := fs.Create(ctx, secCtx, plan); err != nil {
		t.Fatalf("create plan: %v", err)
	}
	bli := map[string]any{
		objects.FieldKeyID:            "BLI-VIS-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Durability Reverse Ref BLI",
		objects.FieldKeyDescription:   "Backlog item verifying reverse-ref persistence during durability flush.",
		objects.FieldKeyStatus:        objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := fs.Create(ctx, secCtx, bli); err != nil {
		t.Fatalf("create bli: %v", err)
	}

	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-BASE-001", "PRI-BASE-001"},
	})
	BindReverseReferenceIndexProjectRoot(tmpDir)

	if err := fs.Update(ctx, secCtx, "BLI-VIS-001", map[string]any{
		objects.FieldKeyPriorityPlanRef: "PRI-VIS-001",
	}); err != nil {
		t.Fatalf("update add priority_plan_ref: %v", err)
	}
	if err := fs.EnsureCLIObjectMutationVisible(ctx, []string{objects.KindBacklogItem}); err != nil {
		t.Fatalf("EnsureCLIObjectMutationVisible after add: %v", err)
	}

	depsAfterAdd := loadFreshReverseRefDependents(t, tmpDir, "PRI-VIS-001")
	if !slices.Contains(depsAfterAdd, "BLI-VIS-001") {
		t.Fatalf("expected BLI-VIS-001 in persisted dependents after add, got %v", depsAfterAdd)
	}
	if baseDeps := loadFreshReverseRefDependents(t, tmpDir, "PRI-BASE-001"); !slices.Contains(baseDeps, "BLI-BASE-001") {
		t.Fatalf("baseline edge lost after add: %v", baseDeps)
	}

	if err := fs.Update(ctx, secCtx, "BLI-VIS-001", map[string]any{
		objects.FieldKeyPriorityPlanRef: FieldUnset,
	}); err != nil {
		t.Fatalf("update unset priority_plan_ref: %v", err)
	}
	if err := fs.EnsureCLIObjectMutationVisible(ctx, []string{objects.KindBacklogItem}); err != nil {
		t.Fatalf("EnsureCLIObjectMutationVisible after remove: %v", err)
	}

	depsAfterRemove := loadFreshReverseRefDependents(t, tmpDir, "PRI-VIS-001")
	if slices.Contains(depsAfterRemove, "BLI-VIS-001") {
		t.Fatalf("expected BLI-VIS-001 cleared from persisted dependents after remove, got %v", depsAfterRemove)
	}
}

func TestFlushPendingReverseReferenceIndexPersistForProject_NegativeAndRaceBoundaries(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)

	BindReverseReferenceIndexProjectRoot(tmpDir)
	// 1. Read-only / no-mutation path must not write reverse-reference-index.json.
	if err := FlushPendingReverseReferenceIndexPersistForProject(tmpDir); err != nil {
		t.Fatalf("read-only flush error: %v", err)
	}
	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if fileutil.Exists(cachePath) {
		t.Fatalf("read-only flush unexpectedly created %s", cachePath)
	}

	// 2. Timer-fired race boundary: ready index with mutation sequence advanced while timer pointer cleared.
	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-BASE-RACE", "PRI-BASE-RACE"},
	})
	BindReverseReferenceIndexProjectRoot(tmpDir)
	ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
	if !GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("expected seeded reverse-reference index to be ready")
	}
	GetGlobalReverseReferenceIndex().AddReference("BLI-RACE-001", "PRI-RACE-001")
	scheduleReverseReferenceIndexPersist(tmpDir)
	if old := revRefPersistTimer.Swap(nil); old != nil {
		old.Stop()
	}
	if err := FlushPendingReverseReferenceIndexPersistForProject(tmpDir); err != nil {
		t.Fatalf("flush after cleared timer: %v", err)
	}
	if deps := loadFreshReverseRefDependents(t, tmpDir, "PRI-RACE-001"); !slices.Contains(deps, "BLI-RACE-001") {
		t.Fatalf("expected BLI-RACE-001 persisted despite cleared timer race, got %v", deps)
	}

	// 3. Unbound project root must be a safe no-op.
	StopReverseReferenceIndexPersistForTest(tmpDir)
	if err := FlushPendingReverseReferenceIndexPersistForProject(tmpDir); err != nil {
		t.Fatalf("unbound root flush returned error: %v", err)
	}
}
