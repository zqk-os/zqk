package specbuilder

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type trackingBody struct {
	*bytes.Reader
	closed *atomic.Int32
}

func (b *trackingBody) Close() error {
	b.closed.Add(1)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResiliencyTransport_ClosesRetriedBodiesAndHonorsContextCancel(t *testing.T) {
	t.Parallel()

	var closedCount atomic.Int32
	var attempts atomic.Int32
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := attempts.Add(1)
		status := http.StatusInternalServerError
		if n == 3 {
			status = http.StatusOK
		}
		return &http.Response{
			StatusCode: status,
			Body:       &trackingBody{Reader: bytes.NewReader([]byte("body")), closed: &closedCount},
		}, nil
	})

	rt := newResiliencyTransport(base, RetryPolicy{MaxRetries: 3, Backoff: time.Millisecond})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/api", nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if got := closedCount.Load(); got != 2 {
		t.Fatalf("expected 2 retried 5xx response bodies to be closed, got %d", got)
	}

	// Context cancellation during backoff must abort immediately instead of sleeping 5s.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	failAlways := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("err"))}, nil
	})
	rtSlow := newResiliencyTransport(failAlways, RetryPolicy{MaxRetries: 3, Backoff: 5 * time.Second})
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/slow", nil)
	start := time.Now()
	if _, err := rtSlow.RoundTrip(req2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("backoff did not honor context cancellation; took %v", time.Since(start))
	}
}

func TestMiddleware_RedactionAndNilGuards(t *testing.T) {
	t.Parallel()

	req, _ := http.NewRequest(http.MethodGet, "https://user:secret@example.com/v1/items?api_key=supersecret#frag", nil)
	got := redactRequestURL(req)
	if strings.Contains(got, "secret") || strings.Contains(got, "api_key") {
		t.Fatalf("expected credentials/query to be redacted, got %q", got)
	}
	if got != "https://example.com/v1/items" {
		t.Fatalf("unexpected redacted URL: %q", got)
	}

	if _, err := newTelemetryTransport(nil, "api").RoundTrip(nil); err == nil {
		t.Fatal("expected error for nil request in telemetryTransport")
	}
	if _, err := newResiliencyTransport(nil, RetryPolicy{}).RoundTrip(nil); err == nil {
		t.Fatal("expected error for nil request in resiliencyTransport")
	}
	if _, err := newAuthTransport(nil, []AuthStrategy{nil}).RoundTrip(nil); err == nil {
		t.Fatal("expected error for nil request in authTransport")
	}
	var nilClient *defaultAPIClient
	if _, err := nilClient.Do(req); err == nil {
		t.Fatal("expected error on nil defaultAPIClient")
	}
	if _, err := (&defaultAPIClient{client: &http.Client{}}).Do(nil); err == nil {
		t.Fatal("expected error on nil req in defaultAPIClient.Do")
	}
}
