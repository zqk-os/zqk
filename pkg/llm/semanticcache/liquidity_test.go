package semanticcache_test

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/llm/semanticcache"
)

func TestCognitiveLiquidityPool(t *testing.T) {
	mockProv := provider.NewMockGraphProvider()
	graphPool, _ := mockProv.CreatePool(context.Background(), provider.ConnectionConfig{})

	pool := semanticcache.NewCognitiveLiquidityPool(graphPool, time.Minute)
	ctx := context.Background()

	// Test Store and Retrieve
	stateStr := "some shared context state"
	id, err := pool.Store(ctx, stateStr)
	if err != nil {
		t.Fatalf("unexpected error storing: %v", err)
	}

	if id == "" {
		t.Fatalf("expected non-empty ID")
	}

	retrieved, err := pool.Retrieve(ctx, id)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if retrieved != stateStr {
		t.Fatalf("expected %q, got %q", stateStr, retrieved)
	}

	// Test Not Found
	_, err = pool.Retrieve(ctx, "non-existent-id")
	if err == nil {
		t.Fatalf("expected error for non-existent ID")
	}

	// Test Expiration deterministically via an already-expired TTL pool sharing the same graph store.
	expiredPool := semanticcache.NewCognitiveLiquidityPool(graphPool, -2*time.Second)
	expiredID, err := expiredPool.Store(ctx, "already expired context state")
	if err != nil {
		t.Fatalf("unexpected error storing expired entry: %v", err)
	}

	_, err = pool.Retrieve(ctx, expiredID)
	if err == nil {
		t.Fatalf("expected error for expired ID")
	}

	// Test Cleanup
	if err := pool.Cleanup(ctx); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}

	// Add a new one, cleanup immediately (should not delete), then retrieve
	id2, err := pool.Store(ctx, "another state")
	if err != nil {
		t.Fatalf("unexpected error storing second entry: %v", err)
	}
	if err := pool.Cleanup(ctx); err != nil {
		t.Fatalf("second cleanup failed: %v", err)
	}

	_, err = pool.Retrieve(ctx, id2)
	if err != nil {
		t.Fatalf("unexpected error after cleanup for non-expired item: %v", err)
	}
}
