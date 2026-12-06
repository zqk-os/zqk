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

func TestResiliencyInterceptorRejectsOversizedBody(t *testing.T) {
	interceptor := ResiliencyInterceptor(APISpec{MaxRetries: 2})
	rt := interceptor(RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("underlying RoundTrip should not be invoked for oversized body")
		return nil, nil
	}))

	oversized := bytes.NewReader(make([]byte, (10<<20)+1))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.invalid/upload", oversized)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, err := rt.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "exceeds resiliency buffer limit") {
		t.Fatalf("expected oversized body error, got %v", err)
	}
}

func TestResiliencyInterceptorHonorsContextCancellationDuringBackoff(t *testing.T) {
	calls := 0
	interceptor := ResiliencyInterceptor(APISpec{MaxRetries: 10})
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	rt := interceptor(RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader("busy")),
		}, nil
	}))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.invalid/status", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	start := time.Now()
	_, err = rt.RoundTrip(req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("backoff ignored context cancellation: took %v", elapsed)
	}
	if calls != 1 {
		t.Fatalf("expected 1 attempt before cancel, got %d", calls)
	}
}
