package agentdelivery

import (
	"io"
	"net/http"
	"testing"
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
