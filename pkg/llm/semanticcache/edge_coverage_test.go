package semanticcache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/llm/semanticcache"
	"github.com/zqk-os/zqk/pkg/objects"
)

type failingGraphPool struct {
	provider.ConnectionPool
	err error
}

func (f *failingGraphPool) Execute(_ context.Context, _ func(conn provider.GraphConnection) error) error {
	return f.err
}

type failingEmbedLLMClient struct {
	llm.Client
	err error
}

func (f *failingEmbedLLMClient) GenerateEmbedding(_ context.Context, _ string) ([]float32, error) {
	return nil, f.err
}

func TestCognitiveLiquidityPool_ErrorPaths(t *testing.T) {
	ctx := context.Background()
	mockProv := provider.NewMockGraphProvider()
	graphPool, err := mockProv.CreatePool(ctx, provider.ConnectionConfig{})
	if err != nil {
		t.Fatalf("CreatePool failed: %v", err)
	}

	pool := semanticcache.NewCognitiveLiquidityPool(graphPool, 5*time.Minute)

	// Unmarshalable state (func value) triggers json.Marshal error.
	if _, err := pool.Store(ctx, func() {}); err == nil {
		t.Fatal("expected Store error for unmarshalable state")
	}

	// GraphPool execution errors on Store and Cleanup.
	failPool := semanticcache.NewCognitiveLiquidityPool(&failingGraphPool{err: errors.New("graph down")}, 5*time.Minute)
	if _, err := failPool.Store(ctx, "ok"); err == nil {
		t.Fatal("expected Store error when graph pool fails")
	}
	if err := failPool.Cleanup(ctx); err == nil {
		t.Fatal("expected Cleanup error when graph pool fails")
	}

	// Corrupt node shapes in graph to exercise Retrieve validation branches.
	seedNode := func(id string, props map[string]any) {
		t.Helper()
		err := graphPool.Execute(ctx, func(conn provider.GraphConnection) error {
			return conn.CreateNode(ctx, provider.Node{
				ID:         id,
				Labels:     []string{"CognitiveLiquidityState"},
				Properties: props,
			})
		})
		if err != nil {
			t.Fatalf("seedNode %s failed: %v", id, err)
		}
	}

	seedNode("bad-state-type", map[string]any{
		"state":                   12345,
		objects.FieldKeyExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339),
	})
	if _, err := pool.Retrieve(ctx, "bad-state-type"); err == nil {
		t.Fatal("expected error for non-string state property")
	}

	seedNode("bad-expires-type", map[string]any{
		"state":                   `"valid"`,
		objects.FieldKeyExpiresAt: 99999,
	})
	if _, err := pool.Retrieve(ctx, "bad-expires-type"); err == nil {
		t.Fatal("expected error for non-string expires_at property")
	}

	seedNode("bad-expires-rfc3339", map[string]any{
		"state":                   `"valid"`,
		objects.FieldKeyExpiresAt: "not-a-timestamp",
	})
	if _, err := pool.Retrieve(ctx, "bad-expires-rfc3339"); err == nil {
		t.Fatal("expected error for unparseable expires_at")
	}

	seedNode("bad-state-json", map[string]any{
		"state":                   "{broken-json",
		objects.FieldKeyExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339),
	})
	if _, err := pool.Retrieve(ctx, "bad-state-json"); err == nil {
		t.Fatal("expected error for invalid JSON state payload")
	}
}

func TestSemanticCache_GenerateIntentEmbeddingError(t *testing.T) {
	sc := semanticcache.NewSemanticCache(&failingEmbedLLMClient{err: errors.New("embed offline")}, nil)
	if _, err := sc.GenerateIntent(context.Background(), "func main() {}"); err == nil {
		t.Fatal("expected GenerateIntent error when embedding generation fails")
	}
}
