package objectidcache

import (
	stdcontext "context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubCountStorageProvider struct {
	storage.ObjectStorageProvider
	countFn func(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (int, error)
}

func (s *stubCountStorageProvider) Count(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (int, error) {
	return s.countFn(ctx, secCtx, filter)
}

type recordingProgressNotifier struct {
	events []string
}

func (r *recordingProgressNotifier) NotifyCacheProgress(status, message string) {
	r.events = append(r.events, status+":"+message)
}

func TestValidateCacheFreshnessAgainstStorage_AllBranches(t *testing.T) {
	projectRoot := t.TempDir()

	t.Run("nil provider returns true", func(t *testing.T) {
		c := NewObjectIDCache()
		if !c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, nil, 5) {
			t.Fatal("expected true when storage provider is nil")
		}
	})

	t.Run("empty cache returns true", func(t *testing.T) {
		c := NewObjectIDCache()
		prov := &stubCountStorageProvider{
			countFn: func(stdcontext.Context, *pkgctx.SecurityContext, storage.ListFilter) (int, error) {
				t.Fatal("Count should not be called on empty cache")
				return 0, nil
			},
		}
		if !c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, prov, 5) {
			t.Fatal("expected true for empty cache")
		}
	})

	makePopulatedCache := func() *ObjectIDCache {
		c := NewObjectIDCache()
		c.Set("GOAL-1", &ObjectIDCacheEntry{ID: "GOAL-1", Kind: "goal", FilePath: "goals/GOAL-1.yaml", Exists: true})
		c.Set("GOAL-2", &ObjectIDCacheEntry{ID: "GOAL-2", Kind: "goal", FilePath: "goals/GOAL-2.yaml", Exists: true})
		c.Set("REQ-1", &ObjectIDCacheEntry{ID: "REQ-1", Kind: "requirement", FilePath: "requirements/REQ-1.yaml", Exists: true})
		return c
	}

	t.Run("cancelled context before Stage 1 returns false", func(t *testing.T) {
		c := makePopulatedCache()
		ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
		cancel()
		prov := &stubCountStorageProvider{
			countFn: func(stdcontext.Context, *pkgctx.SecurityContext, storage.ListFilter) (int, error) {
				return 3, nil
			},
		}
		if c.ValidateCacheFreshnessAgainstStorage(ctx, projectRoot, prov, 5) {
			t.Fatal("expected false on cancelled context")
		}
	})

	t.Run("Stage 1 total count mismatch returns false", func(t *testing.T) {
		c := makePopulatedCache()
		prov := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				if f.Kind == "" {
					return 99, nil
				}
				return 0, nil
			},
		}
		if c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, prov, 5) {
			t.Fatal("expected false when total storage count differs")
		}
	})

	t.Run("Stage 1 match with maxKindsToCheck=0 skips Stage 2 and returns true", func(t *testing.T) {
		c := makePopulatedCache()
		var kindCalls int
		prov := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				if f.Kind == "" {
					return 3, nil
				}
				kindCalls++
				return 0, nil
			},
		}
		if !c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, prov, 0) {
			t.Fatal("expected true when Stage 1 matches and maxKindsToCheck is 0")
		}
		if kindCalls != 0 {
			t.Fatalf("expected 0 per-kind Count calls, got %d", kindCalls)
		}
	})

	t.Run("Stage 2 rebalancing mismatch returns false", func(t *testing.T) {
		c := makePopulatedCache()
		prov := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				switch f.Kind {
				case "":
					return 3, nil
				case "goal":
					return 1, nil // cache has 2
				case "requirement":
					return 2, nil // cache has 1
				default:
					return 0, nil
				}
			},
		}
		if c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, prov, 5) {
			t.Fatal("expected false when per-kind counts disagree")
		}
	})

	t.Run("Stage 1 error falls through to Stage 2 and per-kind error is skipped", func(t *testing.T) {
		c := makePopulatedCache()
		prov := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				switch f.Kind {
				case "":
					return 0, errors.New("total count unsupported")
				case "goal":
					return 0, errors.New("transient timeout")
				case "requirement":
					return 1, nil
				default:
					return 0, nil
				}
			},
		}
		if !c.ValidateCacheFreshnessAgainstStorage(stdcontext.Background(), projectRoot, prov, 5) {
			t.Fatal("expected true when Stage 1 errors and Stage 2 matches/skips transient errors")
		}
	})

	t.Run("Stage 2 truncates to maxKindsToCheck and respects mid-loop cancel", func(t *testing.T) {
		c := makePopulatedCache()
		ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
		var kindCalls int
		prov := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				if f.Kind == "" {
					return 3, nil
				}
				kindCalls++
				if f.Kind == "goal" {
					return 2, nil
				}
				return 1, nil
			},
		}
		if !c.ValidateCacheFreshnessAgainstStorage(ctx, projectRoot, prov, 1) {
			t.Fatal("expected true with maxKindsToCheck=1")
		}
		if kindCalls != 1 {
			t.Fatalf("expected 1 per-kind call when capped at 1, got %d", kindCalls)
		}

		// Cancel right after Stage 1 completes so Stage 2 detects ctx.Err()
		provCancel := &stubCountStorageProvider{
			countFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
				if f.Kind == "" {
					cancel()
					return 3, nil
				}
				return 1, nil
			},
		}
		if c.ValidateCacheFreshnessAgainstStorage(ctx, projectRoot, provCancel, 5) {
			t.Fatal("expected false when context is cancelled before Stage 2 loop")
		}
	})
}

func TestCacheWorker_SuccessErrorAndPanicRecovery(t *testing.T) {
	projectRoot := t.TempDir()
	goalsDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(goalsDir, "GOAL-worker-1.yaml"), []byte("id: GOAL-worker-1\nkind: goal\ntitle: Worker Goal\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	c := NewObjectIDCache()
	buildCtx := &CacheBuildContext{
		ProjectRoot: projectRoot,
		Cache:       c,
	}

	notADir := filepath.Join(projectRoot, "regular-file-not-dir")
	if err := fileutil.WriteFile(notADir, []byte("not a directory"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	jobs := make(chan cacheJob, 2)
	results := make(chan error, 2)
	jobs <- cacheJob{kind: "goal", kindDir: goalsDir}
	jobs <- cacheJob{kind: "broken", kindDir: notADir}
	close(jobs)

	cacheWorker(jobs, results, buildCtx)
	close(results)

	var gotNil, gotErr int
	for err := range results {
		if err == nil {
			gotNil++
		} else {
			gotErr++
		}
	}
	if gotNil+gotErr != 2 {
		t.Fatalf("expected 2 results, got nil=%d err=%d", gotNil, gotErr)
	}
	if _, ok := c.Get("GOAL-worker-1"); !ok {
		t.Fatal("expected GOAL-worker-1 to be populated by cacheWorker")
	}

	// Panic recovery branch: nil buildCtx panics inside processCacheJob when adding entries
	panicJobs := make(chan cacheJob, 1)
	panicResults := make(chan error, 1)
	panicJobs <- cacheJob{kind: "goal", kindDir: goalsDir}
	close(panicJobs)
	cacheWorker(panicJobs, panicResults, nil)
	err := <-panicResults
	if err == nil || !strings.Contains(err.Error(), "panic in cache worker") {
		t.Fatalf("expected panic recovery error, got %v", err)
	}
}

func TestProgressCallback_And_SetProgressNotifier(t *testing.T) {
	c := NewObjectIDCache()
	rec := &recordingProgressNotifier{}
	c.SetProgressNotifier(rec)

	cb := &objectIDCacheProgressCallback{cache: c}
	cb.OnLoading()
	cb.OnLoaded(nil)
	cb.OnError(errors.New("boom"))
	cb.OnTimeout()
	c.notifyCacheProgress("building", "50%")

	if len(rec.events) != 5 {
		t.Fatalf("expected 5 progress events, got %d: %v", len(rec.events), rec.events)
	}
	if !strings.HasPrefix(rec.events[0], "loading:") ||
		!strings.HasPrefix(rec.events[1], "ready:") ||
		!strings.HasPrefix(rec.events[2], "error:") ||
		!strings.HasPrefix(rec.events[3], "timeout:") ||
		rec.events[4] != "building:50%" {
		t.Fatalf("unexpected progress events: %v", rec.events)
	}

	// Setting nil resets to no-op without panicking
	c.SetProgressNotifier(nil)
	cb.OnLoading()
	cb.OnLoaded(nil)
	cb.OnError(errors.New("ignored"))
	cb.OnTimeout()
	if len(rec.events) != 5 {
		t.Fatalf("expected no further events after nil notifier, got %d", len(rec.events))
	}
}

func TestFlushPendingPersist_EdgeBranches_And_Teardown(t *testing.T) {
	t.Cleanup(func() {
		StopObjectIDCachePersistForTest("")
		persistWarnMsg.Store("")
	})

	// Clean flush is a no-op
	StopObjectIDCachePersistForTest("")
	FlushPendingObjectIDCachePersist()

	// Dirty with empty root returns cleanly
	persistRoot.Store("")
	persistDirty.Store(true)
	FlushPendingObjectIDCachePersist()
	if persistDirty.Load() {
		t.Fatal("expected persistDirty to be cleared on empty root")
	}

	// Dirty with unwritable root (a regular file blocking cache directory creation) triggers save error & re-marks dirty
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	persistRoot.Store(blocker)
	persistWarnMsg.Store("custom save warn")
	persistDirty.Store(true)
	FlushPendingObjectIDCachePersist()
	if !persistDirty.Load() {
		t.Fatal("expected persistDirty to remain true after SaveCache failure")
	}
	StopObjectIDCachePersistForTest(blocker)

	// TeardownObjectIDCacheTestRoot on empty root is a no-op, and on valid temp root cleans up cleanly
	TeardownObjectIDCacheTestRoot("")
	TeardownObjectIDCacheTestRoot(tmp)
}

func TestAccessors_Metadata_And_BackgroundWaitEdgeCases(t *testing.T) {
	// Nil receiver guards on accessors
	var nilCache *ObjectIDCache
	if cnt, mapsNil := nilCache.SnapshotStats(); cnt != 0 || !mapsNil {
		t.Fatalf("expected (0, true) for nil SnapshotStats, got (%d, %v)", cnt, mapsNil)
	}
	if ids := nilCache.CollectIDs(); ids != nil {
		t.Fatalf("expected nil CollectIDs on nil cache, got %v", ids)
	}
	if cnt := nilCache.KindBucketCount("goal"); cnt != 0 {
		t.Fatalf("expected 0 KindBucketCount on nil cache, got %d", cnt)
	}
	nilCache.ForEachEntry(func(*ObjectIDCacheEntry) {
		t.Fatal("nil ForEachEntry should not invoke callback")
	})

	c := NewObjectIDCache()
	if got := c.GetMetadata(); got != nil {
		t.Fatalf("expected nil metadata on fresh cache, got %+v", got)
	}
	now := time.Now().Truncate(time.Second)
	c.metadata = &ObjectIDCacheMetadata{
		BuildTime:   now,
		ProjectRoot: "/tmp/proj",
		ProcessDir:  "/tmp/proj/.zqk/process",
	}
	metaCopy := c.GetMetadata()
	if metaCopy == nil || metaCopy.ProjectRoot != "/tmp/proj" {
		t.Fatalf("unexpected metadata copy: %+v", metaCopy)
	}
	metaCopy.ProjectRoot = "/tmp/mutated"
	if c.metadata.ProjectRoot != "/tmp/proj" {
		t.Fatal("GetMetadata did not return an isolated copy")
	}

	c.Set("GOAL-a", &ObjectIDCacheEntry{ID: "GOAL-a", Kind: "goal", FilePath: "goals/GOAL-a.yaml", MTime: now, Exists: true})
	c.Set("REQ-b", &ObjectIDCacheEntry{ID: "REQ-b", Kind: "requirement", FilePath: "requirements/REQ-b.yaml", MTime: now, Exists: true})

	entryCount, mapsNil := c.SnapshotStats()
	if entryCount != 2 || mapsNil {
		t.Fatalf("expected EntryCount=2, mapsNil=false, got (%d, %v)", entryCount, mapsNil)
	}
	if ids := c.CollectIDs(); len(ids) != 2 {
		t.Fatalf("expected 2 collected IDs, got %d", len(ids))
	}
	if cnt := c.KindBucketCount("goal"); cnt != 1 {
		t.Fatalf("expected KindBucketCount(goal)=1, got %d", cnt)
	}
	if cnt := c.KindBucketCount(""); cnt != 0 {
		t.Fatalf("expected KindBucketCount(empty)=0, got %d", cnt)
	}
	visited := 0
	c.ForEachEntry(func(e *ObjectIDCacheEntry) {
		if e != nil {
			visited++
		}
	})
	if visited != 2 {
		t.Fatalf("expected ForEachEntry to visit 2 entries, got %d", visited)
	}
	c.ForEachEntry(nil)
	if entries := c.EntriesForID("GOAL-a"); len(entries) != 1 {
		t.Fatalf("expected 1 entry for GOAL-a, got %d", len(entries))
	}

	// Background wait with zero inflight work returns nil immediately
	tmpRoot := t.TempDir()
	if err := WaitProjectCacheBackgroundWork(stdcontext.Background(), tmpRoot); err != nil {
		t.Fatalf("expected nil wait on idle root, got %v", err)
	}
}
