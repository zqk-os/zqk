package api_builders

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestResiliencyInterceptorHonorsContextCancellationDuringBackoff(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	rt := ResiliencyInterceptor(APISpec{Name: "cancel-test", MaxRetries: 5})(
		RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			attempts++
			cancel()
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("busy")),
			}, nil
		}),
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/api", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext failed: %v", err)
	}

	start := time.Now()
	_, err = rt.RoundTrip(req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt before cancel, got %d", attempts)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("backoff did not cancel promptly: took %v", elapsed)
	}
}

func TestPipelineNilGuardsAndNilInterceptor(t *testing.T) {
	t.Parallel()

	if _, err := TelemetryInterceptor(APISpec{Name: "t"})(nil).RoundTrip(nil); err == nil {
		t.Fatal("expected error for nil next round tripper in TelemetryInterceptor")
	}
	if _, err := ResiliencyInterceptor(APISpec{Name: "r"})(nil).RoundTrip(nil); err == nil {
		t.Fatal("expected error for nil next round tripper in ResiliencyInterceptor")
	}

	// Nil response with nil error must not panic in either interceptor.
	nilRespRT := RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, nil
	})
	client := BuildPipeline(nilRespRT, APISpec{Name: "nil-resp", MaxRetries: 1}, nil, TelemetryInterceptor(APISpec{Name: "nil-resp"}), ResiliencyInterceptor(APISpec{Name: "nil-resp", MaxRetries: 1}))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.test/nil", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext failed: %v", err)
	}
	resp, err := client.Transport.RoundTrip(req)
	if err != nil || resp != nil {
		t.Fatalf("expected (nil, nil) without panic, got (%v, %v)", resp, err)
	}
}
