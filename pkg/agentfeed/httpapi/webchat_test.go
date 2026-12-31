package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

func TestWebChat_GetServesEmbeddedHTMLWithSecurityHeaders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{Token: "test-token", ProjectRoot: root, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := newLoopbackRequest(http.MethodGet, pathWebChat, nil)

	req.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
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
	srv, err := New(Config{Token: "test-token", ProjectRoot: root, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	methods := []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch}
	for _, method := range methods {
		req := newLoopbackRequest(method, pathWebChat, nil)
		req.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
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
	req := newLoopbackRequest(http.MethodGet, pathWebChat, nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth on %s: status = %d, want 401", pathWebChat, rr.Code)
	}

	// Wrong Bearer token -> 401
	req = newLoopbackRequest(http.MethodGet, pathWebChat, nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth on %s: status = %d, want 401", pathWebChat, rr.Code)
	}

	// Valid Bearer token -> 200 HTML with CSP
	req = newLoopbackRequest(http.MethodGet, pathWebChat, nil)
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
	req = newLoopbackRequest(http.MethodGet, pathWebChat, nil)
	req.Header.Set("Authorization", "Bearer chat-secret")
	req.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin on %s: status = %d, want 403", pathWebChat, rr.Code)
	}
}

func TestWebChat_OpsConsoleControlsAndBridgeHooks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{Token: "test-token", ProjectRoot: root, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := newLoopbackRequest(http.MethodGet, pathWebChat, nil)

	req.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", pathWebChat, rr.Code)
	}
	if got := rr.Header().Get("Content-Security-Policy"); got != webChatCSP {
		t.Fatalf("CSP = %q, want %q", got, webChatCSP)
	}

	body := rr.Body.String()
	requiredSnippets := []string{
		// Bridge health strip & DLQ drawer endpoints + badges
		`id="bridgeHealthStrip"`,
		`id="dlqDrawer"`,
		`id="dlqPillBtn"`,
		`/v1/bridge/status`,
		`/v1/bridge/dlq?limit=20`,
		`HMAC Armed`,
		`Bearer Only`,
		`DLQ: 0`,
		// Channel filter pills
		`id="channelFilterBar"`,
		`data-channel="all"`,
		`data-channel="web"`,
		`data-channel="sms"`,
		`data-channel="slack"`,
		`data-channel="telegram"`,
		`data-channel="agent"`,
		// Prompt template quick-launch controls
		`id="quickLaunchBar"`,
		`data-template="tpm-kickoff"`,
		`data-template="roadmap-status"`,
		`data-template="pr-triage"`,
		`data-template="system-check"`,
		`zqk go`,
		`workflow whats-next`,
		// XSS-safe DOM rendering
		`textContent`,
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(body, snippet) {
			t.Errorf("upgraded webchat.html missing expected control/hook %q", snippet)
		}
	}
}

func TestWebChat_EndToEndOpsConsoleWorkflow(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-webchat-e2e-ops")
	const (
		bearerToken   = "webchat-e2e-bearer-token-42"
		slackSecret   = "webchat-e2e-slack-signing-secret"
		genericSecret = "webchat-e2e-generic-hmac-secret"
		egressSecret  = "webchat-e2e-outbound-secret-99"
	)

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, "U-WEBCHAT", bridge.IdentityBinding{AccountID: "ACC-webchat-1"}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := bridge.NewSecurityGate(
		allowlist,
		bridge.NewSlackSignatureVerifier(slackSecret, bridge.ReplayWindowValidator{}),
		bridge.NewGenericHMACVerifier(genericSecret, bridge.ReplayWindowValidator{}),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	dlqPath := filepath.Join(t.TempDir(), "ops_dlq.jsonl")
	reg := bridge.NewEgressRegistry()
	if err := reg.Register(&failingEgressAdapter{
		ch:  bridge.ChannelSlack,
		err: errfmt.Errorf("Authorization: Bearer %s failed", egressSecret),
	}); err != nil {
		t.Fatalf("reg.Register: %v", err)
	}
	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
		DLQPath:        dlqPath,
	})
	_ = router.Dispatch(context.Background(), bridge.EgressMessage{
		EventID: "EVT-OPS-1",
		Channel: bridge.ChannelSlack,
		Summary: "ops dispatch alert",
		Body:    "bridge health check",
	})

	srv, err := New(Config{
		ProjectRoot:           root,
		Token:                 bearerToken,
		AllowArbitraryAgentID: true,
		SkipMCPProbe:          true,
		BridgeSecurity:        gate,
		EgressRouter:          router,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. Unauthenticated requests fail closed across /chat, bridge telemetry, and steer.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, pathWebChat},
		{http.MethodGet, pathBridgeStatus},
		{http.MethodGet, pathBridgeDLQ + "?limit=20"},
		{http.MethodPost, pathFeedSteer},
	} {
		req := newLoopbackRequest(tc.method, tc.path, nil)
		if tc.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s: status = %d, want 401", tc.method, tc.path, rr.Code)
		}
	}

	// 2. Authenticated GET /chat serves ops console UI with strict CSP.
	chatReq := newLoopbackRequest(http.MethodGet, pathWebChat, nil)
	chatReq.Header.Set("Authorization", "Bearer "+bearerToken)
	chatRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200", pathWebChat, chatRec.Code)
	}
	if got := chatRec.Header().Get("Content-Security-Policy"); got != webChatCSP {
		t.Fatalf("GET %s CSP = %q, want %q", pathWebChat, got, webChatCSP)
	}

	// 3. Authenticated GET /v1/bridge/status reflects armed security, channels, and DLQ depth with zero secret leakage.
	statusReq := newLoopbackRequest(http.MethodGet, pathBridgeStatus, nil)
	statusReq.Header.Set("Authorization", "Bearer "+bearerToken)
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200 (%s)", pathBridgeStatus, statusRec.Code, statusRec.Body.String())
	}
	for _, secret := range []string{bearerToken, slackSecret, genericSecret, egressSecret, dlqPath} {
		if strings.Contains(statusRec.Body.String(), secret) {
			t.Fatalf("status leaked secret %q", secret)
		}
	}
	var statusResp BridgeStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode bridge status: %v", err)
	}
	if !statusResp.SecurityEnabled || !statusResp.EgressEnabled || statusResp.DLQDepth != 1 {
		t.Fatalf("unexpected bridge status: %+v", statusResp)
	}

	// 4. Authenticated GET /v1/bridge/dlq?limit=20 returns strictly redacted DLQ entry.
	dlqReq := newLoopbackRequest(http.MethodGet, pathBridgeDLQ+"?limit=20", nil)
	dlqReq.Header.Set("Authorization", "Bearer "+bearerToken)
	dlqRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dlqRec, dlqReq)
	if dlqRec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200 (%s)", pathBridgeDLQ, dlqRec.Code, dlqRec.Body.String())
	}
	if strings.Contains(dlqRec.Body.String(), egressSecret) || strings.Contains(dlqRec.Body.String(), bearerToken) {
		t.Fatalf("DLQ response leaked sensitive credential: %s", dlqRec.Body.String())
	}
	var dlqResp BridgeDLQResponse
	if err := json.Unmarshal(dlqRec.Body.Bytes(), &dlqResp); err != nil {
		t.Fatalf("decode bridge DLQ: %v", err)
	}
	if dlqResp.Returned != 1 || dlqResp.Total != 1 || dlqResp.Truncated {
		t.Fatalf("unexpected DLQ counts: %+v", dlqResp)
	}

	// 5. Authenticated POST /v1/feed/steer dispatches quick-launch prompt template cleanly.
	steerPayload := `{"message":"zqk go — initialize session and inspect workflow whats-next","agent_id":"webchat-ui","to_agent_id":"cursor-tpm","await_peer_ack":true}`
	steerReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(steerPayload))
	steerReq.Header.Set("Authorization", "Bearer "+bearerToken)
	steerReq.Header.Set("Content-Type", "application/json")
	steerRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(steerRec, steerReq)
	if steerRec.Code != http.StatusOK {
		t.Fatalf("POST %s: status = %d, want 200 (%s)", pathFeedSteer, steerRec.Code, steerRec.Body.String())
	}
	var steerResp map[string]any
	if err := json.Unmarshal(steerRec.Body.Bytes(), &steerResp); err != nil {
		t.Fatalf("decode steer response: %v", err)
	}
	if evID, _ := steerResp["event_id"].(string); strings.TrimSpace(evID) == "" {
		t.Fatalf("expected non-empty event_id from steer, got %+v", steerResp)
	}
}
