package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	sseStreamChannelCap    = 16
	sseScannerInitBufBytes = 64 * 1024
	sseScannerMaxBufBytes  = 1024 * 1024
)

// ChatCompletionRequest is a unified request struct for streaming and asynchronous calls.
type ChatCompletionRequest struct {
	Model       string
	System      string
	Messages    []Message
	MaxTokens   int
	Temperature *float64
	TopP        *float64
}

// StreamChunk represents a single incremental event delivered by StreamChatCompletion.
type StreamChunk struct {
	Delta string
	Done  bool
	Usage *TokenUsage
	Err   error
}

// ChatCompletionResult is the terminal outcome collected from an async InvocationHandle.
type ChatCompletionResult struct {
	Content  string
	Usage    TokenUsage
	Duration time.Duration
	Provider string
	Model    string
}

var asyncInvocationSeq atomic.Uint64

// InvocationHandle represents an in-flight asynchronous LLM call with strict cancellation hygiene.
type InvocationHandle struct {
	ID     string
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.RWMutex
	result ChatCompletionResult
	err    error
}

// Done returns a channel that is closed once the asynchronous invocation has finished and cleaned up.
func (h *InvocationHandle) Done() <-chan struct{} {
	return h.done
}

// Cancel terminates the in-flight request context and waits for the worker goroutine to exit cleanly.
func (h *InvocationHandle) Cancel() {
	if h == nil {
		return
	}
	if h.cancel != nil {
		h.cancel()
	}
	<-h.done
}

// Result blocks until the invocation finishes or waitCtx is canceled.
// If waitCtx is canceled first, the underlying invocation is also canceled to avoid leaking goroutines.
func (h *InvocationHandle) Result(waitCtx context.Context) (ChatCompletionResult, error) {
	if h == nil {
		return ChatCompletionResult{}, errfmt.Errorf("nil invocation handle")
	}
	select {
	case <-h.done:
		h.mu.RLock()
		defer h.mu.RUnlock()
		return h.result, h.err
	case <-waitCtx.Done():
		h.Cancel()
		return ChatCompletionResult{}, waitCtx.Err()
	}
}

func sendStreamChunk(ctx context.Context, ch chan<- StreamChunk, chunk StreamChunk) bool {
	select {
	case ch <- chunk:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendStreamChunkBestEffort(ctx context.Context, ch chan<- StreamChunk, chunk StreamChunk) {
	if !sendStreamChunk(ctx, ch, chunk) {
		return
	}
}

func (c *OpenAIClient) buildOpenAIStreamRequest(ctx context.Context, req ChatCompletionRequest) (*http.Request, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.config.ChatModel
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	var msgs []map[string]any
	if strings.TrimSpace(req.System) != "" {
		msgs = append(msgs, map[string]any{
			objects.FieldKeyRole:    "system",
			objects.FieldKeyContent: req.System,
		})
	}
	for _, m := range req.Messages {
		content := m.Content
		if strings.EqualFold(m.Role, "user") {
			sanitized, err := SanitizeUntrustedText(content)
			if err != nil {
				return nil, errfmt.Newf("sanitizing user prompt").Wrap(err)
			}
			content = sanitized
		}
		msgs = append(msgs, map[string]any{
			objects.FieldKeyRole:    m.Role,
			objects.FieldKeyContent: content,
		})
	}

	payload := map[string]any{
		"model":      model,
		"messages":   msgs,
		"max_tokens": maxTokens,
		"stream":     true,
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	} else if c.config.Temperature != nil {
		payload["temperature"] = *c.config.Temperature
	}
	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	} else if c.config.TopP != nil {
		payload["top_p"] = *c.config.TopP
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errfmt.Newf("failed to marshal stream payload").Wrap(err)
	}
	endpointURL := fmt.Sprintf("%s/chat/completions", strings.TrimSuffix(c.config.BaseURL, "/"))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return nil, errfmt.Newf("failed to create stream request").Wrap(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.config.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}
	return httpReq, nil
}

func streamOpenAISSE(ctx context.Context, resp *http.Response, ch chan<- StreamChunk) {
	defer close(ch)
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
	}()

	scanErr := forEachSSEDataLine(ctx, resp.Body, false, func(raw string) bool {
		if raw == "" {
			return true
		}
		if raw == "[DONE]" {
			sendStreamChunkBestEffort(ctx, ch, StreamChunk{Done: true})
			return false
		}
		var chunkPayload struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *TokenUsage `json:"usage,omitempty"`
		}
		if err := json.Unmarshal([]byte(raw), &chunkPayload); err != nil {
			return true
		}
		if len(chunkPayload.Choices) > 0 {
			delta := chunkPayload.Choices[0].Delta.Content
			if delta != "" || chunkPayload.Usage != nil {
				if !sendStreamChunk(ctx, ch, StreamChunk{
					Delta: delta,
					Usage: chunkPayload.Usage,
				}) {
					return false
				}
			}
		}
		return true
	})

	if scanErr != nil && ctx.Err() == nil {
		sendStreamChunkBestEffort(ctx, ch, StreamChunk{Err: scanErr, Done: true})
	}
}

// StreamChatCompletion streams SSE deltas from an OpenAI-compatible /chat/completions endpoint.
// Cancelling ctx immediately terminates the HTTP stream, closes the response body, and exits the worker goroutine.
func (c *OpenAIClient) StreamChatCompletion(ctx context.Context, req ChatCompletionRequest) (<-chan StreamChunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.shouldMock() {
		return nil, errfmt.Errorf("APIKey missing for %s; cannot stream chat completion", c.config.BaseURL)
	}

	httpReq, err := c.buildOpenAIStreamRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	streamHTTP := &http.Client{Timeout: llmHTTPTimeout(c.config.Timeout)}
	resp, err := streamHTTP.Do(httpReq)
	if err != nil {
		return nil, errfmt.Newf("stream request failed").Wrap(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		bodyText := readBoundedHTTPErrorBody(resp.Body)
		return nil, newHTTPStatusError(resp.StatusCode, bodyText, parseRetryAfter(resp.Header.Get("Retry-After")))
	}

	ch := make(chan StreamChunk, sseStreamChannelCap)
	goroutinelabels.NewGoroutine("llm_openai_stream", "stream openai-compatible SSE chunks").StartSimple(func() {
		streamOpenAISSE(ctx, resp, ch)
	})

	return ch, nil
}

// SubmitAsync starts a cancellable asynchronous completion on OpenAIClient.
func (c *OpenAIClient) SubmitAsync(ctx context.Context, req ChatCompletionRequest) (*InvocationHandle, error) {
	return submitAsyncWithClient(ctx, c, c.config.Provider, c.config.ChatModel, req)
}

// DefaultAsyncInvoker wraps any Client to provide the AsyncInvoker capability.
type DefaultAsyncInvoker struct {
	client   Client
	provider string
	model    string
}

// NewAsyncInvoker constructs an AsyncInvoker backed by client.
func NewAsyncInvoker(client Client, provider, model string) *DefaultAsyncInvoker {
	return &DefaultAsyncInvoker{
		client:   client,
		provider: provider,
		model:    model,
	}
}

// SubmitAsync launches a managed goroutine that collects either streaming chunks or a synchronous completion.
func (a *DefaultAsyncInvoker) SubmitAsync(ctx context.Context, req ChatCompletionRequest) (*InvocationHandle, error) {
	if a == nil || a.client == nil {
		return nil, errfmt.Errorf("async invoker client is nil")
	}
	return submitAsyncWithClient(ctx, a.client, a.provider, a.model, req)
}

func submitAsyncWithClient(parentCtx context.Context, client Client, provider, model string, req ChatCompletionRequest) (*InvocationHandle, error) {
	if err := parentCtx.Err(); err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithCancel(parentCtx)
	id := fmt.Sprintf("llm-async-%d", asyncInvocationSeq.Add(1))
	handle := &InvocationHandle{
		ID:     id,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	effectiveModel := strings.TrimSpace(req.Model)
	if effectiveModel == "" {
		effectiveModel = model
	}

	goroutinelabels.NewGoroutine("llm_async_invoke", "execute async LLM invocation").StartSimple(func() {
		defer close(handle.done)
		defer cancel()

		start := time.Now()
		var content string
		var usage TokenUsage
		var err error

		if streamer, ok := client.(StreamCompleter); ok {
			var ch <-chan StreamChunk
			ch, err = streamer.StreamChatCompletion(callCtx, req)
			if err == nil {
				var sb strings.Builder
				for chunk := range ch {
					if chunk.Err != nil {
						err = chunk.Err
						break
					}
					if chunk.Delta != "" {
						sb.WriteString(chunk.Delta)
					}
					if chunk.Usage != nil {
						usage = *chunk.Usage
					}
				}
				content = sb.String()
				if err == nil && callCtx.Err() != nil {
					err = callCtx.Err()
				}
			}
		} else {
			var promptParts []string
			sys := req.System
			for _, m := range req.Messages {
				if strings.EqualFold(m.Role, "system") && sys == "" {
					sys = m.Content
					continue
				}
				promptParts = append(promptParts, m.Content)
			}
			content, err = client.GenerateCompletion(callCtx, strings.Join(promptParts, "\n"), sys)
		}

		handle.mu.Lock()
		handle.result = ChatCompletionResult{
			Content:  content,
			Usage:    usage,
			Duration: time.Since(start),
			Provider: provider,
			Model:    effectiveModel,
		}
		handle.err = err
		handle.mu.Unlock()
	})

	return handle, nil
}

// forEachSSEDataLine scans SSE data lines from body and calls handle for each non-empty payload.
// Scanning stops when ctx is canceled, the stream ends, or handle returns false.
func forEachSSEDataLine(ctx context.Context, body io.Reader, skipDone bool, handle func(raw string) bool) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, sseScannerInitBufBytes), sseScannerMaxBufBytes)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || (skipDone && raw == "[DONE]") {
			continue
		}
		if !handle(raw) {
			return scanner.Err()
		}
	}
	return scanner.Err()
}
