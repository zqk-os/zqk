package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type p370g07GraphConn struct {
	*mockGraphConnectionForSearch
	poolFn   func(context.Context) (provider.ConnectionPool, error)
	createFn func(context.Context, provider.Node) error
	updateFn func(context.Context, string, provider.NodeUpdates) error
}

func (c *p370g07GraphConn) GetPool(ctx context.Context) (provider.ConnectionPool, error) {
	if c.poolFn != nil {
		return c.poolFn(ctx)
	}
	return &p370g07Pool{conn: c}, nil
}

func (c *p370g07GraphConn) CreateNode(ctx context.Context, node provider.Node) error {
	if c.createFn != nil {
		return c.createFn(ctx, node)
	}
	return nil
}

func (c *p370g07GraphConn) UpdateNode(ctx context.Context, id string, updates provider.NodeUpdates) error {
	if c.updateFn != nil {
		return c.updateFn(ctx, id, updates)
	}
	return nil
}

type p370g07Pool struct {
	provider.ConnectionPool
	conn      provider.GraphConnection
	getErr    error
	closedErr error
}

func (p *p370g07Pool) GetConnection(_ context.Context) (provider.GraphConnection, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.conn, nil
}

func (p *p370g07Pool) ReturnConnection(_ provider.GraphConnection) error { return nil }
func (p *p370g07Pool) Close() error                                      { return p.closedErr }
func (p *p370g07Pool) HealthCheck(_ context.Context) error               { return nil }
func (p *p370g07Pool) Stats() provider.PoolStats                         { return provider.PoolStats{} }

type p370g07BulkProvider struct {
	*mockProvider
	bulkUpdateRes *BulkResult
	bulkUpdateErr error
	bulkDeleteRes *BulkResult
	bulkDeleteErr error
	bulkGetRes    *BulkResult
	bulkGetErr    error
	beginTxErr    error
}

func (m *p370g07BulkProvider) BulkUpdate(_ context.Context, _ *pkgctx.SecurityContext, _ []BulkUpdateItem) (*BulkResult, error) {
	if m.bulkUpdateErr != nil {
		return nil, m.bulkUpdateErr
	}
	if m.bulkUpdateRes != nil {
		return m.bulkUpdateRes, nil
	}
	return &BulkResult{SuccessCount: 1}, nil
}

func (m *p370g07BulkProvider) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*BulkResult, error) {
	if m.bulkDeleteErr != nil {
		return nil, m.bulkDeleteErr
	}
	if m.bulkDeleteRes != nil {
		return m.bulkDeleteRes, nil
	}
	return &BulkResult{SuccessCount: 1}, nil
}

func (m *p370g07BulkProvider) BulkGet(_ context.Context, _ *pkgctx.SecurityContext, _ []string) (*BulkResult, error) {
	return m.bulkGetRes, m.bulkGetErr
}

func (m *p370g07BulkProvider) BeginTransaction(ctx context.Context) (ObjectTransaction, error) {
	if m.beginTxErr != nil {
		return nil, m.beginTxErr
	}
	return m.mockProvider.BeginTransaction(ctx)
}

type p370g07Tx struct {
	*mockTransaction
	rollbackErr error
}

func (t *p370g07Tx) Rollback(_ context.Context) error {
	return t.rollbackErr
}

func newP370G07FileStorage(t *testing.T) (*FileObjectStorage, string) {
	t.Helper()
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		if tdErr := RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)); tdErr != nil {
			t.Logf("teardown: %v", tdErr)
		}
	})
	return fos, tmpDir
}

// --- 1. object_storage_graph_search.go ---

func TestPlan370Group07_GraphSearch_CanceledAndErrors(t *testing.T) {
	conn := newMockGraphConnectionForSearch()
	gs, err := NewGraphObjectStorage(conn, "")
	require.NoError(t, err)
	secCtx := pkgctx.NewSystemSecurityContext()
	sCtx := pkgctx.GetStorageContext()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = gs.Search(canceledCtx, secCtx, sCtx, SearchQuery{Query: "alpha"})
	require.Error(t, err)

	_, err = gs.Search(context.Background(), nil, sCtx, SearchQuery{Query: "alpha", Kinds: []string{"goal"}})
	require.Error(t, err)

	conn.queryHandler = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"}
	}
	_, err = gs.Search(context.Background(), secCtx, sCtx, SearchQuery{Query: "alpha", Kinds: []string{"goal"}})
	require.Error(t, err)
}

func TestPlan370Group07_GraphSearch_MultiKindHighlightsAndScores(t *testing.T) {
	conn := newMockGraphConnectionForSearch()
	node1 := &provider.Node{
		ID: "BLI-1",
		Properties: map[string]any{
			objects.FieldKeyID:          "BLI-1",
			objects.FieldKeyKind:        "backlog_item",
			objects.FieldKeyTitle:       "Alpha search title",
			objects.FieldKeyDescription: "Alpha description",
			objects.FieldKeyBody:        "Alpha body text",
		},
	}
	conn.queryHandler = func(_ context.Context, q provider.Query) (*provider.QueryResult, error) {
		assert.Contains(t, q.Query, ":BacklogItem:Goal")
		assert.Contains(t, q.Query, "n.custom")
		assert.NotContains(t, q.Query, "LIMIT")
		return &provider.QueryResult{
			Nodes: []*provider.Node{node1, nil},
			Rows:  []map[string]any{{"n": node1, objects.FieldKeyScore: 0.92}},
		}, nil
	}
	gs, err := NewGraphObjectStorage(conn, "")
	require.NoError(t, err)
	res, err := gs.Search(context.Background(), pkgctx.NewSystemSecurityContext(), pkgctx.GetStorageContext(), SearchQuery{
		Query:     "alpha",
		Kinds:     []string{"backlog_item", "goal"},
		Fields:    []string{"custom"},
		Highlight: true,
	})
	require.NoError(t, err)
	require.Len(t, res.Objects, 1)
	assert.InDelta(t, 0.92, res.Objects[0].Score, 0.001)
	assert.NotEmpty(t, res.Objects[0].Highlights)
}

// --- 2. object_storage_graph_snapshot.go ---

func TestPlan370Group07_GraphSnapshot_ExportAndErrors(t *testing.T) {
	conn := &p370g07GraphConn{mockGraphConnectionForSearch: newMockGraphConnectionForSearch()}
	gs, err := NewGraphObjectStorage(conn, t.TempDir())
	require.NoError(t, err)
	secCtx := pkgctx.NewSystemSecurityContext()

	conn.queryHandler = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, errors.New("query boom")
	}
	require.Error(t, gs.ExportSnapshot(context.Background(), secCtx, filepath.Join(t.TempDir(), "s.gz")))

	conn.queryHandler = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return &provider.QueryResult{}, nil
	}
	require.Error(t, gs.ExportSnapshot(context.Background(), secCtx, filepath.Join(t.TempDir(), "empty.gz")))

	snapOK := filepath.Join(t.TempDir(), "ok.gz")
	conn.queryHandler = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return &provider.QueryResult{Nodes: []*provider.Node{{
			ID: "GOAL-1",
			Properties: map[string]any{
				objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "T",
			},
		}}}, nil
	}
	require.NoError(t, gs.ExportSnapshot(context.Background(), secCtx, snapOK))
	require.NoError(t, gs.ImportSnapshot(context.Background(), secCtx, snapOK))

	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(regFile, []byte("x"), paths.FilePerm600))
	require.Error(t, gs.ExportSnapshot(context.Background(), secCtx, filepath.Join(regFile, "s.gz")))
}

func TestPlan370Group07_GraphSnapshot_ImportFallbacksAndErrors(t *testing.T) {
	tmpDir := t.TempDir()
	conn := &p370g07GraphConn{mockGraphConnectionForSearch: newMockGraphConnectionForSearch()}
	gs, err := NewGraphObjectStorage(conn, tmpDir)
	require.NoError(t, err)
	secCtx := pkgctx.NewSystemSecurityContext()

	require.Error(t, gs.ImportSnapshot(context.Background(), secCtx, filepath.Join(tmpDir, "missing.gz")))

	snapPath := filepath.Join(tmpDir, "snap.gz")
	cs, err := CreateCompressedSnapshot([]map[string]any{
		{objects.FieldKeyID: "GOAL-S1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "S1"},
		{objects.FieldKeyID: "NO-KIND"},
		{objects.FieldKeyKind: "goal"},
	}, time.Now(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)))
	require.NoError(t, err)
	require.NoError(t, WriteCompressedSnapshot(cs, snapPath))

	conn.poolFn = func(_ context.Context) (provider.ConnectionPool, error) {
		return &p370g07Pool{getErr: errors.New("conn fail")}, nil
	}
	require.Error(t, gs.ImportSnapshot(context.Background(), secCtx, snapPath))

	conn.poolFn = func(_ context.Context) (provider.ConnectionPool, error) {
		return &p370g07Pool{conn: conn}, nil
	}
	conn.createFn = func(_ context.Context, _ provider.Node) error { return errors.New("exists") }
	conn.updateFn = func(_ context.Context, _ string, _ provider.NodeUpdates) error {
		return &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "retryable"}
	}
	err = gs.ImportSnapshot(context.Background(), secCtx, snapPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to import node GOAL-S1")
}

func TestPlan370Group07_GraphSnapshot_ImportPoolFallbackBulkCreate(t *testing.T) {
	tmpDir := t.TempDir()
	conn := &p370g07GraphConn{mockGraphConnectionForSearch: newMockGraphConnectionForSearch()}
	conn.poolFn = func(_ context.Context) (provider.ConnectionPool, error) {
		return nil, errors.New("no pool")
	}
	gs, err := NewGraphObjectStorage(conn, tmpDir)
	require.NoError(t, err)

	snapPath := filepath.Join(tmpDir, "snap-bulk.gz")
	cs, err := CreateCompressedSnapshot([]map[string]any{
		{objects.FieldKeyID: "GOAL-B1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "B1"},
	}, time.Now(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)))
	require.NoError(t, err)
	require.NoError(t, WriteCompressedSnapshot(cs, snapPath))

	require.NoError(t, gs.ImportSnapshot(context.Background(), pkgctx.NewSystemSecurityContext(), snapPath))
}

// --- 3. object_storage_hybrid_bulk.go ---

func TestPlan370Group07_HybridBulk_CreateUpdateGetDelete(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	p := &p370g07BulkProvider{mockProvider: &mockProvider{bulkResult: &BulkResult{SuccessCount: 1}}}
	s := &p370g07BulkProvider{mockProvider: &mockProvider{bulkResult: &BulkResult{SuccessCount: 1}}}
	h := NewHybridObjectStorage(p, s)

	res, err := h.BulkCreate(ctx, secCtx, []map[string]any{{objects.FieldKeyID: "BLI-1"}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.SuccessCount)

	s.failWrite = true
	s.writeErr = errors.New("sec create fail")
	_, err = h.BulkCreate(ctx, secCtx, []map[string]any{{objects.FieldKeyID: "BLI-1"}})
	require.Error(t, err)
	s.failWrite = false

	_, err = h.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "BLI-1"}})
	require.NoError(t, err)
	s.bulkUpdateErr = errors.New("sec update fail")
	_, err = h.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "BLI-1"}})
	require.Error(t, err)
	s.bulkUpdateErr = nil

	p.bulkGetRes = &BulkResult{SuccessCount: 2}
	got, err := h.BulkGet(ctx, secCtx, []string{"BLI-1", "BLI-2"})
	require.NoError(t, err)
	assert.Equal(t, 2, got.SuccessCount)

	p.bulkDeleteRes = &BulkResult{SuccessCount: 1, Results: []map[string]any{{objects.FieldKeyID: "BLI-1"}}}
	_, err = h.BulkDelete(ctx, secCtx, []string{"BLI-1"}, true)
	require.NoError(t, err)

	p.bulkDeleteRes = &BulkResult{SuccessCount: 1}
	s.bulkDeleteErr = errors.New("sec del fail")
	_, err = h.BulkDelete(ctx, secCtx, []string{"BLI-1"}, false)
	require.Error(t, err)
}

func TestPlan370Group07_HybridBulk_PrimaryErrors(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	p := &p370g07BulkProvider{mockProvider: &mockProvider{failWrite: true, writeErr: errors.New("pri fail")}}
	s := &p370g07BulkProvider{mockProvider: &mockProvider{}}
	h := NewHybridObjectStorage(p, s)

	_, err := h.BulkCreate(ctx, secCtx, []map[string]any{{objects.FieldKeyID: "BLI-1"}})
	require.Error(t, err)

	p.bulkUpdateErr = errors.New("pri upd fail")
	_, err = h.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "BLI-1"}})
	require.Error(t, err)

	p.bulkDeleteErr = errors.New("pri del fail")
	_, err = h.BulkDelete(ctx, secCtx, []string{"BLI-1"}, false)
	require.Error(t, err)
}

// --- 4. object_storage_hybrid_tx.go ---

func TestPlan370Group07_HybridTx_BeginAndLifecycleErrors(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	p := &p370g07BulkProvider{mockProvider: &mockProvider{}, beginTxErr: errors.New("pri tx")}
	s := &p370g07BulkProvider{mockProvider: &mockProvider{}}
	h := NewHybridObjectStorage(p, s)

	_, err := h.BeginTransaction(ctx)
	require.Error(t, err)

	p.beginTxErr = nil
	p.tx = &mockTransaction{failCreate: true, createErr: errors.New("c fail"), failCommit: true}
	s.beginTxErr = errors.New("sec tx")
	_, err = h.BeginTransaction(ctx)
	require.Error(t, err)

	p.tx = &mockTransaction{}
	s.beginTxErr = nil
	p.tx = &mockTransaction{}
	okTx, err := h.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, okTx.Create(ctx, secCtx, map[string]any{"id": "OK-1"}))
	require.NoError(t, okTx.Commit(ctx))

	ptx := &p370g07Tx{mockTransaction: &mockTransaction{failCommit: true}, rollbackErr: errors.New("rb1")}
	stx := &p370g07Tx{mockTransaction: &mockTransaction{failCommit: true}}
	htx := &HybridObjectTransaction{primaryTx: ptx, secondaryTx: stx}
	require.Error(t, htx.Commit(ctx))
	ptx.failCommit = false
	require.Error(t, htx.Commit(ctx))
	require.Error(t, htx.Rollback(ctx))
	ptx.rollbackErr = nil
	require.NoError(t, htx.Rollback(ctx))
	assert.Error(t, (&HybridObjectTransaction{
		primaryTx:   &mockTransaction{failCreate: true, createErr: errors.New("c")},
		secondaryTx: &mockTransaction{},
	}).Create(ctx, secCtx, map[string]any{"id": "1"}))
}

func TestPlan370Group07_HybridTx_ReadAndPrimaryUpdateBranches(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	ptx := &mockTransaction{failRead: true, readErr: ErrObjectNotFound}
	stx := &mockTransaction{readObj: map[string]any{objects.FieldKeyID: "OBJ-1"}}
	htx := &HybridObjectTransaction{primaryTx: ptx, secondaryTx: stx}

	obj, err := htx.Read(ctx, secCtx, "OBJ-1")
	require.NoError(t, err)
	assert.Equal(t, "OBJ-1", obj[objects.FieldKeyID])

	ptx.readErr = errors.New("fatal read")
	_, err = htx.Read(ctx, secCtx, "OBJ-1")
	require.Error(t, err)

	ptx.readErr = ErrObjectNotFound
	require.NoError(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "new"}))

	ptx.failRead = false
	readOK, err := htx.Read(ctx, secCtx, "OBJ-1")
	require.NoError(t, err)
	assert.Equal(t, "OBJ-1", readOK[objects.FieldKeyID])
	require.NoError(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "ok"}))
	ptx.failUpdate = true
	ptx.updateErr = errors.New("pri upd")
	require.Error(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "fail"}))
	ptx.failUpdate = false
	stx.failUpdate = true
	stx.updateErr = errors.New("validation failed: pri-exists")
	require.Error(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "fail2"}))
}

func TestPlan370Group07_HybridTx_MigrationAndDeleteBranches(t *testing.T) {
	ctx := context.Background()
	ptx := &mockTransaction{failRead: true, readErr: ErrObjectNotFound}
	secCtx := pkgctx.NewSystemSecurityContext()
	stx := &mockTransaction{readObj: map[string]any{objects.FieldKeyID: "OBJ-1"}}
	htx := &HybridObjectTransaction{primaryTx: ptx, secondaryTx: stx}

	ptx.failCreate = true
	ptx.createErr = errors.New("mig fail")
	require.Error(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "new"}))

	ptx.failCreate = false
	stx.failUpdate = true
	stx.updateErr = errors.New("validation failed: bad")
	require.Error(t, htx.Update(ctx, secCtx, "OBJ-1", map[string]any{"title": "new"}))

	ptx.failDelete = true
	ptx.deleteErr = errors.New("pri del")
	require.Error(t, htx.Delete(ctx, secCtx, "OBJ-1", false))
	ptx.failDelete = false
	stx.deleteErr = errors.New("object not found")
	stx.failDelete = true
	require.NoError(t, htx.Delete(ctx, secCtx, "OBJ-1", false))
	stx.deleteErr = errors.New("sec del boom")
	require.Error(t, htx.Delete(ctx, secCtx, "OBJ-1", false))
}

// --- 5. object_storage_stream_backed_ops.go ---

func TestPlan370Group07_StreamBacked_HelpersAndEdgeCases(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "1")
	fos, tmpDir := newP370G07FileStorage(t)

	secCtx := pkgctx.NewSystemSecurityContext()
	res := fos.ensureStreamBackedResult(nil, objects.KindKeystoreEntry, secCtx)
	assert.Equal(t, objects.KindKeystoreEntry, res[objects.FieldKeyKind])

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := fos.existsStreamBacked(canceledCtx, "CMD-1", "command_metric")
	require.Error(t, err)

	ok, err := fos.existsStreamBacked(context.Background(), "MISSING-ID", "command_metric")
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = fos.readStreamBacked("MISSING-ID", "command_metric", secCtx)
	require.ErrorIs(t, err, ErrObjectNotFound)

	regFile := filepath.Join(tmpDir, "regular-file")
	require.NoError(t, fileutil.WriteFile(regFile, []byte("x"), paths.FilePerm600))
	_, err = fileExistsOnDisk(filepath.Join(regFile, "child"), "stat err")
	require.Error(t, err)
}

func TestPlan370Group07_StreamBacked_SegmentAndCorruptCurrent(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "1")
	fos, tmpDir := newP370G07FileStorage(t)

	segPath, offset, err := AppendToStream(tmpDir, "command_metric", "CMD-SEG-1", map[string]any{
		objects.FieldKeyID:    "CMD-SEG-1",
		objects.FieldKeyKind:  "command_metric",
		objects.FieldKeyTitle: "Seg",
	}, time.Now())
	require.NoError(t, err)
	require.NoError(t, AppendStreamLocationToRegistry(tmpDir, "command_metric", "CMD-SEG-1", FormatStreamLocation(segPath, offset)))

	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := fos.readStreamBacked("CMD-SEG-1", "command_metric", secCtx)
	require.NoError(t, err)
	assert.Equal(t, "Seg", obj[objects.FieldKeyTitle])

	exists, err := fos.existsStreamBacked(context.Background(), "CMD-SEG-1", "command_metric")
	require.NoError(t, err)
	assert.True(t, exists)

	require.NoError(t, WriteStreamBackedCurrentState(tmpDir, "command_metric", "CMD-CUR-1", []byte("id: CMD-CUR-1\ntitle: Cur\n")))
	curObj, err := fos.readStreamBacked("CMD-CUR-1", "command_metric", secCtx)
	require.NoError(t, err)
	assert.Equal(t, "Cur", curObj[objects.FieldKeyTitle])

	require.NoError(t, AppendStreamLocationToRegistry(tmpDir, "command_metric", "CMD-NOSEG", FormatStreamLocation(filepath.Join(tmpDir, "no-seg.log"), 0)))
	_, err = fos.readStreamBacked("CMD-NOSEG", "command_metric", secCtx)
	require.ErrorIs(t, err, ErrObjectNotFound)
	require.NoError(t, AppendStreamLocationToRegistry(tmpDir, "command_metric", "CMD-BADOFF", FormatStreamLocation(segPath, 999999)))
	_, err = fos.readStreamBacked("CMD-BADOFF", "command_metric", secCtx)
	require.Error(t, err)

	okDisk, err := fileExistsOnDisk(segPath, "stat")
	require.NoError(t, err)
	assert.True(t, okDisk)

	require.NoError(t, WriteStreamBackedCurrentState(tmpDir, "command_metric", "CMD-BAD", []byte(":\n  - [unclosed")))
	_, err = fos.readStreamBacked("CMD-BAD", "command_metric", secCtx)
	require.Error(t, err)

	err = fos.updateStreamBacked(context.Background(), "CMD-SEG-1", "command_metric", true, "CMD-SEG-2", obj, map[string]any{"title": "New"}, obj, secCtx)
	require.NoError(t, err)
}

// --- 6. object_update_map_merge.go ---

func TestPlan370Group07_MapMerge_TableDriven(t *testing.T) {
	cases := []struct {
		name     string
		existing map[string]any
		updates  map[string]any
		check    func(*testing.T, map[string]any)
	}{
		{name: "nil existing", existing: nil, updates: map[string]any{"a": 1}},
		{name: "empty updates", existing: map[string]any{"a": 1}, updates: nil, check: func(t *testing.T, m map[string]any) {
			assert.Equal(t, 1, m["a"])
		}},
		{name: "unset key", existing: map[string]any{"k": 1}, updates: map[string]any{"k": FieldUnset}, check: func(t *testing.T, m map[string]any) {
			_, ok := m["k"]
			assert.False(t, ok)
		}},
		{name: "non-string key in map[any]any", existing: map[string]any{"m": "scalar"}, updates: map[string]any{"m": map[any]any{1: "bad"}}, check: func(t *testing.T, m map[string]any) {
			assert.IsType(t, map[any]any{}, m["m"])
		}},
		{name: "replace scalar with map copy", existing: map[string]any{"m": "scalar"}, updates: map[string]any{"m": map[string]any{"k": "v"}}, check: func(t *testing.T, m map[string]any) {
			assert.Equal(t, map[string]any{"k": "v"}, m["m"])
		}},
		{name: "merge existing map with map[any]any", existing: map[string]any{"m": map[string]any{"a": 1}}, updates: map[string]any{"m": map[any]any{"b": 2}}, check: func(t *testing.T, m map[string]any) {
			assert.Equal(t, map[string]any{"a": 1, "b": 2}, m["m"])
		}},
		{name: "nil patch ignored as scalar", existing: map[string]any{"m": map[string]any{"a": 1}}, updates: map[string]any{"m": nil}, check: func(t *testing.T, m map[string]any) {
			assert.Nil(t, m["m"])
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			applyFieldUpdates(tc.existing, tc.updates)
			if tc.check != nil {
				tc.check(t, tc.existing)
			}
		})
	}
}

// --- 7. object_write_behind_apply.go ---

func TestPlan370Group07_WriteBehindApply_SwitchAndDrain(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	fos, tmpDir := newP370G07FileStorage(t)

	buf := NewObjectWriteBuffer()
	wal, err := NewObjectWAL(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("wal close: %v", closeErr)
		}
	})
	w := NewObjectWriteBehindWorker(buf, wal, tmpDir, fos)

	assert.False(t, isRetryableWriteBehindApplyDrop(nil))
	assert.False(t, isRetryableWriteBehindApplyDrop(errors.New("other")))
	assert.True(t, isRetryableWriteBehindApplyDrop(errors.New(ConstStreamSaveQueueIsFull)))

	require.NoError(t, w.apply(ctx, &PendingOp{Op: "unknown"}, secCtx))
	require.Error(t, w.apply(ctx, &PendingOp{Op: "create", ID: "G-1", Kind: "goal", Data: []byte(":bad")}, secCtx))
	require.Error(t, w.apply(ctx, &PendingOp{Op: "update", ID: "G-1", Kind: "goal", Data: []byte(":bad")}, secCtx))
	require.NoError(t, w.apply(ctx, &PendingOp{Op: "delete", ID: "G-1", Kind: "goal"}, secCtx))

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	w.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		return errors.New("hard error")
	}
	buf.Enqueue("create", objects.KindGoal, "G-DRAIN-1", 1, nil)
	w.drain(ctx, secCtx, logger)
	assert.Equal(t, 1, buf.Len())

	attempts := 0
	w.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		attempts++
		if attempts == 1 {
			return errors.New(ConstStreamSaveQueueIsFull)
		}
		return nil
	}
	w.drain(ctx, secCtx, logger)
	assert.Equal(t, 0, buf.Len())
	assert.Equal(t, 2, attempts)
}

// --- 8. operation_executor_cache.go ---

func TestPlan370Group07_CacheManager_ConsistencyAndCleanup(t *testing.T) {
	ctx := context.Background()
	cm := NewCacheManager(ctx, &TestStorage{objects: make(map[string]map[string]any)})

	var nilCM *CacheManager
	tr0, co0, fa0 := nilCM.GetCacheManagerStats()
	assert.Equal(t, int64(0), tr0+co0+fa0)

	cm.pendingInvalidations["inv-stale"] = &PendingInvalidation{
		ID:        "inv-stale",
		Status:    cacheInvalidationStatusPending,
		StartedAt: time.Now().Add(-1 * time.Minute),
	}
	status := cm.GetConsistencyStatus()
	assert.False(t, status.IsConsistent)
	assert.NotEmpty(t, status.Warnings)

	oldTime := time.Now().Add(-2 * time.Hour)
	for i := range 105 {
		id := strings.Join([]string{"inv-old", string(rune('a' + i%26)), string(rune('0' + i/26))}, "-")
		cm.pendingInvalidations[id] = &PendingInvalidation{
			ID:          id,
			Status:      cacheInvalidationStatusCompleted,
			CompletedAt: &oldTime,
		}
	}
	cm.cleanupOldInvalidations()
	assert.LessOrEqual(t, len(cm.pendingInvalidations), 5)

	cm.executeInvalidation(ctx, &PendingInvalidation{ID: "inv-ok", ObjectIDs: []string{"BLI-1"}, Reason: "test"})
	tr1, co1, fa1 := cm.GetCacheManagerStats()
	assert.Equal(t, int64(0), tr1)
	assert.Equal(t, int64(1), co1)
	assert.Equal(t, int64(0), fa1)

	invID := cm.InvalidateAsync(ctx, []string{"BLI-3"}, "async-test")
	assert.NotEmpty(t, invID)
	require.Eventually(t, func() bool {
		tr2, co2, fa2 := cm.GetCacheManagerStats()
		return tr2 >= 1 && co2 >= 2 && fa2 == 0
	}, 2*time.Second, 5*time.Millisecond)

	assert.True(t, isRetryableErrorEnhanced(ErrVersionConflict))
	assert.False(t, isRetryableErrorEnhanced(ErrGraphNotAvailable))
	assert.False(t, isRetryableErrorEnhanced(errors.New("permanent")))
}
