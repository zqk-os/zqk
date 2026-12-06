package indexer

import (
	"context"
	"fmt"
	"strings"
)

type EmbeddingService interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

type MemoryStore interface {
	Upsert(ctx context.Context, id string, vector []float32) error
}

type IndexerWorker struct {
	embeddingService EmbeddingService
	memoryStore      MemoryStore
}

func NewIndexerWorker(e EmbeddingService, m MemoryStore) *IndexerWorker {
	return &IndexerWorker{
		embeddingService: e,
		memoryStore:      m,
	}
}

func (w *IndexerWorker) Index(ctx context.Context, id string, text string) error {
	if w == nil || w.embeddingService == nil || w.memoryStore == nil {
		return fmt.Errorf("indexer worker, embedding service, or memory store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("indexer object ID cannot be empty")
	}
	vector, err := w.embeddingService.Embed(ctx, text)
	if err != nil {
		return err
	}
	return w.memoryStore.Upsert(ctx, id, vector)
}
