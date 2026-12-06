package adapters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/types"
)

func TestHTTPAndCommandAdapters_SafetyGuards(t *testing.T) {
	var nilHTTP *HTTPAdapter
	if err := nilHTTP.Send(context.Background(), types.Message{}, types.Action{Endpoint: "http://example.com"}); err == nil {
		t.Fatal("expected error for nil HTTPAdapter.Send")
	}
	zeroHTTP := &HTTPAdapter{}
	if err := zeroHTTP.Send(context.Background(), types.Message{}, types.Action{Endpoint: "http://example.com"}); err == nil {
		t.Fatal("expected error for uninitialized HTTPAdapter.Send")
	}

	httpAd := NewHTTPAdapter(nil)
	for _, bad := range []string{"http://", "https://", "http:///only-path", "://bad"} {
		if err := httpAd.Validate(types.Action{Endpoint: bad}); err == nil {
			t.Errorf("expected Validate to reject malformed endpoint %q", bad)
		}
	}

	// UTF-8 safe header casing
	hdr := httpAd.toHeaderCase("école_id")
	if !utf8.ValidString(hdr) || hdr != "École-Id" {
		t.Fatalf("expected valid UTF-8 header case École-Id, got %q", hdr)
	}

	// Oversized error response body is bounded to maxWebhookResponseSnippetBytes
	bigBody := strings.Repeat("x", maxWebhookResponseSnippetBytes*4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(bigBody))
	}))
	t.Cleanup(srv.Close)
	err := httpAd.Send(context.Background(), types.Message{Payload: map[string]any{"k": "v"}}, types.Action{Endpoint: srv.URL})
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
	if len(err.Error()) > maxWebhookResponseSnippetBytes+128 {
		t.Fatalf("expected bounded error response snippet, got len=%d", len(err.Error()))
	}

	var nilCmd *CommandAdapter
	if err := nilCmd.Send(context.Background(), types.Message{}, types.Action{Endpoint: "true"}); err == nil {
		t.Fatal("expected error for nil CommandAdapter.Send")
	}
}
