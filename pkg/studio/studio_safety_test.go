package studio

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStudio_SafetyBoundsUTF8AndNilGuards(t *testing.T) {
	t.Run("truncateText preserves UTF-8 runes and handles non-positive max", func(t *testing.T) {
		if got := replyAckTruncation.Apply("hello", 0); got != "" {
			t.Fatalf("expected empty string for max=0, got %q", got)
		}
		if got := replyAckTruncation.Apply("hello", -5); got != "" {
			t.Fatalf("expected empty string for max=-5, got %q", got)
		}
		got := replyAckTruncation.Apply("🚀✨🎯🔥", 2)
		if !utf8.ValidString(got) || got != "🚀✨..." {
			t.Fatalf("expected valid UTF-8 rune truncation '🚀✨...', got %q", got)
		}
	})

	t.Run("oversized POST body rejected by MaxBytesReader", func(t *testing.T) {
		srv := NewServer(t.TempDir(), nil)
		oversized := bytes.NewBufferString(`{"message":"` + strings.Repeat("a", maxStudioRequestBytes+1024) + `","to_agent_id":"peer-1"}`)

		req := newAuthorizedStudioPost(srv, "/api/inbox/respond", oversized.Bytes())
		rec := httptest.NewRecorder()
		srv.handleInboxRespond(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for oversized respond body, got %d", rec.Code)
		}

		oversizedAck := bytes.NewBufferString(`{"in_reply_to":"` + strings.Repeat("b", maxStudioRequestBytes+1024) + `"}`)
		reqAck := newAuthorizedStudioPost(srv, "/api/inbox/ack", oversizedAck.Bytes())
		recAck := httptest.NewRecorder()
		srv.handleInboxAck(recAck, reqAck)
		if recAck.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for oversized ack body, got %d", recAck.Code)
		}
	})

	t.Run("nil Server and DashboardBuilder guards and port range validation", func(t *testing.T) {
		var nilSrv *Server
		if nilSrv.Dashboard() != nil || nilSrv.Addr() != "" {
			t.Fatal("expected nil Server accessors to return zero values")
		}
		if err := nilSrv.Start("127.0.0.1:0"); err == nil {
			t.Fatal("expected error for nil Server.Start")
		}
		if err := nilSrv.Shutdown(context.Background()); err != nil {
			t.Fatalf("expected nil error for nil Server.Shutdown, got %v", err)
		}
		if _, err := nilSrv.StartWithPortFallback("127.0.0.1", 8080, 8081); err == nil {
			t.Fatal("expected error for nil Server.StartWithPortFallback")
		}

		srv := NewServer(t.TempDir(), nil)
		if _, err := srv.StartWithPortFallback("127.0.0.1", 0, 10); err == nil {
			t.Fatal("expected error for invalid startPort=0")
		}
		if _, err := srv.StartWithPortFallback("127.0.0.1", 8080, 70000); err == nil {
			t.Fatal("expected error for invalid endPort=70000")
		}

		var nilDash *DashboardBuilder
		if nilDash.WithCustomAssetsDir("/tmp") != nil || nilDash.RenderHTML() != "" {
			t.Fatal("expected nil DashboardBuilder methods to be safe")
		}
		zeroDash := &DashboardBuilder{}
		if zeroDash.RenderHTML() == "" {
			t.Fatal("expected zero-value DashboardBuilder.RenderHTML to succeed")
		}
	})
}
