package objectidcache

import (
	stdcontext "context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// A scheduler start installs a process-wide goroutine budget for the rest of the test binary. The
// background build must still be counted before it is spawned, otherwise a teardown that calls
// WaitProjectCacheBackgroundWork right after the trigger sees idle while the build is about to write
// .zqk/cache under a root t.TempDir is removing.
func TestTriggerBackgroundObjectIDCacheBuild_CountedBeforeReturnUnderBudget(t *testing.T) {
	prev := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{}))
	t.Cleanup(func() { goroutinelabels.SetDefaultBudget(prev) })

	for range 8 {
		root := t.TempDir()
		t.Cleanup(func() {
			if err := WaitProjectCacheBackgroundWork(stdcontext.Background(), root); err != nil {
				t.Errorf("join background build: %v", err)
			}
			TeardownObjectIDCacheTestRoot(root)
		})
		TriggerBackgroundObjectIDCacheBuild(root)
		if !HasProjectCacheBackgroundState(root) {
			t.Fatalf("background build for %s was not counted before TriggerBackgroundObjectIDCacheBuild returned", root)
		}
	}
}

func TestCacheWarm_NoOpNotifier(t *testing.T) {
	if noOpCacheProgressNotifier == nil {
		t.Fatal("expected non-nil noOpCacheProgressNotifier")
	}
	noOpCacheProgressNotifier.NotifyCacheProgress("kind", "step")
}

func TestWarmCASIndexesFromCache_ExcludesDraftPlane(t *testing.T) {
	testRoot, fos, secCtx := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	if secCtx == nil {
		t.Fatal("expected security context from test environment")
	}
	cache := NewObjectIDCache()

	draftID := "DOC-warm-draft-001"
	draftPath := storage.ObjectDraftPlanePath(testRoot, objects.KindDocEntry, draftID)
	cache.Set(draftID, &ObjectIDCacheEntry{
		ID:       draftID,
		Kind:     objects.KindDocEntry,
		FilePath: draftPath,
		MTime:    time.Now(),
		Exists:   true,
	})

	warmCASIndexesFromCache(stdcontext.Background(), testRoot, cache, fos, 100*time.Millisecond)

	cas, err := fos.GetContentAddressableStorageForTest(objects.KindDocEntry)
	if err == nil && cas != nil {
		if hash, err := cas.GetIndex().GetHash(draftID); err == nil && hash != "" {
			t.Fatalf("CAS index should NOT contain draft ID %s, got %s", draftID, hash)
		}
	}
}
