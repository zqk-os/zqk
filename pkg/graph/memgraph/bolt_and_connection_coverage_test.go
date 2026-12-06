package memgraph

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
)

type stubBoltResult struct {
	neo4j.ResultWithContext
	records []*neo4j.Record
	err     error
}

func (r *stubBoltResult) Collect(_ context.Context) ([]*neo4j.Record, error) {
	return r.records, r.err
}

type stubManagedTx struct {
	neo4j.ManagedTransaction
	runRes neo4j.ResultWithContext
	runErr error
}

func (tx *stubManagedTx) Run(_ context.Context, _ string, _ map[string]any) (neo4j.ResultWithContext, error) {
	return tx.runRes, tx.runErr
}

type stubExplicitTx struct {
	neo4j.ExplicitTransaction
	runRes neo4j.ResultWithContext
	runErr error
}

func (tx *stubExplicitTx) Run(_ context.Context, _ string, _ map[string]any) (neo4j.ResultWithContext, error) {
	return tx.runRes, tx.runErr
}

type stubBoltSession struct {
	neo4j.SessionWithContext
	runRes       neo4j.ResultWithContext
	runErr       error
	writeTx      neo4j.ManagedTransaction
	writeErr     error
	lastWriteQry string
}

func (s *stubBoltSession) Run(_ context.Context, _ string, _ map[string]any, _ ...func(*neo4j.TransactionConfig)) (neo4j.ResultWithContext, error) {
	return s.runRes, s.runErr
}

func (s *stubBoltSession) ExecuteWrite(ctx context.Context, work neo4j.ManagedTransactionWork, _ ...func(*neo4j.TransactionConfig)) (any, error) {
	if s.writeErr != nil {
		return nil, s.writeErr
	}
	return work(s.writeTx)
}

func TestGetOrCreateSession_ErrorBoundaries(t *testing.T) {
	ctx := context.Background()

	// Nil boltClient returns initialization error.
	c1 := &memgraphConnection{}
	_, err := c1.getOrCreateSession(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), memgraphErrBoltClientNotInitialized)

	// Nil boltClient.driver returns driver error.
	c2 := &memgraphConnection{boltClient: &boltClient{}}
	_, err = c2.getOrCreateSession(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bolt driver not initialized")

	// Cached session is returned directly.
	sess := &stubBoltSession{}
	c3 := &memgraphConnection{session: sess}
	got, err := c3.getOrCreateSession(ctx)
	require.NoError(t, err)
	assert.Equal(t, sess, got)
}

func TestExecuteBoltQuery_PathsAndTruncation(t *testing.T) {
	ctx := context.Background()
	longQuery := "MATCH (n:Goal) WHERE n.description = '" + strings.Repeat("a", 100) + "' RETURN n"

	// 1. session.Run returns error (also exercises query label > 80 char truncation).
	c := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session:        &stubBoltSession{runErr: errors.New("bolt run boom")},
	}
	_, err := c.executeBoltQuery(ctx, longQuery, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bolt run boom")

	// 2. result.Collect returns error.
	c.session = &stubBoltSession{
		runRes: &stubBoltResult{err: errors.New("collect boom")},
	}
	_, err = c.executeBoltQuery(ctx, "MATCH (n) RETURN n", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "collect boom")

	// 3. Happy path returns collected records.
	rec := &neo4j.Record{Keys: []string{"n"}, Values: []any{"ok"}}
	c.session = &stubBoltSession{
		runRes: &stubBoltResult{records: []*neo4j.Record{rec}},
	}
	got, err := c.executeBoltQuery(ctx, "MATCH (n) RETURN n", map[string]any{"k": "v"})
	require.NoError(t, err)
	require.Len(t, got, 1)

	// 4. Open transaction delegates to executeBoltQueryInTransaction.
	tx := &memgraphTransaction{
		conn:       c,
		explicitTx: &stubExplicitTx{runRes: &stubBoltResult{records: []*neo4j.Record{rec}}},
	}
	c.SetOpenTransaction(tx)
	gotTx, err := c.executeBoltQuery(ctx, "MATCH (n) RETURN n", nil)
	require.NoError(t, err)
	require.Len(t, gotTx, 1)
}

func TestCreateNode_AutoCommitAndErrorBoundaries(t *testing.T) {
	ctx := pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{NamespaceID: "ns-test"})
	node := provider.Node{
		ID:         "node-1",
		Labels:     []string{"Goal"},
		Properties: map[string]any{"title": "test"},
	}

	// 1. Nil boltClient fails closed.
	cNil := &memgraphConnection{}
	require.Error(t, cNil.CreateNode(ctx, node))

	// 2. Auto-commit happy path via ExecuteWrite.
	c := &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     &boltClient{},
		session: &stubBoltSession{
			writeTx: &stubManagedTx{
				runRes: &stubBoltResult{records: []*neo4j.Record{}},
			},
		},
	}
	require.NoError(t, c.CreateNode(ctx, node))

	// 3. Auto-commit tx.Run error propagates.
	c.session = &stubBoltSession{
		writeTx: &stubManagedTx{runErr: errors.New("write run failed")},
	}
	err := c.CreateNode(ctx, node)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write run failed")

	// 4. Auto-commit result.Collect error propagates.
	c.session = &stubBoltSession{
		writeTx: &stubManagedTx{runRes: &stubBoltResult{err: errors.New("write collect failed")}},
	}
	err = c.CreateNode(ctx, node)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write collect failed")

	// 5. Open transaction delegates to memgraphTransaction.CreateNode.
	c.SetOpenTransaction(&memgraphTransaction{
		conn:       c,
		explicitTx: &stubExplicitTx{runRes: &stubBoltResult{records: []*neo4j.Record{}}},
	})
	require.NoError(t, c.CreateNode(ctx, node))
}

func TestMemgraphTransaction_ExecuteQuery_Boundaries(t *testing.T) {
	ctx := context.Background()

	// 1. Nil explicitTx returns error.
	txNil := &memgraphTransaction{}
	_, err := txNil.ExecuteQuery(ctx, provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN 1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "transaction not initialized")

	// 2. Unsupported query language returns error.
	tx := &memgraphTransaction{
		explicitTx: &stubExplicitTx{runRes: &stubBoltResult{}},
	}
	_, err = tx.ExecuteQuery(ctx, provider.Query{Language: "sql", Query: "SELECT 1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported query language")

	// 3. collectCypher error propagates.
	txErr := &memgraphTransaction{
		explicitTx: &stubExplicitTx{runErr: errors.New("tx query boom")},
	}
	_, err = txErr.ExecuteQuery(ctx, provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN 1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tx query boom")

	// 4. Happy path maps records to rows.
	rec := &neo4j.Record{Keys: []string{"id", "count"}, Values: []any{"G-1", 42}}
	txOK := &memgraphTransaction{
		explicitTx: &stubExplicitTx{runRes: &stubBoltResult{records: []*neo4j.Record{rec}}},
	}
	res, err := txOK.ExecuteQuery(ctx, provider.Query{Language: provider.QueryLanguageCypher, Query: "RETURN id, count"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	assert.Equal(t, "G-1", res.Rows[0]["id"])
	assert.Equal(t, 42, res.Rows[0]["count"])
}
