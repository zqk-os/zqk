package api_builders

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	// DefaultMaxRetryBodyBytes caps the request body buffered for retry replay.
	DefaultMaxRetryBodyBytes int64 = 10 << 20
	maxRetryBackoff                = 30 * time.Second
)

// APISpec defines the configuration for an external API integration.
type APISpec struct {
	Name       string
	BaseURL    string
	Timeout    time.Duration
	MaxRetries int
}

// RoundTripFunc is a signature that matches http.RoundTripper.RoundTrip.
type RoundTripFunc func(req *http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// Interceptor defines a middleware for the HTTP pipeline.
type Interceptor func(next http.RoundTripper) http.RoundTripper

// TelemetryInterceptor injects standard logging.Fluent metrics for observability.
func TelemetryInterceptor(spec APISpec) Interceptor {
	return func(next http.RoundTripper) http.RoundTripper {
		return RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if next == nil {
				return nil, errors.New("next round tripper is nil")
			}
			if req == nil {
				return nil, errors.New("http request is nil")
			}
			start := time.Now()
			logger := logging.GetLoggerFromContext(req.Context())
			reqURL := ""
			if req.URL != nil {
				reqURL = req.URL.String()
			}

			logging.FluentEvent(logger).
				Info(fmt.Sprintf("%s_request_start", spec.Name)).
				URL(reqURL).
				Log()

			resp, err := next.RoundTrip(req)

			duration := time.Since(start)

			if err != nil {
				logging.FluentEvent(logger).
					Error(fmt.Sprintf("%s_request_failure", spec.Name), err).
					Int("latency_ms", int(duration.Milliseconds())).
					Log()
			} else if resp != nil {
				logging.FluentEvent(logger).
					Info(fmt.Sprintf("%s_request_success", spec.Name)).
					Int("latency_ms", int(duration.Milliseconds())).
					Int("status_code", resp.StatusCode).
					Log()
			}

			return resp, err
		})
	}
}

// ResiliencyInterceptor handles basic retries for 429s or 5xxs.
func ResiliencyInterceptor(spec APISpec) Interceptor {
	return func(next http.RoundTripper) http.RoundTripper {
		return RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if next == nil {
				return nil, errors.New("next round tripper is nil")
			}
			if req == nil {
				return nil, errors.New("http request is nil")
			}
			var resp *http.Response
			var err error

			maxRetries := spec.MaxRetries
			if maxRetries <= 0 {
				maxRetries = 1
			}

			// Read body into memory with a strict upper bound to allow retries safely.
			var bodyBytes []byte
			if req.Body != nil {
				bodyBytes, err = io.ReadAll(io.LimitReader(req.Body, DefaultMaxRetryBodyBytes+1))
				_ = req.Body.Close()
				if err != nil {
					return nil, fmt.Errorf("failed to read request body for resiliency: %w", err)
				}
				if int64(len(bodyBytes)) > DefaultMaxRetryBodyBytes {
					return nil, fmt.Errorf("request body exceeds retry buffer limit of %d bytes", DefaultMaxRetryBodyBytes)
				}
			}

			for i := 0; i < maxRetries; i++ {
				if ctxErr := req.Context().Err(); ctxErr != nil {
					return nil, ctxErr
				}

				// Clone request for retry
				clonedReq := req.Clone(req.Context())
				if len(bodyBytes) > 0 {
					clonedReq.Body = io.NopCloser(bytes.NewReader(bodyBytes))
					clonedReq.GetBody = func() (io.ReadCloser, error) {
						return io.NopCloser(bytes.NewReader(bodyBytes)), nil
					}
				}

				resp, err = next.RoundTrip(clonedReq)
				if err == nil && resp != nil && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
					break
				}

				if i < maxRetries-1 {
					if resp != nil && resp.Body != nil {
						_ = resp.Body.Close()
					}
					shift := i
					if shift > 10 {
						shift = 10
					}
					backoff := time.Duration(1<<shift) * 100 * time.Millisecond
					if backoff > maxRetryBackoff {
						backoff = maxRetryBackoff
					}
					timer := time.NewTimer(backoff)
					select {
					case <-req.Context().Done():
						timer.Stop()
						return nil, req.Context().Err()
					case <-timer.C:
					}
				}
			}

			return resp, err
		})
	}
}

// BuildPipeline creates an http.Client with the provided interceptors wrapped around the base transport.
func BuildPipeline(baseTransport http.RoundTripper, spec APISpec, interceptors ...Interceptor) *http.Client {
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}

	transport := baseTransport
	// Apply in reverse order so the first interceptor is the outermost
	for i := len(interceptors) - 1; i >= 0; i-- {
		if interceptors[i] == nil {
			continue
		}
		transport = interceptors[i](transport)
	}

	return &http.Client{
		Transport: transport,
		Timeout:   spec.Timeout,
	}
}
