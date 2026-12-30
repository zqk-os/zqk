package system

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPlan361G03CacheFreshness_UpdatesModifiedFilesAndCleansStale(t *testing.T) {
	root := plan361G03Wave2Root(t)
	live := plan361G03KindFile(t, root, objects.KindGoal, "GOAL-FRESH-G03.yaml", "id: GOAL-FRESH-G03\nkind: goal\ntitle: Fresh\nstatus: originated\n")
	info, err := fileutil.Stat(live)
	if err != nil {
		t.Fatal(err)
	}

	cache := plan361G03BindObjectIDCache(t, root)
	cache.Set("GOAL-FRESH-G03", &ObjectIDCacheEntry{
		ID: "GOAL-FRESH-G03", Kind: objects.KindGoal, FilePath: live, MTime: info.ModTime().Add(-time.Hour), Exists: true,
	})
	cache.Set("GOAL-STALE-G03", &ObjectIDCacheEntry{
		ID: "GOAL-STALE-G03", Kind: objects.KindGoal, FilePath: filepath.Join(filepath.Dir(live), "gone.yaml"), MTime: time.Now(), Exists: true,
	})
	cache.Set("BLI-SKIP-G03", &ObjectIDCacheEntry{
		ID: "BLI-SKIP-G03", Kind: objects.KindBacklogItem, FilePath: live, MTime: info.ModTime().Add(-time.Hour), Exists: true,
	})
	if cache.GetEntryCount() != 3 {
		t.Fatalf("seeded cache entries = %d, want 3", cache.GetEntryCount())
	}

	updated := updateHashRegistryForModifiedFiles(cache, root, []string{objects.KindGoal})
	if updated < 1 {
		t.Fatalf("modified goal should update hash registry, got %d", updated)
	}

	stale := PerformCacheFreshnessCheck(root, "unit", "update", []string{objects.KindGoal})
	if stale < 1 {
		t.Fatalf("expected stale goal cache entry to be cleaned, got %d", stale)
	}
	if _, ok := cache.Get("GOAL-STALE-G03"); ok {
		t.Fatal("stale cache entry should be removed")
	}
	plan361G03JoinRoot(t, root)
}

func TestPlan361G03CacheFreshness_NoModifiedFilesAndSaveError(t *testing.T) {
	root := plan361G03Wave2Root(t)
	cache := plan361G03BindObjectIDCache(t, root)

	if n := updateHashRegistryForModifiedFiles(cache, root, nil); n != 0 {
		t.Fatalf("empty cache should update 0 hash entries, got %d", n)
	}

	live := plan361G03KindFile(t, root, objects.KindGoal, "GOAL-SAVE-G03.yaml", "id: GOAL-SAVE-G03\nkind: goal\n")
	cache.Set("GOAL-SAVE-G03", &ObjectIDCacheEntry{
		ID: "GOAL-SAVE-G03", Kind: objects.KindGoal, FilePath: live, MTime: time.Now().Add(-time.Hour), Exists: true,
	})
	if n := PerformCacheFreshnessCheck(root, "save", "update", []string{objects.KindGoal}); n != 0 {
		t.Fatalf("live goal with matching mtime should not be stale, got %d", n)
	}
	if _, ok := cache.Get("GOAL-SAVE-G03"); !ok {
		t.Fatal("live goal cache entry should remain after freshness check")
	}

	missingProcess := t.TempDir()
	cache.SetMetadata(&ObjectIDCacheMetadata{
		ProjectRoot: missingProcess,
		ProcessDir:  filepath.Join(missingProcess, "missing-process"),
	})
	cache.Set("GOAL-STALE-SAVE", &ObjectIDCacheEntry{
		ID: "GOAL-STALE-SAVE", Kind: objects.KindGoal, FilePath: filepath.Join(missingProcess, "gone.yaml"), MTime: time.Now(), Exists: true,
	})
	staleSave := PerformCacheFreshnessCheck(missingProcess, "save-error", "cleanup", []string{objects.KindGoal})
	if staleSave < 1 {
		t.Fatalf("missing process root should still clean stale entries, got %d", staleSave)
	}
	if _, ok := cache.Get("GOAL-STALE-SAVE"); ok {
		t.Fatal("stale save entry should be removed even when cache save fails")
	}
	plan361G03JoinRoot(t, root)
}
