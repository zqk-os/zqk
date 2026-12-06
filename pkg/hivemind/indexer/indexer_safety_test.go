package indexer

import (
	"context"
	"testing"
)

type stubEmbedder struct{}

func (stubEmbedder) Embed(context.Context, string) ([]float32, error) {
	return []float32{0.1, 0.2}, nil
}

type stubMemoryStore struct {
	upsertedID string
}

func (s *stubMemoryStore) Upsert(_ context.Context, id string, _ []float32) error {
	s.upsertedID = id
	return nil
}

func TestIndexerSafetyGuards(t *testing.T) {
	t.Parallel()

	// Nil IndexerListener / wal / worker.
	var nilListener *IndexerListener
	if err := nilListener.Run(context.Background()); err == nil {
		t.Fatalf("expected error for nil listener")
	}
	if err := NewIndexerListener(nil, nil).Run(context.Background()); err == nil {
		t.Fatalf("expected error for nil wal/worker")
	}

	// Nil IndexerWorker / dependencies / blank ID / cancelled ctx.
	var nilWorker *IndexerWorker
	if err := nilWorker.Index(context.Background(), "REQ-1", "hello"); err == nil {
		t.Fatalf("expected error for nil worker")
	}
	if err := NewIndexerWorker(nil, &stubMemoryStore{}).Index(context.Background(), "REQ-1", "hello"); err == nil {
		t.Fatalf("expected error for nil embeddingService")
	}
	if err := NewIndexerWorker(stubEmbedder{}, nil).Index(context.Background(), "REQ-1", "hello"); err == nil {
		t.Fatalf("expected error for nil memoryStore")
	}

	store := &stubMemoryStore{}
	worker := NewIndexerWorker(stubEmbedder{}, store)
	if err := worker.Index(context.Background(), "   ", "hello"); err == nil {
		t.Fatalf("expected error for blank ID")
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := worker.Index(cancelledCtx, "REQ-1", "hello"); err == nil {
		t.Fatalf("expected error for cancelled ctx")
	}
	if err := worker.Index(context.Background(), "  REQ-1  ", "hello"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.upsertedID != "REQ-1" {
		t.Fatalf("expected trimmed ID REQ-1, got %q", store.upsertedID)
	}

	// Nil LLMEmbeddingService / client / cancelled ctx.
	var nilSvc *LLMEmbeddingService
	if _, err := nilSvc.Embed(context.Background(), "hi"); err == nil {
		t.Fatalf("expected error for nil embedding service")
	}
	if _, err := NewLLMEmbeddingService(nil).Embed(context.Background(), "hi"); err == nil {
		t.Fatalf("expected error for nil llm client")
	}
}
