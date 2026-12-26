package httpheaders

import (
	"net/http"
	"testing"
)

func TestSetEventStreamHeaders_SetsCanonicalSSEHeadersAndOverwritesPrior(t *testing.T) {
	t.Parallel()

	header := make(http.Header)
	SetEventStreamHeaders(header)

	if got := header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want %q", got, "text/event-stream")
	}
	if got := header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want %q", got, "no-cache")
	}
	if got := header.Get("Connection"); got != "keep-alive" {
		t.Fatalf("Connection = %q, want %q", got, "keep-alive")
	}

	// Pre-populated headers must be overwritten while unrelated headers remain intact.
	existing := http.Header{
		"Content-Type":  []string{"application/json", "text/plain"},
		"Cache-Control": []string{"max-age=3600"},
		"Connection":    []string{"close"},
		"X-Custom":      []string{"preserved"},
	}
	SetEventStreamHeaders(existing)

	if vals := existing.Values("Content-Type"); len(vals) != 1 || vals[0] != "text/event-stream" {
		t.Fatalf("Content-Type values = %v, want [text/event-stream]", vals)
	}
	if vals := existing.Values("Cache-Control"); len(vals) != 1 || vals[0] != "no-cache" {
		t.Fatalf("Cache-Control values = %v, want [no-cache]", vals)
	}
	if vals := existing.Values("Connection"); len(vals) != 1 || vals[0] != "keep-alive" {
		t.Fatalf("Connection values = %v, want [keep-alive]", vals)
	}
	if got := existing.Get("X-Custom"); got != "preserved" {
		t.Fatalf("X-Custom = %q, want %q", got, "preserved")
	}
}
