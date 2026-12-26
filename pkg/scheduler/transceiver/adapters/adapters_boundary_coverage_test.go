package adapters

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/types"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type errReadCloser struct {
	err error
}

func (e errReadCloser) Read([]byte) (int, error) {
	return 0, e.err
}

func (e errReadCloser) Close() error {
	return nil
}

func TestCommandAdapter_BoundaryPaths(t *testing.T) {
	t.Parallel()

	cmd := NewCommandAdapter(nil)

	if err := cmd.Validate(types.Action{Endpoint: "true"}); err != nil {
		t.Fatalf("expected valid command action, got %v", err)
	}

	// Unmarshalable payload triggers prepareSendContextAndPayload error.
	if err := cmd.Send(context.Background(), types.Message{Payload: map[string]any{"bad": make(chan int)}}, types.Action{Endpoint: "true"}); err == nil {
		t.Fatal("expected marshal error for channel payload")
	}

	// Nil context defaults to background context and stdout logging branch executes.
	var nilCtx context.Context
	if err := cmd.Send(nilCtx, types.Message{Payload: map[string]any{"k": "v"}}, types.Action{
		Endpoint: "echo hello",
		Timeout:  5 * time.Second,
	}); err != nil {
		t.Fatalf("expected echo command success, got %v", err)
	}

	// Non-zero exit with stderr populates error message from stderr.
	err := cmd.Send(context.Background(), types.Message{Payload: map[string]any{"ok": true}}, types.Action{
		Endpoint: "sh -c 'echo boom-stderr >&2; exit 1'",
	})
	if err == nil || !strings.Contains(err.Error(), "boom-stderr") {
		t.Fatalf("expected stderr error message, got %v", err)
	}

	// Non-zero exit with stdout only falls back from empty stderr to stdout.
	err = cmd.Send(context.Background(), types.Message{Payload: map[string]any{"ok": true}}, types.Action{
		Endpoint: "sh -c 'echo boom-stdout; exit 1'",
	})
	if err == nil || !strings.Contains(err.Error(), "boom-stdout") {
		t.Fatalf("expected stdout fallback error message, got %v", err)
	}
}

func TestHTTPAdapter_BoundaryPaths(t *testing.T) {
	t.Parallel()

	ad := NewHTTPAdapter(nil)

	// Unmarshalable payload triggers prepareSendContextAndPayload error.
	if err := ad.Send(context.Background(), types.Message{Payload: map[string]any{"bad": make(chan int)}}, types.Action{
		Endpoint: "http://127.0.0.1:8080/hook",
	}); err == nil {
		t.Fatal("expected marshal error for channel payload")
	}

	// Malformed endpoint URL triggers http.NewRequestWithContext error.
	if err := ad.Send(context.Background(), types.Message{Payload: map[string]any{"ok": true}}, types.Action{
		Endpoint: "http://[::1]:namedport",
	}); err == nil {
		t.Fatal("expected NewRequestWithContext error for invalid URL")
	}

	// Transport failure triggers client.Do error path.
	errClient := NewHTTPAdapter(nil)
	errClient.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed")
		}),
	}
	if err := errClient.Send(context.Background(), types.Message{Payload: map[string]any{"ok": true}}, types.Action{
		Endpoint: "http://example.invalid/hook",
	}); err == nil || !strings.Contains(err.Error(), "webhook request failed") {
		t.Fatalf("expected webhook request failed error, got %v", err)
	}

	// Response body read error is swallowed cleanly while 2xx still succeeds.
	readErrClient := NewHTTPAdapter(nil)
	readErrClient.client = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       errReadCloser{err: io.ErrUnexpectedEOF},
				Header:     make(http.Header),
			}, nil
		}),
	}
	if err := readErrClient.Send(context.Background(), types.Message{Payload: map[string]any{"ok": true}}, types.Action{
		Endpoint: "http://example.invalid/hook",
	}); err != nil {
		t.Fatalf("expected 200 OK despite body read error, got %v", err)
	}

	// Unset env var credential reference falls through to raw string.
	if got := ad.resolveCredentials("$ZQK_ADAPTERS_UNSET_ENV_VAR_TEST"); got != "$ZQK_ADAPTERS_UNSET_ENV_VAR_TEST" {
		t.Fatalf("expected raw fallback for unset env var, got %q", got)
	}
}
