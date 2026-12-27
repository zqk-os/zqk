package objectidcache

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCacheQueries_Smoke(t *testing.T) {
	// Smoke test ensuring query methods instantiate cleanly
	cache := &ObjectIDCache{}
	entries := cache.GetAll()
	// Empty map is expected for zero-value cache
	if len(entries) != 0 {
		t.Fatalf("expected empty map for zero-value cache, got %d entries", len(entries))
	}
}

// A cache loaded from rootA must not keep writing into rootA's cache dir after Clear;
// otherwise SaveCache(rootB) lands rootB's snapshot under rootA.
func TestCacheQueries_ClearUnbindsLoadedCacheDir(t *testing.T) {
	rootA, _, goalA := setupBoundaryGoalCacheRoot(t, "GOAL-CLEAR-A")
	rootB, _, goalB := setupBoundaryGoalCacheRoot(t, "GOAL-CLEAR-B")

	cache := NewObjectIDCache()
	if err := cache.Update("GOAL-CLEAR-A", "goal", goalA); err != nil {
		t.Fatalf("Update A: %v", err)
	}
	if err := cache.SaveCache(rootA); err != nil {
		t.Fatalf("SaveCache A: %v", err)
	}
	if loaded, err := cache.LoadCache(rootA); err != nil || !loaded {
		t.Fatalf("LoadCache A: loaded=%v err=%v", loaded, err)
	}

	cache.Clear()
	cache.Set("GOAL-CLEAR-B", &ObjectIDCacheEntry{ID: "GOAL-CLEAR-B", Kind: "goal", FilePath: goalB, MTime: time.Now().UTC()})
	if err := cache.SaveCache(rootB); err != nil {
		t.Fatalf("SaveCache B: %v", err)
	}

	for root, wantID := range map[string]string{rootA: "GOAL-CLEAR-A", rootB: "GOAL-CLEAR-B"} {
		data, err := fileutil.ReadFile(filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, paths.ObjectIDCacheFile))
		if err != nil {
			t.Fatalf("read cache file under %s: %v", root, err)
		}
		_, idToKind, metadata, _, err := ParseObjectIDCacheFile(data)
		if err != nil {
			t.Fatalf("parse cache file under %s: %v", root, err)
		}
		if metadata.ProjectRoot != root || len(idToKind) != 1 || idToKind[wantID] != "goal" {
			t.Fatalf("cache file under %s: project_root=%q ids=%v, want %s only", root, metadata.ProjectRoot, idToKind, wantID)
		}
	}
}
