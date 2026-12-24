package specbuilder

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

const maxRetryDrainBytes = 64 * 1024

func redactRequestURL(req *http.Request) string {
	if req == nil || req.URL == nil {
		return ""
	}
	u := *req.URL
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// telemetryTransport injects logging and telemetry.
type telemetryTransport struct {
	base http.RoundTripper
	name string
}

func newTelemetryTransport(base http.RoundTripper, name string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &telemetryTransport{base: base, name: name}
}

func (t *telemetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("http request is nil")
	}
	start := time.Now()

	logger := logging.GetLoggerFromProfile("system")
	safeURL := redactRequestURL(req)

	resp, err := t.base.RoundTrip(req)

	duration := time.Since(start)

	if err != nil {
		logging.Fluent(logger).Error("API Request Failed", err).
			String("api", t.name).
			String("method", req.Method).
			String("url", safeURL).
			String("duration", duration.String()).Log()
		return resp, err
	}

	statusCode := 0
	if resp != nil {
		statusCode = resp.StatusCode
	}
	logging.Fluent(logger).Info("API Request Completed").
		String("api", t.name).
		String("method", req.Method).
		String("url", safeURL).
		Int("status", statusCode).
		String("duration", duration.String()).Log()

	return resp, nil
}

// resiliencyTransport injects retries and backoffs.
type resiliencyTransport struct {
	base        http.RoundTripper
	retryPolicy RetryPolicy
}

func newResiliencyTransport(base http.RoundTripper, policy RetryPolicy) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &resiliencyTransport{base: base, retryPolicy: policy}
}

func drainAndCloseBody(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxRetryDrainBytes)); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := resp.Body.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (r *resiliencyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("http request is nil")
	}
	var resp *http.Response
	var err error

	maxRetries := r.retryPolicy.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 1 // Default to 1 attempt (no retries)
	}

	ctx := req.Context()
	for i := 0; i < maxRetries; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err = r.base.RoundTrip(req)
		if err == nil && resp != nil && resp.StatusCode < 500 {
			break
		}

		if i < maxRetries-1 {
			drainAndCloseBody(resp)
			if r.retryPolicy.Backoff > 0 {
				timer := time.NewTimer(r.retryPolicy.Backoff)
				select {
				case <-ctx.Done():
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
		}
	}

	return resp, err
}

// authTransport applies authentication strategies to the request.
type authTransport struct {
	base       http.RoundTripper
	strategies []AuthStrategy
}

func newAuthTransport(base http.RoundTripper, strategies []AuthStrategy) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &authTransport{base: base, strategies: strategies}
}

func (a *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("http request is nil")
	}
	clone := req.Clone(req.Context())

	for _, strategy := range a.strategies {
		if strategy == nil {
			continue
		}
		if err := strategy.Apply(clone); err != nil {
			return nil, err
		}
	}

	return a.base.RoundTrip(clone)
}
