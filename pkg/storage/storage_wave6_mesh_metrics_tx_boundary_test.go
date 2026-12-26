package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave6MeshTransportStub struct {
	execFn func(ctx context.Context, endpoint, toolName string, args map[string]any) (json.RawMessage, error)
}

func (s *wave6MeshTransportStub) SendHandshake(context.Context, string, federation.HandshakeRequest) (*federation.HandshakeResponse, error) {
	return &federation.HandshakeResponse{}, nil
}

func (s *wave6MeshTransportStub) SendHeartbeat(context.Context, string, string) error {
	return nil
}

func (s *wave6MeshTransportStub) ExecuteTool(ctx context.Context, endpoint, toolName string, args map[string]any) (json.RawMessage, error) {
	if s.execFn != nil {
		return s.execFn(ctx, endpoint, toolName, args)
	}
	return json.RawMessage(`{"objects":[]}`), nil
}

type wave6FullStubStorage struct {
	ObjectStorageProvider
	listFn     func(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error)
	readFn     func(ctx context.Context, secCtx *SecurityContext, id string) (map[string]any, error)
	shutdownFn func(ctx context.Context) error
}

func (s *wave6FullStubStorage) List(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &QueryResult{}, nil
}

func (s *wave6FullStubStorage) Read(ctx context.Context, secCtx *SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return map[string]any{objects.FieldKeyID: id}, nil
}

func (s *wave6FullStubStorage) Create(context.Context, *SecurityContext, map[string]any) error {
	return nil
}
func (s *wave6FullStubStorage) Update(context.Context, *SecurityContext, string, map[string]any) error {
	return nil
}
func (s *wave6FullStubStorage) Delete(context.Context, *SecurityContext, string, bool) error {
	return nil
}
func (s *wave6FullStubStorage) Exists(context.Context, *SecurityContext, string) (bool, error) {
	return true, nil
}
func (s *wave6FullStubStorage) Query(context.Context, *SecurityContext, *StorageContext, Query) (*QueryResult, error) {
	return &QueryResult{}, nil
}
func (s *wave6FullStubStorage) Search(context.Context, *SecurityContext, *StorageContext, SearchQuery) (*SearchResult, error) {
	return &SearchResult{}, nil
}
func (s *wave6FullStubStorage) BeginTransaction(context.Context) (ObjectTransaction, error) {
	return nil, nil
}
func (s *wave6FullStubStorage) BulkCreate(context.Context, *SecurityContext, []map[string]any) (*BulkResult, error) {
	return &BulkResult{}, nil
}
func (s *wave6FullStubStorage) BulkUpdate(context.Context, *SecurityContext, []BulkUpdateItem) (*BulkResult, error) {
	return &BulkResult{}, nil
}
func (s *wave6FullStubStorage) BulkGet(context.Context, *SecurityContext, []string) (*BulkResult, error) {
	return &BulkResult{}, nil
}
func (s *wave6FullStubStorage) BulkDelete(context.Context, *SecurityContext, []string, bool) (*BulkResult, error) {
	return &BulkResult{}, nil
}
func (s *wave6FullStubStorage) Aggregate(context.Context, *SecurityContext, *StorageContext, ListFilter, []Aggregation) (*AggregateResult, error) {
	return &AggregateResult{}, nil
}
func (s *wave6FullStubStorage) GetRelated(context.Context, *SecurityContext, string, string, int) ([]map[string]any, error) {
	return nil, nil
}
func (s *wave6FullStubStorage) GetPath(context.Context, *SecurityContext, string, string) ([]map[string]any, error) {
	return nil, nil
}
func (s *wave6FullStubStorage) GetNeighbors(context.Context, *SecurityContext, string, string) ([]map[string]any, error) {
	return nil, nil
}
func (s *wave6FullStubStorage) Move(context.Context, *SecurityContext, string, string, bool) error {
	return nil
}
func (s *wave6FullStubStorage) Rename(context.Context, *SecurityContext, string, string, bool) error {
	return nil
}
func (s *wave6FullStubStorage) Shutdown(ctx context.Context) error {
	if s.shutdownFn != nil {
		return s.shutdownFn(ctx)
	}
	return nil
}

type wave6CacheProviderStub struct {
	kind string
	path string
	ok   bool
}

func (c *wave6CacheProviderStub) GetFilePathsForKind(string) []string { return nil }
func (c *wave6CacheProviderStub) LocateObject(string) (string, string, bool) {
	return c.kind, c.path, c.ok
}

type wave6MetricsCollectorStub struct {
	id   string
	err  error
	gate <-chan struct{}
}

func (c *wave6MetricsCollectorStub) CollectMetrics(ctx context.Context, secCtx *SecurityContext, windowStart, windowEnd time.Time) (string, error) {
	return c.CollectAndReset(ctx, secCtx, windowStart, windowEnd)
}

func (c *wave6MetricsCollectorStub) CollectAndReset(ctx context.Context, _ *SecurityContext, _, _ time.Time) (string, error) {
	if c.gate != nil {
		select {
		case <-c.gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return c.id, c.err
}

func (c *wave6MetricsCollectorStub) GetMetricType() string { return "stub_metric" }

type wave6EventEmitterStub struct {
	mu     sync.Mutex
	events []string
}

func (e *wave6EventEmitterStub) EmitMetricCollected(_ context.Context, metricType, metricID string, _, _ time.Time, _ error) {
	e.mu.Lock()
	e.events = append(e.events, metricType+":"+metricID)
	e.mu.Unlock()
}

type wave6LockHandleStub struct {
	releaseErr error
	locked     bool
}

func (h *wave6LockHandleStub) Release() error {
	h.locked = false
	return h.releaseErr
}

func (h *wave6LockHandleStub) IsLocked() bool { return h.locked }

type wave6LockStrategyStub struct {
	acquireErr error
	releaseErr error
}

func (s *wave6LockStrategyStub) AcquireLock(string, time.Duration) (LockHandle, error) {
	if s.acquireErr != nil {
		return nil, s.acquireErr
	}
	return &wave6LockHandleStub{releaseErr: s.releaseErr, locked: true}, nil
}

func (s *wave6LockStrategyStub) CleanupStaleLocks(string) error { return nil }
func (s *wave6LockStrategyStub) Name() string                   { return "wave6_stub_lock" }

func TestStorageWave6MeshMetricsTx_MeshStorageListCountAndDelegates(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := &StorageContext{EnableGrouping: true, MaxGroupSize: 10}

	peers := []map[string]any{
		{objects.FieldKeyID: "RK-EMPTY", objects.FieldKeyEndpoint: ""},
		{objects.FieldKeyID: "RK-OK-1", objects.FieldKeyEndpoint: "http://peer1"},
		{objects.FieldKeyID: "RK-ERR", objects.FieldKeyEndpoint: "http://peer-err"},
		{objects.FieldKeyID: "RK-BADJSON", objects.FieldKeyEndpoint: "http://peer-bad"},
		{objects.FieldKeyID: "RK-OK-2", objects.FieldKeyEndpoint: "http://peer2"},
		{objects.FieldKeyID: "RK-OK-3", objects.FieldKeyEndpoint: "http://peer3"},
	}
	local := &wave6FullStubStorage{
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
			if f.Kind == objects.KindRemoteKernel {
				return &QueryResult{Objects: peers}, nil
			}
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "GOAL-B", objects.FieldKeyStatus: "active"}}}, nil
		},
	}
	transport := &wave6MeshTransportStub{
		execFn: func(_ context.Context, endpoint, _ string, _ map[string]any) (json.RawMessage, error) {
			switch endpoint {
			case "http://peer-err":
				return nil, errors.New("unreachable")
			case "http://peer-bad":
				return json.RawMessage(`{invalid`), nil
			default:
				return json.RawMessage(`{"objects":[{"id":"GOAL-A","status":"active"}]}`), nil
			}
		},
	}

	mesh := NewMeshObjectStorage(local, transport)
	require.Equal(t, local, mesh.GetLocal())

	// RemoteKernel kind skips federation fan-out.
	rkRes, err := mesh.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindRemoteKernel})
	require.NoError(t, err)
	require.Len(t, rkRes.Objects, len(peers))

	// Fan-out merges peers, sorts, slices with offset/limit, and groups.
	res, err := mesh.List(ctx, secCtx, storageCtx, ListFilter{
		Kind: objects.KindGoal, SortBy: objects.FieldKeyID, SortAsc: true, Offset: 1, Limit: 2, GroupBy: objects.FieldKeyStatus,
	})
	require.NoError(t, err)
	require.Len(t, res.Objects, 2)
	require.NotNil(t, res.Groups)
	require.Equal(t, 1, res.Meta["total_groups"])

	// Offset beyond length + Count with total_count and fallback.
	beyond, err := mesh.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindGoal, Offset: 99, Limit: 0})
	require.NoError(t, err)
	require.Empty(t, beyond.Objects)

	cnt, err := mesh.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	require.Equal(t, 4, cnt)
	rkCnt, err := mesh.Count(ctx, secCtx, ListFilter{Kind: objects.KindRemoteKernel})
	require.NoError(t, err)
	require.Equal(t, len(peers), rkCnt)
}

func TestStorageWave6MeshMetricsTx_MeshStorageErrorAndPassThroughs(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Default transport + nil local Shutdown.
	nilMesh := NewMeshObjectStorage(nil, nil)
	require.NoError(t, nilMesh.Shutdown(ctx))

	// Local List error propagates in List and Count.
	errLocal := &wave6FullStubStorage{
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("local list down")
		},
		readFn: func(_ context.Context, _ *SecurityContext, _ string) (map[string]any, error) {
			return nil, ErrObjectNotFound
		},
	}
	errMesh := NewMeshObjectStorage(errLocal, &wave6MeshTransportStub{})
	_, err := errMesh.List(ctx, secCtx, nil, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)
	_, err = errMesh.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)
	_, err = errMesh.Read(ctx, secCtx, "GOAL-MISSING")
	require.Error(t, err)

	// Peer list failure returns local objects cleanly.
	noPeerLocal := &wave6FullStubStorage{
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
			if f.Kind == objects.KindRemoteKernel {
				return nil, errors.New("peer query failed")
			}
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}}, nil
		},
	}
	mesh := NewMeshObjectStorage(noPeerLocal, &wave6MeshTransportStub{})
	res, err := mesh.List(ctx, secCtx, nil, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	require.Len(t, res.Objects, 1)

	// Pass-through delegates.
	_, err = mesh.Read(ctx, secCtx, "GOAL-1")
	require.NoError(t, err)
	require.NoError(t, mesh.Create(ctx, secCtx, map[string]any{}))
	require.NoError(t, mesh.Update(ctx, secCtx, "GOAL-1", map[string]any{}))
	require.NoError(t, mesh.Delete(ctx, secCtx, "GOAL-1", false))
	_, err = mesh.Exists(ctx, secCtx, "GOAL-1")
	require.NoError(t, err)
	_, err = mesh.Query(ctx, secCtx, nil, Query{})
	require.NoError(t, err)
	_, err = mesh.Search(ctx, secCtx, nil, SearchQuery{})
	require.NoError(t, err)
	_, err = mesh.BeginTransaction(ctx)
	require.NoError(t, err)
	_, err = mesh.BulkCreate(ctx, secCtx, nil)
	require.NoError(t, err)
	_, err = mesh.BulkUpdate(ctx, secCtx, nil)
	require.NoError(t, err)
	_, err = mesh.BulkGet(ctx, secCtx, nil)
	require.NoError(t, err)
	_, err = mesh.BulkDelete(ctx, secCtx, nil, false)
	require.NoError(t, err)
	_, err = mesh.Aggregate(ctx, secCtx, nil, ListFilter{}, nil)
	require.NoError(t, err)
	_, err = mesh.GetRelated(ctx, secCtx, "GOAL-1", "", 1)
	require.NoError(t, err)
	_, err = mesh.GetPath(ctx, secCtx, "GOAL-1", "GOAL-2")
	require.NoError(t, err)
	_, err = mesh.GetNeighbors(ctx, secCtx, "GOAL-1", "out")
	require.NoError(t, err)
	require.NoError(t, mesh.Move(ctx, secCtx, "GOAL-1", objects.KindGoal, false))
	require.NoError(t, mesh.Rename(ctx, secCtx, "GOAL-1", "GOAL-2", false))
	require.NoError(t, mesh.Shutdown(ctx))
}

func TestStorageWave6MeshMetricsTx_FilePathResolutionAndBuckets(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave6TestEnv(t)
	tmpDir, fos := env.root, env.fos

	withWave6CacheCheckerCleanup(t)
	origProvider := GetGlobalCacheProvider()
	t.Cleanup(func() { SetGlobalCacheProvider(origProvider) })

	// 1. Stream-backed path resolution: missing -> streamLocation -> overlay.
	_, err := fos.getObjectFilePath("CMD-W6-MISS", objects.KindCommandMetric)
	require.Error(t, err)
	fos.setStreamLocation("CMD-W6-LOC", objects.KindCommandMetric, "/tmp/seg.jsonl::42")
	p, err := fos.getObjectFilePath("CMD-W6-LOC", objects.KindCommandMetric)
	require.NoError(t, err)
	require.Equal(t, "/tmp/seg.jsonl::42", p)
	require.NoError(t, WriteStreamBackedCurrentState(tmpDir, objects.KindCommandMetric, "CMD-W6-OVL", []byte("id: CMD-W6-OVL\n")))
	p, err = fos.getObjectFilePath("CMD-W6-OVL", objects.KindCommandMetric)
	require.NoError(t, err)
	require.NotEmpty(t, p)

	// 2. globalCacheProvider hit, unknown kind error, formatLegacyObjectFilename.
	cachedPath := filepath.Join(tmpDir, "cached_goal.yaml")
	require.NoError(t, fileutil.WriteFile(cachedPath, []byte("id: GOAL-W6-PROV\n"), paths.FilePerm644))
	SetGlobalCacheProvider(&wave6CacheProviderStub{kind: objects.KindGoal, path: cachedPath, ok: true})
	p, err = fos.getObjectFilePath("GOAL-W6-PROV", objects.KindGoal)
	require.NoError(t, err)
	require.Equal(t, cachedPath, p)
	SetGlobalCacheProvider(nil)

	_, err = fos.getObjectFilePath("UNK-1", "unknown_wave6_kind")
	require.Error(t, err)
	require.Equal(t, "account-alice.yaml", formatLegacyObjectFilename("account:alice", objects.KindAccount))
	require.Equal(t, "GOAL-1.yaml", formatLegacyObjectFilename("GOAL-1", objects.KindGoal))

	// 3. Legacy file fallback and draft-plane fallback in getCASObjectFilePath.
	goalDir := fos.GetKindDir(objects.KindGoal)
	require.NoError(t, fileutil.EnsureDir(goalDir))
	legacyGoal := filepath.Join(goalDir, "GOAL-W6-LEG.yaml")
	require.NoError(t, fileutil.WriteFile(legacyGoal, []byte("id: GOAL-W6-LEG\n"), paths.FilePerm644))
	p, err = fos.getObjectFilePath("GOAL-W6-LEG", objects.KindGoal)
	require.NoError(t, err)
	require.Equal(t, legacyGoal, p)

	draftID := "DOC-W6-PATH-DRF"
	draftPath := fos.objectDraftPlanePath(objects.KindDocEntry, draftID)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(draftPath)))
	require.NoError(t, fileutil.WriteFile(draftPath, []byte("id: "+draftID+"\n"), paths.FilePerm644))
	p, err = fos.getObjectFilePath(draftID, objects.KindDocEntry)
	require.NoError(t, err)
	require.Equal(t, draftPath, p)
	_, err = fos.getObjectFilePath("DOC-W6-PATH-MISS", objects.KindDocEntry)
	require.Error(t, err)
}

func TestStorageWave6MeshMetricsTx_LegacyPathAndBucketDirNames(t *testing.T) {
	env := newWave6TestEnv(t)
	fos := env.fos

	// Non-bucketed legacy path.
	goalDir := fos.GetKindDir(objects.KindGoal)
	p, err := fos.getLegacyObjectFilePath("GOAL-W6-NB", objects.KindGoal, goalDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(goalDir, "GOAL-W6-NB.yaml"), p)

	// Bucketed kind: current-month hit, older-bucket hit (populates + reuses bucketListCache), and miss fallback.
	auditDir := fos.GetKindDir(objects.KindAuditEvent)
	curMonth := time.Now().Format("2006-01")
	curBucket := filepath.Join(auditDir, curMonth)
	oldBucket := filepath.Join(auditDir, "2024-01")
	require.NoError(t, fileutil.EnsureDir(curBucket))
	require.NoError(t, fileutil.EnsureDir(oldBucket))
	curFile := filepath.Join(curBucket, "AUD-W6-CUR.yaml")
	oldFile := filepath.Join(oldBucket, "AUD-W6-OLD.yaml")
	require.NoError(t, fileutil.WriteFile(curFile, []byte("id: AUD-W6-CUR\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(oldFile, []byte("id: AUD-W6-OLD\n"), paths.FilePerm644))
	fos.bucketedCache.Delete(auditDir)
	fos.bucketListCache.Delete(auditDir)

	p, err = fos.getLegacyObjectFilePath("AUD-W6-CUR", objects.KindAuditEvent, auditDir)
	require.NoError(t, err)
	require.Equal(t, curFile, p)

	p, err = fos.getLegacyObjectFilePath("AUD-W6-OLD", objects.KindAuditEvent, auditDir)
	require.NoError(t, err)
	require.Equal(t, oldFile, p)

	// Second call hits bucketListCache and falls back to root path for missing file.
	p, err = fos.getLegacyObjectFilePath("AUD-W6-MISS", objects.KindAuditEvent, auditDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(auditDir, "AUD-W6-MISS.yaml"), p)

	// loadBucketDirNames on nonexistent dir and on non-dir file.
	names, err := fos.loadBucketDirNames(filepath.Join(t.TempDir(), "missing"))
	require.NoError(t, err)
	require.Empty(t, names)

	notDir := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, fileutil.WriteFile(notDir, []byte("x"), paths.FilePerm644))
	_, err = fos.loadBucketDirNames(notDir)
	require.Error(t, err)
}

func newWave6MetricsTestFixtures() (context.Context, *SecurityContext, time.Time, *wave6EventEmitterStub) {
	return context.Background(), pkgctx.NewSystemSecurityContext(), time.Now().UTC(), &wave6EventEmitterStub{}
}

func TestStorageWave6MeshMetricsTx_UnifiedMetricsCollectorSyncAndTSDB(t *testing.T) {
	ctx, secCtx, now, emitter := newWave6MetricsTestFixtures()
	tsdb := &stubTSDBProvider{}
	store := &wave6FullStubStorage{
		readFn: func(_ context.Context, _ *SecurityContext, id string) (map[string]any, error) {
			if id == "MET-READ-ERR" {
				return nil, errors.New("read failed")
			}
			return map[string]any{objects.FieldKeyID: id}, nil
		},
	}

	coll := NewUnifiedMetricsCollector(UnifiedMetricsCollectorConfig{
		Storage: store, EventEmitter: emitter, TSDB: tsdb, AsyncBufferSize: 0,
	})
	defer coll.Stop()

	require.NotNil(t, coll.GetCollector("cas_metric"))
	require.NotNil(t, coll.GetCollector("cas"))
	require.NotNil(t, coll.GetCollector(objects.KindFileLockMetric))
	require.NotNil(t, coll.GetCollector("file_lock"))
	require.NotNil(t, coll.GetCollector("audit_metric"))
	require.NotNil(t, coll.GetCollector("audit"))
	require.Nil(t, coll.GetCollector("unknown"))
	require.Nil(t, coll.GetAsyncCollector("unknown"))

	// Sync success with TSDB export + Read error + WritePoint error branches.
	coll.casCollector = &wave6MetricsCollectorStub{id: "MET-CAS-1"}
	coll.fileLockCollector = &wave6MetricsCollectorStub{id: "MET-READ-ERR"}
	coll.auditCollector = &wave6MetricsCollectorStub{id: "MET-AUD-1"}

	ids, err := coll.CollectAllMetrics(ctx, secCtx, now.Add(-time.Hour), now)
	require.NoError(t, err)
	require.Len(t, ids, 3)

	tsdb.err = errors.New("tsdb write failed")
	id, err := coll.CollectMetricsByType(ctx, secCtx, "audit", now.Add(-time.Hour), now)
	require.NoError(t, err)
	require.Equal(t, "MET-AUD-1", id)

	_, err = coll.CollectMetricsByType(ctx, secCtx, "bogus", now.Add(-time.Hour), now)
	require.Error(t, err)

	// Sync failure across all three collectors.
	coll.casCollector = &wave6MetricsCollectorStub{err: errors.New("cas fail")}
	coll.fileLockCollector = &wave6MetricsCollectorStub{err: errors.New("lock fail")}
	coll.auditCollector = &wave6MetricsCollectorStub{err: errors.New("audit fail")}
	_, err = coll.CollectAllMetrics(ctx, secCtx, now.Add(-time.Hour), now)
	require.Error(t, err)
}

func TestStorageWave6MeshMetricsTx_UnifiedMetricsCollectorAsync(t *testing.T) {
	ctx, secCtx, now, emitter := newWave6MetricsTestFixtures()

	coll := NewUnifiedMetricsCollector(UnifiedMetricsCollectorConfig{
		Storage: &wave6FullStubStorage{}, EventEmitter: emitter,
		EnableAsyncCAS: true, EnableAsyncFileLock: true, AsyncBufferSize: 8,
	})
	require.NotNil(t, coll.GetAsyncCollector("cas"))
	require.NotNil(t, coll.GetAsyncCollector("file_lock"))

	// Replace async workers with deterministic gated stubs to avoid race between CollectAllMetrics return and callbacks.
	coll.casAsyncCollector.Stop()
	coll.fileLockAsyncCollector.Stop()

	gate := make(chan struct{})
	coll.casAsyncCollector = NewAsyncMetricsCollector(&wave6MetricsCollectorStub{id: "MET-ASYNC-CAS", gate: gate}, 4)
	coll.fileLockAsyncCollector = NewAsyncMetricsCollector(&wave6MetricsCollectorStub{err: errors.New("async lock err"), gate: gate}, 4)
	coll.auditCollector = &wave6MetricsCollectorStub{id: "MET-SYNC-AUD"}

	_, err := coll.CollectAllMetrics(ctx, secCtx, now.Add(-time.Hour), now)
	require.NoError(t, err)
	close(gate)
	coll.Stop()

	// CollectMetricsByType async happy path + canceled ctx path.
	coll2 := NewUnifiedMetricsCollector(UnifiedMetricsCollectorConfig{
		Storage: &wave6FullStubStorage{}, EventEmitter: emitter, EnableAsyncCAS: true, AsyncBufferSize: 4,
	})
	coll2.casAsyncCollector.Stop()
	coll2.casAsyncCollector = NewAsyncMetricsCollector(&wave6MetricsCollectorStub{id: "MET-ASYNC-ONE"}, 4)
	gotID, err := coll2.CollectMetricsByType(ctx, secCtx, "cas_metric", now.Add(-time.Hour), now)
	require.NoError(t, err)
	require.Equal(t, "MET-ASYNC-ONE", gotID)

	blockGate := make(chan struct{})
	coll2.casAsyncCollector.Stop()
	coll2.casAsyncCollector = NewAsyncMetricsCollector(&wave6MetricsCollectorStub{id: "MET-NEVER", gate: blockGate}, 4)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = coll2.CollectMetricsByType(canceledCtx, secCtx, "cas", now.Add(-time.Hour), now)
	require.Error(t, err)
	close(blockGate)
	coll2.Stop()
}

func TestStorageWave6MeshMetricsTx_ApplyUpdateFromBufferPaths(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	tmpDir, fos, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := context.Background()

	origHook := loadStorageHookHandler(&lifecycleHookHandler)
	t.Cleanup(func() { storeStorageHookHandler(&lifecycleHookHandler, origHook) })
	storeStorageHookHandler(&lifecycleHookHandler, func(_ context.Context, _, _, _ string, _ map[string]any) error {
		return errors.New("hook warn")
	})

	// Empty data: stream returns nil, non-stream returns error, unknown kind returns error.
	require.NoError(t, fos.applyUpdateFromBuffer(ctx, "CMD-W6-EMPTY", objects.KindCommandMetric, nil, secCtx))
	require.Error(t, fos.applyUpdateFromBuffer(ctx, "GOAL-W6-EMPTY", objects.KindGoal, nil, secCtx))
	require.Error(t, fos.applyUpdateFromBuffer(ctx, "UNK-1", "unknown_wave6_kind", []byte("id: UNK-1\n"), secCtx))

	// Stream update: invalid YAML error, then valid YAML with status change.
	require.Error(t, fos.applyUpdateFromBuffer(ctx, "CMD-W6-U1", objects.KindCommandMetric, []byte(":::bad"), secCtx))
	cmdPayload := []byte("id: CMD-W6-U1\nkind: command_metric\nstatus: completed\n")
	require.NoError(t, fos.applyUpdateFromBuffer(ctx, "CMD-W6-U1", objects.KindCommandMetric, cmdPayload, secCtx))

	// CAS update: invalid YAML error, then valid structural update on created object.
	cas, err := fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, cas.Create("GOAL-W6-BUF1", []byte("id: GOAL-W6-BUF1\nkind: goal\nstatus: originated\ntitle: Old\n")))
	require.Error(t, fos.applyUpdateFromBuffer(ctx, "GOAL-W6-BUF1", objects.KindGoal, []byte(":::bad"), secCtx))
	require.NoError(t, fos.applyUpdateFromBuffer(ctx, "GOAL-W6-BUF1", objects.KindGoal, []byte("id: GOAL-W6-BUF1\nkind: goal\nstatus: active\ntitle: New\n"), secCtx))

	// Runtime-delta-only CAS update path.
	cfgDir := filepath.Join(tmpDir, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.EnsureDir(cfgDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaKindsConfigFile), []byte("kinds:\n  - kind: goal\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaFieldsConfigFile), []byte("goal:\n  - progress\n"), paths.FilePerm644))
	require.NoError(t, fos.applyUpdateFromBuffer(ctx, "GOAL-W6-BUF1", objects.KindGoal, []byte("id: GOAL-W6-BUF1\nkind: goal\nstatus: active\ntitle: New\nprogress: 50\n"), secCtx))

	// Direct applyFileUpdateFromBuffer & dispatchStatusGateway.
	require.Error(t, fos.applyFileUpdateFromBuffer(ctx, "UNK-1", "unknown_wave6_kind", []byte("id: UNK-1\n"), secCtx))
	goalPath, err := fos.getObjectFilePath("GOAL-W6-BUF1", objects.KindGoal)
	require.NoError(t, err)
	require.NotEmpty(t, goalPath)
	require.NoError(t, fos.applyFileUpdateFromBuffer(ctx, "GOAL-W6-BUF1", objects.KindGoal, []byte("id: GOAL-W6-BUF1\nkind: goal\nstatus: completed\ntitle: FileUpd\n"), secCtx))
	require.NoError(t, fos.dispatchStatusGateway(ctx, secCtx, map[string]any{}, objects.KindGoal, "active"))
}

func newWave6MaturationReport(id, title string, fitness float64) map[string]any {
	obj := newWave2MaturationReport(id, title, fitness)
	obj[objects.FieldKeyDescription] = "Wave 6 transaction maturation report fixture"
	return obj
}

func TestStorageWave6MeshMetricsTx_FileTransactionCommitAndRollback(t *testing.T) {
	tmpDir, fos, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := WithCLIOperation(pkgctx.WithAllowCoreObjectDelete(pkgctx.NewSystemContext()))

	// Pre-create objects for Update and Delete.
	require.NoError(t, fos.Create(ctx, secCtx, newWave6MaturationReport("MAT-TX-UPD", "Before", 70)))
	require.NoError(t, fos.Create(ctx, secCtx, newWave6MaturationReport("MAT-TX-DEL", "DeleteMe", 65)))

	// 1. Happy-path Commit with Create, Update, Delete (existing + missing) and ReleaseLocks warning.
	coord := NewFileTransactionCoordinator(tmpDir, &wave6LockStrategyStub{releaseErr: errors.New("release warn")})
	adapter := &FileSystemAdapter{coordinator: coord, storage: fos}
	tx := adapter.BeginTransaction(ctx)
	tx.operations = []transactionOp{
		{opType: OpCreate, id: "MAT-TX-NEW", kind: "maturation_report", obj: newWave6MaturationReport("MAT-TX-NEW", "Created", 80)},
		{opType: OpUpdate, id: "MAT-TX-UPD", kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "After"}},
		{opType: OpDelete, id: "MAT-TX-DEL", kind: "maturation_report"},
		{opType: OpDelete, id: "MAT-TX-MISSING", kind: "maturation_report"},
	}
	tx.AddFile(filepath.Join(tmpDir, "lock1"))
	require.NoError(t, tx.Commit(ctx, secCtx))
	// Re-committing or rolling back a committed tx fails.
	require.Error(t, tx.Commit(ctx, secCtx))
	require.Error(t, tx.Rollback(ctx))

	// 2. Rollback an active tx, then Commit fails.
	txRB := adapter.BeginTransaction(ctx)
	txRB.AddFile(filepath.Join(tmpDir, "lock2"))
	require.NoError(t, txRB.Rollback(ctx))
	require.Error(t, txRB.Commit(ctx, secCtx))

	// 3. AcquireLocks failure.
	failLockAdapter := &FileSystemAdapter{
		coordinator: NewFileTransactionCoordinator(tmpDir, &wave6LockStrategyStub{acquireErr: errors.New("lock busy")}),
		storage:     fos,
	}
	txLockFail := failLockAdapter.BeginTransaction(ctx)
	txLockFail.AddFile(filepath.Join(tmpDir, "lock3"))
	require.Error(t, txLockFail.Commit(ctx, secCtx))
}

func TestStorageWave6MeshMetricsTx_FileTransactionCompensateApplied(t *testing.T) {
	tmpDir, fos, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := WithCLIOperation(pkgctx.WithAllowCoreObjectDelete(pkgctx.NewSystemContext()))

	require.NoError(t, fos.Create(ctx, secCtx, newWave6MaturationReport("MAT-CMP-UPD", "OrigTitle", 71)))
	require.NoError(t, fos.Create(ctx, secCtx, newWave6MaturationReport("MAT-CMP-DEL", "KeepTitle", 66)))

	coord := NewFileTransactionCoordinator(tmpDir, &wave6LockStrategyStub{releaseErr: errors.New("defer release warn")})
	adapter := &FileSystemAdapter{coordinator: coord, storage: fos}

	// Failing Update triggers full reverse compensation of Delete -> Update -> Create.
	tx := adapter.BeginTransaction(ctx)
	tx.AddFile(filepath.Join(tmpDir, "cmp1"))
	tx.operations = []transactionOp{
		{opType: OpCreate, id: "MAT-CMP-NEW", kind: "maturation_report", obj: newWave6MaturationReport("MAT-CMP-NEW", "Temp", 81)},
		{opType: OpUpdate, id: "MAT-CMP-UPD", kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "Mutated"}},
		{opType: OpDelete, id: "MAT-CMP-DEL", kind: "maturation_report"},
		{opType: OpUpdate, id: "MAT-CMP-NOEXIST", kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "Boom"}},
	}
	require.Error(t, tx.Commit(ctx, secCtx))

	// Verify compensation restored deleted & updated objects and removed created object.
	gotUpd, err := fos.Read(ctx, secCtx, "MAT-CMP-UPD")
	require.NoError(t, err)
	require.Equal(t, "OrigTitle", objects.GetString(gotUpd, objects.FieldKeyTitle))
	gotDel, err := fos.Read(ctx, secCtx, "MAT-CMP-DEL")
	require.NoError(t, err)
	require.Equal(t, "KeepTitle", objects.GetString(gotDel, objects.FieldKeyTitle))
	_, err = fos.Read(ctx, secCtx, "MAT-CMP-NEW")
	require.ErrorIs(t, err, ErrObjectNotFound)

	// Failing Create and failing Delete branches + compensation error joining.
	txCreateFail := adapter.BeginTransaction(ctx)
	txCreateFail.operations = []transactionOp{
		{opType: OpCreate, id: "MAT-CMP-UPD", kind: "maturation_report", obj: newWave6MaturationReport("MAT-CMP-UPD", "Dup", 70)},
	}
	require.Error(t, txCreateFail.Commit(ctx, secCtx))

	txDelFail := adapter.BeginTransaction(ctx)
	txDelFail.operations = []transactionOp{
		{opType: OpDelete, id: "BAD-ID-NO-KIND", kind: "unknown_kind"},
	}
	require.Error(t, txDelFail.Commit(ctx, secCtx))

	// Direct compensateApplied with missing create (ErrObjectNotFound ignored) and failing update (compensationErr joined).
	joined := tx.compensateApplied(ctx, secCtx, []appliedTxOp{
		{opType: OpCreate, id: "MAT-ALREADY-GONE"},
		{opType: OpUpdate, id: "MAT-GHOST-UPD", prevObj: map[string]any{objects.FieldKeyTitle: "X"}},
	}, errors.New("root commit failure"))
	require.Error(t, joined)
	require.Contains(t, joined.Error(), "rollback of update MAT-GHOST-UPD failed")
}
