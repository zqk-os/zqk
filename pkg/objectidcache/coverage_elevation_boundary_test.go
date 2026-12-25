package objectidcache

import (
	stdcontext "context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubShutdownStorageProvider struct {
	storage.ObjectStorageProvider
	shutdownErr error
	called      atomic.Int32
}

func (s *stubShutdownStorageProvider) Shutdown(stdcontext.Context) error {
	s.called.Add(1)
	return s.shutdownErr
}

type stubCASIndexWarmer struct {
	err   error
	calls atomic.Int32
}

func (w *stubCASIndexWarmer) EnsureCASIndexFromPaths(string, map[string]string) error {
	w.calls.Add(1)
	return w.err
}

type elevationProgressRecorder struct {
	events []string
}

func (r *elevationProgressRecorder) NotifyCacheProgress(status, _ string) {
	r.events = append(r.events, status)
}

func TestParseReferenceKind_AllForms(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "account:acct-1", want: objects.KindAccount},
		{in: "domain:organizational:goal:GOAL-1", want: "goal"},
		{in: "backlog_item:BLI-9", want: "backlog_item"},
		{in: "GOAL-123", want: "goal"},
		{in: "plainid", want: ""},
	}
	for _, tc := range cases {
		if got := parseReferenceKind(tc.in); got != tc.want {
			t.Fatalf("parseReferenceKind(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDiscoverObjectKinds_ContextAndWrappers(t *testing.T) {
	root := t.TempDir()
	procDir := datacell.ProcessPrimaryDir(root)
	if err := fileutil.MkdirAll(filepath.Join(procDir, "goals"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	if got := discoverObjectKinds(procDir); len(got) == 0 {
		t.Fatalf("expected non-empty discovered kinds for %s", procDir)
	}

	var nilCtx stdcontext.Context
	if got := DiscoverObjectKindsWithContext(nilCtx, procDir); len(got) == 0 {
		t.Fatalf("expected non-empty discovered kinds with nil context")
	}

	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()
	if got := DiscoverObjectKindsWithContext(canceledCtx, procDir); len(got) > 0 && got[0] == "" {
		t.Fatalf("unexpected empty kind in %v", got)
	}
}

func TestSubscriberHandleMutation_And_NilGuards(t *testing.T) {
	var nilSub *objectIDCacheSubscriber
	if err := nilSub.HandleMutation(t.Context(), storage.MutationEvent{Op: storage.MutationOpPut}); err != nil {
		t.Fatalf("nil subscriber HandleMutation error: %v", err)
	}

	tmpDir := t.TempDir()
	validFile := filepath.Join(tmpDir, "goal.yaml")
	if err := fileutil.WriteStandardFile(validFile, []byte("id: GOAL-SUB-1\n")); err != nil {
		t.Fatal(err)
	}

	c := &ObjectIDCache{}
	// Exercise ensureMapsLocked when all three maps start nil.
	c.Set("GOAL-SUB-1", &ObjectIDCacheEntry{ID: "GOAL-SUB-1", Kind: "goal", FilePath: validFile})

	sub := &objectIDCacheSubscriber{cache: c}
	if err := sub.HandleMutation(t.Context(), storage.MutationEvent{
		Op: storage.MutationOpPut, ID: "GOAL-SUB-1", Kind: "goal", Path: validFile,
	}); err != nil {
		t.Fatalf("HandleMutation Put error: %v", err)
	}
	if err := sub.HandleMutation(t.Context(), storage.MutationEvent{
		Op: storage.MutationOpPut, ID: "GOAL-SUB-MISS", Kind: "goal", Path: filepath.Join(tmpDir, "missing.yaml"),
	}); err != nil {
		t.Fatalf("HandleMutation Put missing error: %v", err)
	}
	if err := sub.HandleMutation(t.Context(), storage.MutationEvent{
		Op: storage.MutationOpDelete, ID: "GOAL-SUB-1",
	}); err != nil {
		t.Fatalf("HandleMutation Delete error: %v", err)
	}
}

func TestNilCacheAndAccessorBoundaryGuards(t *testing.T) {
	var nilCache *ObjectIDCache
	nilCache.SetProgressNotifier(nil)
	nilCache.ClearInMemoryCache(t.TempDir())
	nilCache.Clear()
	nilCache.InvalidateKind("goal")
	if got := nilCache.kindNamesForReverseReferenceScan(); got != nil {
		t.Fatalf("expected nil kind names, got %v", got)
	}
	if got := nilCache.GetMetadata(); got != nil {
		t.Fatalf("expected nil metadata, got %+v", got)
	}
	nilCache.SetMetadata(nil)
	if got := nilCache.readCacheFilePath(t.TempDir()); got == "" {
		t.Fatal("expected non-empty fallback cache path for nil cache")
	}
	if err := nilCache.SaveCache(t.TempDir()); err == nil {
		t.Fatal("expected error calling SaveCache on nil cache")
	}

	uninit := &ObjectIDCache{}
	uninit.InvalidateKind("goal")
	uninit.ClearInMemoryCache("")
	if got := uninit.EntriesForID(""); got != nil {
		t.Fatalf("expected nil for empty ID, got %v", got)
	}
	if got := uninit.EntriesForID("GOAL-X"); got != nil {
		t.Fatalf("expected nil for uninitialized cache, got %v", got)
	}
	if got := uninit.GetEntriesByKind(""); got != nil {
		t.Fatalf("expected nil for empty kind, got %v", got)
	}

	c := NewObjectIDCache()
	c.processDir = t.TempDir()
	c.Set("UNK-1", &ObjectIDCacheEntry{ID: "UNK-1", Kind: "unknown_custom_kind", FilePath: "unk.yaml"})
	if got := c.EntriesForID("MISSING"); got != nil {
		t.Fatalf("expected nil for missing ID, got %v", got)
	}
	if entry, ok := c.Get("UNK-1"); !ok || entry.FilePath != filepath.Join(c.processDir, "unk.yaml") {
		t.Fatalf("unexpected entryFromBucket for unknown kind: (%+v, %v)", entry, ok)
	}
	if got := resolveBucketEntryFullPath("", "", "rel.yaml"); got != "rel.yaml" {
		t.Fatalf("expected rel.yaml with empty base, got %q", got)
	}
}

func TestValidateAndCleanStale_HealsCASAndTracksMTimeDrift(t *testing.T) {
	testRoot, fos, secCtx := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(testRoot)
	})

	createCtx := pkgctx.WithPromoteOnCreate(t.Context())
	if err := fos.Create(createCtx, secCtx, map[string]any{
		"id":          "GOAL-HEAL-1",
		"kind":        "goal",
		"title":       "Heal Target",
		"description": "Substantive description for CAS healing boundary test.",
		"status":      "active",
	}); err != nil {
		t.Fatalf("fos.Create failed: %v", err)
	}
	if err := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(testRoot, 2*time.Second); err != nil {
		t.Fatalf("FlushAllListingIndexes failed: %v", err)
	}

	procDir := datacell.ProcessPrimaryDir(testRoot)
	driftFile := filepath.Join(procDir, "goals", "drift.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(driftFile), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(driftFile, []byte("id: GOAL-DRIFT-1\n")); err != nil {
		t.Fatal(err)
	}

	c := NewObjectIDCache()
	c.processDir = procDir
	c.Set("GOAL-HEAL-1", &ObjectIDCacheEntry{
		ID: "GOAL-HEAL-1", Kind: "goal",
		FilePath: filepath.Join(procDir, "goals", "deleted_old_hash.yaml"),
		MTime:    time.Now(),
	})
	c.Set("GOAL-DRIFT-1", &ObjectIDCacheEntry{
		ID: "GOAL-DRIFT-1", Kind: "goal", FilePath: driftFile,
		MTime: time.Now().Add(-10 * time.Minute),
	})
	c.Set("GOAL-GONE-1", &ObjectIDCacheEntry{
		ID: "GOAL-GONE-1", Kind: "goal",
		FilePath: filepath.Join(procDir, "goals", "gone.yaml"),
		MTime:    time.Now(),
	})
	c.idToIndex = nil

	changes := c.ValidateAndCleanStale()
	if changes != 2 {
		t.Fatalf("expected 2 changes (1 healed + 1 stale), got %d", changes)
	}
	if _, ok := c.Get("GOAL-HEAL-1"); !ok {
		t.Fatal("expected GOAL-HEAL-1 to be healed and retained")
	}
	if _, ok := c.Get("GOAL-GONE-1"); ok {
		t.Fatal("expected GOAL-GONE-1 to be removed")
	}
	c.removeStaleIDsLocked([]string{"NOT-IN-MAP"})
}

func TestDrainPending_BurstAndResolutionBranches(t *testing.T) {
	testRoot, fos, secCtx := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	storage.ResetObjectIDCachePendingForTest()
	t.Cleanup(func() {
		storage.ResetObjectIDCachePendingForTest()
		TeardownObjectIDCacheTestRoot(testRoot)
	})

	createCtx := pkgctx.WithPromoteOnCreate(t.Context())
	if err := fos.Create(createCtx, secCtx, map[string]any{
		"id":          "GOAL-DRAIN-LIVE",
		"kind":        "goal",
		"title":       "Drain Live CAS",
		"description": "Substantive description for CAS pending drain boundary test.",
		"status":      "active",
	}); err != nil {
		t.Fatalf("fos.Create failed: %v", err)
	}
	if err := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(testRoot, 2*time.Second); err != nil {
		t.Fatalf("FlushAllListingIndexes failed: %v", err)
	}

	procDir := datacell.ProcessPrimaryDir(testRoot)
	liveYAML := filepath.Join(procDir, "goals", "drain-parsed.yaml")
	if err := fileutil.WriteStandardFile(liveYAML, []byte("id: GOAL-DRAIN-PARSED\n")); err != nil {
		t.Fatal(err)
	}

	// Missing file triggers invalidate path, empty kind triggers parseReferenceKind, audit_event triggers high-volume clear.
	storage.NoteObjectIDCachePending(testRoot, string(storage.ObjectIDCachePendingOpUpdate), "GOAL-DRAIN-LIVE", "goal", filepath.Join(procDir, "goals", "old.yaml"), "test")
	storage.NoteObjectIDCachePending(testRoot, string(storage.ObjectIDCachePendingOpUpdate), "GOAL-DRAIN-PARSED", "", liveYAML, "test")
	storage.NoteObjectIDCachePending(testRoot, string(storage.ObjectIDCachePendingOpUpdate), "GOAL-DRAIN-GONE", "goal", filepath.Join(procDir, "goals", "missing.yaml"), "test")
	storage.NoteObjectIDCachePending(testRoot, string(storage.ObjectIDCachePendingOpUpdate), "AUD-DRAIN-1", objects.KindAuditEvent, liveYAML, "test")

	for i := 0; i < storage.SignificantCacheChangePendingThreshold; i++ {
		id := fmt.Sprintf("GOAL-BURST-%d", i)
		storage.NoteObjectIDCachePending(testRoot, string(storage.ObjectIDCachePendingOpInvalidate), id, "goal", "", "burst")
	}

	drainObjectIDCachePending(testRoot)

	glob := GetGlobalObjectIDCache()
	if _, ok := glob.Get("GOAL-DRAIN-LIVE"); !ok {
		t.Fatal("expected GOAL-DRAIN-LIVE to be resolved and cached")
	}
	if _, ok := glob.Get("GOAL-DRAIN-PARSED"); !ok {
		t.Fatal("expected GOAL-DRAIN-PARSED to be cached via parseReferenceKind")
	}
}

func TestPersistCacheChanges_DelayProtectedRootAndEquivalence(t *testing.T) {
	testRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(testRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	oldDebounce, oldMax := cachePersistDebounce, cachePersistMaxDelay
	t.Cleanup(func() {
		StopObjectIDCachePersistForTest("")
		cachePersistDebounce = oldDebounce
		cachePersistMaxDelay = oldMax
	})

	persistCacheChanges(nil, testRoot, "nil cache")
	if isProtectedCacheRootInTest(nil, "") {
		t.Fatal("expected false for empty root")
	}
	if skipObjectIDCachePersistForTestIsolation("") {
		t.Fatal("expected false for empty root")
	}

	// Trigger immediate max-delay flush without sleeping.
	cachePersistDebounce = time.Hour
	cachePersistMaxDelay = time.Millisecond
	persistFirstAt.Store(time.Now().Add(-time.Second).UnixNano())
	persistCacheChanges(GetGlobalObjectIDCache(), testRoot, "max delay flush")

	// Trigger remain < wait branch.
	StopObjectIDCachePersistForTest("")
	cachePersistDebounce = time.Hour
	cachePersistMaxDelay = 10 * time.Second
	persistFirstAt.Store(time.Now().Add(-time.Second).UnixNano())
	persistCacheChanges(GetGlobalObjectIDCache(), testRoot, "remain clamp")
	StopObjectIDCachePersistForTest("")

	// isEquivalentProjectRoot variants including symlink resolution.
	if isEquivalentProjectRoot("", testRoot) {
		t.Fatal("expected false for empty path")
	}
	if !isEquivalentProjectRoot(testRoot+string(filepath.Separator)+".", testRoot) {
		t.Fatal("expected cleaned equivalent paths to match")
	}
	linkPath := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(testRoot, linkPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}
	if !isEquivalentProjectRoot(linkPath, testRoot) {
		t.Fatal("expected symlinked root to match target root")
	}

	// TeardownObjectIDCacheTestRoot shuts down and removes registered storage provider.
	if _, err := storage.GetGlobalStorageProviderCache().GetOrCreate(t.Context(), testRoot); err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}
	TeardownObjectIDCacheTestRoot(testRoot)
	if _, ok := storage.GetGlobalStorageProviderCache().Get(testRoot); ok {
		t.Fatal("expected provider removed from StorageProviderCache after teardown")
	}
}

func TestEnsureObjectIDCacheReady_WarmStorageAndObservers(t *testing.T) {
	testRoot1, fos1, secCtx1 := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	testRoot2 := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(testRoot2), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(testRoot1)
		TeardownObjectIDCacheTestRoot(testRoot2)
	})

	if err := fos1.Create(t.Context(), secCtx1, map[string]any{
		"id":    "GOAL-READY-1",
		"kind":  "goal",
		"title": "Ready Goal",
	}); err != nil {
		t.Fatalf("fos1.Create failed: %v", err)
	}

	prevSave, prevBuild, prevHit, prevMiss := getCacheLifecycleObservers()
	var buildEvents atomic.Int32
	SetCacheLifecycleObservers(prevSave, func(string, string, int, bool, time.Duration) {
		buildEvents.Add(1)
	}, prevHit, prevMiss)
	t.Cleanup(func() {
		SetCacheLifecycleObservers(prevSave, prevBuild, prevHit, prevMiss)
	})

	rec := &elevationProgressRecorder{}
	if err := EnsureObjectIDCacheReady(t.Context(), testRoot1, true, rec, fos1); err != nil {
		t.Fatalf("EnsureObjectIDCacheReady(root1, rebuild) failed: %v", err)
	}
	if err := EnsureObjectIDCacheReady(t.Context(), testRoot1, false, rec, fos1); err != nil {
		t.Fatalf("EnsureObjectIDCacheReady(root1, loaded) failed: %v", err)
	}
	if err := EnsureObjectIDCacheReady(t.Context(), testRoot2, false, nil, nil); err != nil {
		t.Fatalf("EnsureObjectIDCacheReady(root2) failed: %v", err)
	}

	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()
	if err := EnsureObjectIDCacheReady(canceledCtx, testRoot2, true, nil, nil); err == nil {
		t.Fatal("expected error for canceled context")
	}

	// Fresh cache BuildCache on testRoot1 hits finishLoadedCacheBuild + load observer.
	fresh := NewObjectIDCache()
	if err := fresh.BuildCache(t.Context(), testRoot1, false); err != nil {
		t.Fatalf("fresh.BuildCache(load) failed: %v", err)
	}
	if buildEvents.Load() < 2 {
		t.Fatalf("expected >= 2 build observer callbacks (build+load), got %d", buildEvents.Load())
	}
}

func TestCacheWarm_HelpersShutdownAndParallelPaths(t *testing.T) {
	testRoot := t.TempDir()
	cache := NewObjectIDCache()
	cache.Set("GOAL-W1", &ObjectIDCacheEntry{ID: "GOAL-W1", Kind: "goal", FilePath: filepath.Join(testRoot, "g1.yaml")})

	// Test factory provider nil fallback and error path.
	cacheStorageFactoryMu.Lock()
	origFactory := cacheStorageFactoryProvider
	cacheStorageFactoryProvider = nil
	cacheStorageFactoryMu.Unlock()
	t.Cleanup(func() {
		cacheStorageFactoryMu.Lock()
		cacheStorageFactoryProvider = origFactory
		cacheStorageFactoryMu.Unlock()
	})
	if fn := getCacheStorageFactoryProvider(); fn == nil {
		t.Fatal("expected non-nil default storage factory provider")
	}

	cacheStorageFactoryMu.Lock()
	cacheStorageFactoryProvider = func(stdcontext.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory unavailable")
	}
	cacheStorageFactoryMu.Unlock()
	if got := GetStorageProviderForCache(testRoot); got != nil {
		t.Fatalf("expected nil storage provider on factory error, got %v", got)
	}
	warmCASIndexesFromCacheUntilShutdown(t.Context(), testRoot, cache, nil, 0)()

	// Non-FileObjectStorage provider exercises fileStorage == nil branch.
	nonFileProv := &stubShutdownStorageProvider{}
	warmCASIndexesFromCacheUntilShutdown(t.Context(), testRoot, cache, nonFileProv, 0)()

	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()
	warmCASIndexesFromCacheUntilShutdown(canceledCtx, testRoot, cache, nonFileProv, 0)()

	// buildStorageShutdownFunc exercises shutdownable success and error.
	okProv := &stubShutdownStorageProvider{}
	buildStorageShutdownFunc(okProv, 0)()
	errProv := &stubShutdownStorageProvider{shutdownErr: errors.New("close err")}
	buildStorageShutdownFunc(errProv, 50*time.Millisecond)()
	if okProv.called.Load() != 1 || errProv.called.Load() != 1 {
		t.Fatal("expected Shutdown invoked on both stub providers")
	}

	// preInitKindMapperForWarm and mergeCASIndexesInParallel with nil ctx, >= 4 kinds, unknown kind, and canceled ctx.
	var nilCtx stdcontext.Context
	byKind := map[string]map[string]string{
		"goal":              {"G-1": "g1.yaml"},
		"requirement":       {"R-1": "r1.yaml"},
		"backlog_item":      {"B-1": "b1.yaml"},
		"priority_plan":     {"P-1": "p1.yaml"},
		"unknown_warm_kind": {"U-1": "u1.yaml"},
	}
	preInitKindMapperForWarm(nilCtx, byKind)
	preInitKindMapperForWarm(canceledCtx, byKind)

	warmer := &stubCASIndexWarmer{err: errors.New("warm error")}
	mergeCASIndexesInParallel(nilCtx, warmer, byKind)
	mergeCASIndexesInParallel(canceledCtx, warmer, byKind)
	if warmer.calls.Load() < 4 {
		t.Fatalf("expected >= 4 warmer calls, got %d", warmer.calls.Load())
	}
	flushWarmedCASIndexes(testRoot, cache, 0)
}

func TestBackgroundCacheBuilders_SyncFallbackAndWait(t *testing.T) {
	origResolver := getProjectRootResolver()
	SetProjectRootResolver(func(s string) string { return s })
	t.Cleanup(func() {
		SetProjectRootResolver(origResolver)
	})

	// Empty root guards across background_wait.go and cache_warm.go.
	triggerBackgroundObjectIDCacheBuild("", false)
	triggerBackgroundReverseReferenceIndexBuild("")
	projectCacheBgIncObjectID("")
	projectCacheBgDecObjectID("")
	projectCacheBgDecObjectID(filepath.Join(t.TempDir(), "unregistered"))
	projectCacheBgDecReverseRef("")
	notifyCacheSidecarsIdle("")
	if err := WaitProjectCacheBackgroundWork(t.Context(), ""); err != nil {
		t.Fatalf("expected nil wait for empty root, got %v", err)
	}
	if HasProjectCacheBackgroundState("") {
		t.Fatal("expected false for empty root")
	}

	validRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(validRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(validRoot)
	})

	// Timeout of 1ns causes discovery timeout -> kindMapper fallback in tryBuildAndSaveReverseReferenceIndexSync.
	if tryBuildAndSaveReverseReferenceIndexSync("", time.Second) {
		t.Fatal("expected false for empty root")
	}
	if !tryBuildAndSaveReverseReferenceIndexSync(validRoot, time.Nanosecond) {
		t.Fatal("expected true via kindMapper fallback when discovery times out on validRoot")
	}

	// Blocked .zqk file causes SaveCache to fail -> triggers background fallback in triggerBackgroundReverseReferenceIndexBuild.
	blockedRoot := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("blocker")); err != nil {
		t.Fatal(err)
	}
	if tryBuildAndSaveReverseReferenceIndexSync(blockedRoot, 5*time.Second) {
		t.Fatal("expected false when .zqk is a regular file")
	}
	if err := ensureReverseReferenceIndexSync(blockedRoot, datacell.ProcessPrimaryDir(blockedRoot), nil); err == nil {
		t.Fatal("expected error when sync with discovery fails")
	}
	if err := ensureReverseReferenceIndexSync(blockedRoot, datacell.ProcessPrimaryDir(blockedRoot), []string{"goal"}); err == nil {
		t.Fatal("expected error when BuildFromScan/SaveCache fails on blocked root")
	}
	triggerBackgroundReverseReferenceIndexBuild(blockedRoot)
	if err := WaitProjectCacheBackgroundWork(t.Context(), blockedRoot); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(blockedRoot): %v", err)
	}

	// Background object ID cache build + force rebuild drained cleanly before exit.
	TriggerBackgroundObjectIDCacheBuild(validRoot)
	TriggerBackgroundObjectIDCacheForceRebuild(blockedRoot)
	if err := WaitProjectCacheBackgroundWork(t.Context(), validRoot); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(validRoot): %v", err)
	}
	if err := WaitProjectCacheBackgroundWork(t.Context(), blockedRoot); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(blockedRoot 2): %v", err)
	}
}

func TestUpdateObjectIDCache_And_BuildEdgeErrors(t *testing.T) {
	testRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	procDir := datacell.ProcessPrimaryDir(testRoot)
	if err := fileutil.MkdirAll(filepath.Join(procDir, "goals"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		TeardownObjectIDCacheTestRoot(testRoot)
	})

	goalFile := filepath.Join(procDir, "goals", "GOAL-UPD-1.yaml")
	if err := fileutil.WriteStandardFile(goalFile, []byte("id: GOAL-UPD-1\n")); err != nil {
		t.Fatal(err)
	}

	// Update twice: second call hits existed == true branch.
	if err := UpdateObjectIDCache("GOAL-UPD-1", "goal", goalFile); err != nil {
		t.Fatalf("first UpdateObjectIDCache failed: %v", err)
	}
	if err := UpdateObjectIDCache("GOAL-UPD-1", "goal", goalFile); err != nil {
		t.Fatalf("second UpdateObjectIDCache failed: %v", err)
	}

	// SkipIndexUpdateWait path.
	releaseSkip := filecas.AcquireSkipIndexUpdateWait()
	if err := UpdateObjectIDCache("GOAL-UPD-1", "goal", goalFile); err != nil {
		t.Fatalf("UpdateObjectIDCache with skip wait failed: %v", err)
	}
	releaseSkip()

	// InvalidateObjectIDCacheKind with metadata.ProjectRoot populated.
	glob := GetGlobalObjectIDCache()
	glob.SetMetadata(&ObjectIDCacheMetadata{ProjectRoot: testRoot, ProcessDir: procDir})
	InvalidateObjectIDCacheKind("goal")

	// discoverKindsForBuild with canceled context and SaveCache error on missing processDir.
	missingRoot := t.TempDir()
	c := NewObjectIDCache()
	if err := c.SaveCache(missingRoot); err == nil {
		t.Fatal("expected SaveCache error when processDir is missing")
	}
	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()
	buildCtx := initializeCacheBuildContext(c, missingRoot, true)
	if kinds := discoverKindsForBuild(canceledCtx, missingRoot, buildCtx); kinds == nil {
		t.Fatal("expected non-nil slice from discoverKindsForBuild fallback")
	}
	ensureReverseReferenceIndexAfterBuild(t.TempDir(), []string{"goal"}, true, buildCtx.Logger)
}
