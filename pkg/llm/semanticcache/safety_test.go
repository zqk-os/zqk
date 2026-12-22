package semanticcache

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestCognitiveLiquidityPool_NilAndBlankGuards(t *testing.T) {
	t.Parallel()

	var nilPool *CognitiveLiquidityPool
	if _, err := nilPool.Store(nilContext, map[string]any{"k": "v"}); err == nil {
		t.Fatal("expected error for nil pool Store")
	}
	if _, err := nilPool.Retrieve(nilContext, "id-1"); err == nil {
		t.Fatal("expected error for nil pool Retrieve")
	}
	if err := nilPool.Cleanup(nilContext); err == nil {
		t.Fatal("expected error for nil pool Cleanup")
	}

	emptyPool := NewCognitiveLiquidityPool(nil, time.Minute)
	if _, err := emptyPool.Store(context.Background(), "x"); err == nil {
		t.Fatal("expected error for nil graphPool Store")
	}
	if _, err := emptyPool.Retrieve(context.Background(), "   "); err == nil {
		t.Fatal("expected error for nil graphPool Retrieve")
	}
}

func TestCognitiveLiquidityPool_StoreAndCleanupUseUTC(t *testing.T) {
	t.Parallel()

	var createdNode provider.Node
	var cleanupNow string
	mockConn := &mockGraphConn{
		createNodeFn: func(ctx context.Context, node provider.Node) error {
			createdNode = node
			return nil
		},
		executeQueryFn: func(ctx context.Context, q provider.Query) (*provider.QueryResult, error) {
			if v, ok := q.Params["now"].(string); ok {
				cleanupNow = v
			}
			return &provider.QueryResult{}, nil
		},
	}
	pool := NewCognitiveLiquidityPool(&mockGraphPool{conn: mockConn}, time.Hour)

	if _, err := pool.Store(nilContext, map[string]any{"a": 1}); err != nil {
		t.Fatalf("Store failed: %v", err)
	}
	createdAt, _ := createdNode.Properties[objects.FieldKeyCreatedAt].(string)
	expiresAt, _ := createdNode.Properties[objects.FieldKeyExpiresAt].(string)
	if !strings.HasSuffix(createdAt, "Z") || !strings.HasSuffix(expiresAt, "Z") {
		t.Fatalf("expected UTC RFC3339 timestamps ending with Z, got created_at=%q expires_at=%q", createdAt, expiresAt)
	}

	if _, err := pool.Retrieve(context.Background(), "   "); err == nil {
		t.Fatal("expected error for blank id in Retrieve")
	}

	if err := pool.Cleanup(nilContext); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	if !strings.HasSuffix(cleanupNow, "Z") {
		t.Fatalf("expected UTC RFC3339 cleanup now param ending with Z, got %q", cleanupNow)
	}
}

func TestSemanticCache_NilGuards(t *testing.T) {
	t.Parallel()

	var nilCache *SemanticCache
	if _, err := nilCache.GenerateIntent(nilContext, "code"); err == nil {
		t.Fatal("expected error for nil SemanticCache.GenerateIntent")
	}
	if _, err := nilCache.GenerateEmbedding(nilContext, "text"); err == nil {
		t.Fatal("expected error for nil SemanticCache.GenerateEmbedding")
	}
	if _, err := nilCache.GenerateCompletion(nilContext, "p", "s"); err == nil {
		t.Fatal("expected error for nil SemanticCache.GenerateCompletion")
	}
	if _, err := nilCache.DescribeImage(nilContext, nil); err == nil {
		t.Fatal("expected error for nil SemanticCache.DescribeImage")
	}
	if _, err := nilCache.SemanticCompare(nilContext, "a", "b"); err == nil {
		t.Fatal("expected error for nil SemanticCache.SemanticCompare")
	}

	uninit := NewSemanticCache(nil, nil)
	if _, err := uninit.GenerateIntent(context.Background(), "code"); err == nil {
		t.Fatal("expected error for nil client in SemanticCache")
	}
}

type mockGraphPool struct {
	provider.ConnectionPool
	conn provider.GraphConnection
}

func (m *mockGraphPool) Execute(ctx context.Context, fn func(conn provider.GraphConnection) error) error {
	return fn(m.conn)
}

type mockGraphConn struct {
	provider.GraphConnection
	createNodeFn   func(ctx context.Context, node provider.Node) error
	executeQueryFn func(ctx context.Context, q provider.Query) (*provider.QueryResult, error)
}

func (m *mockGraphConn) CreateNode(ctx context.Context, node provider.Node) error {
	if m.createNodeFn != nil {
		return m.createNodeFn(ctx, node)
	}
	return nil
}

func (m *mockGraphConn) ExecuteQuery(ctx context.Context, q provider.Query) (*provider.QueryResult, error) {
	if m.executeQueryFn != nil {
		return m.executeQueryFn(ctx, q)
	}
	return &provider.QueryResult{}, nil
}
