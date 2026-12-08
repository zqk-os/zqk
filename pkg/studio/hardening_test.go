package studio

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStudioServer_ReadHeaderTimeoutConfigured(t *testing.T) {
	srv := NewServer(t.TempDir())
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	if srv.httpServer == nil {
		t.Fatal("expected httpServer to be initialized")
	}
	if srv.httpServer.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v, want > 0", srv.httpServer.ReadHeaderTimeout)
	}
}

func TestStudioInboxHandlers_RejectOversizedBodyWith413(t *testing.T) {
	srv := NewServer(t.TempDir())
	oversized := `{"message":"` + strings.Repeat("x", studioMaxWriteBodyBytes+1024) + `"}`

	cases := []struct {
		name    string
		handler http.HandlerFunc
		path    string
	}{
		{name: "ack", handler: srv.handleInboxAck, path: "/api/inbox/ack"},
		{name: "respond", handler: srv.handleInboxRespond, path: "/api/inbox/respond"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(oversized))
			req.Host = "127.0.0.1"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(HeaderStudioToken, srv.SessionToken())
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusRequestEntityTooLarge, rec.Body.String())
			}
		})
	}
}
