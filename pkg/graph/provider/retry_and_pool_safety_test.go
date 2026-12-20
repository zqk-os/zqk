package provider

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestRetryAndBasePool_SafetyGuards(t *testing.T) {
	// Nil fn and nil ctx must not panic.
	if err := Retry(nilContext, nil, nil); err == nil {
		t.Fatal("expected error for nil retry function")
	}

	// Wrapped retryable *GraphError must be unwrapped via errors.As and retried.
	attempts := 0
	cfg := &RetryConfig{
		MaxAttempts:   3,
		InitialDelay:  time.Millisecond,
		MaxDelay:      5 * time.Millisecond,
		BackoffFactor: math.NaN(), // NaN backoff must clamp safely instead of wrapping negative
	}
	err := Retry(nilContext, cfg, func() error {
		attempts++
		if attempts < 2 {
			return fmt.Errorf("wrapped: %w", &GraphError{Code: ErrorCodeTimeout, Message: "transient"})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected wrapped retryable GraphError to succeed on retry, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("got %d attempts, want 2", attempts)
	}

	// WithTimeout(nil, ...) must not panic.
	c, cancel := WithTimeout(nilContext, time.Second)
	defer cancel()
	if _, ok := c.Deadline(); !ok {
		t.Fatal("expected deadline on WithTimeout(nil, 1s)")
	}

	// NewBasePool(nil, ...) must not panic.
	pool := NewBasePool(nil, 2)
	if pool == nil {
		t.Fatal("expected non-nil BasePool")
	}
	if _, err := pool.GetConnection(nilContext, nil); err == nil {
		t.Fatal("expected error for nil createFn")
	}

	var nilPool *BasePool
	if _, err := nilPool.GetConnection(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil BasePool.GetConnection")
	}
}
