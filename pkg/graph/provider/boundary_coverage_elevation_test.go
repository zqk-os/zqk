package provider

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingRecorder struct {
	enabled bool
	err     error
	calls   int
}

func (r *failingRecorder) IsEnabled() bool { return r.enabled }

func (r *failingRecorder) Record(string, observability.Builder) error {
	r.calls++
	return r.err
}

type failingClosePool struct {
	ConnectionPool
	getErr   error
	closeErr error
}

func (p *failingClosePool) GetConnection(context.Context) (GraphConnection, error) {
	return nil, p.getErr
}

func (p *failingClosePool) Close() error {
	return p.closeErr
}

type failingTx struct {
	GraphTransaction
	rollbackErr error
}

func (t *failingTx) Rollback(context.Context) error {
	return t.rollbackErr
}

type failingPoolConn struct {
	*MockConnection
	closeErr error
}

func (c *failingPoolConn) CloseInternal() error {
	return c.closeErr
}

func TestMetricsCollector_DisabledAndAsyncConfigBranches(t *testing.T) {
	disabled := NewMetricsCollectorWithConfig(&MetricsConfig{
		Enabled:        false,
		AsyncRecording: false,
		SampleRate:     1.0,
	})
	disabled.recordAsync(func() { t.Error("disabled collector must not execute recordAsync") })
	disabled.RecordOperation("op", time.Millisecond, nil)
	disabled.RecordRetry("op", 1, nil)
	disabled.RecordConnectionAcquired(time.Millisecond)
	disabled.RecordConnectionReleased()
	disabled.RecordConnectionError(errors.New("conn err"))
	disabled.RecordTransactionStarted()
	disabled.RecordTransactionCommitted(time.Millisecond)
	disabled.RecordTransactionRolledBack(time.Millisecond, "abort")
	disabled.RecordTransactionError(errors.New("tx err"))
	disabled.RecordPoolWait(time.Millisecond)
	disabled.RecordPoolSizeChange(1, 1, 2)
	disabled.RecordQuery("q", time.Millisecond, 1, nil)
	disabled.RecordBatch(1, time.Millisecond, 1, false, nil)
	disabled.RecordHealthCheck(time.Millisecond, true)
	snap := disabled.GetMetrics()
	assert.Equal(t, int64(0), snap.TotalOperations)

	// Transition sync -> async with BufferSize <= 0 and exercise async worker + Stop drain.
	asyncCollector := NewMetricsCollectorWithConfig(&MetricsConfig{
		Enabled:        true,
		AsyncRecording: false,
		SampleRate:     1.0,
	})
	asyncCollector.UpdateConfig(&MetricsConfig{
		Enabled:        true,
		AsyncRecording: true,
		BufferSize:     0,
		SampleRate:     1.0,
	})
	done := make(chan struct{})
	asyncCollector.recordAsync(func() { close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async recorder goroutine")
	}
	asyncCollector.Stop()
}

func TestMetricsCollector_OperationRetryTxQueryAndEncodeBoundaries(t *testing.T) {
	c := NewMetricsCollectorWithConfig(&MetricsConfig{
		Enabled:        true,
		AsyncRecording: false,
		SampleRate:     1.0,
	})
	// Cover both min-update and max-update branches in RecordOperation.
	c.RecordOperation("op", 10*time.Millisecond, nil)
	c.RecordOperation("op", 2*time.Millisecond, nil)
	c.RecordOperation("op", 25*time.Millisecond, errors.New("boom"))
	// Cover successful retry branch.
	c.RecordRetry("op", 2, nil)
	// Cover rollback decrementing open transactions.
	c.RecordTransactionStarted()
	c.RecordTransactionRolledBack(3*time.Millisecond, "conflict")
	// Cover query error branch.
	c.RecordQuery("q1", 4*time.Millisecond, 0, errors.New("query failed"))

	snap := c.GetMetrics()
	require.Contains(t, snap.Operations, "op")
	assert.Equal(t, 2*time.Millisecond, snap.Operations["op"].MinDuration)
	assert.Equal(t, 25*time.Millisecond, snap.Operations["op"].MaxDuration)
	assert.Equal(t, int64(1), snap.Retries["op"].SuccessfulRetries)
	assert.Equal(t, int64(1), snap.Queries["q1"].FailureCount)

	// Encode snapshot with non-empty Retries map.
	encoded, err := EncodeMetricsSnapshotForPersistence(snap)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"op"`)

	// NaN float forces json.Marshal error branch in EncodeMetricsSnapshotForPersistence.
	badSnap := snap
	badSnap.Pool.UtilizationRate = math.NaN()
	_, err = EncodeMetricsSnapshotForPersistence(badSnap)
	require.Error(t, err)
}

func TestRetry_NegativeParamsOverflowAndCanceledContext(t *testing.T) {
	d, maxD, b := normalizeRetryParams(&RetryConfig{
		InitialDelay:  -5 * time.Millisecond,
		MaxDelay:      -10 * time.Millisecond,
		BackoffFactor: math.NaN(),
	})
	assert.Equal(t, time.Duration(0), d)
	assert.Equal(t, time.Duration(0), maxD)
	assert.Equal(t, 1.0, b)

	// Overflow branch with maxDelay > 0 and maxDelay == 0.
	assert.Equal(t, 5*time.Second, nextRetryDelay(time.Duration(math.MaxInt64/2), 5*time.Second, 10.0))
	assert.Equal(t, time.Duration(math.MaxInt64), nextRetryDelay(time.Duration(math.MaxInt64/2), 0, 10.0))

	// waitForRetryDelay with already-canceled context.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	waitErr := waitForRetryDelay(canceledCtx, time.Hour)
	require.Error(t, waitErr)
	var ge *GraphError
	require.ErrorAs(t, waitErr, &ge)
	assert.Equal(t, ErrorCodeDeadlineExceeded, ge.Code)

	// Non-GraphError returned while context gets canceled inside fn.
	ctx1, cancel1 := context.WithCancel(context.Background())
	err := Retry(ctx1, &RetryConfig{MaxAttempts: 2, InitialDelay: time.Millisecond, BackoffFactor: 1.0}, func() error {
		cancel1()
		return errors.New("raw error after cancel")
	})
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, ErrorCodeDeadlineExceeded, ge.Code)

	// Retryable GraphError followed by context cancellation before retry wait.
	ctx2, cancel2 := context.WithCancel(context.Background())
	err = Retry(ctx2, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Hour, BackoffFactor: 1.0}, func() error {
		cancel2()
		return &GraphError{Code: ErrorCodeTimeout, Message: "transient"}
	})
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, ErrorCodeDeadlineExceeded, ge.Code)
}

func TestBasePool_RecorderRollbackCloseAndConnectViaPoolErrors(t *testing.T) {
	// ConnectViaPool joins GetConnection and Close errors.
	_, _, err := ConnectViaPool(context.Background(), ConnectionConfig{}, func(context.Context, ConnectionConfig) (ConnectionPool, error) {
		return &failingClosePool{
			getErr:   errors.New("get failed"),
			closeErr: errors.New("close failed"),
		}, nil
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get failed")
	assert.Contains(t, err.Error(), "close failed")

	// BasePool with custom failing recorder, failing tx rollback, and failing CloseInternal.
	pool := NewBasePool(&ConnectionConfig{MaxConns: 1}, 1)
	rec := &failingRecorder{enabled: true, err: errors.New("record failed")}
	pool.recorder = rec

	store := NewMockStore()
	conn1 := &failingPoolConn{MockConnection: &MockConnection{store: store}, closeErr: errors.New("close1")}
	conn1.SetOpenTransaction(&failingTx{rollbackErr: errors.New("rollback failed")})
	rollbackOpenTransaction(conn1)

	// PrePopulate more than capacity triggers overflow CloseInternal error logging.
	require.NoError(t, pool.PrePopulate(context.Background(), func() (ConnectionWrapper, error) {
		return &failingPoolConn{MockConnection: &MockConnection{store: store}, closeErr: errors.New("overflow close")}, nil
	}, 1))
	// Fill pool, then Execute with another failing connection that cannot be returned because pool is full.
	connExtra := &failingPoolConn{MockConnection: &MockConnection{store: store}, closeErr: errors.New("return close err")}
	require.NoError(t, pool.Execute(context.Background(), func() (ConnectionWrapper, error) {
		return connExtra, nil
	}, func(GraphConnection) error {
		// Re-fill channel while conn is checked out so deferred ReturnConnection hits default -> CloseInternal error.
		pool.connections <- &failingPoolConn{MockConnection: &MockConnection{store: store}, closeErr: errors.New("idle close err")}
		return nil
	}))
	// Also test ReturnConnection recording metrics via custom recorder.
	cOut, getErr := pool.GetConnection(context.Background(), nil)
	require.NoError(t, getErr)
	require.NoError(t, pool.ReturnConnection(cOut))
	assert.Greater(t, rec.calls, 0)

	// PrePopulate overflow path on full pool.
	pool.maxSize = 2
	require.NoError(t, pool.PrePopulate(context.Background(), func() (ConnectionWrapper, error) {
		return &failingPoolConn{MockConnection: &MockConnection{store: store}, closeErr: errors.New("prepop overflow")}, nil
	}, 2))
	// Close pool with idle failing connections.
	require.NoError(t, pool.Close())
}

func TestMockProvider_TxDelegationFiltersBatchLocksAndPersistErrors(t *testing.T) {
	ctx := context.Background()
	store := NewMockStore()
	conn := &MockConnection{store: store}

	// Populate nodes & edges for ListNodes/ListEdges/MergeLock/ExecuteBatch coverage.
	require.NoError(t, conn.CreateNode(ctx, Node{ID: "n1", Labels: []string{"A", "B"}, Properties: map[string]any{"env": "prod"}}))
	require.NoError(t, conn.CreateNode(ctx, Node{ID: "n2", Labels: []string{"A", "B"}, Properties: map[string]any{"env": "dev"}}))
	require.NoError(t, conn.CreateEdge(ctx, Edge{FromID: "n1", ToID: "n2", Type: "REL1"}))

	// ListNodes with labels + property mismatch, canceled context, and no-label property filter.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := conn.ListNodes(canceled, NodeFilter{Labels: []string{"A"}})
	require.Error(t, err)

	labeled, err := conn.ListNodes(ctx, NodeFilter{Labels: []string{"A", "B"}, Properties: map[string]any{"env": "prod"}})
	require.NoError(t, err)
	assert.Len(t, labeled, 1)

	unlabeled, err := conn.ListNodes(ctx, NodeFilter{Properties: map[string]any{"env": "prod"}})
	require.NoError(t, err)
	assert.Len(t, unlabeled, 1)

	// ListEdges with non-matching type filter.
	edges, err := conn.ListEdges(ctx, EdgeFilter{Type: "OTHER"})
	require.NoError(t, err)
	assert.Empty(t, edges)

	// ExecuteBatch with create_edge.
	batchRes, err := conn.ExecuteBatch(ctx, []Operation{
		{Type: "create_edge", Data: Edge{FromID: "n2", ToID: "n1", Type: "BACK"}},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, batchRes.SuccessCount)

	// executeMergeLockQuery taking over an expired lock.
	res1 := conn.executeMergeLockQuery(map[string]any{"resourceID": "r1", "ownerID": "o1", "now": int64(10), "expiresAt": int64(20)})
	assert.Equal(t, true, res1.Rows[0]["acquired"])
	res2 := conn.executeMergeLockQuery(map[string]any{"resourceID": "r1", "ownerID": "o2", "now": int64(30), "expiresAt": int64(50)})
	assert.Equal(t, true, res2.Rows[0]["acquired"])

	// Open transaction delegation for Create/Get/Update/Delete node & edge and ExecuteQuery.
	tx, err := conn.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, conn.CreateNode(ctx, Node{ID: "n3", Labels: []string{"C"}}))
	gotN, err := conn.GetNode(ctx, "n1", nil)
	require.NoError(t, err)
	assert.Equal(t, "n1", gotN.ID)
	require.NoError(t, conn.UpdateNode(ctx, "n1", NodeUpdates{Properties: map[string]any{"k": "v"}}))
	require.NoError(t, conn.DeleteNode(ctx, "n2", nil))
	require.NoError(t, conn.CreateEdge(ctx, Edge{FromID: "n1", ToID: "n3", Type: "TXREL"}))
	gotE, err := conn.GetEdge(ctx, "n1", "n2", "REL1")
	require.NoError(t, err)
	assert.Equal(t, "REL1", gotE.Type)
	require.NoError(t, conn.UpdateEdge(ctx, "n1", "n2", "REL1", EdgeUpdates{Properties: map[string]any{"w": 2}}))
	_, err = conn.ExecuteQuery(ctx, Query{Query: "MATCH (n) RETURN n"})
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
}

func TestMockStore_SaveToDiskErrorBranchesAndTraverserIndexBoundaries(t *testing.T) {
	// 1) .zqk is a regular file -> getPersistPath EnsureDir & saveToDisk EnsureDir fail cleanly.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
	t.Setenv("ZQK_PROJECT_ROOT", blockedRoot)
	store := NewMockStore()
	store.saveToDisk()

	// 2) mock_graph.json is a directory -> WriteSecureFile fails cleanly.
	dirCollisionRoot := t.TempDir()
	mockGraphDir := filepath.Join(dirCollisionRoot, paths.ProjectDataDir, paths.CacheDir, "mock_graph.json")
	require.NoError(t, fileutil.MkdirAll(mockGraphDir, paths.DirPerm755))
	t.Setenv("ZQK_PROJECT_ROOT", dirCollisionRoot)
	store.saveToDisk()

	// 3) Unmarshalable node property -> json.MarshalIndent fails cleanly.
	store.nodes["bad"] = &Node{ID: "bad", Properties: map[string]any{"fn": func() {}}}
	store.saveToDisk()

	// BoundEdgeTraverser & VertexLabelIndex edge branches.
	traverser := NewBoundEdgeTraverser(NewVertexLabelIndex(), 10, time.Second)
	traverser.IndexNode(&Node{ID: "self", Labels: []string{"L"}})
	traverser.IndexEdge(&Edge{FromID: "self", ToID: "self", Type: "LOOP"})
	traverser.RemoveNode("self")

	assert.False(t, nodeMatchesTraversalFilter(nil, false, NodeFilter{Labels: []string{"L"}}))
	assert.Equal(t, 10, parseCypherLimit("notanumber", 10))
	assert.Equal(t, 10, parseCypherLimit("0", 10))

	var nilIdx *VertexLabelIndex
	assert.Nil(t, nilIdx.IndexedLabels())
}
