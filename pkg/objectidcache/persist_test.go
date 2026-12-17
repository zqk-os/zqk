package objectidcache

import (
	"bytes"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSaveCache_WritesCompactJSON(t *testing.T) {
	projectRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(projectRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	c := NewObjectIDCache()
	if err := c.SaveCache(projectRoot); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, paths.ObjectIDCacheFile)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("\n  ")) {
		t.Fatalf("object-id-cache.json is pretty-printed (%d bytes); SaveCache must compact-marshal", len(data))
	}
	if _, _, _, _, err := ParseObjectIDCacheFile(data); err != nil {
		t.Fatal(err)
	}
}

func TestPersistCacheChanges_CoalescesSaves(t *testing.T) {
	projectRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(projectRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	oldDebounce, oldMax := cachePersistDebounce, cachePersistMaxDelay
	cachePersistDebounce = time.Hour
	cachePersistMaxDelay = 2 * time.Hour
	prevSave, prevBuild, prevHit, prevMiss := getCacheLifecycleObservers()
	t.Cleanup(func() {
		FlushPendingObjectIDCachePersist()
		cachePersistDebounce = oldDebounce
		cachePersistMaxDelay = oldMax
		SetCacheLifecycleObservers(prevSave, prevBuild, prevHit, prevMiss)
	})

	cache := GetGlobalObjectIDCache()
	if err := cache.SaveCache(projectRoot); err != nil {
		t.Fatal(err)
	}

	var saves atomic.Int32
	SetCacheLifecycleObservers(func(string, int, time.Duration) {
		saves.Add(1)
	}, prevBuild, prevHit, prevMiss)

	for range 50 {
		persistCacheChanges(cache, projectRoot, "test coalesce")
	}
	FlushPendingObjectIDCachePersist()
	if got := saves.Load(); got != 1 {
		t.Fatalf("coalesced persist: got %d SaveCache calls, want 1", got)
	}
}

func TestUpdate_DraftPlanePathPreserved(t *testing.T) {
	projectRoot := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if err := fileutil.MkdirAll(processDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	draftPath := storage.ObjectDraftPlanePath(projectRoot, "goal", "GOAL-draft-cache-1")
	if err := fileutil.MkdirAll(filepath.Dir(draftPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(draftPath, []byte("id: GOAL-draft-cache-1\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	c := NewObjectIDCache()
	c.processDir = processDir
	if err := c.Update("GOAL-draft-cache-1", "goal", draftPath); err != nil {
		t.Fatal(err)
	}
	got, ok := c.Get("GOAL-draft-cache-1")
	if !ok {
		t.Fatal("draft id missing from object-id-cache")
	}
	if got.FilePath != draftPath {
		t.Fatalf("cache path=%s want draft plane %s", got.FilePath, draftPath)
	}
}

func TestPersistCacheChanges_SkipsProtectedRepoRootInTest(t *testing.T) {
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot, err := paths.ModuleRootFromPath(wd)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		StopObjectIDCachePersistForTest("")
	})
	StopObjectIDCachePersistForTest("")

	cache := NewObjectIDCache()
	persistCacheChanges(cache, repoRoot, "protected repo root must be skipped")
	if persistDirty.Load() {
		t.Fatal("expected persistCacheChanges to skip protected repo root during test execution")
	}
	if cur, _ := persistRoot.Load().(string); cur == repoRoot {
		t.Fatalf("expected persistRoot not to be bound to protected repo root %s", repoRoot)
	}

	// Defense-in-depth: even if persistRoot was bound to repoRoot before ZQK_TEST_ROOT changed,
	// FlushPendingObjectIDCachePersist must not panic or write into protected repo state.
	persistRoot.Store(repoRoot)
	persistDirty.Store(true)
	FlushPendingObjectIDCachePersist()
	if persistDirty.Load() {
		t.Fatal("expected FlushPendingObjectIDCachePersist to clear dirty flag without saving to protected repo root")
	}
}
