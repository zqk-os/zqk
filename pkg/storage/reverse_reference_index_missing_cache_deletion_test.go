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

func TestReverseReferenceIndex_DeleteWithMissingCacheDoesNotPersistIncompleteCache(t *testing.T) {
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() {
		resetReverseReferenceIndexSyncForTest(t)
	})

	tmpDir := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(tmpDir)
		EvictReverseReferenceIndexForProject(tmpDir)
	})

	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(tmpDir)
	revRefBoundRoot.Store(tmpDir)
	GetGlobalReverseReferenceIndex().setProjectRoot(tmpDir)

	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if fileutil.Exists(cachePath) {
		t.Fatal("expected cache to be absent before deletion")
	}

	updateReverseReferenceIndexOnDeleteForProject(tmpDir, "CRIT-DELETED-NOCACHE")
	FlushPendingReverseReferenceIndexPersist()

	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("deletion with a missing cache marked the index ready")
	}
	ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("loading after deletion with a missing cache marked the index ready-empty")
	}
	if fileutil.Exists(cachePath) {
		data, err := fileutil.ReadFile(cachePath)
		if err != nil {
			t.Fatalf("read cache: %v", err)
		}
		t.Fatalf("deletion with a missing cache persisted an incomplete cache:\n%s", data)
	}
}

func TestReverseReferenceIndex_CUDWithMissingCacheDoesNotPersistIncompleteCache(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(root string)
	}{
		{
			name: "create",
			mutate: func(root string) {
				updateReverseReferenceIndexOnCreateForProject(root, "BLI-NOCACHE-CREATE", map[string]any{
					objects.FieldKeyID:              "BLI-NOCACHE-CREATE",
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyPriorityPlanRef: "PRI-NOCACHE-TARGET",
					objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
				})
			},
		},
		{
			name: "update",
			mutate: func(root string) {
				oldObj := map[string]any{
					objects.FieldKeyID:              "BLI-NOCACHE-UPDATE",
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyPriorityPlanRef: "PRI-NOCACHE-OLD",
					objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
				}
				newObj := map[string]any{
					objects.FieldKeyID:              "BLI-NOCACHE-UPDATE",
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyPriorityPlanRef: "PRI-NOCACHE-NEW",
					objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
				}
				updateReverseReferenceIndexOnUpdateForProject(root, "BLI-NOCACHE-UPDATE", oldObj, newObj)
			},
		},
		{
			name: "delete",
			mutate: func(root string) {
				updateReverseReferenceIndexOnDeleteForProject(root, "BLI-NOCACHE-DELETE")
			},
		},
		{
			name: "id_change",
			mutate: func(root string) {
				obj := map[string]any{
					objects.FieldKeyID:              "BLI-NOCACHE-NEWID",
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyPriorityPlanRef: "PRI-NOCACHE-TARGET",
					objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
				}
				updateReverseReferenceIndexOnIDChangeForProject(root, "BLI-NOCACHE-OLDID", "BLI-NOCACHE-NEWID", obj)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := setupIsolatedReverseRefTempRoot(t)
			BindReverseReferenceIndexProjectRoot(tmpDir)

			cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
			if fileutil.Exists(cachePath) {
				t.Fatalf("expected cache %s absent before %s mutation", cachePath, tc.name)
			}

			tc.mutate(tmpDir)
			FlushPendingReverseReferenceIndexPersist()
			FlushReverseReferenceIndexPersist()

			if revRefPersistTimer.Load() != nil {
				t.Fatalf("%s on missing cache left a pending persist timer armed", tc.name)
			}
			if fileutil.Exists(cachePath) {
				data, err := fileutil.ReadFile(cachePath)
				if err != nil {
					t.Fatalf("read unexpected cache: %v", err)
				}
				t.Fatalf("%s on missing cache persisted partial reverse-reference-index.json:\n%s", tc.name, data)
			}
			if GetGlobalReverseReferenceIndex().IsReady() {
				t.Fatalf("%s on missing cache marked global index ready", tc.name)
			}
			if GetReverseReferenceIndexForProject(tmpDir).IsReady() {
				t.Fatalf("%s on missing cache marked project index ready", tc.name)
			}

			ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
			ensureReverseReferenceIndexLoadedForIndex(GetReverseReferenceIndexForProject(tmpDir), tmpDir)
			if GetGlobalReverseReferenceIndex().IsReady() || GetReverseReferenceIndexForProject(tmpDir).IsReady() {
				t.Fatalf("reloading after %s on missing cache marked index ready", tc.name)
			}
			if fileutil.Exists(cachePath) {
				t.Fatalf("reloading after %s on missing cache unexpectedly created %s", tc.name, cachePath)
			}
		})
	}
}

func seedMissingCacheE2EPlanAndBLI(t *testing.T, root string, ctx context.Context, secCtx *pkgctx.SecurityContext, planID, childID string) {
	t.Helper()
	fs1, err := NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(1): %v", err)
	}
	CreateCASVisible(t, fs1, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Pre-existing Plan Before Cache Invalidation",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)
	CreateCASVisible(t, fs1, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              childID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Pre-existing BLI Referencing Plan",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}, objects.ObjectStatusInProgress)
	if err := FlushListingIndexForProjectRoot(root, objects.KindPriorityPlan); err != nil {
		t.Fatalf("FlushListingIndexForProjectRoot(priority_plan): %v", err)
	}
	if err := FlushListingIndexForProjectRoot(root, objects.KindBacklogItem); err != nil {
		t.Fatalf("FlushListingIndexForProjectRoot(backlog_item): %v", err)
	}
	if err := fs1.Close(); err != nil {
		t.Fatalf("Close fs1: %v", err)
	}
}

func runColdCreateUpdateOnMissingCache(t *testing.T, root string, ctx context.Context, secCtx *pkgctx.SecurityContext, otherBLIID, otherPlanID string) {
	t.Helper()
	fs2, err := NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(2): %v", err)
	}
	CreateCASVisible(t, fs2, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            otherPlanID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Unrelated Plan Created While Cache Missing",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)
	CreateCASVisible(t, fs2, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              otherBLIID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Unrelated BLI Created While Cache Missing",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeyPriorityPlanRef: otherPlanID,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}, objects.ObjectStatusInProgress)
	if err := fs2.Update(ctx, secCtx, otherBLIID, map[string]any{
		objects.FieldKeyTitle: "Unrelated BLI Updated While Cache Missing",
	}); err != nil {
		t.Fatalf("Update %s: %v", otherBLIID, err)
	}
	FlushPendingReverseReferenceIndexPersist()
	FlushReverseReferenceIndexPersist()
	if err := fs2.Close(); err != nil {
		t.Fatalf("Close fs2: %v", err)
	}
}

func TestReverseReferenceIndex_MissingCacheCreateUpdateDoesNotHideExistingDependents(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	if err := paths.EnsureDir(filepath.Join(tmpDir, paths.ProcessBacklogDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir backlog: %v", err)
	}

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	const (
		planID      = "PRI-NOCACHE-E2E-001"
		childID     = "BLI-NOCACHE-E2E-001"
		otherPlanID = "PRI-NOCACHE-E2E-002"
		otherBLIID  = "BLI-NOCACHE-E2E-002"
	)

	seedMissingCacheE2EPlanAndBLI(t, tmpDir, ctx, secCtx, planID, childID)

	// Simulate cache invalidation (missing reverse-reference-index.json) and a cold CLI process.
	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if err := fileutil.Remove(cachePath); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("remove cache: %v", err)
	}
	resetReverseReferenceIndexSyncForTest(t)
	EvictReverseReferenceIndexForProject(tmpDir)

	runColdCreateUpdateOnMissingCache(t, tmpDir, ctx, secCtx, otherBLIID, otherPlanID)

	if fileutil.Exists(cachePath) {
		data, readErr := fileutil.ReadFile(cachePath)
		if readErr != nil {
			t.Fatalf("read unexpected cache: %v", readErr)
		}
		t.Fatalf("Create/Update with missing cache poisoned reverse-reference-index.json:\n%s", data)
	}

	// Fresh CLI process must still discover the pre-existing BLI via DependentsForID fallback.
	resetReverseReferenceIndexSyncForTest(t)
	EvictReverseReferenceIndexForProject(tmpDir)

	freshStore, err := NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(3): %v", err)
	}
	t.Cleanup(func() {
		if closeErr := freshStore.Close(); closeErr != nil {
			t.Logf("freshStore.Close: %v", closeErr)
		}
	})

	deps := DependentsForID(ctx, freshStore, planID)
	if !slices.Contains(deps, childID) {
		t.Fatalf("fresh DependentsForID(%s) = %v, want pre-existing %s included", planID, deps, childID)
	}
}

func TestReverseReferenceIndex_ReadyCachePersistsAllCUDMutationsAcrossReload(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)

	const (
		basePlan  = "PRI-READY-BASE"
		baseBLI   = "BLI-READY-BASE"
		planOne   = "PRI-READY-ONE"
		planTwo   = "PRI-READY-TWO"
		bliID     = "BLI-READY-MUT-001"
		renamedID = "BLI-READY-MUT-002"
	)

	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{baseBLI, basePlan},
	})
	BindReverseReferenceIndexProjectRoot(tmpDir)
	ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
	if !GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("expected seeded reverse-reference index to report IsReady() == true")
	}

	// 1. Create
	createdObj := map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: planOne,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}
	updateReverseReferenceIndexOnCreateForProject(tmpDir, bliID, createdObj)
	FlushPendingReverseReferenceIndexPersist()
	if deps := loadFreshReverseRefDependents(t, tmpDir, planOne); !slices.Contains(deps, bliID) {
		t.Fatalf("after create: reloaded dependents(%s) = %v, want %s", planOne, deps, bliID)
	}

	// 2. Update
	updatedObj := map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: planTwo,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}
	updateReverseReferenceIndexOnUpdateForProject(tmpDir, bliID, createdObj, updatedObj)
	FlushPendingReverseReferenceIndexPersist()
	if deps := loadFreshReverseRefDependents(t, tmpDir, planOne); slices.Contains(deps, bliID) {
		t.Fatalf("after update: stale dependent %s still in %s: %v", bliID, planOne, deps)
	}
	if deps := loadFreshReverseRefDependents(t, tmpDir, planTwo); !slices.Contains(deps, bliID) {
		t.Fatalf("after update: reloaded dependents(%s) = %v, want %s", planTwo, deps, bliID)
	}

	// 3. IDChange
	renamedObj := map[string]any{
		objects.FieldKeyID:              renamedID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: planTwo,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}
	updateReverseReferenceIndexOnIDChangeForProject(tmpDir, bliID, renamedID, renamedObj)
	FlushPendingReverseReferenceIndexPersist()
	depsAfterRename := loadFreshReverseRefDependents(t, tmpDir, planTwo)
	if slices.Contains(depsAfterRename, bliID) {
		t.Fatalf("after id_change: old ID %s still present in %s: %v", bliID, planTwo, depsAfterRename)
	}
	if !slices.Contains(depsAfterRename, renamedID) {
		t.Fatalf("after id_change: renamed ID %s missing from %s: %v", renamedID, planTwo, depsAfterRename)
	}

	// 4. Delete
	updateReverseReferenceIndexOnDeleteForProject(tmpDir, renamedID)
	FlushPendingReverseReferenceIndexPersist()
	if deps := loadFreshReverseRefDependents(t, tmpDir, planTwo); slices.Contains(deps, renamedID) {
		t.Fatalf("after delete: deleted ID %s still present in %s: %v", renamedID, planTwo, deps)
	}
	if baseDeps := loadFreshReverseRefDependents(t, tmpDir, basePlan); !slices.Contains(baseDeps, baseBLI) {
		t.Fatalf("baseline edge %s -> %s lost across ready-cache CUD cycle: %v", baseBLI, basePlan, baseDeps)
	}
}
