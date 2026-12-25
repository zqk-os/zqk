package provider

import (
	"context"
	"errors"
	"math"
	"time"
)

func normalizeRetryParams(config *RetryConfig) (delay, maxDelay time.Duration, backoff float64) {
	delay = config.InitialDelay
	if delay < 0 {
		delay = 0
	}
	maxDelay = config.MaxDelay
	if maxDelay < 0 {
		maxDelay = 0
	}
	backoff = config.BackoffFactor
	if math.IsNaN(backoff) || math.IsInf(backoff, 0) || backoff <= 0 {
		backoff = 1.0
	}
	return delay, maxDelay, backoff
}

func isRetryableGraphError(graphErr *GraphError, retryableCodes []ErrorCode) bool {
	if graphErr.IsRetryable() {
		return true
	}
	for _, code := range retryableCodes {
		if graphErr.Code == code {
			return true
		}
	}
	return false
}

func waitForRetryDelay(ctx context.Context, delay time.Duration) error {
	retryTimer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		if !retryTimer.Stop() {
			select {
			case <-retryTimer.C:
			default:
			}
		}
		return &GraphError{
			Code:    ErrorCodeDeadlineExceeded,
			Message: "context cancelled during retry",
			Cause:   ctx.Err(),
		}
	case <-retryTimer.C:
		return nil
	}
}

func nextRetryDelay(delay, maxDelay time.Duration, backoff float64) time.Duration {
	nextNs := float64(delay) * backoff
	if math.IsNaN(nextNs) || math.IsInf(nextNs, 0) || nextNs >= float64(math.MaxInt64) {
		if maxDelay > 0 {
			return maxDelay
		}
		return time.Duration(math.MaxInt64)
	}
	next := time.Duration(nextNs)
	if maxDelay > 0 && next > maxDelay {
		return maxDelay
	}
	return next
}

// Retry executes a function with retry logic based on the provided configuration
func Retry(ctx context.Context, config *RetryConfig, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return &GraphError{
			Code:    ErrorCodeValidationFailed,
			Message: "retry function is nil",
		}
	}
	if config == nil {
		config = DefaultRetryConfig()
	}

	var lastErr error
	delay, maxDelay, backoff := normalizeRetryParams(config)

	for attempt := 0; attempt < config.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return &GraphError{
				Code:    ErrorCodeDeadlineExceeded,
				Message: "context cancelled",
				Cause:   ctx.Err(),
			}
		}

		err := fn()
		if err == nil {
			return nil
		}
		lastErr = err

		var graphErr *GraphError
		if !errors.As(err, &graphErr) {
			if ctx.Err() != nil {
				return &GraphError{
					Code:    ErrorCodeDeadlineExceeded,
					Message: "context cancelled",
					Cause:   ctx.Err(),
				}
			}
			return err
		}

		if !isRetryableGraphError(graphErr, config.RetryableErrors) {
			return err
		}

		if attempt == config.MaxAttempts-1 {
			break
		}

		if waitErr := waitForRetryDelay(ctx, delay); waitErr != nil {
			return waitErr
		}
		delay = nextRetryDelay(delay, maxDelay, backoff)
	}

	return &GraphError{
		Code:    ErrorCodeRetryExhausted,
		Message: "retry attempts exhausted",
		Cause:   lastErr,
	}
}

// WithTimeout wraps a context with a timeout if not already set
func WithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		// Context already has a deadline, return as-is
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}
