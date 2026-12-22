package objectidcache

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type edgeProgressNotifier struct {
	events []string
}

func (r *edgeProgressNotifier) NotifyCacheProgress(status, _ string) {
	r.events = append(r.events, status)
}

func TestEdgeCoverage_ProgressNotifierAndCallbacks(t *testing.T) {
	noOpCacheProgressNotifier.NotifyCacheProgress("loading", "noop")

	c := &ObjectIDCache{}
	c.SetProgressNotifier(nil)
	rec := &edgeProgressNotifier{}
	c.SetProgressNotifier(rec)

	cb := &objectIDCacheProgressCallback{cache: c}
	cb.OnLoading()
	cb.OnLoaded(nil)
	cb.OnError(errors.New("boom"))
	cb.OnTimeout()
	c.notifyCacheProgress("building", "working")

	if len(rec.events) != 5 {
		t.Fatalf("expected 5 progress events, got %d (%v)", len(rec.events), rec.events)
	}
}

func TestEdgeCoverage_GetSetUpdateInvalidateBulk(t *testing.T) {
	// Get on nil byKind returns false.
	empty := &ObjectIDCache{}
	if _, ok := empty.Get("GOAL-1"); ok {
		t.Fatalf("expected miss on nil cache")
	}

	// Set nil or empty kind is a no-op.
	empty.Set("GOAL-1", nil)
	empty.Set("GOAL-1", &ObjectIDCacheEntry{ID: "GOAL-1", Kind: ""})

	// Hook hit/miss callbacks (restored via defer).
	origHit, origMiss := onCacheHit, onCacheMiss
	var hits, misses int
	onCacheHit = func(string, logging.Logger) { hits++ }
	onCacheMiss = func(string, int, logging.Logger) { misses++ }
	defer func() {
		onCacheHit = origHit
		onCacheMiss = origMiss
	}()

	tmpDir := t.TempDir()
	c := &ObjectIDCache{
		byKind:      make(map[string][]KindBucketEntry),
		idToKind:    make(map[string]string),
		idToIndex:   make(map[string]int),
		countByKind: make(map[string]int),
		processDir:  datacell.ProcessPrimaryDir(tmpDir),
	}

	// Miss triggers onCacheMiss.
	if _, ok := c.Get("GOAL-MISSING"); ok {
		t.Fatalf("expected miss")
	}
	if misses != 1 {
		t.Fatalf("expected 1 miss callback, got %d", misses)
	}

	// Set entry, then corrupt idToIndex to exercise linear fallback scan.
	f1 := filepath.Join(tmpDir, "goal1.yaml")
	if err := fileutil.WriteStandardFile(f1, []byte("id: GOAL-1\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if err := c.Update("GOAL-1", "goal", f1); err != nil {
		t.Fatalf("Update existing file failed: %v", err)
	}
	c.idToIndex["GOAL-1"] = 999 // out-of-bounds triggers linear fallback
	if got, ok := c.Get("GOAL-1"); !ok || got == nil || got.ID != "GOAL-1" {
		t.Fatalf("expected linear fallback hit for GOAL-1, got %v %v", got, ok)
	}
	if hits != 1 {
		t.Fatalf("expected 1 hit callback, got %d", hits)
	}

	// Re-Set GOAL-1 under a different kind to decrement and delete old countByKind.
	c.Set("GOAL-1", &ObjectIDCacheEntry{ID: "GOAL-1", Kind: "requirement", FilePath: f1})
	if _, ok := c.countByKind["goal"]; ok {
		t.Fatalf("expected old kind count deleted")
	}

	// Update with missing file invalidates and returns error.
	if err := c.Update("GOAL-1", "requirement", filepath.Join(tmpDir, "missing.yaml")); err == nil {
		t.Fatalf("expected error on missing file")
	}
	if _, ok := c.Get("GOAL-1"); ok {
		t.Fatalf("expected GOAL-1 invalidated after missing-file Update")
	}

	// Invalidate on nil idToKind and missing ID are safe no-ops.
	(&ObjectIDCache{}).Invalidate("X")
	c.Invalidate("NON-EXISTENT")

	// Invalidate with nil idToIndex initializes map.
	c.Set("GOAL-2", &ObjectIDCacheEntry{ID: "GOAL-2", Kind: "goal", FilePath: f1})
	c.idToIndex = nil
	c.Invalidate("GOAL-2")

	// BulkInvalidate on nil idToKind returns 0.
	if n := (&ObjectIDCache{}).BulkInvalidate([]string{"A"}); n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}
	c.Set("GOAL-3", &ObjectIDCacheEntry{ID: "GOAL-3", Kind: "goal", FilePath: f1})
	c.Set("REQ-1", &ObjectIDCacheEntry{ID: "REQ-1", Kind: "requirement", FilePath: f1})
	c.idToIndex = nil
	if n := c.BulkInvalidate([]string{"GOAL-3", "REQ-1", "MISSING"}); n != 2 {
		t.Fatalf("expected 2 invalidated, got %d", n)
	}
}

func TestEdgeCoverage_LoadCacheBranchesAndIsPopulated(t *testing.T) {
	tmpDir := t.TempDir()
	procDir := datacell.ProcessPrimaryDir(tmpDir)
	if err := fileutil.MkdirAll(procDir, fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir processDir: %v", err)
	}

	c := &ObjectIDCache{}
	cachePath := c.getCacheFilePath(tmpDir)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir cache dir: %v", err)
	}

	// 1. Missing cache file -> false, nil.
	if ok, err := c.LoadCache(tmpDir); ok || err != nil {
		t.Fatalf("expected (false, nil) for missing cache, got (%v, %v)", ok, err)
	}

	// 2. Corrupt JSON -> false, nil.
	if err := fileutil.WriteStandardFile(cachePath, []byte("{corrupt")); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if ok, err := c.LoadCache(tmpDir); ok || err != nil {
		t.Fatalf("expected (false, nil) for corrupt cache, got (%v, %v)", ok, err)
	}

	// 3. Wrong ProjectRoot -> false, nil.
	wrongRootPayload, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"project_root":  "/some/other/root",
			"build_time":    time.Now().UTC(),
			"process_mtime": time.Now().UTC(),
		},
		"by_kind": map[string]any{},
	})
	if err := fileutil.WriteStandardFile(cachePath, wrongRootPayload); err != nil {
		t.Fatalf("write wrong root: %v", err)
	}
	if ok, err := c.LoadCache(tmpDir); ok || err != nil {
		t.Fatalf("expected (false, nil) for wrong root, got (%v, %v)", ok, err)
	}

	// 4. Stale mtime (>5s) + old build (>24h) -> false, nil.
	stalePayload, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"project_root":  tmpDir,
			"build_time":    time.Now().UTC().Add(-48 * time.Hour),
			"process_mtime": time.Now().UTC().Add(-2 * time.Hour),
		},
		"by_kind": map[string]any{
			"goal": []map[string]any{{"id": "GOAL-1", "path": "g1.yaml"}},
		},
	})
	if err := fileutil.WriteStandardFile(cachePath, stalePayload); err != nil {
		t.Fatalf("write stale: %v", err)
	}
	if ok, err := c.LoadCache(tmpDir); ok || err != nil {
		t.Fatalf("expected (false, nil) for stale old cache, got (%v, %v)", ok, err)
	}

	// 5. Valid empty cache -> true, nil (triggers empty-cache warning path) and IsPopulatedForProject == false.
	info, err := fileutil.Stat(procDir)
	if err != nil {
		t.Fatalf("stat procDir: %v", err)
	}
	emptyValidPayload, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"project_root":  tmpDir,
			"build_time":    time.Now().UTC(),
			"process_mtime": info.ModTime(),
		},
		"by_kind": map[string]any{},
	})
	if err := fileutil.WriteStandardFile(cachePath, emptyValidPayload); err != nil {
		t.Fatalf("write empty valid: %v", err)
	}
	if ok, err := c.LoadCache(tmpDir); !ok || err != nil {
		t.Fatalf("expected (true, nil) for empty valid cache, got (%v, %v)", ok, err)
	}
	if c.IsPopulatedForProject(tmpDir) {
		t.Fatalf("expected IsPopulatedForProject=false for empty cache")
	}
	if c.IsPopulatedForProject("/wrong/root") {
		t.Fatalf("expected IsPopulatedForProject=false for wrong root")
	}

	// 6. Missing processDir -> false, nil.
	missingProcRoot := t.TempDir()
	missingCachePath := c.getCacheFilePath(missingProcRoot)
	_ = fileutil.MkdirAll(filepath.Dir(missingCachePath), fileutil.StandardDirPerm)
	missingProcPayload, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"project_root":  missingProcRoot,
			"build_time":    time.Now().UTC(),
			"process_mtime": time.Now().UTC(),
		},
		"by_kind": map[string]any{},
	})
	_ = fileutil.WriteStandardFile(missingCachePath, missingProcPayload)
	if ok, err := c.LoadCache(missingProcRoot); ok || err != nil {
		t.Fatalf("expected (false, nil) when processDir missing, got (%v, %v)", ok, err)
	}
}

func TestEdgeCoverage_WarmHelpersAndReverseRefSync(t *testing.T) {
	if capN := warmWorkerCap(); capN < 4 || capN > 16 {
		t.Fatalf("expected warmWorkerCap in [4,16], got %d", capN)
	}

	c := &ObjectIDCache{}
	if s := c.getWarmStorageForBuild(); s != nil {
		t.Fatalf("expected nil warm storage")
	}

	// tryBuildAndSaveReverseReferenceIndexSync invalid timeout returns false.
	tmpDir := t.TempDir()
	if tryBuildAndSaveReverseReferenceIndexSync(tmpDir, 0) {
		t.Fatalf("expected false for non-positive timeout")
	}

	// Valid temp project with process dir.
	procDir := datacell.ProcessPrimaryDir(tmpDir)
	if err := fileutil.MkdirAll(procDir, fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir procDir: %v", err)
	}
	if err := ensureReverseReferenceIndexSync(tmpDir, procDir, nil); err != nil {
		t.Fatalf("ensureReverseReferenceIndexSync(empty kinds) failed: %v", err)
	}
	// Second call hits LoadCache fast path.
	if err := ensureReverseReferenceIndexSync(tmpDir, procDir, []string{"goal"}); err != nil {
		t.Fatalf("ensureReverseReferenceIndexSync(cached) failed: %v", err)
	}

	// Background trigger on valid root completes via sync fast path.
	triggerBackgroundReverseReferenceIndexBuild(tmpDir)

	// High-volume kind no-op in UpdateObjectIDCache.
	if err := UpdateObjectIDCache("AUD-1", "audit_event", filepath.Join(tmpDir, "missing.yaml")); err != nil {
		t.Fatalf("expected high-volume kind no-op, got %v", err)
	}
	// Missing file returns error.
	if err := UpdateObjectIDCache("GOAL-MISS", "goal", filepath.Join(tmpDir, "missing.yaml")); err == nil {
		t.Fatalf("expected error for missing file")
	}

	// Background wait helpers for unknown root.
	if HasProjectCacheBackgroundState(tmpDir) {
		t.Fatalf("expected no bg state for fresh tmpDir")
	}
	if err := WaitProjectCacheBackgroundWork(stdcontext.Background(), tmpDir); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	RegisterCacheSidecarsIdleCallback(nil)
}
