package circuitbreaker

import (
	"context"
	"testing"
)

func TestTPMRateLimiterSafetyGuards(t *testing.T) {
	var nilLimiter *TPMRateLimiter
	if err := nilLimiter.Wait(context.Background(), 10); err == nil {
		t.Fatalf("expected error on nil TPMRateLimiter.Wait")
	}

	if err := NewTPMRateLimiter(0).Wait(context.Background(), 10); err == nil {
		t.Fatalf("expected error on zero TPM rate limit")
	}
	if err := NewTPMRateLimiter(-100).Wait(context.Background(), 10); err == nil {
		t.Fatalf("expected error on negative TPM rate limit")
	}

	rl := NewTPMRateLimiter(60)
	if err := rl.Wait(nilContext, 0); err != nil {
		t.Fatalf("Wait(nil, 0) unexpected error: %v", err)
	}
	if err := rl.Wait(nilContext, -5); err != nil {
		t.Fatalf("Wait(nil, -5) unexpected error: %v", err)
	}
	if rl.tokens > 60 {
		t.Fatalf("negative requestedTokens must not inflate token bucket: got %v", rl.tokens)
	}

	// Exhaust bucket, then cancel context while waiting.
	if err := rl.Wait(context.Background(), 60); err != nil {
		t.Fatalf("drain Wait: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rl.Wait(ctx, 10); err == nil {
		t.Fatalf("expected context cancellation error")
	}
}
