package memgraph

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

const (
	boundaryMemgraphErrBoom = "boundary boom"
	boundaryInvalidHost     = "bad host\x7f"
)

type boundarySession struct {
	neo4j.SessionWithContext
	runRes      neo4j.ResultWithContext
	runErr      error
	beginTx     neo4j.ExplicitTransaction
	beginErr    error
	beginPanic  bool
	closeErr    error
	writeTx     neo4j.ManagedTransaction
	writeErr    error
	closeCalled bool
}

func (s *boundarySession) Run(_ context.Context, _ string, _ map[string]any, _ ...func(*neo4j.TransactionConfig)) (neo4j.ResultWithContext, error) {
	return s.runRes, s.runErr
}

func (s *boundarySession) BeginTransaction(_ context.Context, _ ...func(*neo4j.TransactionConfig)) (neo4j.ExplicitTransaction, error) {
	if s.beginPanic {
		panic("begin tx panic")
	}
	return s.beginTx, s.beginErr
}

func (s *boundarySession) Close(_ context.Context) error {
	s.closeCalled = true
	return s.closeErr
}

func (s *boundarySession) ExecuteWrite(ctx context.Context, work neo4j.ManagedTransactionWork, _ ...func(*neo4j.TransactionConfig)) (any, error) {
	if s.writeErr != nil {
		return nil, s.writeErr
	}
	return work(s.writeTx)
}

type boundaryExplicitTx struct {
	neo4j.ExplicitTransaction
	runRes      neo4j.ResultWithContext
	runErr      error
	commitErr   error
	rollbackErr error
}

func (tx *boundaryExplicitTx) Run(_ context.Context, _ string, _ map[string]any) (neo4j.ResultWithContext, error) {
	return tx.runRes, tx.runErr
}

func (tx *boundaryExplicitTx) Commit(_ context.Context) error {
	return tx.commitErr
}

func (tx *boundaryExplicitTx) Rollback(_ context.Context) error {
	return tx.rollbackErr
}

type boundaryBoltResult struct {
	neo4j.ResultWithContext
	records []*neo4j.Record
	err     error
}

func (r *boundaryBoltResult) Collect(_ context.Context) ([]*neo4j.Record, error) {
	return r.records, r.err
}

type boundaryRoundTripper struct {
	resp *http.Response
	err  error
}

func (rt boundaryRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return rt.resp, rt.err
}

type boundaryErrorReader struct{}

func (boundaryErrorReader) Read([]byte) (int, error) {
	return 0, errors.New(boundaryMemgraphErrBoom)
}

func (boundaryErrorReader) Close() error {
	return nil
}

type boundaryFakeConn struct {
	provider.GraphConnection
}

func TestBoundaryBoltClientAndHTTPClient(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	_, err := newBoltClient(&MemGraphConfig{Host: boundaryInvalidHost})
	require.Error(t, err)

	bc, err := newBoltClient(&MemGraphConfig{Host: "127.0.0.1", Port: 0})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, bc.close(ctx))
	})

	sess := bc.newSession(ctx, neo4j.SessionConfig{})
	require.NotNil(t, sess)
	require.NoError(t, sess.Close(ctx))

	conn := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     bc,
	}
	createdSess, err := conn.getOrCreateSession(ctx)
	require.NoError(t, err)
	require.NotNil(t, createdSess)
	require.NoError(t, conn.CloseInternal())

	httpClient := newMemgraphClient(&MemGraphConfig{Host: "localhost", Port: 0})
	assert.Equal(t, "http://localhost:7444", httpClient.baseURL)

	_, err = httpClient.executeQuery(ctx, "RETURN 1", map[string]any{"bad": func() {}})
	require.Error(t, err)

	badReqClient := &memgraphClient{baseURL: "http://\x7f", httpClient: http.DefaultClient}
	_, err = badReqClient.executeQuery(ctx, "RETURN 1", nil)
	require.Error(t, err)

	errBodyClient := &memgraphClient{
		baseURL: "http://localhost:7444",
		httpClient: &http.Client{
			Transport: boundaryRoundTripper{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(boundaryErrorReader{}),
				},
			},
		},
	}
	_, err = errBodyClient.executeQuery(ctx, "RETURN 1", nil)
	require.Error(t, err)
}

func TestBoundaryBoltHelpersAndConnectionErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	noDriver := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
	}
	_, err := noDriver.executeBoltQuery(ctx, "RETURN 1", nil)
	require.Error(t, err)

	errBoom := errors.New(boundaryMemgraphErrBoom)
	txConn := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session:        &boundarySession{runErr: errBoom, closeErr: errBoom},
	}
	_, err = txConn.executeBoltQueryInTransaction(ctx, &stubManagedTx{runErr: errBoom}, "RETURN 1", nil)
	require.Error(t, err)
	_, err = txConn.executeBoltQueryInTransaction(ctx, &stubManagedTx{runRes: &boundaryBoltResult{err: errBoom}}, "RETURN 1", nil)
	require.Error(t, err)

	_, err = txConn.GetNode(ctx, "n1", nil)
	require.Error(t, err)
	require.Error(t, txConn.UpdateNode(ctx, "n1", provider.NodeUpdates{
		Properties:       map[string]any{"a": 1, "b": 2},
		AddLabels:        []string{"Extra"},
		RemoveProperties: []string{"old"},
	}))
	_, err = txConn.GetEdge(ctx, "a", "b", "REL")
	require.Error(t, err)
	_, err = txConn.ListEdges(ctx, provider.EdgeFilter{})
	require.Error(t, err)
	_, err = txConn.ExecuteQuery(ctx, provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN 1"})
	require.Error(t, err)
	_, err = txConn.ExecuteTraversal(ctx, provider.TraversalQuery{StartNodeID: "a", MaxDepth: 2})
	require.Error(t, err)

	txConn.SetOpenTransaction(&memgraphTransaction{
		conn:       txConn,
		explicitTx: &boundaryExplicitTx{rollbackErr: errBoom},
	})
	txConn.rollbackOpenTransaction()
	assert.False(t, txConn.HasOpenTransaction())
	txConn.Reset()
	assert.Nil(t, txConn.session)
}

func TestBoundaryConnectionQueriesAndPathExtraction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	nodeA := neo4j.Node{ElementId: "e1", Labels: []string{"N"}, Props: map[string]any{"id": "a"}}
	nodeB := neo4j.Node{ElementId: "e2", Labels: []string{"N"}, Props: map[string]any{"id": "b"}}
	shortEdgeRec := &neo4j.Record{Keys: []string{"fromID"}, Values: []any{"only-one"}}
	conn := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session: &boundarySession{
			runRes: &boundaryBoltResult{records: []*neo4j.Record{shortEdgeRec}},
		},
	}
	edges, err := conn.ListEdges(ctx, provider.EdgeFilter{FromID: "a", ToID: "b", Type: "REL", Properties: map[string]any{"w": 1}, Limit: 5, Offset: 1})
	require.NoError(t, err)
	assert.Empty(t, edges)

	queryRec := &neo4j.Record{Keys: []string{"n", "other"}, Values: []any{nodeA, nodeB}}
	conn.session = &boundarySession{runRes: &boundaryBoltResult{records: []*neo4j.Record{queryRec}}}
	res, err := conn.ExecuteQuery(ctx, provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN n, other"})
	require.NoError(t, err)
	assert.Len(t, res.Nodes, 1)

	vecQ, vecParams := buildStandardVectorQuery(&provider.VectorQuery{Vector: []float32{1, 2}, Threshold: 0.5, Limit: 0})
	assert.NotContains(t, vecQ, "LIMIT")
	assert.Equal(t, float32(0.5), vecParams["threshold"])

	conn.session = &boundarySession{runRes: &boundaryBoltResult{records: []*neo4j.Record{}}}
	vecRes, err := conn.ExecuteVectorQuery(ctx, provider.VectorQuery{
		Query:     "MATCH (n) RETURN n",
		Vector:    []float32{0.1},
		Threshold: 0.2,
		Filter:    provider.NodeFilter{Properties: map[string]any{"kind": "goal"}},
	})
	require.NoError(t, err)
	assert.Nil(t, vecRes.Nodes)

	cyclePath := neo4j.Path{
		Nodes: []neo4j.Node{nodeA, nodeB},
		Relationships: []neo4j.Relationship{
			{Type: "AB"},
			{Type: "BA"},
		},
	}
	pNodes, pEdges := extractPathNodesAndEdges(cyclePath)
	assert.Len(t, pNodes, 2)
	assert.Len(t, pEdges, 2)
}

func TestBoundaryExecuteBatch_ChunksFallbackAndRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	nilConn := &memgraphConnection{BaseConnection: &provider.BaseConnection{}}
	_, err := nilConn.ExecuteBatch(ctx, []provider.Operation{{Type: "create_node"}})
	require.Error(t, err)

	emptyConn := &memgraphConnection{BaseConnection: &provider.BaseConnection{}, boltClient: &boltClient{}}
	emptyRes, err := emptyConn.ExecuteBatch(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, emptyRes.SuccessCount)

	beginFailConn := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session:        &boundarySession{beginErr: errors.New(boundaryMemgraphErrBoom)},
	}
	_, err = beginFailConn.ExecuteBatch(ctx, []provider.Operation{{Type: "unknown"}})
	require.Error(t, err)

	// Invalid chunk payload falls back to executeBatchSingleOp and triggers rollbackBatchTx.
	for _, op := range []provider.Operation{
		{Type: "create_node", Data: "bad"},
		{Type: "update_node", Data: "bad"},
		{Type: "delete_node", Data: "bad"},
		{Type: "create_edge", Data: "bad"},
		{Type: "update_edge", Data: "bad"},
		{Type: "delete_edge", Data: "bad"},
		{Type: "execute_query", Data: "bad"},
		{Type: "unknown_op"},
	} {
		c := &memgraphConnection{
			BaseConnection: &provider.BaseConnection{},
			boltClient:     &boltClient{},
			session: &boundarySession{
				beginTx: &boundaryExplicitTx{runRes: &boundaryBoltResult{}},
			},
		}
		_, opErr := c.ExecuteBatch(ctx, []provider.Operation{op})
		require.Error(t, opErr)
	}

	// Chunk errors and commit failure trigger rollbackBatchTx.
	errRun := errors.New("chunk run boom")
	for _, ops := range [][]provider.Operation{
		{
			{Type: "create_node", Data: provider.Node{ID: "n1", Labels: []string{"Goal"}}},
			{Type: "create_node", Data: provider.Node{ID: "n2", Labels: []string{"Goal"}}},
		},
		{
			{Type: "update_node", Data: map[string]any{"id": "n1"}},
			{Type: "update_node", Data: map[string]any{"id": "n2"}},
		},
	} {
		c := &memgraphConnection{
			BaseConnection: &provider.BaseConnection{},
			boltClient:     &boltClient{},
			session:        &boundarySession{beginTx: &boundaryExplicitTx{runErr: errRun}},
		}
		_, chunkErr := c.ExecuteBatch(ctx, ops)
		require.Error(t, chunkErr)
	}

	commitFailConn := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session: &boundarySession{
			beginTx: &boundaryExplicitTx{
				runRes:    &boundaryBoltResult{},
				commitErr: errors.New("commit boom"),
			},
		},
	}
	_, err = commitFailConn.ExecuteBatch(ctx, []provider.Operation{
		{Type: "delete_node", Data: map[string]any{"id": "n1", "labels": []string{"Goal"}}},
		{Type: "update_edge", Data: map[string]any{"from_id": "a", "to_id": "b", "type": "REL", "properties": map[string]any{"k": "v"}}},
		{Type: "delete_edge", Data: map[string]any{"from_id": "a", "to_id": "b", "type": "REL"}},
		{Type: "execute_query", Data: provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN 1"}},
	})
	require.Error(t, err)
}

func TestBoundaryExecuteBatch_ExistingOpenTxErrorPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	c := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
	}
	c.SetOpenTransaction(&memgraphTransaction{
		conn:       c,
		explicitTx: &boundaryExplicitTx{runErr: errors.New("tx query fail")},
	})
	res, err := c.ExecuteBatch(ctx, []provider.Operation{
		{Type: "create_node", Data: provider.Node{ID: "n1"}},
		{Type: "create_node", Data: provider.Node{ID: "n2"}},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.FailureCount)
}

func TestBoundaryPoolAndProvider_EdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	badPool, err := NewMemGraphConnectionPool(&MemGraphConfig{Host: boundaryInvalidHost, PoolSize: 1})
	require.NoError(t, err)
	_, err = badPool.GetConnection(ctx)
	require.Error(t, err)

	pool, err := NewMemGraphConnectionPool(&MemGraphConfig{Host: "127.0.0.1", PoolSize: 1})
	require.NoError(t, err)

	c1, err := pool.GetConnection(ctx)
	require.NoError(t, err)
	c2 := &memgraphConnection{BaseConnection: &provider.BaseConnection{}}
	c2.SetOpenTransaction(&memgraphTransaction{
		conn:       c2,
		explicitTx: &boundaryExplicitTx{rollbackErr: errors.New("rb boom")},
	})
	require.NoError(t, pool.ReturnConnection(c1))
	require.NoError(t, pool.ReturnConnection(c2))

	pool.discardConnection(&memgraphConnection{BaseConnection: &provider.BaseConnection{}})
	assert.Equal(t, 0, pool.Stats().Active)

	cancelCtx, cancel := context.WithCancel(ctx)
	err = pool.Execute(cancelCtx, func(provider.GraphConnection) error {
		cancel()
		return errors.New("canceled inside fn")
	})
	require.Error(t, err)

	// Re-fill channel then Close drains non-empty pool, and subsequent operations fail closed safely.
	c3, err := pool.GetConnection(ctx)
	require.NoError(t, err)
	require.NoError(t, pool.ReturnConnection(c3))
	require.NoError(t, pool.Close())
	require.NoError(t, pool.Close())
	_, err = pool.GetConnection(ctx)
	require.Error(t, err)
	require.NoError(t, pool.ReturnConnection(&memgraphConnection{BaseConnection: &provider.BaseConnection{}}))

	mgProv := NewMemGraphProvider(&MemGraphConfig{Host: "127.0.0.1"})
	_, err = mgProv.Connect(ctx, provider.ConnectionConfig{Host: boundaryInvalidHost, MaxConns: 1})
	require.Error(t, err)

	wrapper := &singleConnectionWrapper{
		conn: boundaryFakeConn{},
		pool: pool,
	}
	// CloseConnection logs ReturnConnection error on unknown conn and closes pool cleanly.
	assert.NotPanics(t, func() {
		assert.NoError(t, wrapper.Close())
	})
}

func newBoundaryConnWithSession(sess neo4j.SessionWithContext) *memgraphConnection {
	return &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session:        sess,
	}
}

func TestBoundaryTransactions_LifecycleAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	_, err := (&memgraphConnection{BaseConnection: &provider.BaseConnection{}}).BeginTransaction(ctx)
	require.Error(t, err)

	// Panic during session.BeginTransaction is recovered cleanly.
	panicConn := newBoundaryConnWithSession(&boundarySession{beginPanic: true})
	_, err = panicConn.BeginTransaction(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "panic during BeginTransaction")

	// Happy path BeginTransaction sets open tx, second call rejects.
	okConn := newBoundaryConnWithSession(&boundarySession{beginTx: &boundaryExplicitTx{runRes: &boundaryBoltResult{}}})
	tx, err := okConn.BeginTransaction(ctx)
	require.NoError(t, err)
	_, err = okConn.BeginTransaction(ctx)
	require.Error(t, err)
	require.NoError(t, tx.UpdateNode(ctx, "n1", provider.NodeUpdates{
		Properties:       map[string]any{"k": "v"},
		AddLabels:        []string{"L"},
		RemoveProperties: []string{"old"},
	}))
	require.NoError(t, tx.DeleteNode(ctx, "n1", []string{"L1", "L2"}))
	require.NoError(t, tx.UpdateEdge(ctx, "a", "b", "REL", provider.EdgeUpdates{
		Properties: map[string]any{"k1": "v1", "k2": "v2"},
	}))

	// Commit guards: nil conn, already rolled back, nil explicitTx, already committed.
	noConnTx := &memgraphTransaction{}
	require.Error(t, noConnTx.Commit(ctx))
	rolledTx := &memgraphTransaction{conn: okConn, rolledBack: true}
	require.Error(t, rolledTx.Commit(ctx))
	nilBoltTx := &memgraphTransaction{conn: okConn}
	require.Error(t, nilBoltTx.Commit(ctx))
	committedTx := &memgraphTransaction{conn: okConn, committed: true}
	require.Error(t, committedTx.Commit(ctx))

	// Nil explicitTx guards and collectCypher error on GetEdge.
	require.Error(t, nilBoltTx.UpdateNode(ctx, "n", provider.NodeUpdates{}))
	require.Error(t, nilBoltTx.DeleteNode(ctx, "n", nil))
	_, err = nilBoltTx.GetEdge(ctx, "a", "b", "REL")
	require.Error(t, err)
	require.Error(t, nilBoltTx.UpdateEdge(ctx, "a", "b", "REL", provider.EdgeUpdates{}))

	errEdgeTx := &memgraphTransaction{
		conn:       okConn,
		explicitTx: &boundaryExplicitTx{runErr: errors.New(boundaryMemgraphErrBoom)},
	}
	_, err = errEdgeTx.GetEdge(ctx, "a", "b", "REL")
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "unexpected"))
}
