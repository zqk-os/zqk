package httpapi

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestWebChat_GetServesEmbeddedHTMLWithSecurityHeaders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{ProjectRoot: root, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, pathWebChat, nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200 (%s)", pathWebChat, rr.Code, rr.Body.String())
	}

	wantHeaders := map[string]string{
		"Content-Type":            "text/html; charset=utf-8",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": webChatCSP,
	}
	for k, want := range wantHeaders {
		if got := rr.Header().Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}

	body := rr.Body.String()
	if !strings.Contains(body, "<!DOCTYPE html>") && !strings.Contains(body, "<!doctype html>") {
		t.Errorf("expected valid HTML doctype in response body")
	}
	if !strings.Contains(body, "/v1/feed/steer") || !strings.Contains(body, "/v1/feed/ack") ||
		!strings.Contains(body, "/v1/feed/pending") || !strings.Contains(body, "/v1/feed/stream") {
		t.Errorf("expected embedded UI to wire /v1/feed/{steer,ack,pending,stream} endpoints")
	}
	if !strings.Contains(body, "sessionStorage") {
		t.Errorf("expected embedded UI to store Bearer token in sessionStorage")
	}
}

func TestWebChat_ZeroExternalAssetsAndNoInnerHTML(t *testing.T) {
	t.Parallel()
	html := string(webChatHTML)
	if len(html) == 0 {
		t.Fatal("webChatHTML is empty")
	}

	// Zero external script/font/asset URLs (air-gapped & Tailscale/HTTPS safe).
	extURLRe := regexp.MustCompile(`(?i)(https?://|//cdn\.|googleapis\.com|unpkg\.com|jsdelivr\.net|cdnjs\.)`)
	if loc := extURLRe.FindString(html); loc != "" {
		t.Errorf("embedded webchat.html must contain zero external URLs, found %q", loc)
	}

	// XSS prevention: strictly textContent / DOM creation, never innerHTML or unsafe sinks.
	unsafeSinks := []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"}
	for _, sink := range unsafeSinks {
		if strings.Contains(html, sink) {
			t.Errorf("embedded webchat.html must not use unsafe DOM sink %q", sink)
		}
	}
}

func TestWebChat_RejectsNonGETMethods(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{ProjectRoot: root, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	methods := []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch}
	for _, method := range methods {
		req := httptest.NewRequest(method, pathWebChat, nil)
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s status = %d, want 405", method, pathWebChat, rr.Code)
		}
	}
}

func TestWebChat_AuthGatedFailClosed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{ProjectRoot: root, Token: "chat-secret", SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Missing Bearer token -> 401
	req := httptest.NewRequest(http.MethodGet, pathWebChat, nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth on %s: status = %d, want 401", pathWebChat, rr.Code)
	}

	// Wrong Bearer token -> 401
	req = httptest.NewRequest(http.MethodGet, pathWebChat, nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth on %s: status = %d, want 401", pathWebChat, rr.Code)
	}

	// Valid Bearer token -> 200 HTML with CSP
	req = httptest.NewRequest(http.MethodGet, pathWebChat, nil)
	req.Header.Set("Authorization", "Bearer chat-secret")
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid auth on %s: status = %d, want 200 (%s)", pathWebChat, rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Security-Policy"); got != webChatCSP {
		t.Errorf("CSP = %q, want %q", got, webChatCSP)
	}

	// Cross-origin request rejected -> 403
	req = httptest.NewRequest(http.MethodGet, pathWebChat, nil)
	req.Header.Set("Authorization", "Bearer chat-secret")
	req.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin on %s: status = %d, want 403", pathWebChat, rr.Code)
	}
}
