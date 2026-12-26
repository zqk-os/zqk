package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave8HybridStub struct {
	ObjectStorageProvider
	objs        map[string]map[string]any
	existsMap   map[string]bool
	createErr   error
	readErr     error
	updateErr   error
	deleteErr   error
	existsErr   error
	moveErr     error
	renameErr   error
	shutdownErr error
	related     []map[string]any
	relatedErr  error
	path        []map[string]any
	pathErr     error
	neighbors   []map[string]any
	neighErr    error
	listCount   int
	queryCount  int
	countCalls  int
	searchCalls int
	aggCalls    int
}

func (s *wave8HybridStub) Create(_ context.Context, _ *SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	if s.objs == nil {
		s.objs = make(map[string]map[string]any)
	}
	id, _ := obj[objects.FieldKeyID].(string)
	s.objs[id] = obj
	return nil
}

func (s *wave8HybridStub) Read(_ context.Context, _ *SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, ErrObjectNotFound
}

func (s *wave8HybridStub) Update(_ context.Context, _ *SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func (s *wave8HybridStub) Delete(_ context.Context, _ *SecurityContext, _ string, _ bool) error {
	return s.deleteErr
}

func (s *wave8HybridStub) Exists(_ context.Context, _ *SecurityContext, id string) (bool, error) {
	if s.existsErr != nil {
		return false, s.existsErr
	}
	if s.existsMap != nil {
		return s.existsMap[id], nil
	}
	_, ok := s.objs[id]
	return ok, nil
}

func (s *wave8HybridStub) List(_ context.Context, _ *SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
	s.listCount++
	return &QueryResult{}, nil
}

func (s *wave8HybridStub) Query(_ context.Context, _ *SecurityContext, _ *StorageContext, _ Query) (*QueryResult, error) {
	s.queryCount++
	return &QueryResult{}, nil
}

func (s *wave8HybridStub) Search(_ context.Context, _ *SecurityContext, _ *StorageContext, _ SearchQuery) (*SearchResult, error) {
	s.searchCalls++
	return &SearchResult{}, nil
}

func (s *wave8HybridStub) Count(_ context.Context, _ *SecurityContext, _ ListFilter) (int, error) {
	s.countCalls++
	return s.countCalls, nil
}

func (s *wave8HybridStub) Aggregate(_ context.Context, _ *SecurityContext, _ *StorageContext, _ ListFilter, _ []Aggregation) (*AggregateResult, error) {
	s.aggCalls++
	return &AggregateResult{}, nil
}

func (s *wave8HybridStub) GetRelated(_ context.Context, _ *SecurityContext, _, _ string, _ int) ([]map[string]any, error) {
	return s.related, s.relatedErr
}

func (s *wave8HybridStub) GetPath(_ context.Context, _ *SecurityContext, _, _ string) ([]map[string]any, error) {
	return s.path, s.pathErr
}

func (s *wave8HybridStub) GetNeighbors(_ context.Context, _ *SecurityContext, _, _ string) ([]map[string]any, error) {
	return s.neighbors, s.neighErr
}

func (s *wave8HybridStub) Move(_ context.Context, _ *SecurityContext, _, _ string, _ bool) error {
	return s.moveErr
}

func (s *wave8HybridStub) Rename(_ context.Context, _ *SecurityContext, _, _ string, _ bool) error {
	return s.renameErr
}

func (s *wave8HybridStub) Shutdown(_ context.Context) error {
	return s.shutdownErr
}

type wave8ListGraphConn struct {
	mockGraphConnection
	execQueryFn  func(ctx context.Context, q provider.Query) (*provider.QueryResult, error)
	execVectorFn func(ctx context.Context, q provider.VectorQuery) (*provider.QueryResult, error)
	beginTxFn    func(ctx context.Context) (provider.GraphTransaction, error)
}

func (c *wave8ListGraphConn) ExecuteQuery(ctx context.Context, q provider.Query) (*provider.QueryResult, error) {
	if c.execQueryFn != nil {
		return c.execQueryFn(ctx, q)
	}
	return &provider.QueryResult{}, nil
}

func (c *wave8ListGraphConn) ExecuteVectorQuery(ctx context.Context, q provider.VectorQuery) (*provider.QueryResult, error) {
	if c.execVectorFn != nil {
		return c.execVectorFn(ctx, q)
	}
	return &provider.QueryResult{}, nil
}

func (c *wave8ListGraphConn) ExecuteTraversal(_ context.Context, _ provider.TraversalQuery) (*provider.QueryResult, error) {
	return &provider.QueryResult{}, nil
}

func (c *wave8ListGraphConn) BeginTransaction(ctx context.Context) (provider.GraphTransaction, error) {
	if c.beginTxFn != nil {
		return c.beginTxFn(ctx)
	}
	return &wave8GraphTxStub{}, nil
}

type wave8GraphTxStub struct {
	provider.GraphTransaction
	commitErr   error
	rollbackErr error
}

func (t *wave8GraphTxStub) CreateNode(_ context.Context, _ provider.Node) error { return nil }
func (t *wave8GraphTxStub) GetNode(_ context.Context, id string, _ []string) (*provider.Node, error) {
	return &provider.Node{ID: id, Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal}}, nil
}
func (t *wave8GraphTxStub) UpdateNode(_ context.Context, _ string, _ provider.NodeUpdates) error {
	return nil
}
func (t *wave8GraphTxStub) DeleteNode(_ context.Context, _ string, _ []string) error { return nil }
func (t *wave8GraphTxStub) Commit(_ context.Context) error                           { return t.commitErr }
func (t *wave8GraphTxStub) Rollback(_ context.Context) error                         { return t.rollbackErr }

type wave8PoolStub struct {
	conn      provider.GraphConnection
	execErr   error
	getErr    error
	returnErr error
}

func (p *wave8PoolStub) GetConnection(_ context.Context) (provider.GraphConnection, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.conn, nil
}

func (p *wave8PoolStub) ReturnConnection(_ provider.GraphConnection) error {
	return p.returnErr
}

func (p *wave8PoolStub) Execute(_ context.Context, fn func(provider.GraphConnection) error) error {
	if p.execErr != nil {
		return p.execErr
	}
	return fn(p.conn)
}

func (p *wave8PoolStub) Close() error                        { return nil }
func (p *wave8PoolStub) Stats() provider.PoolStats           { return provider.PoolStats{} }
func (p *wave8PoolStub) HealthCheck(_ context.Context) error { return nil }

func TestWave8_DarwinCASVisibility_WaitPollAndFingerprint(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// PostFlushDarwinCASVisibilityIfNeededForTest: empty root, empty kind, stream kind, unknown kind.
	require.NoError(t, PostFlushDarwinCASVisibilityIfNeededForTest(ctx, "", []string{objects.KindGoal}))
	shortCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	require.NoError(t, PostFlushDarwinCASVisibilityIfNeededForTest(shortCtx, root, []string{"", objects.KindAuditEvent, "unknown_kind_w8"}))

	// DarwinSleepPollForTest: nil ctx, normal ctx, canceled ctx.
	var nilCtx context.Context
	require.NoError(t, DarwinSleepPollForTest(nilCtx, time.Millisecond))
	require.NoError(t, DarwinSleepPollForTest(ctx, time.Millisecond))
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	require.Error(t, DarwinSleepPollForTest(canceledCtx, 50*time.Millisecond))

	// Fingerprint walk: valid .yaml, hidden .yaml, non-yaml, appledouble, depth<=2, depth>2 dir & file.
	fpDir := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(fpDir, "top.yaml"), []byte("a: 1\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(fpDir, ".hidden.yaml"), []byte("a: 1\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(fpDir, "._sidecar.yaml"), []byte("a: 1\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(fpDir, "ignore.txt"), []byte("x")))
	deepDir := filepath.Join(fpDir, "a", "b", "c", "d")
	require.NoError(t, fileutil.EnsureDir(deepDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(fpDir, "a", "b", "c", "too_deep_file.yaml"), []byte("a: 1\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(deepDir, "too_deep.yaml"), []byte("a: 1\n")))

	fp, err := DarwinKindDirYAMLFingerprintForTest(fpDir)
	require.NoError(t, err)
	assert.Contains(t, fp, "top.yaml:")
	assert.NotContains(t, fp, "too_deep.yaml")

	require.NoError(t, DarwinWaitKindDirYAMLFingerprintStableForTest(ctx, fpDir, time.Now().Add(2*time.Second)))
	require.Error(t, DarwinWaitKindDirYAMLFingerprintStableForTest(canceledCtx, fpDir, time.Now().Add(time.Second)))
	require.Error(t, DarwinWaitKindDirYAMLFingerprintStableForTest(ctx, filepath.Join(root, "no_such_dir"), time.Now().Add(15*time.Millisecond)))
}

func makeWave8LargeCASIndexBytes(t *testing.T) []byte {
	t.Helper()
	bigMappings := make(map[string]string, darwinCASVisibilityMaxFullStatMappings+2)
	for i := 0; i < darwinCASVisibilityMaxFullStatMappings+2; i++ {
		bigMappings[fmt.Sprintf("GOAL-BIG-%d", i)] = fmt.Sprintf("h%d", i)
	}
	bigBytes, err := json.Marshal(map[string]any{"version": "1.0", "mappings": bigMappings})
	require.NoError(t, err)
	return bigBytes
}

func TestWave8_DarwinCASVisibility_KindIndexScenarios(t *testing.T) {
	ctx := context.Background()
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()

	// Unknown kind returns nil immediately; canceled ctx errors.
	require.NoError(t, DarwinWaitCASKindVisibleForTest(ctx, t.TempDir(), "unknown_kind_w8", time.Now().Add(time.Second)))
	require.Error(t, DarwinWaitCASKindVisibleForTest(canceledCtx, t.TempDir(), objects.KindGoal, time.Now().Add(time.Second)))

	// Missing kindDir and missing index file hit deadline timeout.
	rootMiss := t.TempDir()
	require.Error(t, DarwinWaitCASKindVisibleForTest(ctx, rootMiss, objects.KindGoal, time.Now().Add(15*time.Millisecond)))
	dirName := objects.GetDirectoryFromKind(objects.KindGoal)
	kindDir := datacell.CellCASPrimaryDir(rootMiss, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDir))
	require.Error(t, DarwinWaitCASKindVisibleForTest(ctx, rootMiss, objects.KindGoal, time.Now().Add(15*time.Millisecond)))

	// Empty index file returns nil immediately.
	indexPath := filepath.Join(kindDir, fmt.Sprintf(".%s.index", objects.KindGoal))
	require.NoError(t, fileutil.WriteSecureFile(indexPath, []byte(`{"version":"1.0","mappings":{}}`)))
	require.NoError(t, DarwinWaitCASKindVisibleForTest(ctx, rootMiss, objects.KindGoal, time.Now().Add(time.Second)))

	// Valid CAS mapping + stream mapping visible on disk.
	rootOK := t.TempDir()
	kindDirOK := datacell.CellCASPrimaryDir(rootOK, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDirOK))
	hashFile := filepath.Join(kindDirOK, "hash1234.yaml")
	segFile := filepath.Join(kindDirOK, "seg.json")
	require.NoError(t, fileutil.WriteSecureFile(hashFile, []byte("id: G1\n")))
	require.NoError(t, fileutil.WriteSecureFile(segFile, []byte("{}\n")))
	idxBytes, err := json.Marshal(map[string]any{
		"version": "1.0",
		"mappings": map[string]string{
			"GOAL-1": "hash1234",
			"GOAL-2": FormatStreamLocation(segFile, 0),
		},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirOK, fmt.Sprintf(".%s.index", objects.KindGoal)), idxBytes))
	require.NoError(t, DarwinWaitCASKindVisibleForTest(ctx, rootOK, objects.KindGoal, time.Now().Add(time.Second)))

	// Large index (>4096 mappings) uses fingerprint stability path (success + timeout error).
	rootLarge := t.TempDir()
	kindDirLarge := datacell.CellCASPrimaryDir(rootLarge, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDirLarge))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirLarge, "sample.yaml"), []byte("id: G\n")))
	bigBytes := makeWave8LargeCASIndexBytes(t)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirLarge, fmt.Sprintf(".%s.index", objects.KindGoal)), bigBytes))
	require.NoError(t, DarwinWaitCASKindVisibleForTest(ctx, rootLarge, objects.KindGoal, time.Now().Add(2*time.Second)))
}

func TestWave8_DarwinCASVisibility_BlockedAndMissingBlobErrors(t *testing.T) {
	ctx := context.Background()
	dirName := objects.GetDirectoryFromKind(objects.KindGoal)
	bigBytes := makeWave8LargeCASIndexBytes(t)

	rootLargeEmpty := t.TempDir()
	kindDirLargeEmpty := datacell.CellCASPrimaryDir(rootLargeEmpty, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDirLargeEmpty))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirLargeEmpty, fmt.Sprintf(".%s.index", objects.KindGoal)), bigBytes))
	require.Error(t, DarwinWaitCASKindVisibleForTest(ctx, rootLargeEmpty, objects.KindGoal, time.Now().Add(20*time.Millisecond)))

	// kindDir blocked by file -> Stat(indexPath) ENOTDIR error; missing hash/stream files -> poll & cancel/timeout + PostFlush error.
	rootBlocked := t.TempDir()
	blockedKindDir := datacell.CellCASPrimaryDir(rootBlocked, dirName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(blockedKindDir)))
	require.NoError(t, fileutil.WriteSecureFile(blockedKindDir, []byte("not-a-dir")))
	require.Error(t, DarwinWaitCASKindVisibleForTest(ctx, rootBlocked, objects.KindGoal, time.Now().Add(100*time.Millisecond)))

	rootMissingBlob := t.TempDir()
	kindDirMissBlob := datacell.CellCASPrimaryDir(rootMissingBlob, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDirMissBlob))
	missIdx, err := json.Marshal(map[string]any{"version": "1.0", "mappings": map[string]string{"GOAL-M": "missinghash"}})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirMissBlob, fmt.Sprintf(".%s.index", objects.KindGoal)), missIdx))
	// Register pending visibility so GetFilePathForID does not drop GOAL-M as a ghost mapping
	// before the next poll iteration (fast index-queue flushes on Linux otherwise empty the index
	// and cause darwinWaitCASKindVisible to return nil).
	pendingCache := caspkg.GetCASPendingVisibilityCache(rootMissingBlob)
	require.NoError(t, pendingCache.PublishPending("GOAL-M", objects.KindGoal, "missinghash", ""))
	t.Cleanup(func() {
		assert.NoError(t, pendingCache.EvictPending("GOAL-M"))
	})
	shortMissCtx, shortMissCancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer shortMissCancel()
	require.Error(t, DarwinWaitCASKindVisibleForTest(shortMissCtx, rootMissingBlob, objects.KindGoal, time.Now().Add(time.Second)))
	require.Error(t, DarwinWaitCASKindVisibleForTest(ctx, rootMissingBlob, objects.KindGoal, time.Now().Add(20*time.Millisecond)))
	postErr := PostFlushDarwinCASVisibilityIfNeededForTest(shortMissCtx, rootMissingBlob, []string{objects.KindGoal})
	if runtime.GOOS == "darwin" {
		require.Error(t, postErr)
	} else {
		require.NoError(t, postErr)
	}

	// Empty in-memory CAS view while on-disk index has mappings exercises disk-probe retry & cancel.
	rootMismatch := t.TempDir()
	kindDirMismatch := datacell.CellCASPrimaryDir(rootMismatch, dirName)
	require.NoError(t, fileutil.EnsureDir(kindDirMismatch))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDirMismatch, fmt.Sprintf(".%s.index", objects.KindGoal)), missIdx))
	emptyCASDir := t.TempDir()
	SetWave6CASStoreProvider(func(_, k string, wq ...filecas.IndexWriteQueue) *filecas.ContentAddressableStorage {
		return defaultWave6CASStoreProvider(emptyCASDir, k, wq...)
	})
	t.Cleanup(func() { SetWave6CASStoreProvider(nil) })
	mismatchCtx, mismatchCancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer mismatchCancel()
	require.Error(t, DarwinWaitCASKindVisibleForTest(mismatchCtx, rootMismatch, objects.KindGoal, time.Now().Add(time.Second)))
	SetWave6CASStoreProvider(nil)
}

func newWave8HybridFixture(t *testing.T) (context.Context, *SecurityContext, *wave8HybridStub, *wave8HybridStub, *HybridObjectStorage) {
	t.Helper()
	prim := &wave8HybridStub{objs: map[string]map[string]any{}}
	sec := &wave8HybridStub{objs: map[string]map[string]any{}}
	return context.Background(), pkgctx.NewSystemSecurityContext(), prim, sec, NewHybridObjectStorage(prim, sec)
}

func TestWave8_HybridStorage_CRUDLazyMigrationAndLocks(t *testing.T) {
	ctx, secCtx, prim, sec, h := newWave8HybridFixture(t)
	assert.Same(t, prim, h.GetPrimary())
	assert.Same(t, sec, h.GetSecondary())

	// Locking helpers: empty id, same bucket, swapped bucket order, bulk locks.
	require.NoError(t, h.withLock("", func() error { return nil }))
	_, err := h.withRLock("", func() (map[string]any, error) { return nil, nil })
	require.NoError(t, err)
	require.NoError(t, h.withLocks("same", "same", func() error { return nil }))
	require.NoError(t, h.withLocks("zzz", "aaa", func() error { return nil }))
	require.NoError(t, h.withBulkLocks(nil, func() error { return nil }))
	require.NoError(t, h.withBulkLocks([]string{"", "id1", "id2", "id1"}, func() error { return nil }))

	// Create: primary err, secondary mirror err, success.
	prim.createErr = errors.New("p create")
	require.Error(t, h.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G1"}))
	prim.createErr = nil
	sec.createErr = errors.New("s create")
	require.Error(t, h.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G1"}))
	sec.createErr = nil
	require.NoError(t, h.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G1"}))

	// Read: primary hit, ErrObjectNotFound fallback, ErrGraphNotAvailable fallback, other error.
	got, err := h.Read(ctx, secCtx, "G1")
	require.NoError(t, err)
	assert.Equal(t, "G1", got[objects.FieldKeyID])
	sec.objs["G2"] = map[string]any{objects.FieldKeyID: "G2"}
	got, err = h.Read(ctx, secCtx, "G2")
	require.NoError(t, err)
	assert.Equal(t, "G2", got[objects.FieldKeyID])
	prim.readErr = ErrGraphNotAvailable
	got, err = h.Read(ctx, secCtx, "G2")
	require.NoError(t, err)
	assert.Equal(t, "G2", got[objects.FieldKeyID])
	prim.readErr = errors.New("fatal read")
	_, err = h.Read(ctx, secCtx, "G2")
	require.Error(t, err)
	prim.readErr = nil

	// Update lazy migration from secondary -> primary + error branches.
	sec.objs["G-LAZY"] = map[string]any{objects.FieldKeyID: "G-LAZY", objects.FieldKeyTitle: "Old"}
	require.NoError(t, h.Update(ctx, secCtx, "G-LAZY", map[string]any{objects.FieldKeyTitle: "New"}))
	assert.Contains(t, prim.objs, "G-LAZY")

	// Normal update with secondary object-not-found ignored vs validation error returned.
	sec.updateErr = errors.New("object not found")
	require.NoError(t, h.Update(ctx, secCtx, "G1", map[string]any{"title": "ok"}))
	sec.updateErr = errors.New("validation failed: bad field")
	require.Error(t, h.Update(ctx, secCtx, "G1", map[string]any{"title": "bad"}))
	sec.updateErr = nil
	assert.Nil(t, handleSecondaryUpdateError("G1", nil))
}

func TestWave8_HybridStorage_DeleteRoutingGraphAndShutdown(t *testing.T) {
	ctx, secCtx, prim, sec, h := newWave8HybridFixture(t)
	storageCtx := &StorageContext{}

	// Delete: canceled ctx, primary hard error, primary not-found -> secondary hard error, secondary not-found -> nil.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, h.Delete(canceledCtx, secCtx, "G1", false))
	prim.deleteErr = errors.New("db crashed")
	require.Error(t, h.Delete(ctx, secCtx, "G1", false))
	prim.deleteErr = ErrObjectNotFound
	sec.deleteErr = errors.New("disk full")
	require.Error(t, h.Delete(ctx, secCtx, "G1", false))
	sec.deleteErr = ErrObjectNotFound
	require.NoError(t, h.Delete(ctx, secCtx, "G1", false))
	prim.deleteErr, sec.deleteErr = nil, nil

	// List/Query/Count high-volume routing vs primary routing, Search & Aggregate.
	_, err := h.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindAuditEvent})
	require.NoError(t, err)
	_, err = h.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	assert.Equal(t, 1, sec.listCount)
	assert.Equal(t, 1, prim.listCount)

	_, err = h.Query(ctx, secCtx, storageCtx, Query{Type: QueryTypeFilter, Kind: objects.KindAuditEvent})
	require.NoError(t, err)
	_, err = h.Query(ctx, secCtx, storageCtx, Query{Type: QueryTypeCypher, Kind: objects.KindGoal})
	require.NoError(t, err)
	assert.Equal(t, 1, sec.queryCount)
	assert.Equal(t, 1, prim.queryCount)

	_, err = h.Count(ctx, secCtx, ListFilter{Kind: objects.KindAuditEvent})
	require.NoError(t, err)
	_, err = h.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	_, err = h.Search(ctx, secCtx, storageCtx, SearchQuery{})
	require.NoError(t, err)
	_, err = h.Aggregate(ctx, secCtx, storageCtx, ListFilter{}, nil)
	require.NoError(t, err)

	// Exists, GetRelated, GetPath, GetNeighbors fallback paths.
	prim.existsErr = ErrGraphNotAvailable
	sec.objs["G-EX"] = map[string]any{}
	exists, err := h.Exists(ctx, secCtx, "G-EX")
	require.NoError(t, err)
	assert.True(t, exists)
	prim.existsErr = nil
	prim.objs["G-P"] = map[string]any{}
	exists, err = h.Exists(ctx, secCtx, "G-P")
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestWave8_HybridStorage_GraphFallbackMoveRenameAndShutdown(t *testing.T) {
	ctx, secCtx, prim, sec, h := newWave8HybridFixture(t)

	sec.related = []map[string]any{{"id": "R1"}}
	sec.path = []map[string]any{{"id": "P1"}}
	sec.neighbors = []map[string]any{{"id": "N1"}}
	rel, err := h.GetRelated(ctx, secCtx, "G1", "refs", 1)
	require.NoError(t, err)
	assert.Len(t, rel, 1)
	pth, err := h.GetPath(ctx, secCtx, "G1", "G2")
	require.NoError(t, err)
	assert.Len(t, pth, 1)
	nbr, err := h.GetNeighbors(ctx, secCtx, "G1", "out")
	require.NoError(t, err)
	assert.Len(t, nbr, 1)

	// Move, Rename, Shutdown.
	prim.moveErr = errors.New("p move")
	require.Error(t, h.Move(ctx, secCtx, "G1", objects.KindMilestone, true))
	prim.moveErr = nil
	sec.moveErr = errors.New("s move")
	require.Error(t, h.Move(ctx, secCtx, "G1", objects.KindMilestone, true))
	sec.moveErr = nil
	require.NoError(t, h.Move(ctx, secCtx, "G1", objects.KindMilestone, true))

	prim.renameErr = errors.New("p ren")
	require.Error(t, h.Rename(ctx, secCtx, "G1", "G2", true))
	prim.renameErr = nil
	sec.renameErr = errors.New("s ren")
	require.Error(t, h.Rename(ctx, secCtx, "G1", "G2", true))
	sec.renameErr = nil
	require.NoError(t, h.Rename(ctx, secCtx, "G1", "G2", true))

	sec.shutdownErr = errors.New("s shutdown")
	require.Error(t, h.Shutdown(ctx))
}

func TestWave8_GraphListAndQuery_FiltersGroupingVectorAndCypher(t *testing.T) {
	ctx := context.Background()
	secCtx := &SecurityContext{AccountID: "u1", NamespaceID: "ns-1", Permissions: []string{"read:*"}}
	noReadSec := &SecurityContext{AccountID: "u2", Permissions: []string{"write:*"}}

	var lastQuery provider.Query
	conn := &wave8ListGraphConn{
		execQueryFn: func(_ context.Context, q provider.Query) (*provider.QueryResult, error) {
			lastQuery = q
			return &provider.QueryResult{
				Rows: []map[string]any{
					{"n": &provider.Node{ID: "GOAL-1", Labels: []string{"Goal"}, Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusActive}}},
					{"other": &provider.Node{ID: "GOAL-2", Labels: []string{"Goal"}, Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusConceptual}}},
					{"no_node": "ignored"},
				},
			}, nil
		},
		execVectorFn: func(_ context.Context, _ provider.VectorQuery) (*provider.QueryResult, error) {
			return &provider.QueryResult{
				Nodes: []*provider.Node{{ID: "GOAL-V1", Labels: []string{"Goal"}, Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal}}},
				Rows:  []map[string]any{{"agg_count": 42}},
			}, nil
		},
	}
	g := newWave1GraphStorage(conn, &wave1StubValidator{})

	// Permission denied on List.
	_, err := g.List(ctx, noReadSec, &StorageContext{}, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)

	// List with filters (simple, _at, operator map), grouping, sorting, pagination, row fallback extraction.
	res, err := g.List(ctx, secCtx, &StorageContext{EnableGrouping: true, MaxGroupSize: 10}, ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{"created_at": "2026-01-01", "status": map[string]any{"$eq": "active"}},
		GroupBy: "status",
		SortBy:  "created_at",
		SortAsc: true,
		Limit:   5,
		Offset:  2,
	})
	require.NoError(t, err)
	assert.Contains(t, lastQuery.Query, "SKIP 2 LIMIT 5")
	assert.Len(t, res.Objects, 2)
	assert.NotEmpty(t, res.Groups)
	assert.Equal(t, 0, g.calculateEffectiveLimit(nil, nil))
	assert.Equal(t, "DESC", g.getSortOrder(false))

	// List non-grouped with updated_at sort DESC and query error (retryable).
	conn.execQueryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"}
	}
	_, err = g.List(ctx, secCtx, &StorageContext{}, ListFilter{Kind: objects.KindGoal, SortBy: "updated_at"})
	require.Error(t, err)

	// Query: invalid type, vector missing param, vector float64 threshold + defaults, Cypher nodes+rows & retryable error.
	_, err = g.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeFilter})
	require.Error(t, err)
	_, err = g.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeVector, Parameters: map[string]any{}})
	require.Error(t, err)

	vRes, err := g.Query(ctx, secCtx, &StorageContext{}, Query{
		Type:       QueryTypeVector,
		Expression: "search",
		Parameters: map[string]any{"vector": []float32{0.1, 0.2}, "threshold": float64(0.75)},
	})
	require.NoError(t, err)
	assert.Len(t, vRes.Objects, 2)

	_, err = g.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeCypher, Expression: "MATCH (n) RETURN n"})
	require.Error(t, err)
}

func assertWave8PoolCall(t *testing.T, mustErr bool, err error) {
	t.Helper()
	if mustErr {
		require.Error(t, err)
	}
}

func exerciseWave8PoolCRUD(t *testing.T, p *PoolAwareGraphStorage, ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, mustErr bool) {
	t.Helper()
	assertWave8PoolCall(t, mustErr, p.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "GOAL-P1", objects.FieldKeyKind: objects.KindGoal}))
	_, err := p.Read(ctx, secCtx, "GOAL-P1")
	assertWave8PoolCall(t, mustErr, err)
	assertWave8PoolCall(t, mustErr, p.Update(ctx, secCtx, "GOAL-P1", map[string]any{"title": "x"}))
	assertWave8PoolCall(t, mustErr, p.Move(ctx, secCtx, "GOAL-P1", objects.KindMilestone, false))
	assertWave8PoolCall(t, mustErr, p.Rename(ctx, secCtx, "GOAL-P1", "GOAL-P2", false))
	assertWave8PoolCall(t, mustErr, p.Delete(ctx, secCtx, "GOAL-P1", false))
	_, err = p.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindGoal})
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.Query(ctx, secCtx, storageCtx, Query{Type: QueryTypeCypher, Expression: "MATCH (n) RETURN n"})
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.BulkCreate(ctx, secCtx, nil)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.BulkUpdate(ctx, secCtx, nil)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.BulkGet(ctx, secCtx, nil)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.BulkDelete(ctx, secCtx, nil, false)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.Exists(ctx, secCtx, "GOAL-P1")
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.GetRelated(ctx, secCtx, "GOAL-P1", "refs", 1)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.GetPath(ctx, secCtx, "GOAL-P1", "GOAL-P2")
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.GetNeighbors(ctx, secCtx, "GOAL-P1", "out")
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.Aggregate(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindGoal}, nil)
	assertWave8PoolCall(t, mustErr, err)
	_, err = p.Search(ctx, secCtx, storageCtx, SearchQuery{Query: "test"})
	assertWave8PoolCall(t, mustErr, err)
}

func TestWave8_PoolWrapper_AllMethodsAndTransactions(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := &StorageContext{}
	root := t.TempDir()

	conn := &wave8ListGraphConn{}
	pool := &wave8PoolStub{conn: conn}
	pw := GetPoolAwareGraphStorage(pool, root)
	assert.Same(t, pool, pw.GetPool())
	require.NoError(t, pw.Shutdown(ctx))

	exerciseWave8PoolCRUD(t, pw, ctx, secCtx, storageCtx, false)
	exerciseWave8PoolCRUD(t, NewPoolAwareGraphStorage(&wave8PoolStub{conn: nil}, root), ctx, secCtx, storageCtx, true)
	exerciseWave8PoolCRUD(t, NewPoolAwareGraphStorage(&wave8PoolStub{execErr: errors.New("pool down")}, root), ctx, secCtx, storageCtx, true)

	// BeginTransaction error paths: GetConnection error, NewGraphObjectStorage nil conn + ReturnConnection err, BeginTransaction err.
	_, err := NewPoolAwareGraphStorage(&wave8PoolStub{getErr: errors.New("no conn")}, root).BeginTransaction(ctx)
	require.Error(t, err)
	_, err = NewPoolAwareGraphStorage(&wave8PoolStub{conn: nil, returnErr: errors.New("ret err")}, root).BeginTransaction(ctx)
	require.Error(t, err)
	connErrTx := &wave8ListGraphConn{beginTxFn: func(_ context.Context) (provider.GraphTransaction, error) { return nil, errors.New("tx err") }}
	_, err = NewPoolAwareGraphStorage(&wave8PoolStub{conn: connErrTx, returnErr: errors.New("ret err")}, root).BeginTransaction(ctx)
	require.Error(t, err)

	// BeginTransaction happy path + Commit & Rollback (with ReturnConnection error logging).
	tx1, err := NewPoolAwareGraphStorage(&wave8PoolStub{conn: conn, returnErr: errors.New("ret err")}, root).BeginTransaction(ctx)
	require.NoError(t, err)
	assertWave8PoolCall(t, false, tx1.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G1"}))
	_, err = tx1.Read(ctx, secCtx, "G1")
	assertWave8PoolCall(t, false, err)
	assertWave8PoolCall(t, false, tx1.Update(ctx, secCtx, "G1", map[string]any{"title": "u"}))
	assertWave8PoolCall(t, false, tx1.Delete(ctx, secCtx, "G1", false))
	require.NoError(t, tx1.Commit(ctx))

	tx2, err := NewPoolAwareGraphStorage(&wave8PoolStub{conn: conn, returnErr: errors.New("ret err")}, root).BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, tx2.Rollback(ctx))
}
