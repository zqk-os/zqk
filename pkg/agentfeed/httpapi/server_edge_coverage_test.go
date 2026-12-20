package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithAuth_NonLoopbackRequiresToken(t *testing.T) {
	// New rejects non-loopback without TLS+token.
	if _, err := New(Config{
		ProjectRoot:  t.TempDir(),
		ListenAddr:   "0.0.0.0:0",
		Token:        "",
		SkipMCPProbe: true,
	}); err == nil {
		t.Fatal("expected New to reject non-loopback without TLS and token")
	}

	// Defense-in-depth inside withAuth rejects non-loopback with empty token.
	srv := &Server{
		cfg: Config{
			ListenAddr: "0.0.0.0:0",
			Token:      "",
		},
	}
	handler := srv.withAuth(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := newLoopbackRequest(http.MethodGet, "http://127.0.0.1/v1/feed/pending", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for non-loopback without token, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "bearer token required") {
		t.Fatalf("expected bearer token error message, got %q", rec.Body.String())
	}
}

func TestListenAndServe_InvalidAddrAndInvalidTLS(t *testing.T) {
	// Invalid port triggers net.Listen error path.
	srvBadAddr, err := New(Config{Token: "test-token",
		ProjectRoot:  t.TempDir(),
		ListenAddr:   "127.0.0.1:999999",
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New(bad addr) failed: %v", err)
	}
	if err := srvBadAddr.ListenAndServe(context.Background()); err == nil {
		t.Fatal("expected error for invalid listen port")
	}

	// Non-existent TLS cert/key exercises ServeTLS error path.
	srvBadTLS, err := New(Config{Token: "test-token",
		ProjectRoot:  t.TempDir(),
		ListenAddr:   "127.0.0.1:0",
		TLSCertFile:  "/nonexistent/cert.pem",
		TLSKeyFile:   "/nonexistent/key.pem",
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New(bad TLS) failed: %v", err)
	}
	if err := srvBadTLS.ListenAndServe(context.Background()); err == nil {
		t.Fatal("expected ServeTLS error for nonexistent cert/key")
	}
}

func TestHandlers_ValidationAndMethodGuards(t *testing.T) {
	srv, err := New(Config{Token: "test-token",
		ProjectRoot:  t.TempDir(),
		ListenAddr:   "127.0.0.1:0",
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"steer_get_405", http.MethodGet, "/v1/feed/steer", "", http.StatusMethodNotAllowed},
		{"steer_bad_json", http.MethodPost, "/v1/feed/steer", "{bad", http.StatusBadRequest},
		{"steer_bad_agent", http.MethodPost, "/v1/feed/steer", `{"agent_id":"../evil","message":"hi"}`, http.StatusBadRequest},
		{"steer_bad_feed_id", http.MethodPost, "/v1/feed/steer", `{"feed_id":"../evil","message":"hi"}`, http.StatusBadRequest},
		{"steer_empty_msg", http.MethodPost, "/v1/feed/steer", `{"message":"   "}`, http.StatusBadRequest},
		{"steer_default_agent_disabled", http.MethodPost, "/v1/feed/steer", `{"message":"hello default agent"}`, http.StatusBadRequest},

		{"ack_get_405", http.MethodGet, "/v1/feed/ack", "", http.StatusMethodNotAllowed},
		{"ack_bad_json", http.MethodPost, "/v1/feed/ack", "{bad", http.StatusBadRequest},
		{"ack_bad_in_reply_to", http.MethodPost, "/v1/feed/ack", `{"in_reply_to":"../bad","agent_id":"a","persona_ref":"PER-1"}`, http.StatusBadRequest},
		{"ack_bad_agent_id", http.MethodPost, "/v1/feed/ack", `{"in_reply_to":"EV-1","agent_id":"../bad","persona_ref":"PER-1"}`, http.StatusBadRequest},
		{"ack_bad_persona_ref", http.MethodPost, "/v1/feed/ack", `{"in_reply_to":"EV-1","agent_id":"a","persona_ref":"../bad"}`, http.StatusBadRequest},
		{"ack_missing_fields", http.MethodPost, "/v1/feed/ack", `{"in_reply_to":"","agent_id":"a","persona_ref":"PER-1"}`, http.StatusBadRequest},

		{"wake_get_405", http.MethodGet, "/v1/feed/wake", "", http.StatusMethodNotAllowed},
		{"wake_bad_json", http.MethodPost, "/v1/feed/wake", "{bad", http.StatusBadRequest},
		{"wake_bad_agent", http.MethodPost, "/v1/feed/wake", `{"agent_id":"../evil","message":"hi"}`, http.StatusBadRequest},
		{"wake_empty_msg", http.MethodPost, "/v1/feed/wake", `{"message":"   "}`, http.StatusBadRequest},
		{"wake_default_agent_disabled", http.MethodPost, "/v1/feed/wake", `{"message":"wake ping"}`, http.StatusBadRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newLoopbackRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
			if tc.method == http.MethodPost && req.Header.Get("Content-Type") == "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: expected HTTP %d, got %d (%s)", tc.name, tc.want, rec.Code, rec.Body.String())
			}
		})
	}
}
