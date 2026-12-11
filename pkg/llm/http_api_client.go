package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/specbuilder"
)

// HTTPStatusError represents a non-200 HTTP response from an LLM provider, preserving status code and Retry-After.
type HTTPStatusError struct {
	StatusCode int
	Body       string
	RetryAfter time.Duration
}

// Error formats the HTTP status error consistently with existing API error diagnostics.
func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("API error: status=%d body=%s", e.StatusCode, e.Body)
}

func newHTTPStatusError(statusCode int, body string, retryAfter time.Duration) *HTTPStatusError {
	return &HTTPStatusError{
		StatusCode: statusCode,
		Body:       body,
		RetryAfter: retryAfter,
	}
}

// parseRetryAfter parses an HTTP Retry-After header value (either delay-seconds or HTTP-date).
func parseRetryAfter(raw string) time.Duration {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// defaultLLMHTTPTimeout is used only when Config.Timeout is unset.
// Local Ollama DefaultConfig is 900s; the old 3m floor caused
// "Client.Timeout exceeded while awaiting headers" then static_mock.
// TRACK: follow-up in kernel backlog
const defaultLLMHTTPTimeout = 3 * time.Minute

func llmHTTPTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultLLMHTTPTimeout
	}
	return timeout
}

func newLLMAPIClient(name, baseURL string, timeout time.Duration) specbuilder.APIClient {
	spec := specbuilder.APISpec{
		Name:    name,
		BaseURL: baseURL,
		Timeout: llmHTTPTimeout(timeout),
		RetryPolicy: specbuilder.RetryPolicy{
			MaxRetries: 2,
			Backoff:    2 * time.Second,
		},
	}
	apiClient, err := specbuilder.NewBuilder().
		WithSpec(spec).
		WithTelemetry(true).
		WithResiliency(true).
		Build()
	if err != nil || apiClient == nil {
		apiClient, _ = specbuilder.NewBuilder().WithSpec(spec).Build()
	}
	return apiClient
}

func createJSONPostRequest(ctx context.Context, url string, payload any) (*http.Request, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errfmt.Newf("failed to marshal payload").Wrap(err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, errfmt.Newf("failed to create request").Wrap(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func executeHTTPRequest(client specbuilder.APIClient, req *http.Request) (*http.Response, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, errfmt.Newf("request failed").Wrap(err)
	}
	return resp, nil
}
