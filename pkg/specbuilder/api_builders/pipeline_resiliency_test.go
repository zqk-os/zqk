package api_builders

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestResiliencyInterceptor_RejectsOversizedRequestBody(t *testing.T) {
	t.Parallel()

	called := false
	rt := ResiliencyInterceptor(APISpec{MaxRetries: 2})(RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}))

	oversized := bytes.Repeat([]byte("a"), int(maxRetryRequestBodyBytes)+1)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.com/upload", bytes.NewReader(oversized))
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}

	resp, err := rt.RoundTrip(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected error for oversized retry request body, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum retry buffer size") {
		t.Fatalf("unexpected error: %v", err)
	}
	if called {
		t.Fatal("expected downstream RoundTripper not to be called when request body exceeds retry buffer limit")
	}
}

func TestResiliencyInterceptor_ContextCanceledDuringBackoff(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	attempts := 0
	rt := ResiliencyInterceptor(APISpec{MaxRetries: 5})(RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		attempts++
		cancel()
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader("unavailable")),
		}, nil
	}))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/retry", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}

	start := time.Now()
	resp, err := rt.RoundTrip(req)
	elapsed := time.Since(start)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected exactly 1 attempt before cancellation during backoff, got %d", attempts)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("expected immediate cancellation during backoff, took %v", elapsed)
	}
}
