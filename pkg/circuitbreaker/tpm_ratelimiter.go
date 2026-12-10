package circuitbreaker

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// TPMRateLimiter manages token usage over time to prevent API 429 errors.
type TPMRateLimiter struct {
	mu         sync.Mutex
	tpm        int
	tokens     float64
	lastRefill time.Time
}

// NewTPMRateLimiter creates a new rate limiter that allows up to `tpm` Tokens Per Minute.
func NewTPMRateLimiter(tpm int) *TPMRateLimiter {
	return &TPMRateLimiter{
		tpm:        tpm,
		tokens:     float64(tpm),
		lastRefill: time.Now(),
	}
}

// Wait blocks until the requested number of tokens is available or the context is canceled.
func (rl *TPMRateLimiter) Wait(ctx context.Context, requestedTokens int) error {
	if rl == nil {
		return fmt.Errorf("tpm rate limiter is nil")
	}
	if rl.tpm <= 0 {
		return fmt.Errorf("invalid TPM rate limit %d: must be positive", rl.tpm)
	}
	if requestedTokens <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if requestedTokens > rl.tpm {
		// Cap to prevent deadlock if a single request exceeds TPM
		requestedTokens = rl.tpm
	}

	var waitTimer *time.Timer
	defer func() {
		if waitTimer != nil {
			waitTimer.Stop()
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		rl.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(rl.lastRefill)

		refillAmount := (float64(rl.tpm) / 60.0) * elapsed.Seconds()
		if refillAmount > 0 {
			rl.tokens += refillAmount
			if rl.tokens > float64(rl.tpm) {
				rl.tokens = float64(rl.tpm)
			}
			rl.lastRefill = now
		}

		if rl.tokens >= float64(requestedTokens) {
			rl.tokens -= float64(requestedTokens)
			rl.mu.Unlock()
			return nil
		}

		tokensNeeded := float64(requestedTokens) - rl.tokens
		waitSeconds := tokensNeeded / (float64(rl.tpm) / 60.0)
		waitDuration := time.Duration(waitSeconds * float64(time.Second))
		if waitDuration <= 0 {
			waitDuration = time.Millisecond
		}
		rl.mu.Unlock()

		if waitTimer == nil {
			waitTimer = time.NewTimer(waitDuration)
		} else {
			waitTimer.Reset(waitDuration)
		}
		select {
		case <-ctx.Done():
			if !waitTimer.Stop() {
				select {
				case <-waitTimer.C:
				default:
				}
			}
			return ctx.Err()
		case <-waitTimer.C:
			// Check again after waiting
		}
	}
}
