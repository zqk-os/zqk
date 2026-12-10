package semanticcache

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// SemanticCache wraps an LLM client to intercept Generation calls,
// comparing intent via vector similarity in the MemGraph backend.
type SemanticCache struct {
	client  llm.Client
	storage storage.ObjectStorageProvider
}

// NewSemanticCache creates a new SemanticCache.
func NewSemanticCache(client llm.Client, storage storage.ObjectStorageProvider) *SemanticCache {
	return &SemanticCache{
		client:  client,
		storage: storage,
	}
}

func (c *SemanticCache) requireClient(ctx context.Context) (context.Context, llm.Client, error) {
	if c == nil || c.client == nil {
		return nil, nil, errfmt.Errorf("semantic cache client is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return ctx, c.client, nil
}

// GenerateIntent generates an intent, using the cache if possible.
func (c *SemanticCache) GenerateIntent(ctx context.Context, code string) (string, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return "", err
	}
	// First, generate an embedding for the input code
	embedding, err := client.GenerateEmbedding(ctx, code)
	if err != nil {
		return "", errfmt.Newf("failed to generate embedding for cache lookup").Wrap(err)
	}

	if c.storage != nil {
		// Try to find a similar code block in the cache
		query := storage.Query{
			Type:       storage.QueryTypeVector,
			Expression: "MATCH (n:CodeEntity) WHERE vector.similarity(n.embedding, $vector) > $threshold RETURN n",
			Parameters: map[string]any{
				"vector":    embedding,
				"threshold": float32(0.95), // High threshold for cache hit
				"limit":     1,
			},
		}

		// Note: In a real implementation, we would need the security and storage contexts.
		// Since llm.Client doesn't receive them, we have to use empty ones or pass them in a different way.
		// For this phase, we assume the graph handles its own system-level auth for this internal operation.
		result, err := c.storage.Query(ctx, nil, nil, query)
		if err == nil && result != nil && len(result.Objects) > 0 {
			// Cache hit!
			if intent, ok := result.Objects[0][objects.FieldKeyIntent].(string); ok && intent != "" {
				return intent, nil
			}
		}
	}

	// Cache miss, generate intent using LLM
	return client.GenerateIntent(ctx, code)
}

// GenerateEmbedding just delegates to the underlying client.
func (c *SemanticCache) GenerateEmbedding(ctx context.Context, text string) ([]float32, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return nil, err
	}
	return client.GenerateEmbedding(ctx, text)
}

// AnalyzeVideoFrames delegates to the underlying client.
func (c *SemanticCache) AnalyzeVideoFrames(ctx context.Context, frames [][]byte, script string) (llm.AnalysisResult, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return llm.AnalysisResult{}, err
	}
	return client.AnalyzeVideoFrames(ctx, frames, script)
}

// GenerateCompletion delegates to the underlying client.
func (c *SemanticCache) GenerateCompletion(ctx context.Context, prompt string, system string) (string, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return "", err
	}
	return client.GenerateCompletion(ctx, prompt, system)
}

// GenerateStructuredCompletion delegates to the underlying client.
func (c *SemanticCache) GenerateStructuredCompletion(ctx context.Context, messages []llm.Message, tools []llm.ToolDefinition) (llm.StructuredCompletionResponse, error) {
	return c.GenerateStructuredCompletionWithOptions(ctx, messages, tools, llm.StructuredCompletionOptions{})
}

func (c *SemanticCache) GenerateStructuredCompletionWithOptions(ctx context.Context, messages []llm.Message, tools []llm.ToolDefinition, opts llm.StructuredCompletionOptions) (llm.StructuredCompletionResponse, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return llm.StructuredCompletionResponse{}, err
	}
	return llm.StructuredCompletion(ctx, client, messages, tools, opts)
}

// VerifyImage delegates to the underlying client.
func (c *SemanticCache) VerifyImage(ctx context.Context, image []byte, referenceImage []byte, textPrompt string) (llm.AnalysisResult, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return llm.AnalysisResult{}, err
	}
	return client.VerifyImage(ctx, image, referenceImage, textPrompt)
}

// DescribeImage delegates to the underlying client.
func (c *SemanticCache) DescribeImage(ctx context.Context, image []byte) (string, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return "", err
	}
	return client.DescribeImage(ctx, image)
}

// DescribeScene delegates to the underlying client.
func (c *SemanticCache) DescribeScene(ctx context.Context, frames [][]byte) (string, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return "", err
	}
	return client.DescribeScene(ctx, frames)
}

// SemanticCompare delegates to the underlying client.
func (c *SemanticCache) SemanticCompare(ctx context.Context, observedDescription string, expectedNarrative string) (float64, error) {
	ctx, client, err := c.requireClient(ctx)
	if err != nil {
		return 0, err
	}
	return client.SemanticCompare(ctx, observedDescription, expectedNarrative)
}
