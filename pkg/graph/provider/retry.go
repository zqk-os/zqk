package provider

import (
	"context"
	"errors"
	"math"
	"time"
)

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
	delay := config.InitialDelay
	if delay < 0 {
		delay = 0
	}
	maxDelay := config.MaxDelay
	if maxDelay < 0 {
		maxDelay = 0
	}
	backoff := config.BackoffFactor
	if math.IsNaN(backoff) || math.IsInf(backoff, 0) || backoff <= 0 {
		backoff = 1.0
	}

	for attempt := 0; attempt < config.MaxAttempts; attempt++ {
		// Check context cancellation
		if ctx.Err() != nil {
			return &GraphError{
				Code:    ErrorCodeDeadlineExceeded,
				Message: "context cancelled",
				Cause:   ctx.Err(),
			}
		}

		// Execute the function
		err := fn()
		if err == nil {
			return nil // Success
		}

		lastErr = err

		// Check if error is retryable (supports wrapped *GraphError)
		var graphErr *GraphError
		if !errors.As(err, &graphErr) {
			// Not a GraphError, check if it's a timeout or context error
			if ctx.Err() != nil {
				return &GraphError{
					Code:    ErrorCodeDeadlineExceeded,
					Message: "context cancelled",
					Cause:   ctx.Err(),
				}
			}
			// Non-retryable error, return immediately
			return err
		}

		// Check if this error code is retryable
		if !graphErr.IsRetryable() {
			// Check if it's in the retryable list
			retryable := false
			for _, code := range config.RetryableErrors {
				if graphErr.Code == code {
					retryable = true
					break
				}
			}
			if !retryable {
				return err // Not retryable
			}
		}

		// Last attempt, don't wait
		if attempt == config.MaxAttempts-1 {
			break
		}

		// Wait before retry using an explicitly stopped timer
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
			// Continue to next attempt
		}

		// Exponential backoff with overflow/NaN protection
		nextNs := float64(delay) * backoff
		if math.IsNaN(nextNs) || math.IsInf(nextNs, 0) || nextNs >= float64(math.MaxInt64) {
			if maxDelay > 0 {
				delay = maxDelay
			} else {
				delay = time.Duration(math.MaxInt64)
			}
		} else {
			delay = time.Duration(nextNs)
			if maxDelay > 0 && delay > maxDelay {
				delay = maxDelay
			}
		}
	}

	// All retries exhausted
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
