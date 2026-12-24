package cas

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// casStoreProvider is the test DI factory for opening a ContentAddressableStorage
// instance without coupling individual test cases to a concrete constructor call.
var casStoreProvider = filecas.NewContentAddressableStorage

func makeTestKindDir(t *testing.T, root, kindDirName string) string {
	t.Helper()
	kindDir := datacell.CellCASPrimaryDir(root, kindDirName)
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	return kindDir
}

func openTestCASStore(t *testing.T, kindDir, kind string) *filecas.ContentAddressableStorage {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	return casStoreProvider(kindDir, kind)
}

func openTestKindCASStore(t *testing.T, root, kindDirName, kind string) (string, *filecas.ContentAddressableStorage) {
	t.Helper()
	kindDir := makeTestKindDir(t, root, kindDirName)
	return kindDir, casStoreProvider(kindDir, kind)
}

func writeCASTestHashFile(t *testing.T, dir, content string) (string, string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	h := hashHex([]byte(content))
	p := filepath.Join(dir, h+".yaml")
	require.NoError(t, fileutil.WriteFile(p, []byte(content), paths.FilePerm644))
	return h, p
}

func seedCASTestHashFile(t *testing.T, dir, content string) {
	t.Helper()
	h, p := writeCASTestHashFile(t, dir, content)
	require.NotEmpty(t, h)
	require.NotEmpty(t, p)
}

func makeManualOrphanQueue(t *testing.T, capacity int) *CASOrphanCleanupQueue {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	q := &CASOrphanCleanupQueue{
		queue:     make(chan *orphanCleanupRequest, capacity),
		ctx:       ctx,
		cancel:    cancel,
		wgManager: GlobalNewWaitGroupManager(),
		metrics:   &CASMetrics{},
		logger:    logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
	q.DisableBackgroundWorkerForTest()
	return q
}

func TestCASOrphanCleanupQueue_ProcessIdleAndBuckets(t *testing.T) {
	// Nil receiver GetQueueStats returns zero struct.
	var nilQ *CASOrphanCleanupQueue
	require.Equal(t, CASOrphanCleanupQueueStats{}, nilQ.GetQueueStats())

	// Bucket name helper boundaries.
	require.True(t, isTwoCharCASBucketName("ab"))
	require.True(t, isTwoCharCASBucketName("0F"))
	require.False(t, isTwoCharCASBucketName("a"))
	require.False(t, isTwoCharCASBucketName("abc"))
	require.False(t, isTwoCharCASBucketName("zz"))

	// Refuse delete on non-hash, keeper match/mismatch, corrupt sole blob, and sibling bucket blobs.
	root := t.TempDir()
	require.False(t, refuseOrphanCASHashDelete(filepath.Join(root, "plain.yaml")))

	soleHash, solePath := writeCASTestHashFile(t, root, "id: GOAL-SOLE\nkind: goal\n")
	require.True(t, refuseOrphanCASHashDelete(solePath, soleHash))
	require.False(t, refuseOrphanCASHashDelete(solePath, hashHex([]byte("other"))))
	require.True(t, refuseOrphanCASHashDelete(solePath))

	_, corruptBlob := writeCASTestHashFile(t, root, "corrupt_without_id: true\n")
	require.True(t, refuseOrphanCASHashDelete(corruptBlob))

	// Sibling hash in another 2-char hex bucket allows removal of older blob.
	bucketRoot := t.TempDir()
	_, b1Path := writeCASTestHashFile(t, filepath.Join(bucketRoot, "ab"), "id: GOAL-BUCKET\nver: 1\n")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(bucketRoot, "zz"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(bucketRoot, "note.txt"), []byte("x"), paths.FilePerm644))
	seedCASTestHashFile(t, filepath.Join(bucketRoot, "cd"), "id: GOAL-BUCKET\nver: 2\n")
	require.False(t, refuseOrphanCASHashDelete(b1Path))

	// Sibling hash in parent dir allows removal of bucketed blob.
	parentRoot := t.TempDir()
	_, childBlob := writeCASTestHashFile(t, filepath.Join(parentRoot, "ef"), "id: GOAL-PARENT\nv: 1\n")
	seedCASTestHashFile(t, parentRoot, "id: GOAL-PARENT\nv: 2\n")
	require.False(t, refuseOrphanCASHashDelete(childBlob))

	// RemoveOrphanCASHashFileSync: sole survivor refused, missing + leftover .tmp removed.
	require.NoError(t, RemoveOrphanCASHashFileSync(solePath))
	_, statErr := fileutil.Stat(solePath)
	require.NoError(t, statErr)

	missingPath := filepath.Join(root, "nonexistent.yaml")
	require.NoError(t, fileutil.WriteFile(missingPath+".tmp", []byte("leftover"), paths.FilePerm644))
	require.NoError(t, RemoveOrphanCASHashFileSync(missingPath))
	_, statErr = fileutil.Stat(missingPath + ".tmp")
	require.True(t, fileutil.IsNotExist(statErr))

	// ProcessQueueIfIdle: empty, workerRunning, cancelled ctx, batch cap (>50), and queue full.
	q := makeManualOrphanQueue(t, 60)
	n, err := q.ProcessQueueIfIdle(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, n)

	for i := 0; i < 52; i++ {
		p := filepath.Join(root, "orphan-"+string(rune('a'+(i%26)))+".txt")
		require.NoError(t, q.EnqueueCleanup(p))
	}
	atomic.StoreInt32(&q.workerRunning, 1)
	n, err = q.ProcessQueueIfIdle(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, n)
	atomic.StoreInt32(&q.workerRunning, 0)

	n, err = q.ProcessQueueIfIdle(context.Background())
	require.NoError(t, err)
	require.Equal(t, casOrphanCleanupBatchSize, n)

	for i := 0; i < casOrphanCleanupBatchSize; i++ {
		require.NoError(t, q.EnqueueCleanup(filepath.Join(root, "cancel-item.txt")))
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = q.ProcessQueueIfIdle(cancelCtx)
	require.ErrorIs(t, err, context.Canceled)

	fullQ := makeManualOrphanQueue(t, 1)
	require.NoError(t, fullQ.EnqueueCleanup(filepath.Join(root, "one.txt")))
	require.Error(t, fullQ.EnqueueCleanup(filepath.Join(root, "two.txt")))
}

func TestCASOrphanCleanupQueue_ProcessBatchFailureAndDrafts(t *testing.T) {
	q := makeManualOrphanQueue(t, 16)
	q.processBatch(nil)

	// Read-only dir causes RemoveOrphanCASHashFileSync to fail (rename + remove both fail).
	roDir := filepath.Join(t.TempDir(), "ro")
	require.NoError(t, fileutil.MkdirAll(roDir, paths.DirPerm755))
	roFile := filepath.Join(roDir, "orphan.txt")
	require.NoError(t, fileutil.WriteFile(roFile, []byte("x"), paths.FilePerm644))
	require.NoError(t, os.Chmod(roDir, 0o500))
	t.Cleanup(func() {
		if chErr := os.Chmod(roDir, paths.DirPerm755); chErr != nil {
			t.Errorf("restore roDir perms: %v", chErr)
		}
	})
	if os.Geteuid() != 0 {
		require.Error(t, RemoveOrphanCASHashFileSync(roFile))
		prevCb := GetOrphanCleanupEventCallbackForTest()
		t.Cleanup(func() { SetOrphanCleanupEventCallback(prevCb) })
		SetOrphanCleanupEventCallback(func(_ context.Context, _ string, _ CASFacade, _, _, _ string, _, _, _ int, _ time.Duration, _ []string) {
		})
		q.SetProjectRoot(t.TempDir())
		q.processBatch([]*orphanCleanupRequest{{filePath: roFile, retries: casOrphanCleanupMaxRetries}})
	}

	// CleanupOrphanedDrafts: empty root, missing dir, blocked dir, subdir + fresh + old files.
	qDrafts := makeManualOrphanQueue(t, 16)
	count, err := qDrafts.CleanupOrphanedDrafts(context.Background(), "", time.Hour)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	draftRoot := t.TempDir()
	qDrafts.SetProjectRoot(draftRoot)
	count, err = qDrafts.CleanupOrphanedDrafts(context.Background(), "", time.Hour)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	fileBlocker := filepath.Join(draftRoot, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	_, err = qDrafts.CleanupOrphanedDrafts(context.Background(), fileBlocker, time.Hour)
	require.Error(t, err)

	draftsDir := filepath.Join(draftRoot, paths.ProjectDataDir, paths.DraftsSubdir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(draftsDir, "nested-subdir"), paths.DirPerm755))
	freshFile := filepath.Join(draftsDir, "fresh.yaml")
	oldFile := filepath.Join(draftsDir, "old.yaml")
	require.NoError(t, fileutil.WriteFile(freshFile, []byte("a"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(oldFile, []byte("b"), paths.FilePerm644))
	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(oldFile, oldTime, oldTime))

	count, err = qDrafts.CleanupOrphanedDrafts(context.Background(), "", time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Drain with short deadline takes the remaining < drainTimeout path.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	require.NoError(t, qDrafts.Drain(drainCtx))
}

type stubOrphanCASFacade struct{}

func (stubOrphanCASFacade) GetContentAddressableStorage(_ string) (*filecas.ContentAddressableStorage, error) {
	return nil, errors.New("unused in orphan boundary test")
}

func (stubOrphanCASFacade) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return nil
}

func TestCASOrphanCleanupQueue_CoordinatorAuditAndRetryBoundaries(t *testing.T) {
	root := t.TempDir()
	q := makeManualOrphanQueue(t, 8)
	q.SetProjectRoot(root)
	q.SetStorage(stubOrphanCASFacade{})
	require.Equal(t, root, q.GetProjectRoot())
	require.NotNil(t, q.GetStorage())

	// 1. Non-nil event callback + storage emits coordinator event on multi-file batch.
	prevCb := GetOrphanCleanupEventCallbackForTest()
	t.Cleanup(func() { SetOrphanCleanupEventCallback(prevCb) })
	cbDone := make(chan string, 1)
	SetOrphanCleanupEventCallback(func(_ context.Context, _ string, _ CASFacade, _, _, status string, batchSize, successCount, _ int, _ time.Duration, _ []string) {
		if batchSize == 2 && successCount == 2 {
			cbDone <- status
		}
	})
	f1 := filepath.Join(root, "orphan-a.txt")
	f2 := filepath.Join(root, "orphan-b.txt")
	require.NoError(t, fileutil.WriteFile(f1, []byte("a"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(f2, []byte("b"), paths.FilePerm644))
	q.processBatch([]*orphanCleanupRequest{{filePath: f1}, {filePath: f2}})
	require.Equal(t, "complete", <-cbDone)

	// 2. Nil event callback falls back to audit creator for multi-file batch.
	prevAudit := GetAuditCreator()
	t.Cleanup(func() { SetAuditCreator(prevAudit) })
	SetOrphanCleanupEventCallback(nil)
	var auditCalls atomic.Int32
	SetAuditCreator(func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ CASFacade, batchSize, _, _ int, _ int64, _ []string) {
		if batchSize == 2 {
			auditCalls.Add(1)
		}
	})
	f3 := filepath.Join(root, "orphan-c.txt")
	f4 := filepath.Join(root, "orphan-d.txt")
	require.NoError(t, fileutil.WriteFile(f3, []byte("c"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(f4, []byte("d"), paths.FilePerm644))
	q.processBatch([]*orphanCleanupRequest{{filePath: f3}, {filePath: f4}})
	require.Equal(t, int32(1), auditCalls.Load())

	// 3. Failed cleanup below max retries schedules async requeue into q.queue.
	if os.Geteuid() != 0 {
		roDir := filepath.Join(t.TempDir(), "ro-retry")
		require.NoError(t, fileutil.MkdirAll(roDir, paths.DirPerm755))
		roFile := filepath.Join(roDir, "locked.txt")
		require.NoError(t, fileutil.WriteFile(roFile, []byte("x"), paths.FilePerm644))
		require.NoError(t, os.Chmod(roDir, 0o500))
		t.Cleanup(func() {
			if chErr := os.Chmod(roDir, paths.DirPerm755); chErr != nil {
				t.Errorf("restore ro-retry perms: %v", chErr)
			}
		})
		qRetry := makeManualOrphanQueue(t, 4)
		qRetry.processBatch([]*orphanCleanupRequest{{filePath: roFile, retries: 0}})
		require.Eventually(t, func() bool {
			return len(qRetry.queue) == 1
		}, 3*time.Second, 20*time.Millisecond)
	}
}

type stubComparableBatchListener struct{ count atomic.Int32 }

func (s *stubComparableBatchListener) OnListingIndexBatchEvent(_ context.Context, _ string, _ CASFacade, _ string, _ int, _ time.Duration, _ string, _ error) {
	s.count.Add(1)
}

func TestListingIndexWriteQueue_BoundariesAndFailClosed(t *testing.T) {
	// Per-project-root helpers + ResetListingIndexWriteQueuesForTesting (restore default factory in cleanup).
	SetListingIndexWriteQueueFactoryToPerProjectRoot()
	t.Cleanup(func() {
		ResetListingIndexWriteQueuesForTesting()
		SetListingIndexWriteQueueFactory(nil)
	})
	root := t.TempDir()
	otherRoot := t.TempDir()
	require.Same(t, GetListingIndexWriteQueueForProjectRoot(otherRoot), GetListingIndexWriteQueueForProjectRoot(otherRoot))
	require.NoError(t, FlushKindListingIndexForProjectRootWithTimeout(root, "goal", time.Second))
	require.NoError(t, FlushAllListingIndexesForProjectRootWithTimeout(otherRoot, time.Second))
	RemoveListingIndexWriteQueueForProjectRoot(root)
	// Acquiring a retired root returns a shut-down queue.
	retiredQ := GetListingIndexWriteQueueForProjectRoot(root)
	require.NotNil(t, retiredQ)
	ResetListingIndexWriteQueuesForTesting()

	// Listener adapter + nil safety + unregister.
	var nilQueue *ListingIndexWriteQueue
	nilQueue.RegisterBatchEventListener(nil)
	require.Nil(t, nilQueue.getListeners())
	require.False(t, NewListingIndexWriteQueueForTest().canReuseQueue(nil))
	signalIndexUpdateCompletion(nil, nil)

	q := NewListingIndexWriteQueueForTest()
	defer func() {
		if err := q.Shutdown(); err != nil {
			t.Errorf("shutdown queue: %v", err)
		}
	}()
	var cbFired atomic.Int32
	fnListener := ListingIndexBatchEventFunc(func(_ context.Context, _ string, _ CASFacade, _ string, _ int, _ time.Duration, _ string, _ error) {
		cbFired.Add(1)
	})
	fnListener.OnListingIndexBatchEvent(context.Background(), root, nil, "goal", 1, time.Millisecond, "complete", nil)
	require.Equal(t, int32(1), cbFired.Load())

	l1 := &stubComparableBatchListener{}
	l2 := &stubComparableBatchListener{}
	q.RegisterBatchEventListener(nil)
	q.RegisterBatchEventListener(l1)
	q.RegisterBatchEventListener(l2)
	require.Len(t, q.getListeners(), 2)
	q.UnregisterBatchEventListener(l1)
	require.Len(t, q.getListeners(), 1)
	q.UnregisterBatchEventListener(l2)
	require.Nil(t, q.getListeners())

	// Pre-cancelled & pre-expired contexts fail closed before enqueue.
	kindDir, casStore := openTestKindCASStore(t, root, "goals", "goal")

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := q.EnqueueUpdateContext(cancelledCtx, "goal", "G-1", "h1", casStore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cancelled")

	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()
	_, err = q.EnqueueUpdateContext(expiredCtx, "goal", "G-1", "h1", casStore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "deadline exceeded")

	// EnqueueRemoveNoWait + FlushKindContext + FlushAllWithDeadline expired.
	h, _ := writeCASTestHashFile(t, kindDir, "id: G-RM\nkind: goal\n")
	require.NoError(t, q.EnqueueUpdate("goal", "G-RM", h, casStore))
	require.NoError(t, q.EnqueueRemoveNoWait("goal", "G-RM", casStore))
	require.NoError(t, q.FlushKindContext(context.Background(), "goal", 2*time.Second))
	require.Error(t, q.FlushAllWithDeadline(time.Now().Add(-time.Second)))

	// Direct processBatch edge cases: empty batch and nil CAS error path.
	iq := &indexQueue{
		parentQueue: q,
		kind:        "goal",
		queue:       make(chan *indexUpdateRequest, 1),
		closingCh:   make(chan struct{}),
		ctx:         context.Background(),
	}
	iq.projectRoot.Store(root)
	require.NoError(t, iq.processBatch(nil))
	require.Error(t, iq.processBatch([]*indexUpdateRequest{{objectID: "G1", hash: "h1"}}))
}

func TestListingIndexWriteQueue_FullChannelAndFlushTimeouts(t *testing.T) {
	q := NewListingIndexWriteQueueForTest()
	iqCtx, iqCancel := context.WithCancel(context.Background())
	defer iqCancel()
	iq := &indexQueue{
		parentQueue: q,
		kind:        "goal",
		queue:       make(chan *indexUpdateRequest, 1),
		closingCh:   make(chan struct{}),
		ctx:         iqCtx,
		cancel:      iqCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_full_q",
	}
	// Mark workerRunning=1 so wakeWorkerLocked does not start a background goroutine.
	iq.workerRunning.Store(1)
	iq.pendingItems.Store(1)
	iq.queue <- &indexUpdateRequest{objectID: "G-FILL", hash: "h0"}
	q.queues["goal"] = iq

	require.False(t, q.IsDrained())

	// FlushKindContext hits timeout when pendingItems never drains.
	require.Error(t, q.FlushKindContext(context.Background(), "goal", 20*time.Millisecond))

	// FlushKindContext respects caller deadline earlier than timeout and pre-cancelled context.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer shortCancel()
	require.Error(t, q.FlushKindContext(shortCtx, "goal", 5*time.Second))
	preCancelCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	require.Error(t, q.FlushKindContext(preCancelCtx, "goal", 5*time.Second))
	require.Equal(t, int64(1), q.GetPendingCount())
	require.NotEmpty(t, q.GetQueueStats())

	// Full channel + caller context deadline exceeded.
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer dlCancel()
	_, err := q.EnqueueInternalWithContext(dlCtx, "goal", "G-2", "h2", "", "", nil, nil, false, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "deadline exceeded")

	// Full channel + caller context cancelled asynchronously.
	cCtx, cCancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_cas_idx_enqueue_cancel", "enqueue while queue full until cancelled").
		StartSimple(func() {
			_, enqErr := q.EnqueueInternalWithContext(cCtx, "goal", "G-3", "h3", "", "", nil, nil, false, false)
			errCh <- enqErr
		})
	cCancel()
	require.Error(t, <-errCh)

	// Full channel + queue context cancelled.
	iqCancel()
	_, err = q.EnqueueInternalWithContext(context.Background(), "goal", "G-4", "h4", "", "", nil, nil, false, false)
	require.Error(t, err)

	// Full channel + closingCh closed asynchronously while blocked.
	iq2Ctx, iq2Cancel := context.WithCancel(context.Background())
	defer iq2Cancel()
	iq2 := &indexQueue{
		parentQueue: q,
		kind:        "requirement",
		queue:       make(chan *indexUpdateRequest, 1),
		closingCh:   make(chan struct{}),
		ctx:         iq2Ctx,
		cancel:      iq2Cancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_full_q2",
	}
	iq2.workerRunning.Store(1)
	iq2.pendingItems.Store(1)
	iq2.queue <- &indexUpdateRequest{objectID: "R-FILL", hash: "h0"}
	q.queues["requirement"] = iq2

	closeErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_cas_idx_enqueue_close", "enqueue while queue full until closing").
		StartSimple(func() {
			_, enqErr := q.EnqueueInternalWithContext(context.Background(), "requirement", "R-5", "h5", "", "", nil, nil, false, false)
			closeErrCh <- enqErr
		})
	require.Eventually(t, func() bool {
		return iq2.pendingItems.Load() >= 2
	}, 200*time.Millisecond, time.Millisecond)
	iq2.beginClosing()
	require.Error(t, <-closeErrCh)
}

func TestCASPendingVisibilityCache_BoundariesAndRecovery(t *testing.T) {
	// Nil receiver guards.
	var nilCache *CASPendingVisibilityCache
	nilCache.BeginOrderedShutdown()
	require.False(t, nilCache.WritesRejected())
	require.Nil(t, nilCache.SnapshotPending())
	require.NoError(t, nilCache.EvictPendingIfHash("id", "h"))
	require.NoError(t, nilCache.DumpPendingToDurableIndexes(nil))
	require.NoError(t, nilCache.withPendingFileLock(func() error { return nil }))

	root := t.TempDir()
	cache := GetCASPendingVisibilityCache(root)
	require.NotNil(t, cache)

	// Corrupt disk JSON and expired entries during reload.
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cache.filePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(cache.filePath, []byte("{corrupt-json"), paths.FilePerm644))
	cache.loadFromDisk()

	expiredMap := PendingVisibilityMap{
		Version: "1.0.0",
		Entries: map[string]PendingVisibilityEntry{
			"OLD-1": {ObjectID: "OLD-1", Kind: "goal", Hash: "h-old", CreatedAt: time.Now().Add(-20 * time.Minute)},
		},
	}
	rawExpired, err := json.Marshal(expiredMap)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(cache.filePath, rawExpired, paths.FilePerm644))
	_, found := cache.LookupPending("OLD-1")
	require.False(t, found)

	// RestorePendingAfterFailedMutation: empty ID, non-empty oldHash, empty oldHash.
	RestorePendingAfterFailedMutation(root, "", "goal", "h1", "")
	RestorePendingAfterFailedMutation(root, "OBJ-R1", "goal", "h-restored", "ab")
	got, ok := cache.LookupPending("OBJ-R1")
	require.True(t, ok)
	require.Equal(t, "h-restored", got.Hash)
	RestorePendingAfterFailedMutation(root, "OBJ-R1", "goal", "", "")
	_, ok = cache.LookupPending("OBJ-R1")
	require.False(t, ok)

	// ConfirmPendingAfterDurableMapping: empty, missing, corrupt JSON, mismatch, match.
	ConfirmPendingAfterDurableMapping("", "OBJ-C", "h1")
	indexPath := filepath.Join(root, paths.ProjectDataDir, "process", "goals", ".goals.index")
	ConfirmPendingAfterDurableMapping(indexPath, "OBJ-C", "h1")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(indexPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(indexPath, []byte("{bad"), paths.FilePerm644))
	ConfirmPendingAfterDurableMapping(indexPath, "OBJ-C", "h1")

	require.NoError(t, cache.PublishPending("OBJ-C", "goal", "h-match", ""))
	require.NoError(t, fileutil.WriteFile(indexPath, []byte(`{"mappings":{"OBJ-C":"h-other"}}`), paths.FilePerm644))
	ConfirmPendingAfterDurableMapping(indexPath, "OBJ-C", "h-match")
	_, ok = cache.LookupPending("OBJ-C")
	require.True(t, ok)

	require.NoError(t, fileutil.WriteFile(indexPath, []byte(`{"mappings":{"OBJ-C":"h-match"}}`), paths.FilePerm644))
	ConfirmPendingAfterDurableMapping(indexPath, "OBJ-C", "h-match")
	_, ok = cache.LookupPending("OBJ-C")
	require.False(t, ok)
}

func TestCASPendingVisibilityCache_DumpAndSaveFailClosed(t *testing.T) {
	// DumpPendingToDurableIndexes: invalid entry, nil getCAS, getCAS error, bucketKey success, then PublishPending rejected.
	dumpRoot := t.TempDir()
	dumpCache := GetCASPendingVisibilityCache(dumpRoot)
	require.NoError(t, dumpCache.PublishPending("BAD-EMPTY", "goal", "", ""))
	require.NoError(t, dumpCache.PublishPending("ERR-OBJ", "goal", hashHex([]byte("err")), ""))
	goodHash, _ := writeCASTestHashFile(t, filepath.Join(datacell.CellCASPrimaryDir(dumpRoot, "goals"), "aa"), "id: GOOD-OBJ\n")
	require.NoError(t, dumpCache.PublishPending("GOOD-OBJ", "goal", goodHash, "aa"))

	require.NoError(t, dumpCache.DumpPendingToDurableIndexes(nil))
	_, casStore := openTestKindCASStore(t, dumpRoot, "goals", "goal")
	callCount := 0
	dumpErr := dumpCache.DumpPendingToDurableIndexes(func(kind string) (*filecas.ContentAddressableStorage, error) {
		callCount++
		if callCount == 1 {
			return nil, errors.New("storage lookup failed")
		}
		return casStore, nil
	})
	require.Error(t, dumpErr)
	require.Error(t, dumpCache.PublishPending("AFTER-SHUTDOWN", "goal", "h", ""))

	// saveToDiskLocked fails closed when parent .zqk is a regular file.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
	blockedCache := &CASPendingVisibilityCache{
		filePath: filepath.Join(blockedRoot, paths.ProjectDataDir, "cas_pending_visibility.json"),
		inMemory: map[string]PendingVisibilityEntry{"A": {ObjectID: "A"}},
	}
	require.Error(t, blockedCache.saveToDiskLocked())
}
