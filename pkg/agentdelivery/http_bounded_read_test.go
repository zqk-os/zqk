package agentdelivery

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/specbuilder"
)

type countingInfiniteReader struct {
	readBytes int64
	closed    bool
}

func (r *countingInfiniteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	r.readBytes += int64(len(p))
	return len(p), nil
}

func (r *countingInfiniteReader) Close() error {
	r.closed = true
	return nil
}

func TestFinishHTTPDelivery_BoundsBodyDrain(t *testing.T) {
	body := &countingInfiniteReader{}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       body,
	}

	res, err := finishHTTPDelivery("http://example.invalid/hook", resp)
	if err != nil {
		t.Fatalf("finishHTTPDelivery unexpected error: %v", err)
	}
	if res.HTTPStatusCode != http.StatusOK {
		t.Fatalf("HTTPStatusCode = %d, want 200", res.HTTPStatusCode)
	}
	if !body.closed {
		t.Fatal("expected response body to be closed")
	}
	if body.readBytes > maxHTTPDiscardBytes {
		t.Fatalf("drained %d bytes, want <= %d", body.readBytes, maxHTTPDiscardBytes)
	}
	if body.readBytes != maxHTTPDiscardBytes {
		t.Fatalf("drained %d bytes, want %d", body.readBytes, maxHTTPDiscardBytes)
	}
	var _ io.ReadCloser = body
}

type failingReadCloser struct {
	readErr  error
	closeErr error
}

func (f failingReadCloser) Read([]byte) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	return 0, io.EOF
}

func (f failingReadCloser) Close() error {
	return f.closeErr
}

func TestFinishHTTPDelivery_HandlesDrainAndCloseErrorsExplicitly(t *testing.T) {
	t.Parallel()

	readErr := errors.New("injected read failure")
	closeErr := errors.New("injected close failure")

	res, err := finishHTTPDelivery("http://example.invalid/hook", &http.Response{
		StatusCode: http.StatusOK,
		Body:       failingReadCloser{readErr: readErr, closeErr: closeErr},
	})
	if res.HTTPStatusCode != http.StatusOK {
		t.Fatalf("HTTPStatusCode = %d, want 200", res.HTTPStatusCode)
	}
	if !errors.Is(err, readErr) || !errors.Is(err, closeErr) {
		t.Fatalf("expected joined drain and close errors, got %v", err)
	}

	_, errNon2xx := finishHTTPDelivery("http://example.invalid/hook", &http.Response{
		StatusCode: http.StatusBadGateway,
		Body:       failingReadCloser{closeErr: closeErr},
	})
	if errNon2xx == nil || !strings.Contains(errNon2xx.Error(), "502") || !errors.Is(errNon2xx, closeErr) {
		t.Fatalf("expected joined status and close error, got %v", errNon2xx)
	}
}

func TestBuildDefaultAPISpecHTTPClient_HandlesBuilderErrorsExplicitly(t *testing.T) {
	t.Parallel()

	failBuild := func(specbuilder.APISpec) (specbuilder.APIClient, error) {
		return nil, errors.New("builder failed")
	}
	okBuild := func(spec specbuilder.APISpec) (specbuilder.APIClient, error) {
		return specbuilder.NewBuilder().WithSpec(spec).Build()
	}

	gotFallback := buildDefaultAPISpecHTTPClient(failBuild, okBuild)
	if gotFallback == nil {
		t.Fatal("expected non-nil fallback APIClient")
	}

	gotStdlib := buildDefaultAPISpecHTTPClient(failBuild, failBuild)
	httpClient, ok := gotStdlib.(*http.Client)
	if !ok || httpClient == nil || httpClient.Timeout <= 0 {
		t.Fatalf("expected stdlib *http.Client fallback with positive timeout, got %#v", gotStdlib)
	}
}
