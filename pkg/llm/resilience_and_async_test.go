package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestResilientClient_CircuitBreakerFailFastAndFallbackChain(t *testing.T) {
	t.Parallel()

	var primaryCalls atomic.Int32
	primary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
			primaryCalls.Add(1)
			return "", errors.New("connection refused")
		},
	}
	secondary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
			return "", errors.New("secondary 503")
		},
	}
	tertiary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
			return "tertiary-ok", nil
		},
	}

	cb := NewCircuitBreaker("http://127.0.0.1:19999/v1", CircuitBreakerConfig{
		FailureThreshold: 2,
		ResetTimeout:     time.Minute,
	})

	// 1. Fail-closed without fallbacks: breaker opens after 2 failures, next call fails fast with ErrCircuitOpen.
	fc := NewResilientClient(primary, nil, 50*time.Millisecond).
		WithCircuitBreaker(cb).
		WithMetadata("ollama", "qwen", TimeoutSourceDefaultLocal)
	fc.maxRetries = 2
	fc.retryDelay = time.Millisecond

	_, err := fc.GenerateCompletion(context.Background(), "hi", "")
	if err == nil {
		t.Fatal("expected fail-closed error")
	}
	if !strings.Contains(err.Error(), "open") {
		t.Fatalf("expected breaker state in error, got %v", err)
	}
	callsBeforeOpen := primaryCalls.Load()

	// Next call must fail fast without touching primary.
	_, err = fc.GenerateCompletion(context.Background(), "hi again", "")
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen when breaker is open, got %v", err)
	}
	if primaryCalls.Load() != callsBeforeOpen {
		t.Fatalf("expected 0 additional primary calls while breaker open, got %d", primaryCalls.Load()-callsBeforeOpen)
	}

	// 2. Ordered fallback chain: primary (breaker open) -> secondary (fails) -> tertiary (succeeds).
	chained := NewResilientClient(primary, secondary, 50*time.Millisecond).
		WithCircuitBreaker(cb).
		WithFallbacks(tertiary)
	chained.maxRetries = 1
	chained.retryDelay = time.Millisecond

	out, err := chained.GenerateCompletion(context.Background(), "hi", "")
	if err != nil {
		t.Fatalf("expected tertiary fallback to succeed, got %v", err)
	}
	if out != "tertiary-ok" {
		t.Fatalf("got %q, want tertiary-ok", out)
	}
}

func TestResilientClient_RetryAfterAndNoRetryOn4xx(t *testing.T) {
	t.Parallel()

	// 1. Retry-After respected on HTTP 429
	var attempts atomic.Int32
	primary429 := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
			if attempts.Add(1) == 1 {
				return "", newHTTPStatusError(http.StatusTooManyRequests, "rate limited", 40*time.Millisecond)
			}
			return "recovered", nil
		},
	}
	rc := NewResilientClient(primary429, nil, time.Second)
	rc.maxRetries = 3
	rc.retryDelay = 2 * time.Millisecond
	rc.jitterFn = func(d time.Duration) time.Duration { return d }

	start := time.Now()
	out, err := rc.GenerateCompletion(context.Background(), "hello", "")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected recovery after 429 Retry-After, got %v", err)
	}
	if out != "recovered" {
		t.Fatalf("got %q, want recovered", out)
	}
	if elapsed < 35*time.Millisecond {
		t.Fatalf("expected Retry-After delay >= 35ms, elapsed=%v", elapsed)
	}

	// 2. 4xx (401/403/404/422) must never be retried
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity} {
		var calls atomic.Int32
		p := &MockLLMClient{
			GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
				calls.Add(1)
				return "", newHTTPStatusError(code, "client error", 0)
			},
		}
		client := NewResilientClient(p, nil, time.Second)
		client.maxRetries = 3
		client.retryDelay = time.Millisecond
		_, err := client.GenerateCompletion(context.Background(), "hello", "")
		if err == nil {
			t.Fatalf("status %d should fail", code)
		}
		if calls.Load() != 1 {
			t.Fatalf("status %d called %d times, want 1 (no retry)", code, calls.Load())
		}
	}
}

func TestResilientClient_BoundedConcurrencySemaphore(t *testing.T) {
	t.Parallel()

	var inFlight atomic.Int32
	var maxObserved atomic.Int32
	started := make(chan struct{}, 4)
	release := make(chan struct{})

	primary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, prompt string, system string) (string, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxObserved.Load()
				if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
					break
				}
			}
			started <- struct{}{}
			select {
			case <-release:
				inFlight.Add(-1)
				return "ok", nil
			case <-ctx.Done():
				inFlight.Add(-1)
				return "", ctx.Err()
			}
		},
	}

	rc := NewResilientClient(primary, nil, time.Second).WithMaxConcurrent(2)
	rc.maxRetries = 1

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("llm_sem_test", "bounded concurrency worker").StartSimple(func() {
			defer wg.Done()
			_, _ = rc.GenerateCompletion(context.Background(), "work", "")
		})
	}
	<-started
	<-started

	// 3rd concurrent caller with short ctx deadline must fail waiting on semaphore (respecting ctx.Done()).
	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := rc.GenerateCompletion(shortCtx, "blocked", "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded while semaphore full, got %v", err)
	}

	close(release)
	wg.Wait()

	if maxObserved.Load() > 2 {
		t.Fatalf("max concurrent observed = %d, want <= 2", maxObserved.Load())
	}
}

func TestOpenAIStreamAndAsyncCancellation_ZeroGoroutineLeak(t *testing.T) {
	// Start an SSE server that streams one chunk then hangs until client cancels.
	serverDone := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"part1"}}]}`)
		_, _ = fmt.Fprintln(w)
		if flusher != nil {
			flusher.Flush()
		}
		if r.Header.Get("X-Test-Finish") == "1" {
			_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"-part2"}}]}`)
			_, _ = fmt.Fprintln(w)
			_, _ = fmt.Fprintln(w, `data: [DONE]`)
			_, _ = fmt.Fprintln(w)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		<-r.Context().Done()
		serverDone <- struct{}{}
	}))
	defer srv.Close()

	baseGoroutines := runtime.NumGoroutine()
	client := NewOpenAIClient(context.Background(), &Config{
		Provider:  "openai",
		BaseURL:   srv.URL,
		APIKey:    "test-key",
		ChatModel: "gpt-4o-mini",
		Timeout:   5 * time.Second,
	})

	// 1. Streaming cancellation closes channel and cleans up goroutine + HTTP body.
	streamCtx, cancelStream := context.WithCancel(context.Background())
	ch, err := client.StreamChatCompletion(streamCtx, ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "stream me"}},
	})
	if err != nil {
		t.Fatalf("StreamChatCompletion failed: %v", err)
	}
	first := <-ch
	if first.Delta != "part1" {
		t.Fatalf("first delta = %q, want part1", first.Delta)
	}
	cancelStream()
	// Drain channel until closed.
	for range ch {
	}

	// 2. Async cancellation cleans up worker goroutine cleanly.
	handle, err := client.SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "async me"}},
	})
	if err != nil {
		t.Fatalf("SubmitAsync failed: %v", err)
	}
	handle.Cancel()
	select {
	case <-handle.Done():
	case <-time.After(time.Second):
		t.Fatal("InvocationHandle.Done() did not close after Cancel()")
	}

	// Wait deterministically for HTTP server handler goroutines to settle and verify no goroutine leak.
	pollCtx, pollCancel := context.WithTimeout(context.Background(), time.Second)
	defer pollCancel()
	if err := testkit.EventuallyWithContext(pollCtx, 10*time.Millisecond, func(context.Context) (bool, error) {
		return runtime.NumGoroutine() <= baseGoroutines+4, nil
	}); err != nil {
		if after := runtime.NumGoroutine(); after > baseGoroutines+6 {
			t.Fatalf("potential goroutine leak: before=%d after=%d", baseGoroutines, after)
		}
	}
}
