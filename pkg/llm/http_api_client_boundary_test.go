package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type stubBodyReader struct {
	data []byte
	err  error
	done bool
}

func (r *stubBodyReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	n := copy(p, r.data)
	return n, r.err
}

type stubDoClient struct {
	resp *http.Response
	err  error
}

func (c stubDoClient) Do(*http.Request) (*http.Response, error) {
	return c.resp, c.err
}

func TestReadBoundedHTTPErrorBody_BoundaryPaths(t *testing.T) {
	t.Parallel()

	if got := readBoundedHTTPErrorBody(nil); got != "" {
		t.Fatalf("nil body = %q, want empty", got)
	}

	emptyErrReader := &stubBodyReader{err: errors.New("read boom")}
	if got := readBoundedHTTPErrorBody(emptyErrReader); got != "" {
		t.Fatalf("zero-byte error body = %q, want empty", got)
	}

	partialErrReader := &stubBodyReader{data: []byte("partial-err"), err: errors.New("truncated")}
	if got := readBoundedHTTPErrorBody(partialErrReader); got != "partial-err" {
		t.Fatalf("partial error body = %q, want %q", got, "partial-err")
	}

	okReader := strings.NewReader("clean-error-body")
	if got := readBoundedHTTPErrorBody(okReader); got != "clean-error-body" {
		t.Fatalf("clean body = %q, want %q", got, "clean-error-body")
	}
}

func TestHTTPAPIClient_HelpersAndErrorPaths(t *testing.T) {
	t.Parallel()

	statusErr := newHTTPStatusError(http.StatusTooManyRequests, "rate limited", 3*time.Second)
	if !strings.Contains(statusErr.Error(), "status=429") || statusErr.RetryAfter != 3*time.Second {
		t.Fatalf("unexpected HTTPStatusError: %+v", statusErr)
	}

	futureDate := time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)
	pastDate := time.Now().Add(-30 * time.Second).UTC().Format(http.TimeFormat)
	if parseRetryAfter("") != 0 || parseRetryAfter("0") != 0 || parseRetryAfter("-5") != 0 {
		t.Fatal("expected non-positive retry-after values to return 0")
	}
	if parseRetryAfter("7") != 7*time.Second {
		t.Fatalf("expected 7s retry-after, got %v", parseRetryAfter("7"))
	}
	if parseRetryAfter(futureDate) <= 0 || parseRetryAfter(pastDate) != 0 || parseRetryAfter("invalid") != 0 {
		t.Fatal("unexpected HTTP-date retry-after parsing result")
	}

	if llmHTTPTimeout(0) != defaultLLMHTTPTimeout || llmHTTPTimeout(5*time.Second) != 5*time.Second {
		t.Fatal("unexpected llmHTTPTimeout result")
	}

	ctx := context.Background()
	if _, err := createJSONPostRequest(ctx, "http://127.0.0.1:1/v1", make(chan int)); err == nil {
		t.Fatal("expected marshal error for channel payload")
	}
	if _, err := createJSONPostRequest(ctx, "://bad-url", map[string]string{"k": "v"}); err == nil {
		t.Fatal("expected request creation error for malformed URL")
	}
	req, err := createJSONPostRequest(ctx, "http://127.0.0.1:1/v1", map[string]string{"k": "v"})
	if err != nil || req.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected valid JSON post request: req=%v err=%v", req, err)
	}

	if _, err := executeHTTPRequest(stubDoClient{err: errors.New("dial fail")}, req); err == nil {
		t.Fatal("expected executeHTTPRequest error")
	}
	expectedResp := &http.Response{StatusCode: http.StatusOK}
	gotResp, err := executeHTTPRequest(stubDoClient{resp: expectedResp}, req)
	if err != nil || gotResp != expectedResp {
		t.Fatalf("executeHTTPRequest success = (%v, %v)", gotResp, err)
	}
}
