package indexer

import (
	"context"
	"fmt"

	"github.com/zqk-os/zqk/pkg/llm"
)

// LLMEmbeddingService implements EmbeddingService using pkg/llm.
type LLMEmbeddingService struct {
	client llm.Client
}

// NewLLMEmbeddingService creates a new LLMEmbeddingService.
func NewLLMEmbeddingService(client llm.Client) *LLMEmbeddingService {
	return &LLMEmbeddingService{
		client: client,
	}
}

// Embed generates an embedding for the given text.
func (s *LLMEmbeddingService) Embed(ctx context.Context, text string) ([]float32, error) {
	if s == nil || s.client == nil {
		return nil, fmt.Errorf("embedding service or llm client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.client.GenerateEmbedding(ctx, text)
}
