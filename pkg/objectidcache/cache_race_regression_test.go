package objectidcache

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestObjectIDCache_ThreadSafetyRegression(t *testing.T) {
	t.Run("static_floor_sync_invariants_and_mutex_guard", testObjectIDCacheStaticFloor)
	t.Run("operational_dynamic_high_contention_race_free", testObjectIDCacheOperationalDynamic)
	t.Run("negative_adversarial_nil_cleared_mutated_and_empty_ids", testObjectIDCacheNegativeAdversarial)
}

func setupObjectIDCacheGoalDir(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(root)
	goalDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindGoal))
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goal dir: %v", err)
	}
	return root, processDir, goalDir
}

func launchContentionWorker(wg *sync.WaitGroup, startCh <-chan struct{}, name, purpose string, fn func()) {
	wg.Add(1)
	goroutinelabels.NewGoroutine(name, purpose).StartSimple(func() {
		defer wg.Done()
		<-startCh
		fn()
	})
}

func newInitializedObjectIDCache(root, processDir string) *ObjectIDCache {
	c := NewObjectIDCache()
	c.SetMetadata(&ObjectIDCacheMetadata{
		BuildTime:   time.Now().UTC(),
		ProjectRoot: root,
		ProcessDir:  processDir,
	})
	return c
}

func testObjectIDCacheStaticFloor(t *testing.T) {
	verifyCacheMutexDisciplineAST(t)

	root, processDir, goalDir := setupObjectIDCacheGoalDir(t)

	liveFile := filepath.Join(goalDir, "goal-static-001.yaml")
	if err := fileutil.WriteStandardFile(liveFile, []byte("id: GOAL-STATIC-001\nkind: goal\n")); err != nil {
		t.Fatalf("write live fixture: %v", err)
	}
	staleFile := filepath.Join(goalDir, "goal-stale-002.yaml")
	if err := fileutil.WriteStandardFile(staleFile, []byte("id: GOAL-STALE-002\nkind: goal\n")); err != nil {
		t.Fatalf("write stale fixture: %v", err)
	}

	c := newInitializedObjectIDCache(root, processDir)

	if err := c.Update("GOAL-STATIC-001", objects.KindGoal, liveFile); err != nil {
		t.Fatalf("Update live file: %v", err)
	}
	if err := c.Update("GOAL-STALE-002", objects.KindGoal, staleFile); err != nil {
		t.Fatalf("Update stale file: %v", err)
	}

	got, ok := c.Get("GOAL-STATIC-001")
	if !ok || got == nil || got.FilePath != liveFile {
		t.Fatalf("Get(GOAL-STATIC-001) = (%+v, %v), want path %s", got, ok, liveFile)
	}
	kind, path, found := c.LocateObject("GOAL-STATIC-001")
	if !found || kind != objects.KindGoal || path != liveFile {
		t.Fatalf("LocateObject(GOAL-STATIC-001) = (%q, %q, %v), want (%q, %q, true)", kind, path, found, objects.KindGoal, liveFile)
	}
	filePaths := c.GetFilePathsForKind(objects.KindGoal)
	if len(filePaths) != 2 {
		t.Fatalf("GetFilePathsForKind(goal) len = %d, want 2", len(filePaths))
	}

	if err := fileutil.Remove(staleFile); err != nil {
		t.Fatalf("remove stale fixture: %v", err)
	}
	if cleaned := c.ValidateAndCleanStale(); cleaned != 1 {
		t.Fatalf("ValidateAndCleanStale() = %d, want 1", cleaned)
	}
	if _, stillPresent := c.Get("GOAL-STALE-002"); stillPresent {
		t.Fatal("stale entry GOAL-STALE-002 remained in cache after ValidateAndCleanStale")
	}

	c.Invalidate("GOAL-STATIC-001")
	if _, stillPresent := c.Get("GOAL-STATIC-001"); stillPresent {
		t.Fatal("invalidated entry GOAL-STATIC-001 remained in cache")
	}
	if _, _, stillFound := c.LocateObject("GOAL-STATIC-001"); stillFound {
		t.Fatal("LocateObject returned true for invalidated entry")
	}
}

func verifyCacheMutexDisciplineAST(t *testing.T) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	cacheGoPath := filepath.Join(filepath.Dir(thisFile), "cache.go")
	src, err := fileutil.ReadFile(cacheGoPath)
	if err != nil {
		t.Fatalf("read cache.go: %v", err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, cacheGoPath, src, 0)
	if err != nil {
		t.Fatalf("parse cache.go: %v", err)
	}

	funcs := make(map[string]*ast.FuncDecl)
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			funcs[fn.Name.Name] = fn
		}
	}

	assertSetLocksBeforeGetProcessDir(t, fset, funcs["Set"])
	assertGetNoByKindReadAfterRUnlock(t, fset, funcs["Get"])
	assertAddEntriesAcquiresLock(t, funcs["AddEntriesFromBuild"])
	assertReadCacheFilePathFallbackUnlockedSafe(t, funcs["readCacheFilePath"])
}

func assertSetLocksBeforeGetProcessDir(t *testing.T, fset *token.FileSet, fn *ast.FuncDecl) {
	t.Helper()
	if fn == nil {
		t.Fatal("cache.go missing Set method")
	}
	var lockPos, getProcessDirPos token.Pos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if sel.Sel.Name == "withLockTimeout" && !lockPos.IsValid() {
			lockPos = call.Pos()
		}
		if sel.Sel.Name == "getProcessDir" && !getProcessDirPos.IsValid() {
			getProcessDirPos = call.Pos()
		}
		return true
	})
	if !lockPos.IsValid() || !getProcessDirPos.IsValid() {
		t.Fatalf("Set must call withLockTimeout and getProcessDir (lock=%v, getProcessDir=%v)", lockPos.IsValid(), getProcessDirPos.IsValid())
	}
	if getProcessDirPos < lockPos {
		t.Fatalf("Set calls getProcessDir at line %d before acquiring withLockTimeout at line %d",
			fset.Position(getProcessDirPos).Line, fset.Position(lockPos).Line)
	}
}

func assertGetNoByKindReadAfterRUnlock(t *testing.T, fset *token.FileSet, fn *ast.FuncDecl) {
	t.Helper()
	if fn == nil {
		t.Fatal("cache.go missing Get method")
	}
	var rUnlockPos token.Pos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RUnlock" {
			rUnlockPos = call.Pos()
		}
		return true
	})
	if !rUnlockPos.IsValid() {
		t.Fatal("Get must release c.mu via RUnlock")
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Pos() <= rUnlockPos {
			return true
		}
		if sel.Sel.Name == "byKind" || sel.Sel.Name == "idToKind" || sel.Sel.Name == "metadata" || sel.Sel.Name == "processDir" {
			t.Fatalf("Get reads cache field %q at line %d after RUnlock at line %d",
				sel.Sel.Name, fset.Position(sel.Pos()).Line, fset.Position(rUnlockPos).Line)
		}
		return true
	})
}

func assertAddEntriesAcquiresLock(t *testing.T, fn *ast.FuncDecl) {
	t.Helper()
	if fn == nil {
		t.Fatal("cache.go missing AddEntriesFromBuild method")
	}
	foundLock := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if ok && (sel.Sel.Name == "RunInLockWithLogger" || sel.Sel.Name == "withLockTimeout" || sel.Sel.Name == "Lock") {
			foundLock = true
		}
		return true
	})
	if !foundLock {
		t.Fatal("AddEntriesFromBuild must acquire c.mu lock before mutating cache maps")
	}
}

func assertReadCacheFilePathFallbackUnlockedSafe(t *testing.T, fn *ast.FuncDecl) {
	t.Helper()
	if fn == nil {
		t.Fatal("cache.go missing readCacheFilePath method")
	}
	getCacheCalls := 0
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "getCacheFilePath" {
			getCacheCalls++
		}
		return true
	})
	if getCacheCalls != 1 {
		t.Fatalf("readCacheFilePath must call getCacheFilePath strictly once (inside RLock), found %d calls", getCacheCalls)
	}
}

func testObjectIDCacheOperationalDynamic(t *testing.T) {
	root, processDir, goalDir := setupObjectIDCacheGoalDir(t)

	fixtureFiles := make([]string, 8)
	for i := range fixtureFiles {
		p := filepath.Join(goalDir, fmt.Sprintf("goal-dyn-%02d.yaml", i))
		content := fmt.Sprintf("id: GOAL-DYN-%02d\nkind: goal\n", i)
		if err := fileutil.WriteStandardFile(p, []byte(content)); err != nil {
			t.Fatalf("write fixture %d: %v", i, err)
		}
		fixtureFiles[i] = p
	}

	c := newInitializedObjectIDCache(root, processDir)
	if err := c.SaveCache(root); err != nil {
		t.Fatalf("initial SaveCache: %v", err)
	}

	runOperationalContentionStorm(t, c, root, processDir, fixtureFiles)
	verifyDeterministicPostStormState(t, c, root, processDir, fixtureFiles)
}

func exerciseConcurrentCacheReadInvariants(t *testing.T, c *ObjectIDCache, root, id string, maxEntries int) {
	t.Helper()
	if entry, ok := c.Get(id); ok && entry != nil && entry.ID != id {
		t.Errorf("Get(%s) returned mismatched ID %q", id, entry.ID)
	}
	if kind, _, ok := c.LocateObject(id); ok && kind != objects.KindGoal {
		t.Errorf("LocateObject(%s) returned unexpected kind %q", id, kind)
	}
	if pathsForKind := c.GetFilePathsForKind(objects.KindGoal); len(pathsForKind) > maxEntries {
		t.Errorf("GetFilePathsForKind returned %d > %d entries", len(pathsForKind), maxEntries)
	}
	if allEntries := c.GetAll(); len(allEntries) > maxEntries {
		t.Errorf("GetAll returned %d > %d entries", len(allEntries), maxEntries)
	}
	if meta := c.GetMetadata(); meta != nil && meta.ProjectRoot != root {
		t.Errorf("GetMetadata ProjectRoot = %q, want %q", meta.ProjectRoot, root)
	}
	if entryCount, mapsNil := c.SnapshotStats(); mapsNil && entryCount > 0 {
		t.Errorf("SnapshotStats reported mapsNil=true with entryCount=%d", entryCount)
	}
	if ids := c.CollectIDs(); len(ids) > maxEntries {
		t.Errorf("CollectIDs returned %d > %d entries", len(ids), maxEntries)
	}
	if count := c.GetEntryCount(); count < 0 {
		t.Errorf("GetEntryCount returned negative count %d", count)
	}
	c.GetEnsureRunner()
}

func runOperationalContentionStorm(t *testing.T, c *ObjectIDCache, root, processDir string, fixtureFiles []string) {
	t.Helper()
	const iterations = 60
	startCh := make(chan struct{})
	var wg sync.WaitGroup

	const workerPurpose = "objectidcache operational contention test"

	for w := 0; w < 3; w++ {
		workerID := w
		launchContentionWorker(&wg, startCh, fmt.Sprintf("test_cache_set_update_%d", workerID), workerPurpose, func() {
			for i := 0; i < iterations; i++ {
				idx := (workerID + i) % len(fixtureFiles)
				id := fmt.Sprintf("GOAL-DYN-%02d", idx)
				c.Set(id, &ObjectIDCacheEntry{
					ID:       id,
					Kind:     objects.KindGoal,
					FilePath: fixtureFiles[idx],
					MTime:    time.Now(),
					Exists:   true,
				})
				if err := c.Update(id, objects.KindGoal, fixtureFiles[idx]); err != nil {
					t.Errorf("Update(%s) failed unexpectedly: %v", id, err)
				}
			}
		})
	}

	for w := 0; w < 3; w++ {
		workerID := w
		launchContentionWorker(&wg, startCh, fmt.Sprintf("test_cache_readers_%d", workerID), workerPurpose, func() {
			for i := 0; i < iterations; i++ {
				id := fmt.Sprintf("GOAL-DYN-%02d", (workerID+i)%len(fixtureFiles))
				exerciseConcurrentCacheReadInvariants(t, c, root, id, len(fixtureFiles))
			}
		})
	}

	launchContentionWorker(&wg, startCh, "test_cache_build_and_invalidate", workerPurpose, func() {
		for i := 0; i < iterations; i++ {
			idx := i % len(fixtureFiles)
			id := fmt.Sprintf("GOAL-DYN-%02d", idx)
			c.AddEntriesFromBuild(root, map[string]*ObjectIDCacheEntry{
				id: {
					ID:       id,
					Kind:     objects.KindGoal,
					FilePath: fixtureFiles[idx],
					MTime:    time.Now(),
					Exists:   true,
				},
			})
			if i%3 == 0 {
				c.Invalidate(id)
			}
			if i%5 == 0 {
				if removed := c.BulkInvalidate([]string{id}); removed < 0 {
					t.Errorf("BulkInvalidate returned negative count %d", removed)
				}
			}
		}
	})

	launchContentionWorker(&wg, startCh, "test_cache_persist_meta_clear", workerPurpose, func() {
		for i := 0; i < iterations/2; i++ {
			c.SetMetadata(&ObjectIDCacheMetadata{
				BuildTime:   time.Now().UTC(),
				ProjectRoot: root,
				ProcessDir:  processDir,
			})
			if err := c.SaveCache(root); err != nil {
				t.Errorf("SaveCache failed unexpectedly: %v", err)
			}
			if _, err := c.LoadCache(root); err != nil {
				t.Errorf("LoadCache failed unexpectedly: %v", err)
			}
			if cleaned := c.ValidateAndCleanStale(); cleaned < 0 {
				t.Errorf("ValidateAndCleanStale returned negative count %d", cleaned)
			}
			if i%7 == 0 {
				c.Clear()
			}
		}
	})

	close(startCh)
	wg.Wait()
}

func verifyDeterministicPostStormState(t *testing.T, c *ObjectIDCache, root, processDir string, fixtureFiles []string) {
	t.Helper()
	c.Clear()
	c.SetMetadata(&ObjectIDCacheMetadata{
		BuildTime:   time.Now().UTC(),
		ProjectRoot: root,
		ProcessDir:  processDir,
	})

	buildBatch := make(map[string]*ObjectIDCacheEntry, len(fixtureFiles))
	for i, path := range fixtureFiles {
		id := fmt.Sprintf("GOAL-DYN-%02d", i)
		info, err := fileutil.Stat(path)
		if err != nil {
			t.Fatalf("stat fixture %d: %v", i, err)
		}
		buildBatch[id] = &ObjectIDCacheEntry{
			ID:       id,
			Kind:     objects.KindGoal,
			FilePath: path,
			MTime:    info.ModTime(),
			Exists:   true,
		}
	}
	c.AddEntriesFromBuild(root, buildBatch)
	if gotCount := c.GetEntryCount(); gotCount != len(fixtureFiles) {
		t.Fatalf("post-storm GetEntryCount() = %d, want %d", gotCount, len(fixtureFiles))
	}
	if err := c.SaveCache(root); err != nil {
		t.Fatalf("post-storm SaveCache: %v", err)
	}

	reloaded := NewObjectIDCache()
	loaded, err := reloaded.LoadCache(root)
	if err != nil || !loaded {
		t.Fatalf("reloaded.LoadCache() = (%v, %v), want (true, nil)", loaded, err)
	}
	if reloaded.GetEntryCount() != len(fixtureFiles) {
		t.Fatalf("reloaded.GetEntryCount() = %d, want %d", reloaded.GetEntryCount(), len(fixtureFiles))
	}
	for i, path := range fixtureFiles {
		id := fmt.Sprintf("GOAL-DYN-%02d", i)
		kind, gotPath, ok := reloaded.LocateObject(id)
		if !ok || kind != objects.KindGoal || gotPath != path {
			t.Fatalf("reloaded.LocateObject(%s) = (%q, %q, %v), want (%q, %q, true)", id, kind, gotPath, ok, objects.KindGoal, path)
		}
	}
}

func testObjectIDCacheNegativeAdversarial(t *testing.T) {
	assertNilReceiverFailsClosed(t)

	rootA := t.TempDir()
	rootB := t.TempDir()
	procA := datacell.ProcessPrimaryDir(rootA)
	procB := datacell.ProcessPrimaryDir(rootB)

	// Zero-value cache starts with nil byKind/idToKind/idToIndex/metadata.
	zeroCache := &ObjectIDCache{}
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	const iterations = 80

	const advPurpose = "objectidcache negative adversarial test"

	// Reproduces former cache.go:635 race: concurrent Get on nil/cleared cache while Set initializes maps.
	launchContentionWorker(&wg, startCh, "test_adv_get_nil_and_invalid", advPurpose, func() {
		for i := 0; i < iterations; i++ {
			if _, ok := zeroCache.Get(""); ok {
				t.Errorf("Get(\"\") unexpectedly found entry on adversarial cache")
			}
			if entry, ok := zeroCache.Get("GOAL-ADV-001"); ok && entry != nil && entry.ID != "GOAL-ADV-001" {
				t.Errorf("Get(GOAL-ADV-001) returned mismatched ID %q", entry.ID)
			}
			if _, _, ok := zeroCache.LocateObject(""); ok {
				t.Errorf("LocateObject(\"\") unexpectedly found entry on adversarial cache")
			}
			if emptyKindPaths := zeroCache.GetFilePathsForKind(""); len(emptyKindPaths) != 0 {
				t.Errorf("GetFilePathsForKind(\"\") returned %d entries, want 0", len(emptyKindPaths))
			}
		}
	})

	// Reproduces former cache.go:271 race: concurrent Set while metadata and processDir are mutated.
	launchContentionWorker(&wg, startCh, "test_adv_set_and_invalid_inputs", advPurpose, func() {
		draftPath := storage.ObjectDraftPlanePath(rootA, objects.KindGoal, "GOAL-ADV-001")
		for i := 0; i < iterations; i++ {
			zeroCache.Set("", &ObjectIDCacheEntry{ID: "", Kind: objects.KindGoal, FilePath: draftPath})
			zeroCache.Set("GOAL-ADV-NIL", nil)
			zeroCache.Set("GOAL-ADV-EMPTY-KIND", &ObjectIDCacheEntry{ID: "GOAL-ADV-EMPTY-KIND", Kind: "", FilePath: draftPath})
			zeroCache.Set("GOAL-ADV-001", &ObjectIDCacheEntry{
				ID:       "GOAL-ADV-001",
				Kind:     objects.KindGoal,
				FilePath: draftPath,
				MTime:    time.Now(),
				Exists:   true,
			})
			zeroCache.Invalidate("")
			if err := zeroCache.Update("", objects.KindGoal, draftPath); err == nil {
				t.Errorf("expected error for Update with empty id")
			}
			if err := zeroCache.Update("GOAL-ADV-MISSING", objects.KindGoal, filepath.Join(rootA, "does-not-exist.yaml")); err == nil {
				t.Errorf("expected error for Update with missing file")
			}
		}
	})

	launchContentionWorker(&wg, startCh, "test_adv_metadata_and_clear_mutations", advPurpose, func() {
		for i := 0; i < iterations; i++ {
			switch i % 3 {
			case 0:
				zeroCache.SetMetadata(&ObjectIDCacheMetadata{ProjectRoot: rootA, ProcessDir: procA})
			case 1:
				zeroCache.SetMetadata(&ObjectIDCacheMetadata{ProjectRoot: rootB, ProcessDir: procB})
			default:
				zeroCache.SetMetadata(nil)
				zeroCache.Clear()
			}
		}
	})

	close(startCh)
	wg.Wait()

	if _, ok := zeroCache.Get(""); ok {
		t.Fatal("empty ID must never be stored in cache")
	}
	if _, ok := zeroCache.Get("GOAL-ADV-NIL"); ok {
		t.Fatal("nil entry must never be stored in cache")
	}
	if _, ok := zeroCache.Get("GOAL-ADV-EMPTY-KIND"); ok {
		t.Fatal("empty-kind entry must never be stored in cache")
	}
}

func assertNilReceiverFailsClosed(t *testing.T) {
	t.Helper()
	var nilCache *ObjectIDCache
	if entry, ok := nilCache.Get("GOAL-NIL"); ok || entry != nil {
		t.Fatalf("nilCache.Get = (%v, %v), want (nil, false)", entry, ok)
	}
	if kind, path, ok := nilCache.LocateObject("GOAL-NIL"); ok || kind != "" || path != "" {
		t.Fatalf("nilCache.LocateObject = (%q, %q, %v), want empty/false", kind, path, ok)
	}
	if err := nilCache.Update("GOAL-NIL", objects.KindGoal, "/tmp/none.yaml"); err == nil {
		t.Fatal("nilCache.Update expected error")
	}
	if err := nilCache.SaveCache(t.TempDir()); err == nil {
		t.Fatal("nilCache.SaveCache expected error")
	}
	if loaded, err := nilCache.LoadCache(t.TempDir()); loaded || err != nil {
		t.Fatalf("nilCache.LoadCache = (%v, %v), want (false, nil)", loaded, err)
	}
	if nilCache.ValidateAndCleanStale() != 0 || nilCache.BulkInvalidate([]string{"A"}) != 0 || nilCache.GetEntryCount() != 0 {
		t.Fatal("nilCache mutators/counters must fail closed to 0")
	}
	if nilCache.GetFilePathsForKind(objects.KindGoal) != nil || nilCache.GetMetadata() != nil || nilCache.GetAll() != nil || nilCache.GetEnsureRunner() != nil {
		t.Fatal("nilCache accessors must fail closed to nil")
	}
	nilCache.Set("GOAL-NIL", &ObjectIDCacheEntry{ID: "GOAL-NIL", Kind: objects.KindGoal})
	nilCache.Invalidate("GOAL-NIL")
	nilCache.InvalidateKind(objects.KindGoal)
	nilCache.AddEntriesFromBuild(t.TempDir(), map[string]*ObjectIDCacheEntry{"A": {ID: "A", Kind: objects.KindGoal, FilePath: "a.yaml"}})
	nilCache.SetMetadata(&ObjectIDCacheMetadata{ProjectRoot: t.TempDir()})
	nilCache.Clear()
	nilCache.ClearInMemoryCache(t.TempDir())
}
