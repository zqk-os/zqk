package objectidcache

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestFlushPending_SkipsPersistOutsideTestRoot locks the CI failure where a deferred
// object-id-cache timer flushed into the live checkout .zqk while ZQK_TEST_ROOT was a
// temp project (TestInit_Greenfield_StarterKernelGraph panic).
func TestFlushPending_SkipsPersistOutsideTestRoot(t *testing.T) {
	testRoot := t.TempDir()
	checkoutRoot := fileutil.WorkspaceRootForTestIsolation()
	if checkoutRoot == emptyValue {
		t.Skip("workspace root not discovered; cannot assert live-checkout skip")
	}
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)

	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(testRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	checkoutCache := filepath.Join(checkoutRoot, paths.ProjectDataDir, paths.CacheDir, paths.ObjectIDCacheFile)
	beforeInfo, beforeErr := fileutil.Stat(checkoutCache)

	oldDebounce, oldMax := cachePersistDebounce, cachePersistMaxDelay
	cachePersistDebounce = time.Hour
	cachePersistMaxDelay = 2 * time.Hour
	t.Cleanup(func() {
		StopObjectIDCachePersistForTest("")
		cachePersistDebounce = oldDebounce
		cachePersistMaxDelay = oldMax
	})

	if !skipObjectIDCachePersistForTestIsolation(checkoutRoot) {
		t.Fatalf("expected skip for live checkout root %s under TEST_ROOT=%s", checkoutRoot, testRoot)
	}

	cache := GetGlobalObjectIDCache()
	if !isProtectedCacheRootInTest(cache, checkoutRoot) {
		t.Fatalf("expected protected skip for live checkout root %s under TEST_ROOT=%s", checkoutRoot, testRoot)
	}
	if isProtectedCacheRootInTest(cache, testRoot) {
		t.Fatalf("expected allow for TEST_ROOT=%s", testRoot)
	}
	persistCacheChanges(cache, checkoutRoot, "isolation probe")
	FlushPendingObjectIDCachePersist()

	afterInfo, afterErr := fileutil.Stat(checkoutCache)
	switch {
	case beforeErr != nil && afterErr == nil:
		t.Fatalf("object-id-cache was created under live checkout %s", checkoutCache)
	case beforeErr == nil && afterErr == nil:
		if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
			t.Fatalf("object-id-cache under live checkout changed after skipped flush")
		}
	}

	// Isolated instance: writes under TEST_ROOT remain allowed by the repo write guard.
	fresh := NewObjectIDCache()
	if err := fresh.SaveCache(testRoot); err != nil {
		t.Fatalf("SaveCache under TEST_ROOT: %v", err)
	}
	testCache := filepath.Join(testRoot, paths.ProjectDataDir, paths.CacheDir, paths.ObjectIDCacheFile)
	if _, err := fileutil.Stat(testCache); err != nil {
		t.Fatalf("expected object-id-cache under test root: %v", err)
	}
}

func TestStopObjectIDCachePersistForTest_ClearsRootWhenEmpty(t *testing.T) {
	persistRoot.Store("/some/checkout")
	persistDirty.Store(true)
	StopObjectIDCachePersistForTest("")
	if got, _ := persistRoot.Load().(string); got != emptyValue {
		t.Fatalf("persistRoot=%q want empty", got)
	}
	if persistDirty.Load() {
		t.Fatal("persistDirty still set")
	}
}

func TestRunProjectTestTeardown_StopsObjectIDCachePersistTimer(t *testing.T) {
	testRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(testRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	oldDebounce, oldMax := cachePersistDebounce, cachePersistMaxDelay
	cachePersistDebounce = 5 * time.Millisecond
	cachePersistMaxDelay = time.Hour
	t.Cleanup(func() {
		StopObjectIDCachePersistForTest("")
		cachePersistDebounce = oldDebounce
		cachePersistMaxDelay = oldMax
	})

	cache := GetGlobalObjectIDCache()
	persistCacheChanges(cache, testRoot, "teardown hook probe")
	if !persistDirty.Load() {
		t.Fatal("expected persistDirty to be set")
	}

	if err := storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, nil)); err != nil {
		t.Fatalf("RunProjectTestTeardown: %v", err)
	}
	if persistDirty.Load() {
		t.Fatal("expected RunProjectTestTeardown hook to clear persistDirty")
	}
	if got, _ := persistRoot.Load().(string); got != emptyValue {
		t.Fatalf("expected RunProjectTestTeardown hook to clear persistRoot, got %q", got)
	}
}
