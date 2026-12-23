package indexer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// Mock embedding service and store
type MockEmbedding struct{}

func (m *MockEmbedding) Embed(ctx context.Context, text string) ([]float32, error) {
	return []float32{0.1}, nil
}

type MockStore struct {
	upsertCalled atomic.Bool
}

func (m *MockStore) Upsert(ctx context.Context, id string, vector []float32) error {
	m.upsertCalled.Store(true)
	return nil
}

func TestIndexerListener(t *testing.T) {
	// Setup test environment
	tmpDir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(tmpDir)
	if err != nil {
		t.Fatalf("new wal: %v", err)
	}

	store := &MockStore{}
	worker := NewIndexerWorker(&MockEmbedding{}, store)
	listener := NewIndexerListener(wal, worker)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Append test event
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType: lifecycle.EventTypeStatusTransition,
		Kind:      "requirement",
		ID:        "req-1",
	}); err != nil {
		t.Fatalf("append wal: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("sync wal: %v", err)
	}

	// Run listener and wait deterministically for upsert processing.
	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("indexer_test_listener", "run indexer listener in test").StartSimple(func() {
		done <- listener.Run(ctx)
	})

	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		return store.upsertCalled.Load()
	})
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("listener did not exit on cancel")
	}
}
