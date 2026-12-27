package storage

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testRestartPlanID  = "PRI-test-plan-001"
	testRestartChildID = "BLI-test-child-001"
)

func resetReverseReferenceIndexSyncForTest(t *testing.T) {
	t.Helper()
	if old := revRefPersistTimer.Swap(nil); old != nil {
		old.Stop()
	}
	revRefBoundRoot.Store(emptyValue)
	GetGlobalReverseReferenceIndex().Clear()
}

func resetReverseRefSyncWithCleanup(t *testing.T) {
	t.Helper()
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() { resetReverseReferenceIndexSyncForTest(t) })
}

func setupReverseRefSyncTestDir(t *testing.T) string {
	t.Helper()
	resetReverseRefSyncWithCleanup(t)
	return t.TempDir()
}

func setupUnreadableReverseRefSyncTest(t *testing.T) string {
	t.Helper()
	resetReverseRefSyncWithCleanup(t)
	return reverseReferenceIndexUnreadableCacheRoot(t)
}

func clearReverseRefIndexForRoot(root string) {
	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(root)
	revRefBoundRoot.Store(emptyValue)
}

func seedReadyReverseReferenceCacheForTest(t *testing.T, root string) {
	t.Helper()
	baseline := NewReverseReferenceIndexForProject(root)
	baseline.AddReference("BLI-seed-baseline", "PRI-seed-baseline")
	if err := baseline.SaveCache(root); err != nil {
		t.Fatalf("seed baseline reverse-ref cache: %v", err)
	}
	clearReverseRefIndexForRoot(root)
}

func setupSeededReverseRefSyncTestDir(t *testing.T) string {
	t.Helper()
	tmpDir := setupReverseRefSyncTestDir(t)
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(tmpDir)
		EvictReverseReferenceIndexForProject(tmpDir)
	})
	seedReadyReverseReferenceCacheForTest(t, tmpDir)
	BindReverseReferenceIndexProjectRoot(tmpDir)
	return tmpDir
}

func reloadReverseRefIndexForTest(root string) {
	clearReverseRefIndexForRoot(root)
	BindReverseReferenceIndexProjectRoot(root)
}

func setupSeededPlanChildRef(t *testing.T, planID, childID string) string {
	t.Helper()
	tmpDir := setupSeededReverseRefSyncTestDir(t)
	updateReverseReferenceIndexOnCreate(childID, map[string]any{
		objects.FieldKeyID:              childID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	})
	FlushReverseReferenceIndexPersist()
	return tmpDir
}

func assertSeededBaselinePreserved(t *testing.T, contextLabel string) {
	t.Helper()
	baseDeps := GetGlobalReverseReferenceIndex().GetDependents("PRI-seed-baseline")
	if len(baseDeps) != 1 || baseDeps[0] != "BLI-seed-baseline" {
		t.Fatalf("baseline edge lost after %s: got %v, want [BLI-seed-baseline]", contextLabel, baseDeps)
	}
}

func evalSymlinksForTest(t *testing.T, dir string) string {
	t.Helper()
	evalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
	return evalDir
}

// TestReverseReferenceIndex_CriteriaRefsUpdateAddsDependent verifies in-memory criteria_refs updates.
func TestReverseReferenceIndex_CriteriaRefsUpdateAddsDependent(t *testing.T) {
	BindReverseReferenceIndexProjectRoot(setupReverseRefSyncTestDir(t))

	bli := "BLI-rev-001"
	crit := "CRIT-rev-001"
	oldObj := map[string]any{
		objects.FieldKeyID:              bli,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: "PRI-rev-001",
	}
	updateReverseReferenceIndexOnCreate(bli, oldObj)
	newObj := map[string]any{
		objects.FieldKeyID:              bli,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyPriorityPlanRef: "PRI-rev-001",
		objects.FieldKeyCriteriaRefs:    []string{crit},
	}
	updateReverseReferenceIndexOnUpdate(bli, oldObj, newObj)
	deps := GetGlobalReverseReferenceIndex().GetDependents(crit)
	found := false
	for _, id := range deps {
		if id == bli {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("dependents of %s = %v, want %s", crit, deps, bli)
	}
}

func assertReloadedPlanDependentState(t *testing.T, root, planID, childID string, wantPresent bool, contextLabel string) {
	t.Helper()
	reloadReverseRefIndexForTest(root)
	deps := GetGlobalReverseReferenceIndex().GetDependents(planID)
	if slices.Contains(deps, childID) != wantPresent {
		t.Fatalf("GetDependents(%s) after %s = %v, want %s present=%v", planID, contextLabel, deps, childID, wantPresent)
	}
	assertSeededBaselinePreserved(t, contextLabel)
}

func TestReverseReferenceIndex_CUDPersistsAcrossProcessRestart(t *testing.T) {
	tmpDir := setupSeededPlanChildRef(t, testRestartPlanID, testRestartChildID)

	cachePath := GetGlobalReverseReferenceIndex().GetCacheFilePath(tmpDir)
	if _, err := fileutil.Stat(cachePath); err != nil {
		t.Fatalf("expected reverse-ref cache on disk after CUD persist: %v", err)
	}

	// Simulate a new CLI process: memory cleared, then load from disk.
	assertReloadedPlanDependentState(t, tmpDir, testRestartPlanID, testRestartChildID, true, "CUD reload")
}

func TestReverseReferenceIndex_DeletePersistsAcrossProcessRestart(t *testing.T) {
	tmpDir := setupSeededPlanChildRef(t, testRestartPlanID, testRestartChildID)

	reloadReverseRefIndexForTest(tmpDir)
	updateReverseReferenceIndexOnDelete(testRestartChildID)
	FlushReverseReferenceIndexPersist()

	assertReloadedPlanDependentState(t, tmpDir, testRestartPlanID, testRestartChildID, false, "delete reload")
}

func reverseReferenceIndexUnreadableCacheRoot(t *testing.T) string {
	t.Helper()
	tmpDir := t.TempDir()
	cacheDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.EnsureDir(cacheDir); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	// ReadFile on a directory yields a load error (not missing → false,nil).
	cachePath := filepath.Join(cacheDir, reverseReferenceIndexFile)
	if err := fileutil.EnsureDir(cachePath); err != nil {
		t.Fatalf("mkdir cache path as dir: %v", err)
	}
	return tmpDir
}

func TestEnsureReverseReferenceIndexLoaded_LoadErrorLeavesNotReady(t *testing.T) {
	tmpDir := setupUnreadableReverseRefSyncTest(t)
	BindReverseReferenceIndexProjectRoot(tmpDir)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("LoadCache I/O error must leave reverse-ref index not ready (fail-closed)")
	}
}

func TestFindDependents_LoadCacheErrorFailsClosed(t *testing.T) {
	tmpDir := setupUnreadableReverseRefSyncTest(t)
	f := &FileObjectStorage{projectRoot: tmpDir}
	deps, err := f.findDependents(t.Context(), "BLI-revindex-failclosed", objects.KindBacklogItem)
	if err == nil {
		t.Fatalf("findDependents must fail closed on LoadCache I/O error, got deps=%v", deps)
	}
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("findDependents LoadCache error must not mark the index ready-empty")
	}
}

// A missing cache must not become an authoritative empty index: the next mutation would
// persist it and hide every existing edge from later commands (GH #3549).
func TestFindDependents_MissingCacheLeavesIndexNotReady_GH3549(t *testing.T) {
	tmpDir := setupReverseRefSyncTestDir(t)
	BindReverseReferenceIndexProjectRoot(tmpDir)
	f := &FileObjectStorage{projectRoot: tmpDir}
	deps, err := f.findDependents(t.Context(), "GOAL-revindex-missing", objects.KindGoal)
	if err != nil {
		t.Fatalf("findDependents on missing cache: %v", err)
	}
	if len(deps) != 0 {
		t.Fatalf("findDependents on missing cache = %v, want none", deps)
	}
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("findDependents on a missing cache marked the index ready-empty")
	}
}

// TestEnsureReverseReferenceIndexLoaded_MissingCacheLeavesNotReady verifies that when no cache
// file exists on disk, the index remains not ready rather than failing open as ready-empty (BLI-CEF-R16-REVINDEX-FAILOPEN-001).
func TestEnsureReverseReferenceIndexLoaded_MissingCacheLeavesNotReady(t *testing.T) {
	tmpDir := setupReverseRefSyncTestDir(t)
	BindReverseReferenceIndexProjectRoot(tmpDir)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("Missing cache must leave reverse-ref index not ready (must not fail-open as ready-empty)")
	}
}

func TestIsProjectRootEquivalent_Symlinks(t *testing.T) {
	tmpDir := t.TempDir()
	evalDir := evalSymlinksForTest(t, tmpDir)

	if !isProjectRootEquivalent(tmpDir, evalDir) {
		t.Fatalf("expected %q and %q to be equivalent", tmpDir, evalDir)
	}
	if !isProjectRootEquivalent(evalDir, tmpDir) {
		t.Fatalf("expected %q and %q to be equivalent", evalDir, tmpDir)
	}
	if isProjectRootEquivalent(tmpDir, filepath.Join(tmpDir, "other")) {
		t.Fatalf("expected different paths not to be equivalent")
	}
}

func TestStopReverseReferenceIndexPersistForTest_SymlinkEquivalence(t *testing.T) {
	tmpDir := setupReverseRefSyncTestDir(t)
	evalDir := evalSymlinksForTest(t, tmpDir)

	BindReverseReferenceIndexProjectRoot(evalDir)
	StopReverseReferenceIndexPersistForTest(tmpDir)

	if rev := reverseReferenceBoundProjectRoot(); rev != emptyValue {
		t.Fatalf("expected bound root to be empty after stop with symlink, got %q", rev)
	}
	if !isTestProjectRootUnbound(evalDir) {
		t.Fatalf("expected %q to be marked unbound", evalDir)
	}
	if !isTestProjectRootUnbound(tmpDir) {
		t.Fatalf("expected %q to be marked unbound", tmpDir)
	}
}

func TestFlushPendingCachePersists_NoOpWhenNoTimerAndFlushesPending(t *testing.T) {
	tmpDir := setupReverseRefSyncTestDir(t)
	t.Cleanup(func() {
		StopHighVolumeEventCachePersistForTest("")
	})

	BindReverseReferenceIndexProjectRoot(tmpDir)

	// No timer armed: FlushPending* must be a no-op and must not write cache files.
	FlushPendingReverseReferenceIndexPersist()
	FlushPendingHighVolumeEventCachePersist()

	cacheDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir)
	if entries, err := fileutil.ReadDir(cacheDir); err == nil && len(entries) > 0 {
		t.Fatalf("expected no cache files written when no timer was pending, got %d", len(entries))
	}

	// Armed timers: FlushPending* must cancel timers and flush synchronously.
	scheduleReverseReferenceIndexPersist(tmpDir)
	scheduleHighVolumeEventCachePersist(tmpDir)
	FlushPendingReverseReferenceIndexPersist()
	FlushPendingHighVolumeEventCachePersist()

	if revRefPersistTimer.Load() != nil {
		t.Fatal("expected revRefPersistTimer cleared after FlushPendingReverseReferenceIndexPersist")
	}
	hvePersistMu.Lock()
	hveTimer := hvePersistTimer
	hvePersistMu.Unlock()
	if hveTimer != nil {
		t.Fatal("expected hvePersistTimer cleared after FlushPendingHighVolumeEventCachePersist")
	}
}
