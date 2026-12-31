package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type plan370Group02ErrGraphProvider struct {
	err error
}

func (p *plan370Group02ErrGraphProvider) IsEnabled() bool { return true }
func (p *plan370Group02ErrGraphProvider) GetPool(_ context.Context) (provider.ConnectionPool, error) {
	return nil, p.err
}

type plan370Group02ListErrStorage struct {
	ObjectStorageProvider
	listErr error
}

func (s *plan370Group02ListErrStorage) List(_ context.Context, _ *SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AUD-mock-1"}}}, nil
}

func newPlan370Group02FileStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	tempDir := t.TempDir()
	mustEnsureProcessSpecsLayout(t, tempDir)
	fos, err := NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, fos.Shutdown(context.Background()))
	})
	return tempDir, fos
}

func newPlan370Group02IOQueueManager(t *testing.T, cfg *IOQueueConfig) *IOQueueManager {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	m := &IOQueueManager{
		queues:   make([]*ioQueue, 0),
		config:   cfg,
		ctx:      ctx,
		cancel:   cancel,
		isGlobal: false,
	}
	t.Cleanup(func() {
		cancel()
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer drainCancel()
		if err := m.Drain(drainCtx); err != nil {
			t.Logf("drain cleanup: %v", err)
		}
	})
	return m
}

func TestPlan370Group02_HighVolumeEventCache_CoreAndEviction(t *testing.T) {
	c := NewHighVolumeEventCache()
	now := time.Now().UTC()

	c.insertEntryInTimeOrder(nil)
	c.insertEntryInTimeOrder(&HighVolumeEventCacheEntry{ID: "ignored", Exists: false})
	c.evictOldestToCap(0)
	c.evictOldestToCap(5)

	for i, offset := range []time.Duration{3 * time.Minute, 1 * time.Minute, 2 * time.Minute} {
		id := "AUD-" + string(rune('a'+i))
		c.Set(&HighVolumeEventCacheEntry{
			ID: id, Kind: objects.KindAuditEvent, CreatedAt: now.Add(offset), Exists: true,
		})
	}
	c.Set(&HighVolumeEventCacheEntry{
		ID: "AUD-a", Kind: objects.KindAuditEvent, CreatedAt: now.Add(4 * time.Minute), Exists: true,
	})
	require.Len(t, c.byTime, 3)

	c.evictOldestToCap(1)
	assert.Len(t, c.cache, 1)
	_, ok := c.Get("AUD-a")
	assert.True(t, ok)

	c.InvalidateForProject("")
	c.metadata = &HighVolumeEventCacheMetadata{ProjectRoot: "/other"}
	c.InvalidateForProject("/mine")
	assert.Len(t, c.cache, 1)
	c.InvalidateForProject("/other")
	assert.Empty(t, c.cache)
}

func TestPlan370Group02_HighVolumeEventCache_WorkerConfigEnv(t *testing.T) {
	t.Setenv("ZQK_HIGH_VOLUME_CACHE_BUILD_WORKERS", "0")
	assert.Equal(t, 64, getHighVolumeCacheBuildWorkers())

	t.Setenv("ZQK_HIGH_VOLUME_CACHE_BUILD_WORKERS", "1")
	assert.Equal(t, 4, getHighVolumeCacheBuildWorkers())

	t.Setenv("ZQK_HIGH_VOLUME_CACHE_BUILD_WORKERS", "999")
	assert.Equal(t, 128, getHighVolumeCacheBuildWorkers())

	t.Setenv("ZQK_HIGH_VOLUME_CACHE_KIND_PARALLELISM", "0")
	assert.Equal(t, 4, getHighVolumeCacheKindParallelism())

	t.Setenv("ZQK_HIGH_VOLUME_CACHE_KIND_PARALLELISM", "99")
	assert.Equal(t, 8, getHighVolumeCacheKindParallelism())
}

func TestPlan370Group02_HighVolumeEventCache_BuildBranches(t *testing.T) {
	c := NewHighVolumeEventCache()
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.ErrorIs(t, c.BuildCache(cancelledCtx, t.TempDir(), nil), context.Canceled)
	_, err := c.buildOneKindForHighVolumeCache(cancelledCtx, nil, objects.KindAuditEvent, logging.GetLoggerFromProfile("system"))
	assert.ErrorIs(t, err, context.Canceled)

	tempDir, fos := newPlan370Group02FileStorage(t)
	_ = tempDir

	logger := logging.GetLoggerFromProfile("system")
	_, _, _, err = c.buildCacheDataFromFileStorage(cancelledCtx, fos, logger)
	assert.Error(t, err)

	errStorage := &plan370Group02ListErrStorage{listErr: errors.New("list failed")}
	gotMap, gotSlice, err := c.buildCacheDataFromList(context.Background(), errStorage, logger)
	require.NoError(t, err)
	assert.Empty(t, gotMap)
	assert.Empty(t, gotSlice)

	assert.Nil(t, buildCacheEntryFromObject(map[string]any{}, objects.KindAuditEvent, fos))
	entry := buildCacheEntryFromObject(map[string]any{
		objects.FieldKeyID:        "AUD-build-1",
		objects.FieldKeyEventType: "test_evt",
	}, objects.KindAuditEvent, fos)
	require.NotNil(t, entry)
	assert.False(t, entry.CreatedAt.IsZero())
}

func TestPlan370Group02_HighVolumeEventCache_PipelineErrorsAndRealFile(t *testing.T) {
	tempDir, fos := newPlan370Group02FileStorage(t)
	_ = tempDir

	c := NewHighVolumeEventCache()
	logger := logging.GetLoggerFromProfile("system")
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.Error(t, c.runBuildCachePipeline(cancelledCtx, tempDir, fos, logger))
	_, _, err := c.buildCacheData(cancelledCtx, tempDir, fos, logger)
	assert.Error(t, err)

	secCtx := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:            "AUD-real-1",
		objects.FieldKeyKind:          objects.KindAuditEvent,
		objects.FieldKeyEventType:     "object_creation",
		objects.FieldKeySchemaVersion: "1.0.0",
	}
	require.NoError(t, fos.Create(context.Background(), secCtx, obj))
	require.NoError(t, c.BuildCache(context.Background(), tempDir, fos))
	got := buildCacheEntryFromObject(obj, objects.KindAuditEvent, fos)
	require.NotNil(t, got)
	assert.NotEmpty(t, got.FilePath)
}

func TestPlan370Group02_HighVolumeEventCache_PersistLoadAndSave(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", tempDir)
	c := NewHighVolumeEventCache()
	assert.NoError(t, c.SaveCache(""))

	ok, err := c.LoadCache(tempDir)
	assert.NoError(t, err)
	assert.False(t, ok)

	cachePath := c.getCacheFilePath(tempDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755))

	badPayloads := []string{
		"{not-json",
		`{"metadata":null}`,
		`{"metadata":{"version":"2.0","project_root":"/wrong"}}`,
		`{"metadata":{"version":"9.9","project_root":` + `"` + tempDir + `"` + `}}`,
	}
	for _, payload := range badPayloads {
		require.NoError(t, fileutil.WriteFile(cachePath, []byte(payload), paths.FilePerm600))
		loaded, loadErr := c.LoadCache(tempDir)
		assert.NoError(t, loadErr)
		assert.False(t, loaded)
	}

	v1 := `{"metadata":{"version":"1.0","project_root":"` + tempDir + `"},"entries":{"AUD-1":{"id":"AUD-1","kind":"audit_event","exists":true}}}`
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(v1), paths.FilePerm600))
	loaded, err := c.LoadCache(tempDir)
	require.NoError(t, err)
	assert.True(t, loaded)

	c.Set(&HighVolumeEventCacheEntry{ID: "AUD-2", Kind: "", EventType: "ev", Exists: true, CreatedAt: time.Now().UTC()})
	require.NoError(t, c.SaveCache(tempDir))
	require.NoError(t, c.SaveCache(tempDir))

	flat := c.flatMapFromBuckets(highVolumeEventCacheV2Buckets{"audit_event": nil, "other": {"ev": nil, "ev2": {"id1": nil}}})
	assert.Empty(t, flat)
}

func TestPlan370Group02_IOQueue_ManagerAndScaling(t *testing.T) {
	m := newPlan370Group02IOQueueManager(t, nil)
	m.SetConfig(nil)
	assert.NotNil(t, m.selectQueueRoundRobin())
	m.checkAndScale()

	var cbMu sync.Mutex
	var events []string
	SetIOQueueStateChangeEventCallback(func(_ context.Context, _ string, _ ObjectStorageProvider, changeType string) {
		cbMu.Lock()
		events = append(events, changeType)
		cbMu.Unlock()
	})
	t.Cleanup(func() { SetIOQueueStateChangeEventCallback(nil) })

	tempDir, fos := newPlan370Group02FileStorage(t)
	_ = tempDir

	m.SetStorage(fos)
	m.SetProjectRoot(tempDir)
	m.SetProjectRoot(tempDir)

	m2 := newPlan370Group02IOQueueManager(t, &IOQueueConfig{
		MinQueues: 1, MaxQueues: 2, MaxQueueDepth: 1,
		BatchSize: 1, BatchTimeout: 10 * time.Millisecond, IdleTimeout: 50 * time.Millisecond,
		Strategy: QueueStrategyGrouped,
	})
	q := m2.addQueue(context.Background())
	q.queueDepth.Store(5)
	m2.checkAndScale()
	assert.Len(t, m2.queues, 2)
	m2.checkAndScale()
	assert.Len(t, m2.queues, 2)

	mZero := &IOQueueManager{queues: make([]*ioQueue, 0), config: &IOQueueConfig{}}
	qZero := mZero.addQueue(nil) //nolint:staticcheck // intentionally testing nil context fallback
	require.NotNil(t, qZero)
	mZero.queues = nil
	assert.NotNil(t, mZero.selectQueueGrouped("grp-zero"))
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer drainCancel()
	assert.NoError(t, mZero.Drain(drainCtx))
}

func TestPlan370Group02_IOQueue_EnqueueFullAndCancelled(t *testing.T) {
	mScale := newPlan370Group02IOQueueManager(t, &IOQueueConfig{
		MinQueues: 1, MaxQueues: 2, MaxQueueDepth: 1,
		BatchSize: 10, BatchTimeout: time.Second, IdleTimeout: time.Second,
		Strategy: QueueStrategyGrouped,
	})
	q0 := &ioQueue{
		operations: make(chan *IOOperation, 1), ctx: mScale.ctx, cancel: mScale.cancel,
		wgManager: NewWaitGroupManager(), queueID: "q-scale", manager: mScale,
	}
	q0.workerRunning.Store(1)
	mScale.queues = append(mScale.queues, q0)

	op := &IOOperation{Type: IOOperationRead, FilePath: "missing.yaml", GroupID: "grp-1", Result: make(chan IOResult, 1)}
	require.NoError(t, mScale.Enqueue(op))
	require.NoError(t, mScale.Enqueue(op))
	assert.Len(t, mScale.queues, 2)

	mFull := newPlan370Group02IOQueueManager(t, &IOQueueConfig{
		MinQueues: 1, MaxQueues: 1, MaxQueueDepth: 1,
		BatchSize: 10, BatchTimeout: time.Second, IdleTimeout: time.Second,
		Strategy: QueueStrategyGrouped,
	})
	qFull := &ioQueue{
		operations: make(chan *IOOperation, 1), ctx: mFull.ctx, cancel: mFull.cancel,
		wgManager: NewWaitGroupManager(), queueID: "q-full", manager: mFull,
	}
	qFull.workerRunning.Store(1)
	qFull.operations <- op
	mFull.queues = append(mFull.queues, qFull)
	assert.Error(t, mFull.Enqueue(op))

	mFull.cancel()
	assert.Error(t, mFull.Enqueue(op))
}

func TestPlan370Group02_IOQueueWorker_OperationsAndLifecycle(t *testing.T) {
	tempDir := t.TempDir()
	m := newPlan370Group02IOQueueManager(t, DefaultIOQueueConfig())
	ctx, cancel := context.WithCancel(context.Background())
	q := &ioQueue{
		operations:   make(chan *IOOperation, 8),
		ctx:          ctx,
		cancel:       cancel,
		wgManager:    NewWaitGroupManager(),
		queueID:      "worker-test",
		batchSize:    2,
		batchTimeout: 15 * time.Millisecond,
		idleTimeout:  30 * time.Millisecond,
		manager:      m,
	}

	badYaml := filepath.Join(tempDir, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYaml, []byte(":\n\t[invalid"), paths.FilePerm600))
	goodFile := filepath.Join(tempDir, "sub", "good.yaml")

	cases := []struct {
		name    string
		op      *IOOperation
		wantErr bool
	}{
		{"unknown_op", &IOOperation{Type: IOOperationType("noop"), Result: make(chan IOResult, 1)}, true},
		{"read_missing", &IOOperation{Type: IOOperationRead, FilePath: filepath.Join(tempDir, "none.yaml"), Result: make(chan IOResult, 1)}, true},
		{"read_bad_yaml", &IOOperation{Type: IOOperationRead, FilePath: badYaml, Result: make(chan IOResult, 1)}, true},
		{"write_empty", &IOOperation{Type: IOOperationWrite, FilePath: goodFile, Result: make(chan IOResult, 1)}, true},
		{"write_ok", &IOOperation{Type: IOOperationWrite, FilePath: goodFile, Data: []byte("id: X-1\n"), Result: make(chan IOResult, 1)}, false},
		{"read_ok", &IOOperation{Type: IOOperationRead, FilePath: goodFile, Result: make(chan IOResult, 1)}, false},
	}

	q.wakeWorkerIfNeeded()
	for _, tc := range cases {
		q.operations <- tc.op
		q.queueDepth.Add(1)
	}
	for _, tc := range cases {
		res := <-tc.op.Result
		if tc.wantErr {
			assert.Error(t, res.Err, tc.name)
		} else {
			assert.NoError(t, res.Err, tc.name)
		}
	}

	require.Eventually(t, func() bool {
		return q.workerRunning.Load() == 0
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, int32(0), q.workerRunning.Load())
	cancel()
}

func TestPlan370Group02_IOQueueWorker_DrainAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := &ioQueue{
		operations:   make(chan *IOOperation, 4),
		ctx:          ctx,
		cancel:       cancel,
		wgManager:    NewWaitGroupManager(),
		queueID:      "drain-test",
		batchSize:    1,
		batchTimeout: 50 * time.Millisecond,
		idleTimeout:  50 * time.Millisecond,
	}

	op1 := &IOOperation{Type: IOOperationType("bad"), Result: make(chan IOResult, 1)}
	op2 := &IOOperation{Type: IOOperationType("bad"), Result: make(chan IOResult, 1)}
	q.operations <- op1
	q.operations <- op2
	q.queueDepth.Store(2)
	close(q.operations)

	q.drainAndProcessRemaining(nil, 1)
	assert.Error(t, (<-op1.Result).Err)
	assert.Error(t, (<-op2.Result).Err)
	cancel()

	opBatch := &IOOperation{Type: IOOperationType("bad"), Result: make(chan IOResult, 1)}
	q2 := &ioQueue{operations: make(chan *IOOperation, 1), ctx: context.Background(), wgManager: NewWaitGroupManager(), queueID: "drain-batch"}
	close(q2.operations)
	q2.drainAndProcessRemaining([]*IOOperation{opBatch}, 5)
	assert.Error(t, (<-opBatch.Result).Err)
}

func TestPlan370Group02_IOQueueWorker_DefaultsAndChannelClose(t *testing.T) {
	tempDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &ioQueue{
		operations: make(chan *IOOperation, 4),
		ctx:        ctx,
		cancel:     cancel,
		wgManager:  NewWaitGroupManager(),
		queueID:    "close-test",
	}
	opDirRead := &IOOperation{Type: IOOperationRead, FilePath: tempDir, Result: make(chan IOResult, 1)}
	q.wakeWorkerIfNeeded()
	q.operations <- opDirRead
	q.queueDepth.Add(1)
	close(q.operations)
	assert.Error(t, (<-opDirRead.Result).Err)
}

func TestPlan370Group02_LazyGraphStorage_Boundaries(t *testing.T) {
	tempDir := t.TempDir()
	ctx := context.Background()

	lNoProv := NewLazyGraphStorage(nil, tempDir, false)
	assert.Nil(t, lNoProv.GetPool())
	assert.Error(t, lNoProv.Create(ctx, nil, map[string]any{}))

	lErrProv := NewLazyGraphStorage(&plan370Group02ErrGraphProvider{err: errors.New("dial err")}, tempDir, false)
	assert.Nil(t, lErrProv.GetPool())
	_, err := lErrProv.Read(ctx, nil, "BLI-1")
	assert.Error(t, err)

	lNilPool := NewLazyGraphStorage(&mockGraphProvider{enabled: true}, tempDir, false)
	assert.Nil(t, lNilPool.GetPool())
	_, err = lNilPool.Exists(ctx, nil, "BLI-1")
	assert.ErrorIs(t, err, ErrGraphNotAvailable)

	sockPath := paths.RPCPoolSocketPath(tempDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(sockPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(sockPath, []byte("not-a-socket"), paths.FilePerm600))
	t.Cleanup(func() { assert.NoError(t, fileutil.RemoveAll(sockPath)) })

	lBadSock := NewLazyGraphStorage(nil, tempDir, false)
	_, err = lBadSock.Count(ctx, nil, ListFilter{})
	assert.Error(t, err)
}

func TestPlan370Group02_ListCache_BranchesAndEviction(t *testing.T) {
	t.Cleanup(InvalidateListCache)
	InvalidateListCache()

	assert.Equal(t, "", listFilterFieldsKey(nil))
	assert.Equal(t, "", listFilterFieldsKey(&ListFilter{Fields: []string{"  ", ""}}))
	assert.Equal(t, "id,status", listFilterFieldsKey(&ListFilter{Fields: []string{" status ", "id", ""}}))
	assert.Equal(t, "null", canonicalJSON(nil))
	assert.Equal(t, "", canonicalJSON(make(chan int)))
	assert.Nil(t, copyQueryResult(nil))
	assert.Nil(t, copyMap(nil))

	t.Setenv("ZQK_MCP_ACCOUNT_ID", "acc-plan370")
	assert.True(t, IsMCPMode())

	SetListCache("", &ListFilter{Kind: "goal"}, 10, &QueryResult{})
	SetListCache("/root", nil, 10, &QueryResult{})
	SetListCache("/root", &ListFilter{Kind: "goal"}, 10, nil)

	res := &QueryResult{Objects: []map[string]any{{"id": "G-1"}}}
	for i := 0; i <= maxListCacheEntries; i++ {
		SetListCache("/root", &ListFilter{Kind: "goal", Offset: i}, 10, res)
	}
	InvalidateListCacheForKind("")
	InvalidateListCacheForKind("goal")
	_, ok := GetListCache("/root", &ListFilter{Kind: "goal", Offset: maxListCacheEntries}, 10)
	assert.False(t, ok)
}

func TestPlan370Group02_ListCountConcurrency_Boundaries(t *testing.T) {
	EmitListCountWaitProgress(context.Background())

	maxSlots := getListCountMaxConcurrent()
	bgCtx := context.Background()
	for i := 0; i < maxSlots; i++ {
		_, acqErr := AcquireListCountSlot(bgCtx)
		require.NoError(t, acqErr)
	}
	cancelledCtx, cancel := context.WithCancel(bgCtx)
	cancel()
	got, err := WithListCountSlot(cancelledCtx, func(context.Context) (int, error) {
		return 42, nil
	})
	for i := 0; i < maxSlots; i++ {
		ReleaseListCountSlot(bgCtx)
	}
	assert.Equal(t, 0, got)
	assert.ErrorIs(t, err, context.Canceled)

	t.Setenv("ZQK_LIST_READ_WORKERS", "")
	assert.GreaterOrEqual(t, getListReadWorkers(), 4)
	t.Setenv("ZQK_LIST_READ_WORKERS", "invalid")
	assert.GreaterOrEqual(t, getListReadWorkers(), 4)
	t.Setenv("ZQK_LIST_READ_WORKERS", "1")
	assert.Equal(t, 4, getListReadWorkers())
	t.Setenv("ZQK_LIST_READ_WORKERS", "99")
	assert.Equal(t, 16, getListReadWorkers())

	gotInt, errInt := WithListCountSlotInt(bgCtx, func(listCtx context.Context) (int, error) {
		nestedCtx, acqErr := AcquireListCountSlot(listCtx)
		require.NoError(t, acqErr)
		ReleaseListCountSlot(nestedCtx)
		return 7, nil
	})
	assert.NoError(t, errInt)
	assert.Equal(t, 7, gotInt)

	pool := newListIDWorkerPool([]string{"id-1", "id-2"})
	pool.budget = goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{})
	pool.wg.Add(1)
	pool.startCloser("test.stream", "closer")
	b := pool.newWorker("test.stream", "worker", 1)
	assert.NotNil(t, b)
	pool.wg.Done()
	<-pool.results
}
