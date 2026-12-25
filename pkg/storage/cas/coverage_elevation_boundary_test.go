package cas

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubRecoveryStore struct {
	hash     string
	hashErr  error
	writeErr error
	idx      *filecas.IDIndex
}

func (s *stubRecoveryStore) GetHashForID(_ string) (string, error) {
	return s.hash, s.hashErr
}

func (s *stubRecoveryStore) WriteFileWithSync(_ string, _ []byte) error {
	return s.writeErr
}

func (s *stubRecoveryStore) GetIndex() *filecas.IDIndex {
	return s.idx
}

func assertIdleTickerTransitions(t *testing.T, idleOffset time.Duration, checkFn func(batchLen int, lastWork *time.Time, ticker *time.Ticker) bool) {
	t.Helper()
	idleTicker := time.NewTicker(time.Hour)
	defer idleTicker.Stop()

	recent := time.Now()
	require.False(t, checkFn(0, &recent, idleTicker))

	expired := time.Now().Add(-idleOffset - time.Second)
	require.True(t, checkFn(0, &expired, idleTicker))
	require.False(t, checkFn(1, &expired, idleTicker))
}

func TestOrphanCleanupQueue_DrainShutdownAndIdleTickRegression(t *testing.T) {
	root := t.TempDir()
	q := NewCASOrphanCleanupQueueForTest(GetCASMetrics())

	// Enqueue multiple items and immediately Drain: worker MUST drain q.queue on ctx cancel.
	targets := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		p := filepath.Join(root, "drain-"+string(rune('a'+i))+".yaml")
		require.NoError(t, fileutil.WriteStandardFile(p, []byte("orphan")))
		targets = append(targets, p)
		require.NoError(t, q.EnqueueCleanup(p))
	}

	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	require.NoError(t, q.Drain(drainCtx))
	require.True(t, q.IsDrained())
	for _, p := range targets {
		_, statErr := fileutil.Stat(p)
		require.True(t, fileutil.IsNotExist(statErr), "expected %s to be deleted during Drain", p)
	}

	// Post-shutdown EnqueueCleanup must reject cleanly without leaking items or starting a worker.
	err := q.EnqueueCleanup(filepath.Join(root, "post-shutdown.yaml"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "shutdown")

	// Direct idle-tick boundary branches without waiting 5 minutes.
	qIdle := makeManualOrphanQueue(t, 4)
	assertIdleTickerTransitions(t, casOrphanCleanupIdleTimeout, qIdle.handleOrphanWorkerIdleTick)

	// Drain timeout and canceled context branches when worker wg is held.
	qTimeout := NewCASOrphanCleanupQueueForTest(GetCASMetrics())
	wg := qTimeout.wgManager.CreateGroupForGoroutine(ConstStreamCasOrphanCleanupWorker, ConstStreamCasOrphanCleanupWorker)
	wg.Add(1)
	defer wg.Done()

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer shortCancel()
	require.Error(t, qTimeout.Drain(shortCtx))

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	require.ErrorIs(t, qTimeout.Drain(canceledCtx), context.Canceled)

	// scheduleOrphanRetry skips immediately when queue is already shut down.
	qTimeout.scheduleOrphanRetry([]*orphanCleanupRequest{{filePath: filepath.Join(root, "skip.yaml")}})

	// Concurrent EnqueueCleanup and Shutdown must remain WaitGroup/race clean.
	qRace := NewCASOrphanCleanupQueueForTest(GetCASMetrics())
	var raceWG sync.WaitGroup
	for i := 0; i < 4; i++ {
		idx := i
		goroutinelabels.NewGoroutine("test_orphan_race", "concurrent enqueue").
			WithWaitGroup(&raceWG).
			StartSimple(func() {
				for j := 0; j < 10; j++ {
					p := filepath.Join(root, "race-"+string(rune('a'+idx))+"-"+string(rune('0'+j))+".txt")
					if enqErr := qRace.EnqueueCleanup(p); enqErr != nil {
						return
					}
				}
			})
	}
	qRace.Shutdown()
	raceWG.Wait()
	require.True(t, qRace.IsDrained())

	// Helper error branches for missing dir in anotherLiveCASHashHasObjectID.
	require.False(t, anotherLiveCASHashHasObjectID(filepath.Join(root, "no-such-dir"), "GOL-1", "except"))
}

func newTestListingIndexQueue(t *testing.T) *ListingIndexWriteQueue {
	t.Helper()
	q := NewListingIndexWriteQueueForTest()
	t.Cleanup(func() {
		if err := q.Shutdown(); err != nil {
			t.Errorf("shutdown queue: %v", err)
		}
	})
	return q
}

func TestCASFacadeAndIndexQueueWorker_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()
	calledProvider := false
	SetCASStoreProvider(func(kindDir, kind string, writeQueue ...filecas.IndexWriteQueue) *filecas.ContentAddressableStorage {
		calledProvider = true
		return defaultCASStoreProvider(kindDir, kind, writeQueue...)
	})
	defer SetCASStoreProvider(nil)

	kindDir := datacell.CellCASPrimaryDir(root, "goals")
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	store := openCASStore(kindDir, objects.KindGoal)
	require.NotNil(t, store)
	require.True(t, calledProvider)
	SetCASStoreProvider(nil)

	// Index queue handleIdleTicker & appendAndMaybeFlushBatch boundaries.
	q := newTestListingIndexQueue(t)

	iqCtx, iqCancel := context.WithCancel(context.Background())
	defer iqCancel()
	iq := &indexQueue{
		parentQueue: q,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 4),
		flushReqCh:  make(chan struct{}, 1),
		closingCh:   make(chan struct{}),
		cas:         normalizeCASIndexTarget(store),
		batchSize:   2,
		timeout:     50 * time.Millisecond,
		ctx:         iqCtx,
		cancel:      iqCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_iq_worker_boundary",
	}

	assertIdleTickerTransitions(t, casIndexIdleTimeout, iq.handleIdleTicker)

	batchTicker := time.NewTicker(time.Hour)
	defer batchTicker.Stop()
	h1, p1 := writeCASTestHashFile(t, kindDir, "id: GOL-B1\nkind: goal\n")
	h2, p2 := writeCASTestHashFile(t, kindDir, "id: GOL-B2\nkind: goal\n")
	require.NotEmpty(t, p1)
	require.NotEmpty(t, p2)
	iq.pendingItems.Store(2)
	batch := iq.appendAndMaybeFlushBatch(nil, &indexUpdateRequest{objectID: "GOL-B1", hash: h1}, batchTicker)
	require.Len(t, batch, 1)
	batch = iq.appendAndMaybeFlushBatch(batch, &indexUpdateRequest{objectID: "GOL-B2", hash: h2}, batchTicker)
	require.Empty(t, batch)

	// Closed queue wakeWorkerIfNeeded & snapshotCAS nil branch.
	iq.closed.Store(true)
	iq.wakeWorkerIfNeeded()
	iq.cas = nil
	require.Nil(t, iq.snapshotCAS())
}

func TestIndexQueueValidateAndDrainTimeout_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()
	kindDir, store := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	require.NotEmpty(t, kindDir)
	require.NotEmpty(t, kindDir)
	q := newTestListingIndexQueue(t)

	// validateBatchMappings drops missing-blob entries when cas != nil.
	iqLive := &indexQueue{
		parentQueue: q,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 4),
		flushReqCh:  make(chan struct{}, 1),
		closingCh:   make(chan struct{}),
		cas:         normalizeCASIndexTarget(store),
		batchSize:   2,
		timeout:     50 * time.Millisecond,
		ctx:         context.Background(),
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_iq_validate_missing",
	}
	missingHash := strings.Repeat("9", 64)
	validSet := []*indexUpdateRequest{{objectID: "GOL-NEW", hash: missingHash, bucketKey: "ab"}}
	mOut, bOut, cOut := iqLive.validateBatchMappings(
		store,
		validSet,
		map[string]string{"GOL-STALE": missingHash},
		nil,
		map[string]string{"GOL-STALE": "2026-01-01T00:00:00Z", "GOL-NEW": "2026-01-01T00:00:00Z"},
		GetObjectStorageMetrics(),
	)
	require.Equal(t, missingHash, mOut["GOL-NEW"])
	require.Equal(t, "ab", bOut["GOL-NEW"])
	require.NotContains(t, cOut, "GOL-STALE")

	mNil, bNil, cNil := iqLive.validateBatchMappings(store, validSet, nil, nil, nil, GetObjectStorageMetrics())
	require.Equal(t, missingHash, mNil["GOL-NEW"])
	require.Equal(t, "ab", bNil["GOL-NEW"])
	require.Nil(t, cNil)

	// Drain timeout and canceled context on ListingIndexWriteQueue.
	qDrain := NewListingIndexWriteQueueForTest()
	dqCtx, dqCancel := context.WithCancel(context.Background())
	dq := &indexQueue{
		parentQueue: qDrain,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 2),
		flushReqCh:  make(chan struct{}, 1),
		closingCh:   make(chan struct{}),
		ctx:         dqCtx,
		cancel:      dqCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_drain_hold",
	}
	dqWG := dq.wgManager.CreateGroupForGoroutine(dq.queueID+"_worker", ConstStreamCasIndexWriteQueueWorker)
	dqWG.Add(1)
	defer dqWG.Done()
	qDrain.queues[objects.KindGoal] = dq

	preCancelCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	require.ErrorIs(t, qDrain.Drain(preCancelCtx), context.Canceled)

	// FlushKindContext when workerProcessing == 1 hits timeout.
	dq.workerProcessing.Store(1)
	require.Error(t, qDrain.FlushKindContext(context.Background(), objects.KindGoal, 15*time.Millisecond))
}

func TestCASPendingVisibilityCache_BatchAndFastPathBoundaries(t *testing.T) {
	root := t.TempDir()
	cache := GetCASPendingVisibilityCache(root)
	require.NotNil(t, cache)
	require.NotNil(t, GetCASPendingVisibilityCache(""))

	_, found := cache.reloadFromDiskAndLookup("")
	require.False(t, found)

	// Nil receiver guards.
	var nilCache *CASPendingVisibilityCache
	require.NoError(t, nilCache.EvictPendingBatch([]string{"A"}))
	require.NoError(t, nilCache.EvictPendingBatchIfHash(map[string]string{"A": "h"}))
	RestorePendingAfterFailedMutation(root, "", objects.KindGoal, "", "")

	// Fast no-pending-work path during bulk seeding.
	release := filecas.AcquireSkipIndexUpdateWait()
	require.True(t, cache.hasNoPendingWorkFast())
	require.NoError(t, cache.EvictPendingBatch([]string{"GOL-1"}))
	require.NoError(t, cache.EvictPendingBatchIfHash(map[string]string{"GOL-1": "h1"}))
	release()

	// Publish, EvictPendingBatch (empty IDs + missing + present), EvictPendingBatchIfHash.
	require.NoError(t, cache.PublishPending("GOL-P1", objects.KindGoal, "h1", "ab"))
	require.NoError(t, cache.PublishPending("GOL-P2", objects.KindGoal, "h2", ""))
	release2 := filecas.AcquireSkipIndexUpdateWait()
	require.False(t, cache.hasNoPendingWorkFast())
	release2()

	require.NoError(t, cache.EvictPendingBatch([]string{"", "GOL-MISSING"}))
	require.NoError(t, cache.EvictPendingBatch([]string{"", "GOL-P1"}))
	_, stillThere := cache.LookupPending("GOL-P1")
	require.False(t, stillThere)

	require.NoError(t, cache.EvictPendingBatchIfHash(map[string]string{"": "h2", "GOL-P2": "wrong"}))
	require.NoError(t, cache.EvictPendingBatchIfHash(map[string]string{"GOL-P2": "h2"}))
	_, p2Found := cache.LookupPending("GOL-P2")
	require.False(t, p2Found)

	// ConfirmPendingBatchAfterDurableMapping guards, missing/invalid index, and successful batch confirmation.
	ConfirmPendingBatchAfterDurableMapping("", map[string]string{"A": "h"})
	ConfirmPendingBatchAfterDurableMapping(filepath.Join(root, "missing.index"), map[string]string{"A": "h"})
	badIdxPath := filepath.Join(root, "bad.index")
	require.NoError(t, fileutil.WriteStandardFile(badIdxPath, []byte("{not-json")))
	ConfirmPendingBatchAfterDurableMapping(badIdxPath, map[string]string{"A": "h"})

	kindDir, casStore := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	require.NoError(t, cache.PublishPending("GOL-CONF", objects.KindGoal, "hconf", ""))
	require.NoError(t, casStore.GetIndex().SetMapping("GOL-CONF", "hconf"))
	idxPath := filepath.Join(kindDir, "."+objects.KindGoal+".index")
	ConfirmPendingBatchAfterDurableMapping(idxPath, map[string]string{"GOL-CONF": "wrong"})
	ConfirmPendingBatchAfterDurableMapping(idxPath, map[string]string{"": "hconf", "GOL-CONF": "hconf"})
	_, confFound := cache.LookupPending("GOL-CONF")
	require.False(t, confFound)

	// RestorePendingAfterFailedMutation both restore oldHash and evict empty oldHash.
	RestorePendingAfterFailedMutation(root, "GOL-REST", objects.KindGoal, "oldh", "cd")
	entry, ok := cache.LookupPending("GOL-REST")
	require.True(t, ok)
	require.Equal(t, "oldh", entry.Hash)
	RestorePendingAfterFailedMutation(root, "GOL-REST", objects.KindGoal, "", "")
	_, restFound := cache.LookupPending("GOL-REST")
	require.False(t, restFound)

	// DumpPendingToDurableIndexes captures error from getCAS and skips invalid entries.
	require.NoError(t, cache.PublishPending("GOL-DUMP-ERR", objects.KindGoal, "hdump", ""))
	err := cache.DumpPendingToDurableIndexes(func(_ string) (*filecas.ContentAddressableStorage, error) {
		return nil, errors.New("cas lookup failed")
	})
	require.Error(t, err)
	require.Error(t, cache.PublishPending("GOL-AFTER-SHUT", objects.KindGoal, "h", ""))
}

func TestCASMetricsAndAsyncCollectorAndRecovery_BoundaryCoverage(t *testing.T) {
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	m := &CASMetrics{}
	rec := &stubCASObservabilityRecorder{enabled: true}
	m.recorder = rec

	// Strictly increasing durations exercise every CAS max-update compare-and-swap loop.
	for _, d := range []time.Duration{time.Millisecond, 5 * time.Millisecond} {
		m.RecordOrphanCleanupBatch(d, 2, 2, 0)
		m.RecordCreate(d, nil)
		m.RecordRead(d, nil)
		m.RecordUpdate(d, nil)
		m.RecordDelete(d, nil)
		m.RecordSetMapping(d, nil, false)
		m.RecordIndexSave(d, nil, 1)
	}
	require.Equal(t, int64(5*time.Millisecond), m.MaxCreateTime.Load())

	// Async collector Enable/Disable, disabled drop, double Stop, and collector Create failure.
	storageStub := &stubMetricsStorageWithIDGen{createErr: errors.New("create metric failed")}
	collector := NewCASMetricsCollector(storageStub)
	_, err := collector.CollectMetrics(context.Background(), nil, time.Now().Add(-time.Minute), time.Now())
	require.Error(t, err)

	asyncCol := NewCASMetricsAsyncCollector(storageStub)
	asyncCol.Disable()
	require.NoError(t, asyncCol.CollectMetricsAsync(context.Background(), nil, time.Now(), time.Now(), nil))
	asyncCol.Enable()
	done := make(chan error, 1)
	require.NoError(t, asyncCol.CollectMetricsAsync(context.Background(), nil, time.Now(), time.Now(), func(_ string, cbErr error) {
		done <- cbErr
	}))
	require.Error(t, <-done)
	asyncCol.Stop()
	asyncCol.Stop()

	// Recovery store & write failure paths.
	var typedNil *filecas.ContentAddressableStorage
	require.True(t, isNilCASRecoveryStore(typedNil))
	root := t.TempDir()
	_, realStore := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	failStore := &stubRecoveryStore{
		hash:     strings.Repeat("a", 64),
		writeErr: errors.New("disk full"),
		idx:      realStore.GetIndex(),
	}
	require.False(t, isNilCASRecoveryStore(failStore))

	idFile := filepath.Join(datacell.CellCASPrimaryDir(root, "goals"), "GOL-REC-ERR.yaml")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(idFile), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(idFile, []byte("id: GOL-REC-ERR\nkind: goal\n")))

	_, err = RecoverCASObject(context.Background(), root, "GOL-REC-ERR", objects.KindGoal, nil, failStore)
	require.Error(t, err)

	// EnqueueIndexUpdate error branch in recreateCASObjectFromIDBasedData.
	res := &CASRecoveryResult{ObjectID: "GOL-REC-ERR", Kind: objects.KindGoal}
	err = recreateCASObjectFromIDBasedData(
		filepath.Dir(idFile), "GOL-REC-ERR", objects.KindGoal,
		strings.Repeat("0", 64), filepath.Join(filepath.Dir(idFile), strings.Repeat("0", 64)+".yaml"),
		[]byte("id: GOL-REC-ERR\nkind: goal\n"),
		realStore,
		&CASRecoveryOptions{
			EnqueueIndexUpdate: func(_, _, _ string, _ *filecas.ContentAddressableStorage) error {
				return errors.New("enqueue idx err")
			},
		},
		res,
	)
	require.Error(t, err)

	// removeMissingCASObjectFromIndex with nil GetIndex returns false, nil.
	nilIdxStore := &stubRecoveryStore{}
	removed, remErr := removeMissingCASObjectFromIndex("GOL-X", "h", nilIdxStore, DefaultCASRecoveryOptions(nil), &CASRecoveryResult{})
	require.NoError(t, remErr)
	require.False(t, removed)
}

func TestCASRepairDuplicateLiveResolveAndOrphanGuard_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()

	// ResolveLiveCASFilePathFromKindDir returns false when indexed file does not exist on disk.
	kindDir, casStore := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	require.NoError(t, casStore.GetIndex().SetMapping("GOL-GONE", strings.Repeat("e", 64)))
	_, ok := ResolveLiveCASFilePathFromKindDir(kindDir, objects.KindGoal, "GOL-GONE")
	require.False(t, ok)

	// RepairCASHFilenameMismatch unknown kind & BatchRepairCASMismatch canceled context.
	badHashFile := filepath.Join(kindDir, strings.Repeat("f", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(badHashFile, []byte("id: OBJ-1\n")))
	_, err := RepairCASHFilenameMismatch(context.Background(), root, "unknown_kind_abc", "OBJ-1", badHashFile, nil)
	require.Error(t, err)

	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = BatchRepairCASMismatch(cCtx, root, []CASCorruptionRepairItem{{Kind: "goal", ObjectID: "OBJ-1", CorruptFilePath: badHashFile}}, nil)
	require.ErrorIs(t, err, context.Canceled)

	// QuarantineCASDuplicateLosers missing dir error + bucketed duplicate winner.
	_, errs := QuarantineCASDuplicateLosers(context.Background(), objects.KindGoal, filepath.Join(root, "missing-dir"), t.TempDir(), false)
	require.NotEmpty(t, errs)

	dupKindDir, dupStore := openTestKindCASStore(t, t.TempDir(), "goals", objects.KindGoal)
	require.NotNil(t, dupStore)
	dupHash, p1 := writeCASTestHashFile(t, dupKindDir, "id: GOL-DUP\nver: 1\n")
	require.NotEmpty(t, dupHash)
	seedCASTestHashFile(t, dupKindDir, "id: GOL-DUP\nver: 2\n")
	require.NoError(t, fileutil.Chtimes(p1, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)))
	quarantined, qErrs := QuarantineCASDuplicateLosers(context.Background(), objects.KindGoal, dupKindDir, t.TempDir(), false)
	require.Empty(t, qErrs)
	require.Equal(t, 1, quarantined)

	// CASOrphanGuard: CheckPackageIntegrity with missing dir and invalid YAML, and CheckStagedDeletions rename.
	emptyGuard := NewCASOrphanGuard(t.TempDir())
	res, err := emptyGuard.CheckPackageIntegrity()
	require.NoError(t, err)
	require.Nil(t, res)

	repoDir, procGoals := initGitRepoWithProcessGoalsDir(t)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(procGoals, "bad.yaml"), []byte(":\n\t[invalid")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(procGoals, "noid.yaml"), []byte("status: active\n")))
	oldBlob := filepath.Join(procGoals, strings.Repeat("1", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(oldBlob, []byte("id: GOL-REN\nstatus: active\n")))

	for _, args := range [][]string{
		{"add", "."},
		{"commit", "-m", "initial"},
	} {
		runGitInTempRepo(t, repoDir, args...)
	}

	// Stage CAS rename (delete oldBlob, add newBlob with same ID) -> CheckStagedDeletions sees idStillInStaging.
	newBlob := filepath.Join(procGoals, strings.Repeat("2", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(newBlob, []byte("id: GOL-REN\nstatus: complete\n")))
	require.NoError(t, fileutil.Remove(oldBlob))
	runGitInTempRepo(t, repoDir, "add", "-A")

	guard := NewCASOrphanGuard(repoDir)
	orphans, err := guard.CheckStagedDeletions()
	require.NoError(t, err)
	require.Empty(t, orphans)

	pkgOrphans, err := guard.CheckPackageIntegrity()
	require.NoError(t, err)
	require.Empty(t, pkgOrphans)
}

type stubStorageFacade struct {
	cas *filecas.ContentAddressableStorage
	err error
}

func (s *stubStorageFacade) GetContentAddressableStorage(_ string) (*filecas.ContentAddressableStorage, error) {
	return s.cas, s.err
}

type blockingMetricStorage struct {
	gate chan struct{}
}

func (b *blockingMetricStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	<-b.gate
	return nil
}

func initGitRepoWithProcessGoalsDir(t *testing.T) (string, string) {
	t.Helper()
	repoDir := initTempGitRepoForCASGuard(t)
	procGoals := filepath.Join(repoDir, paths.ProcessDir, "goals")
	require.NoError(t, fileutil.MkdirAll(procGoals, paths.DirPerm755))
	return repoDir, procGoals
}

func initTempGitRepoForCASGuard(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "test"},
		{"config", "user.email", "test@zqk.dev"},
	} {
		runGitInTempRepo(t, repoDir, args...)
	}
	return repoDir
}

func TestCASQueueLifecycleAndFullEnqueue_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()
	q := newTestListingIndexQueue(t)
	kindDir, store := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	require.NotEmpty(t, kindDir)

	// Factory nil & empty root fallback & nonexistent root removal.
	SetListingIndexWriteQueueFactory(nil)
	require.NotNil(t, GetListingIndexWriteQueueForProjectRoot(""))
	RemoveListingIndexWriteQueueForProjectRoot(filepath.Join(root, "unknown-root"))

	// FlushKindContext with 0 timeout hits post-loop deadline path (and canceled context path).
	iq := &indexQueue{
		parentQueue: q,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 4),
		flushReqCh:  make(chan struct{}, 1),
		closingCh:   make(chan struct{}),
		cas:         normalizeCASIndexTarget(store),
		batchSize:   10,
		timeout:     50 * time.Millisecond,
		ctx:         context.Background(),
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_iq_zero_timeout",
	}
	q.queues[objects.KindGoal] = iq
	require.Error(t, q.FlushKindContext(context.Background(), objects.KindGoal, 0))
	cCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	require.Error(t, q.FlushKindContext(cCtx, objects.KindGoal, 0))
	delete(q.queues, objects.KindGoal)

	// Full channel paths in enqueueIndexUpdateRequest: closingCh, queueDone, callerDone.
	fullCtx, fullCancel := context.WithCancel(context.Background())
	fullQ := &indexQueue{
		parentQueue: q,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 1),
		flushReqCh:  make(chan struct{}, 1),
		closingCh:   make(chan struct{}),
		ctx:         fullCtx,
		cancel:      fullCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_full_enqueue_paths",
	}
	fullQ.workerRunning.Store(1)
	fullQ.queue <- &indexUpdateRequest{objectID: "GOL-1", hash: "h1"}

	callerCancelCtx, callerCancel := context.WithCancel(context.Background())
	callerCancel()
	require.Error(t, enqueueIndexUpdateRequest(callerCancelCtx, fullQ, &indexUpdateRequest{objectID: "GOL-2"}))

	fullQ.beginClosing()
	require.Error(t, enqueueIndexUpdateRequest(context.Background(), fullQ, &indexUpdateRequest{objectID: "GOL-3"}))

	fullQ2 := &indexQueue{
		parentQueue: q,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 1),
		closingCh:   make(chan struct{}),
		ctx:         fullCtx,
		cancel:      fullCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_full_enqueue_qdone",
	}
	fullQ2.workerRunning.Store(1)
	fullQ2.queue <- &indexUpdateRequest{objectID: "GOL-1", hash: "h1"}
	fullCancel()
	require.Error(t, enqueueIndexUpdateRequest(context.Background(), fullQ2, &indexUpdateRequest{objectID: "GOL-4"}))
}

func TestCASWorkerErrorsAndOrphanChunks_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()
	iq := &indexQueue{parentQueue: newTestListingIndexQueue(t), kind: objects.KindGoal}
	kindDir := filepath.Join(root, "goals")
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))

	// applyBatchOverlayToMapping with nil req, remove=true, and extract=true.
	mappings := map[string]string{"GOL-DEL": "hdel"}
	applyBatchOverlayToMapping(mappings, []*indexUpdateRequest{
		nil,
		{objectID: "GOL-DEL", remove: true},
		{objectID: "GOL-ADD", hash: "hadd"},
	}, func(req *indexUpdateRequest) (string, bool) { return req.hash, req.hash != "" })
	require.NotContains(t, mappings, "GOL-DEL")
	require.Equal(t, "hadd", mappings["GOL-ADD"])

	// flushShutdownBatch error path when index file path is blocked by a directory.
	badRoot := t.TempDir()
	badKindDir, badStore := openTestKindCASStore(t, badRoot, "goals", objects.KindGoal)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badKindDir, "."+objects.KindGoal+".index"), paths.DirPerm755))
	iqErr := &indexQueue{
		parentQueue: iq.parentQueue,
		kind:        objects.KindGoal,
		queue:       make(chan *indexUpdateRequest, 2),
		closingCh:   make(chan struct{}),
		cas:         normalizeCASIndexTarget(badStore),
		ctx:         context.Background(),
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "test_flush_shutdown_err",
	}
	hBad, pBad := writeCASTestHashFile(t, badKindDir, "id: GOL-SH-ERR\nkind: goal\n")
	require.NotEmpty(t, pBad)
	iqErr.pendingItems.Store(1)
	iqErr.flushShutdownBatch([]*indexUpdateRequest{{objectID: "GOL-SH-ERR", hash: hBad}})
	require.Equal(t, int64(0), iqErr.pendingItems.Load())

	// flushRemainingOrphanBatches multi-chunk (>50) and RemoveOrphanCASHashFileSync non-empty dir error.
	qOrph := makeManualOrphanQueue(t, 60)
	nonEmptyDir := filepath.Join(root, "nonempty-orphan")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(nonEmptyDir, "child.txt"), []byte("x")))
	require.Error(t, RemoveOrphanCASHashFileSync(nonEmptyDir))

	missingWithTmpDir := filepath.Join(root, "missing-orphan")
	require.NoError(t, fileutil.MkdirAll(missingWithTmpDir+".tmp", paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(missingWithTmpDir+".tmp", "child.txt"), []byte("x")))
	require.NoError(t, RemoveOrphanCASHashFileSync(missingWithTmpDir))

	chunkReqs := make([]*orphanCleanupRequest, 0, casOrphanCleanupBatchSize+2)
	for i := 0; i < casOrphanCleanupBatchSize+2; i++ {
		chunkReqs = append(chunkReqs, &orphanCleanupRequest{filePath: filepath.Join(kindDir, "absent-"+string(rune('a'+(i%26)))+".txt")})
	}
	qOrph.flushRemainingOrphanBatches(chunkReqs)
	require.Equal(t, int64(casOrphanCleanupBatchSize+2), qOrph.GetQueueStats().ProcessedTotal)

	// CASMetricsAsyncCollector full channel drop branch.
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()
	gate := make(chan struct{})
	bStore := &blockingMetricStorage{gate: gate}
	asyncQ := NewCASMetricsAsyncCollector(bStore)
	for i := 0; i < 120; i++ {
		require.NoError(t, asyncQ.CollectMetricsAsync(context.Background(), nil, time.Now(), time.Now(), nil))
	}
	close(gate)
	asyncQ.Stop()
}

func TestCASOrphanGuardStagedRefs_BoundaryCoverage(t *testing.T) {
	// Staged deletion with surviving referrer + _internal skip + PackageIntegrity orphan refs.
	repoDir := initTempGitRepoForCASGuard(t)

	procGoals := filepath.Join(repoDir, paths.ProcessDir, "goals")
	procBacklog := filepath.Join(repoDir, paths.ProcessDir, "backlog")
	procInternal := filepath.Join(repoDir, paths.ProcessInternalDir)
	require.NoError(t, fileutil.MkdirAll(procGoals, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(procBacklog, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(procInternal, paths.DirPerm755))

	delHash, delPath := writeCASTestHashFile(t, procGoals, "id: GOL-DEL\nstatus: active\n")
	require.NotEmpty(t, delHash)
	_, refPath := writeCASTestHashFile(t, procBacklog, "id: BLI-REF\nstatus: active\ngoal_refs:\n  - GOL-DEL\npriority_plan_ref: PRI-MISS\n")
	require.NotEmpty(t, refPath)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(procInternal, "schema.yaml"), []byte("id: SCH-INT\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(procGoals, "note.txt"), []byte("note")))

	runGitInTempRepo(t, repoDir, "add", ".")
	runGitInTempRepo(t, repoDir, "commit", "-m", "seed refs")

	require.NoError(t, fileutil.Remove(delPath))
	require.NoError(t, fileutil.Remove(filepath.Join(procInternal, "schema.yaml")))
	require.NoError(t, fileutil.Remove(filepath.Join(procGoals, "note.txt")))
	runGitInTempRepo(t, repoDir, "add", "-A")

	guard := NewCASOrphanGuard(repoDir)
	stagedOrphans, err := guard.CheckStagedDeletions()
	require.NoError(t, err)
	require.Len(t, stagedOrphans, 1)
	require.Equal(t, "GOL-DEL", stagedOrphans[0].DeletedID)

	pkgOrphans, err := guard.CheckPackageIntegrity()
	require.NoError(t, err)
	require.NotEmpty(t, pkgOrphans)
}

func TestCASPendingRecoveryAndRepairErrors_BoundaryCoverage(t *testing.T) {
	// Pending visibility cache: DumpPendingToDurableIndexes with bucketKey, empty entries, nil getCAS, and saveToDiskLocked error.
	root := t.TempDir()
	_, store := openTestKindCASStore(t, root, "goals", objects.KindGoal)
	cache := GetCASPendingVisibilityCache(root)
	require.NoError(t, cache.PublishPending("GOL-BUCKET-DUMP", objects.KindGoal, strings.Repeat("a", 64), "ab"))
	cache.mu.Lock()
	cache.inMemory[""] = PendingVisibilityEntry{Kind: objects.KindGoal, Hash: "h"}
	cache.mu.Unlock()
	require.NoError(t, cache.DumpPendingToDurableIndexes(nil))
	require.NoError(t, cache.DumpPendingToDurableIndexes(func(_ string) (*filecas.ContentAddressableStorage, error) {
		return store, nil
	}))
	mappedHash, mapErr := store.GetIndex().GetHash("GOL-BUCKET-DUMP")
	require.NoError(t, mapErr)
	require.Equal(t, strings.Repeat("a", 64), mappedHash)

	fileBlocker := filepath.Join(root, "file-not-dir")
	require.NoError(t, fileutil.WriteStandardFile(fileBlocker, []byte("x")))
	badCache := &CASPendingVisibilityCache{
		filePath: filepath.Join(fileBlocker, "pending.json"),
		inMemory: map[string]PendingVisibilityEntry{"GOL-1": {ObjectID: "GOL-1"}},
	}
	require.Error(t, badCache.saveToDiskLocked())

	// resolveKindDir alias + RecoverCASKind with StorageFacade + matching-hash WriteFileWithSync failure.
	aliasRoot := t.TempDir()
	paths.AddPathAlias(aliasRoot, "goals", "custom_goals")
	resolvedDir, resErr := resolveKindDir(aliasRoot, objects.KindGoal)
	require.NoError(t, resErr)
	require.Equal(t, filepath.Join(aliasRoot, "custom_goals"), resolvedDir)

	recRoot := t.TempDir()
	_, recStore := openTestKindCASStore(t, recRoot, "goals", objects.KindGoal)
	facade := &stubStorageFacade{cas: recStore}
	recRes, recErr := RecoverCASKind(context.Background(), recRoot, objects.KindGoal, nil, facade)
	require.NoError(t, recErr)
	require.Empty(t, recRes)

	failIdxStore := &stubRecoveryStore{writeErr: errors.New("write fail")}
	sameHashPayload := []byte("id: GOL-MATCH\nkind: goal\n")
	sameHash := calculateSHA256Hash(sameHashPayload)
	err := recreateCASObjectFromIDBasedData(
		t.TempDir(), "GOL-MATCH", objects.KindGoal, sameHash, filepath.Join(t.TempDir(), sameHash+".yaml"),
		sameHashPayload, failIdxStore, DefaultCASRecoveryOptions(nil), &CASRecoveryResult{},
	)
	require.Error(t, err)

	// RepairCASHFilenameMismatch target already exists & blocked quarantine dir + BatchRepairCASMismatch mixed items.
	repRoot := t.TempDir()
	repKindDir, repStore := openTestKindCASStore(t, repRoot, "goals", objects.KindGoal)
	require.NotNil(t, repStore)
	corruptData := []byte("id: GOL-REP\nkind: goal\n")
	realHash := calculateSHA256Hash(corruptData)
	corruptPath := filepath.Join(repKindDir, strings.Repeat("0", 64)+".yaml")
	existingTarget := filepath.Join(repKindDir, realHash+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(corruptPath, corruptData))
	require.NoError(t, fileutil.MkdirAll(existingTarget, paths.DirPerm755))
	_, err = RepairCASHFilenameMismatch(context.Background(), repRoot, objects.KindGoal, "GOL-REP", corruptPath, nil)
	require.Error(t, err)

	// Remove existingTarget so write succeeds, then block quarantine dir with a regular file.
	require.NoError(t, fileutil.Remove(existingTarget))
	qBlocker := filepath.Join(repRoot, "quarantine-blocker")
	require.NoError(t, fileutil.WriteStandardFile(qBlocker, []byte("blocker")))
	_, err = RepairCASHFilenameMismatch(context.Background(), repRoot, objects.KindGoal, "GOL-REP", corruptPath, &CASCorruptionRepairOptions{
		QuarantineDir: qBlocker,
	})
	require.Error(t, err)

	batchRes, batchErr := BatchRepairCASMismatch(context.Background(), repRoot, []CASCorruptionRepairItem{
		{Kind: "", ObjectID: "GOL-BAD", CorruptFilePath: corruptPath},
		{Kind: objects.KindGoal, ObjectID: "GOL-REP", CorruptFilePath: existingTarget},
	}, &CASCorruptionRepairOptions{DryRun: true})
	require.NoError(t, batchErr)
	require.Len(t, batchRes, 2)
}

func TestCASCoverageGap_InventoryQuarantineMembraneAndGuard(t *testing.T) {
	// 1. InventoryCASDuplicateIDs hits casDuplicateInventoryCap (> 200) and QuarantineCASDuplicateLosers error branch.
	capRoot := t.TempDir()
	capKindDir := filepath.Join(datacell.ProcessPrimaryDir(capRoot), "goals")
	require.NoError(t, fileutil.MkdirAll(capKindDir, paths.DirPerm755))
	for i := 0; i <= casDuplicateInventoryCap; i++ {
		id := fmt.Sprintf("GOL-CAP-%03d", i)
		seedCASTestHashFile(t, capKindDir, "id: "+id+"\nrev: 1\n")
		seedCASTestHashFile(t, capKindDir, "id: "+id+"\nrev: 2\n")
	}
	inv := InventoryCASDuplicateIDs(context.Background(), capRoot)
	require.Equal(t, casDuplicateInventoryCap+1, inv.DuplicateCount)
	require.Len(t, inv.Hits, casDuplicateInventoryCap)

	qFileBlocker := filepath.Join(capRoot, "q-is-file")
	require.NoError(t, fileutil.WriteStandardFile(qFileBlocker, []byte("x")))
	qCnt, qErrs := QuarantineCASDuplicateLosers(context.Background(), objects.KindGoal, capKindDir, qFileBlocker, false)
	require.Equal(t, 0, qCnt)
	require.NotEmpty(t, qErrs)

	// 2. refuseOrphanCASHashDelete skips non-hex sibling dirs like "zz" without returning early on another bucket.
	bRoot := t.TempDir()
	hRef, pRef := writeCASTestHashFile(t, filepath.Join(bRoot, "ab"), "id: GOL-ZZ\n")
	require.NotEmpty(t, hRef)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(bRoot, "zz"), paths.DirPerm755))
	require.True(t, refuseOrphanCASHashDelete(pRef))

	// 3. ShouldUseObjectDraftPlane unknown kind (GetOriginStatus error) + ResolveLiveCASFilePathFromKindDir nil CAS provider.
	require.False(t, ShouldUseObjectDraftPlane("unknown_kind_xyz_272", "originated"))
	SetCASStoreProvider(func(_, _ string, _ ...filecas.IndexWriteQueue) *filecas.ContentAddressableStorage {
		return nil
	})
	_, liveOK := ResolveLiveCASFilePathFromKindDir(bRoot, objects.KindGoal, "GOL-1")
	require.False(t, liveOK)
	SetCASStoreProvider(nil)

	// 4. CheckStagedDeletions skips tracked HEAD YAML without an id: field.
	repoDir, procGoals := initGitRepoWithProcessGoalsDir(t)
	noIDPath := filepath.Join(procGoals, "noid-tracked.yaml")
	require.NoError(t, fileutil.WriteStandardFile(noIDPath, []byte("status: active\n")))
	runGitInTempRepo(t, repoDir, "add", ".")
	runGitInTempRepo(t, repoDir, "commit", "-m", "track noid")
	require.NoError(t, fileutil.Remove(noIDPath))
	runGitInTempRepo(t, repoDir, "add", "-A")
	orphans, err := NewCASOrphanGuard(repoDir).CheckStagedDeletions()
	require.NoError(t, err)
	require.Empty(t, orphans)
}

func TestCASCoverageGap_RecoveryPendingSaveAndRepairErrors(t *testing.T) {
	// 1. removeMissingCASObjectFromIndex Save() error when idx.FilePath is a directory.
	dirIndex := t.TempDir()
	idxStore := &stubRecoveryStore{
		idx: &filecas.IDIndex{
			Version:  "1.0",
			Kind:     objects.KindGoal,
			Mappings: map[string]string{"GOL-DEL-FAIL": "h1"},
			FilePath: dirIndex,
		},
	}
	removed, remErr := removeMissingCASObjectFromIndex("GOL-DEL-FAIL", "h1", idxStore, DefaultCASRecoveryOptions(nil), &CASRecoveryResult{})
	require.True(t, removed)
	require.Error(t, remErr)

	// 2. RecoverCASKind & ValidateCASIndex gracefully handle corrupt .goal.index JSON.
	corruptRoot := t.TempDir()
	corruptKindDir, corruptStore := openTestKindCASStore(t, corruptRoot, "goals", objects.KindGoal)
	require.NotNil(t, corruptStore)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(corruptKindDir, "."+objects.KindGoal+".index"), []byte("{not-json")))
	recRes, recErr := RecoverCASKind(context.Background(), corruptRoot, objects.KindGoal, nil, nil)
	require.NoError(t, recErr)
	require.Empty(t, recRes)
	valRes, valErr := ValidateCASIndex(corruptRoot, objects.KindGoal)
	require.NoError(t, valErr)
	require.Empty(t, valRes)

	// 3. applyCASMismatchRepair fails on SetMapping when .goal.index is a directory.
	repRoot := t.TempDir()
	repKindDir := filepath.Join(datacell.CellCASPrimaryDir(repRoot, "goals"))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(repKindDir, "."+objects.KindGoal+".index"), paths.DirPerm755))
	badBlob := filepath.Join(repKindDir, strings.Repeat("0", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(badBlob, []byte("id: GOL-MAP-ERR\nkind: goal\n")))
	_, repErr := RepairCASHFilenameMismatch(context.Background(), repRoot, objects.KindGoal, "GOL-MAP-ERR", badBlob, nil)
	require.Error(t, repErr)

	// 4. Pending visibility: fast-skip ConfirmPending, non-empty dir filePath rename error + RestorePending error paths.
	pendRoot := t.TempDir()
	pendDir := filepath.Join(pendRoot, paths.ProjectDataDir, "cas_pending_visibility.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(pendDir, "keep"), paths.DirPerm755))
	badCache := &CASPendingVisibilityCache{
		filePath: pendDir,
		inMemory: map[string]PendingVisibilityEntry{"GOL-1": {ObjectID: "GOL-1"}},
	}
	require.Error(t, badCache.saveToDiskLocked())
	RestorePendingAfterFailedMutation(pendRoot, "GOL-REST-ERR", objects.KindGoal, "h-old", "")
	RestorePendingAfterFailedMutation(pendRoot, "GOL-REST-ERR", objects.KindGoal, "", "")

	release := filecas.AcquireSkipIndexUpdateWait()
	ConfirmPendingBatchAfterDurableMapping(filepath.Join(corruptKindDir, "."+objects.KindGoal+".index"), map[string]string{"A": "h"})
	release()
}

func TestCASCoverageGap_OrphanAndIndexWorkerEdgeBranches(t *testing.T) {
	// 1. startWorker returns early when closed; drainRemainingOrphanRequests pulls buffered items; scheduleOrphanRetry multi-item + cancel.
	q := NewCASOrphanCleanupQueueForTest(GetCASMetrics())
	q.beginShutdown()
	q.startWorker()

	qManual := makeManualOrphanQueue(t, 8)
	reqA := &orphanCleanupRequest{filePath: filepath.Join(t.TempDir(), "a.yaml")}
	qManual.queue <- reqA
	drained := qManual.drainRemainingOrphanRequests(nil)
	require.Len(t, drained, 1)

	qRetry := makeManualOrphanQueue(t, 8)
	qRetry.scheduleOrphanRetry([]*orphanCleanupRequest{
		{filePath: filepath.Join(t.TempDir(), "r1.yaml")},
		{filePath: filepath.Join(t.TempDir(), "r2.yaml")},
	})
	qRetry.cancel()

	// 2. reconcilePendingVisibilityAfterDurableSave handles nil req + EvictPendingBatch error; mergeDiskIndexUnderLock skips empty-hash req.
	pendRoot := t.TempDir()
	pendDir := filepath.Join(pendRoot, paths.ProjectDataDir, "cas_pending_visibility.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(pendDir, "child"), paths.DirPerm755))
	pendCache := GetCASPendingVisibilityCache(pendRoot)
	pendCache.mu.Lock()
	pendCache.inMemory["GOL-REM"] = PendingVisibilityEntry{ObjectID: "GOL-REM", Kind: objects.KindGoal, Hash: "h-rem"}
	pendCache.mu.Unlock()
	reconcilePendingVisibilityAfterDurableSave(
		filepath.Join(pendRoot, paths.ProcessDir, "goals", ".goal.index"),
		[]*indexUpdateRequest{nil, {objectID: "GOL-REM", remove: true}},
		nil,
	)

	kindDir, store := openTestKindCASStore(t, t.TempDir(), "goals", objects.KindGoal)
	require.NotEmpty(t, kindDir)
	iq := &indexQueue{parentQueue: newTestListingIndexQueue(t), kind: objects.KindGoal}
	mergedMaps, _, _, reloaded := iq.mergeDiskIndexUnderLock(
		normalizeCASIndexTarget(store),
		[]*indexUpdateRequest{{objectID: "GOL-EMPTY-HASH", hash: ""}},
		map[string]string{},
		nil,
		nil,
	)
	require.True(t, reloaded)
	require.NotContains(t, mergedMaps, "GOL-EMPTY-HASH")
}
