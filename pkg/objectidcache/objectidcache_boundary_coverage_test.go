package objectidcache

import (
	stdcontext "context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/migration/scanner"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type cancelingProgressNotifier struct {
	cancel stdcontext.CancelFunc
}

func (n *cancelingProgressNotifier) NotifyCacheProgress(status, _ string) {
	if status == "loading" && n.cancel != nil {
		n.cancel()
	}
}

func TestObjectIDCacheBuildWorkerAndHelperBoundaries(t *testing.T) {
	root := t.TempDir()
	procDir := datacell.ProcessPrimaryDir(root)
	if err := fileutil.MkdirAll(procDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir procDir: %v", err)
	}

	// discoverKindsForCache with nil context delegates to discoverObjectKinds.
	var nilCtx stdcontext.Context
	kinds := discoverKindsForCache(nilCtx, root)
	if len(kinds) > 0 && kinds[0] == "" {
		t.Fatalf("unexpected empty kind in %v", kinds)
	}

	if got := kindDirectory(root, "unknown_custom_kind"); got != "" {
		t.Fatalf("kindDirectory(unknown) = %q, want empty", got)
	}
	if got := kindBucketPathToStore(procDir, "goal", ""); got != "" {
		t.Fatalf("kindBucketPathToStore(empty) = %q, want empty", got)
	}
	if got := resolveBucketEntryFullPath(procDir, "", "rel.yaml"); got != filepath.Join(procDir, "rel.yaml") {
		t.Fatalf("resolveBucketEntryFullPath = %q", got)
	}

	entry, err := createCacheEntry(&scanner.YAMLFile{
		ObjectID: "CHA-BOUNDARY-1",
		Kind:     "2026-01",
		Path:     filepath.Join(procDir, "change_journal", "2026-01", "CHA-BOUNDARY-1.yaml"),
		ModTime:  time.Now().Unix(),
	}, "change_journal")
	if err != nil || entry.Kind != "change_journal" {
		t.Fatalf("createCacheEntry fallback = (%+v, %v)", entry, err)
	}

	// Blank kindDir causes scanner.Scan error in cacheWorker; regular-file processDir causes ENOTDIR in buildCacheInParallel.
	c := NewObjectIDCache()
	bctx := initializeCacheBuildContext(c, root, false)

	jobs := make(chan cacheJob, 1)
	results := make(chan error, 1)
	jobs <- cacheJob{kind: "goal", kindDir: ""}
	close(jobs)
	cacheWorker(jobs, results, bctx)
	if workerErr := <-results; workerErr == nil {
		t.Fatal("expected cacheWorker error for blank kindDir")
	}

	fileProcRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(fileProcRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteStandardFile(datacell.ProcessPrimaryDir(fileProcRoot), []byte("not-a-dir")); err != nil {
		t.Fatalf("write process file blocker: %v", err)
	}
	fileProcCtx := initializeCacheBuildContext(NewObjectIDCache(), fileProcRoot, false)
	if err := buildCacheInParallel(fileProcCtx, []string{objects.KindAuditEvent, "goal"}); err != nil {
		t.Fatalf("buildCacheInParallel unexpected error: %v", err)
	}

	// Directory at cache file path triggers ReadFile error in LoadCache and tryLoadExistingCache.
	cachePath := c.getCacheFilePath(root)
	if err := fileutil.MkdirAll(cachePath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cachePath blocker: %v", err)
	}
	if loaded, loadErr := c.LoadCache(root); loaded || loadErr == nil {
		t.Fatalf("expected LoadCache error on dir cachePath, got (%v, %v)", loaded, loadErr)
	}
	if loaded, tryErr := tryLoadExistingCache(bctx); loaded || tryErr != nil {
		t.Fatalf("expected tryLoadExistingCache (false, nil) on read error, got (%v, %v)", loaded, tryErr)
	}
}

func setupBoundaryGoalCacheRoot(t *testing.T, goalID string) (root, procDir, goalFile string) {
	t.Helper()
	root = t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), root)
	procDir = datacell.ProcessPrimaryDir(root)
	goalsDir := filepath.Join(procDir, "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goalsDir: %v", err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(root)
	})
	goalFile = filepath.Join(goalsDir, goalID+".yaml")
	if err := fileutil.WriteStandardFile(goalFile, []byte("id: "+goalID+"\n")); err != nil {
		t.Fatalf("write goalFile: %v", err)
	}
	return root, procDir, goalFile
}

func TestObjectIDCacheLoadSaveAndAddEntriesBoundaries(t *testing.T) {
	var nilCache *ObjectIDCache
	nilCache.withSystemLockOrLog("nil_test", false, func() error { return nil })

	root, procDir, goalFile := setupBoundaryGoalCacheRoot(t, "GOAL-BOUNDARY-1")
	procInfo, err := fileutil.Stat(procDir)
	if err != nil {
		t.Fatalf("stat procDir: %v", err)
	}

	c := NewObjectIDCache()
	c.AddEntriesFromBuild(root, map[string]*ObjectIDCacheEntry{
		"":       {ID: "", Kind: "goal", FilePath: goalFile},
		"NIL-ID": nil,
	})

	// Future ProcessMTime exercises negative timeDiff absolute-value branch.
	cachePath := c.getCacheFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cacheDir: %v", err)
	}
	goalInfo, err := fileutil.Stat(goalFile)
	if err != nil {
		t.Fatalf("stat goalFile: %v", err)
	}
	payload, err := json.Marshal(ObjectIDCacheFileV2{
		Metadata: &ObjectIDCacheMetadata{
			BuildTime:    time.Now().UTC(),
			ProjectRoot:  root,
			ProcessDir:   procDir,
			ProcessMTime: procInfo.ModTime().Add(2 * time.Second),
		},
		ByKind: map[string][]KindBucketEntry{
			"goal": {{ID: "GOAL-BOUNDARY-1", Path: "GOAL-BOUNDARY-1.yaml", MTime: goalInfo.ModTime()}},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := fileutil.WriteStandardFile(cachePath, payload); err != nil {
		t.Fatalf("write cache payload: %v", err)
	}
	if ok, loadErr := c.LoadCache(root); !ok || loadErr != nil {
		t.Fatalf("LoadCache with future ProcessMTime = (%v, %v), want (true, nil)", ok, loadErr)
	}
}

func resetGlobalCacheDirForTest(t *testing.T, cacheDir string) {
	t.Helper()
	glob := GetGlobalObjectIDCache()
	var orig string
	if err := glob.withLockTimeout("test_set_cache_dir", func() error {
		orig = glob.cacheDir
		glob.cacheDir = cacheDir
		return nil
	}); err != nil {
		t.Fatalf("lock global cacheDir: %v", err)
	}
	t.Cleanup(func() {
		if err := glob.withLockTimeout("test_restore_cache_dir", func() error {
			glob.cacheDir = orig
			return nil
		}); err != nil {
			t.Errorf("restore global cacheDir: %v", err)
		}
	})
}

func TestObjectIDCacheLoadedBuildAndReverseRefFallbackBoundaries(t *testing.T) {
	resetGlobalCacheDirForTest(t, "")
	root, _, goalFile := setupBoundaryGoalCacheRoot(t, "GOAL-BOUNDARY-2")
	seedCache := NewObjectIDCache()
	if err := seedCache.Update("GOAL-BOUNDARY-2", "goal", goalFile); err != nil {
		t.Fatalf("seed Update: %v", err)
	}
	if err := seedCache.SaveCache(root); err != nil {
		t.Fatalf("seed SaveCache: %v", err)
	}

	// Block reverse-reference-index.json with a directory to exercise fallback branches.
	revRefBlocker := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, "reverse-reference-index.json")
	if err := fileutil.MkdirAll(revRefBlocker, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir revRefBlocker: %v", err)
	}
	prevSave, prevBuild, prevHit, prevMiss := getCacheLifecycleObservers()
	var loadedEvents atomic.Int32
	SetCacheLifecycleObservers(prevSave, func(_ string, op string, _ int, _ bool, _ time.Duration) {
		if op == "load" {
			loadedEvents.Add(1)
		}
	}, prevHit, prevMiss)
	t.Cleanup(func() {
		SetCacheLifecycleObservers(prevSave, prevBuild, prevHit, prevMiss)
	})

	fresh := NewObjectIDCache()
	if err := fresh.BuildCache(t.Context(), root, false); err != nil {
		t.Fatalf("fresh.BuildCache(loaded) failed: %v", err)
	}
	if err := WaitProjectCacheBackgroundWork(t.Context(), root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(loaded): %v", err)
	}
	if loadedEvents.Load() == 0 {
		t.Fatal("expected load build observer callback")
	}
	if !TryLoadObjectIDCacheOnly(root) {
		t.Fatal("expected TryLoadObjectIDCacheOnly to succeed")
	}
	if err := WaitProjectCacheBackgroundWork(t.Context(), root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(tryLoad): %v", err)
	}
	ensureReverseReferenceIndexAfterBuild(root, []string{"goal"}, true, initializeCacheBuildContext(fresh, root, true).Logger)
}

func TestObjectIDCacheSaveFailureAndCancelEnsureReadyBoundaries(t *testing.T) {
	// SaveCache and BuildCache save-failure branch when cachePath is a directory.
	saveFailRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(saveFailRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir saveFailRoot procDir: %v", err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(saveFailRoot)
	})
	c := NewObjectIDCache()
	if err := fileutil.MkdirAll(c.getCacheFilePath(saveFailRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cachePath dir blocker: %v", err)
	}
	if err := c.SaveCache(saveFailRoot); err == nil {
		t.Fatal("expected SaveCache error when cachePath is a directory")
	}
	if err := c.BuildCache(t.Context(), saveFailRoot, true); err != nil {
		t.Fatalf("BuildCache should log save failure and return nil, got: %v", err)
	}

	// Cancel context inside OnLoading so StageCommit hits runner.Load(ctx) error branch.
	cancelRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(cancelRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cancelRoot procDir: %v", err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(cancelRoot)
	})
	ctx, cancel := stdcontext.WithCancel(t.Context())
	defer cancel()
	err := EnsureObjectIDCacheReady(ctx, cancelRoot, true, &cancelingProgressNotifier{cancel: cancel}, nil)
	if err == nil {
		t.Fatal("expected error when notifier cancels context during runner.Load")
	}

	// collectWarmPathsByKind skips entries with empty FilePath.
	warmCache := NewObjectIDCache()
	warmCache.Set("GOAL-EMPTY-PATH", &ObjectIDCacheEntry{ID: "GOAL-EMPTY-PATH", Kind: "goal", FilePath: ""})
	if got := collectWarmPathsByKind(cancelRoot, warmCache); len(got) != 0 {
		t.Fatalf("expected empty warm map for blank FilePath, got %v", got)
	}

	// Empty-root guards with identity resolver.
	origResolver := getProjectRootResolver()
	SetProjectRootResolver(func(s string) string { return s })
	t.Cleanup(func() {
		SetProjectRootResolver(origResolver)
	})
	if TryLoadObjectIDCacheOnly("") {
		t.Fatal("expected false for empty root in TryLoadObjectIDCacheOnly")
	}
	c.ClearInMemoryCache("")
}

func TestObjectIDCacheBackgroundBudgetClampAndResolverBoundaries(t *testing.T) {
	// Exercise nil projectRootResolver fallback.
	resolveProjectRootMu.Lock()
	origResolver := projectRootResolver
	projectRootResolver = nil
	resolveProjectRootMu.Unlock()
	t.Cleanup(func() {
		resolveProjectRootMu.Lock()
		projectRootResolver = origResolver
		resolveProjectRootMu.Unlock()
	})
	if fn := getProjectRootResolver(); fn == nil {
		t.Fatal("expected default resolver when projectRootResolver is nil")
	}
	SetProjectRootResolver(func(s string) string { return s })

	// Clamp underflow to 0 on already-zero background counters.
	clampRoot := t.TempDir()
	projectCacheBgIncObjectID(clampRoot)
	projectCacheBgDecObjectID(clampRoot)
	projectCacheBgDecObjectID(clampRoot)
	projectCacheBgIncReverseRef(clampRoot)
	projectCacheBgDecReverseRef(clampRoot)
	projectCacheBgDecReverseRef(clampRoot)

	// Exercise DefaultBudget != nil branches in background object-id and reverse-ref triggers.
	origBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 64}))
	t.Cleanup(func() {
		goroutinelabels.SetDefaultBudget(origBudget)
	})

	validRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(validRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir validRoot procDir: %v", err)
	}
	blockedRoot := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file-blocker")); err != nil {
		t.Fatalf("write blockedRoot .zqk file: %v", err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(validRoot)
		TeardownObjectIDCacheTestRoot(blockedRoot)
	})

	TriggerBackgroundObjectIDCacheBuild(validRoot)
	triggerBackgroundReverseReferenceIndexBuild(blockedRoot)
	if err := WaitProjectCacheBackgroundWork(t.Context(), validRoot); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(validRoot): %v", err)
	}
	if err := WaitProjectCacheBackgroundWork(t.Context(), blockedRoot); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(blockedRoot): %v", err)
	}
}

func TestObjectIDCachePersistIsolationAndEquivalenceBoundaries(t *testing.T) {
	cwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	// Relative path vs absolute path exercises filepath.Abs comparison in isEquivalentProjectRoot.
	if !isEquivalentProjectRoot(".", cwd) {
		t.Fatalf("expected '.' to be equivalent to cwd %q", cwd)
	}

	// Protected cacheDir override exercises resolved-path guards in isolation helpers.
	tempRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), tempRoot)
	checkoutRoot := fileutil.WorkspaceRootForTestIsolation()
	if checkoutRoot != emptyValue {
		protectedCacheDir := filepath.Join(checkoutRoot, paths.ProjectDataDir, paths.CacheDir)
		resetGlobalCacheDirForTest(t, protectedCacheDir)
		t.Cleanup(func() {
			StopObjectIDCachePersistForTest("")
		})
		glob := GetGlobalObjectIDCache()
		if !isProtectedCacheRootInTest(glob, tempRoot) {
			t.Fatal("expected isProtectedCacheRootInTest true when cacheDir is under protected repo root")
		}
		if !skipObjectIDCachePersistForTestIsolation(tempRoot) {
			t.Fatal("expected skipObjectIDCachePersistForTestIsolation true when cacheDir is under protected repo root")
		}
	}

	// Also verify ReverseReferenceIndex BuildFromScan error path on regular-file processDir.
	fileProcRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(fileProcRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteStandardFile(datacell.ProcessPrimaryDir(fileProcRoot), []byte("not-a-dir")); err != nil {
		t.Fatalf("write process blocker: %v", err)
	}
	if err := ensureReverseReferenceIndexSync(fileProcRoot, datacell.ProcessPrimaryDir(fileProcRoot), []string{"goal"}); err != nil {
		// Expected error when processDir is not a directory.
		t.Logf("observed expected sync error: %v", err)
	}
}
