package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Matches Twilio X-Twilio-Signature HMAC-SHA1 specification in tests.
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/objects"
)

func signTwilioTestWebhook(authToken, fullURL string, form url.Values) string {
	var b strings.Builder
	b.WriteString(fullURL)
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range form[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	_, _ = mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func signSlackTestWebhook(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("v0:" + ts + ":"))
	_, _ = mac.Write(body)
	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func signGenericTestWebhook(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestServer_BridgeSecurity_TwilioSMS_E2E_RoundTrip(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-sms-e2e")
	const (
		twilioAuthSecret = "twilio-unit-test-secret-001"
		twilioAccountSID = "AC00000000000000000000000000000001"
		twilioFromNum    = "+15550009999"
		operatorPhone    = "+15551234567"
		operatorAccount  = "ACC-ops-sms-01"
		operatorPersona  = "PER-ops-lead"
		operatorAgent    = "sms_ops_agent"
	)

	// Mock Twilio outbound REST API server to verify outbound EgressRouter delivery.
	var (
		mu             sync.Mutex
		outboundCalled int
		outboundTo     string
		outboundBody   string
		outboundUser   string
	)
	mockTwilioAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, _ := r.BasicAuth()
		_ = r.ParseForm()
		mu.Lock()
		outboundCalled++
		outboundUser = user
		outboundTo = r.FormValue("To")
		outboundBody = r.FormValue("Body")
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"sid":"SM-outbound-1"}`))
	}))
	defer mockTwilioAPI.Close()

	smsSender, err := bridge.NewTwilioSMSSender(bridge.TwilioSMSConfig{
		AccountSID: twilioAccountSID,
		AuthToken:  twilioAuthSecret,
		FromNumber: twilioFromNum,
		BaseURL:    mockTwilioAPI.URL,
		HTTPClient: mockTwilioAPI.Client(),
	})
	if err != nil {
		t.Fatalf("NewTwilioSMSSender: %v", err)
	}

	egressReg := bridge.NewEgressRegistry()
	if err := egressReg.Register(bridge.NewSMSEgressAdapter(smsSender)); err != nil {
		t.Fatalf("Register SMS egress: %v", err)
	}
	egressRouter := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       egressReg,
		DisableRetries: true,
	})

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSMS, operatorPhone, bridge.IdentityBinding{
		AccountID:  operatorAccount,
		PersonaRef: operatorPersona,
		AgentID:    operatorAgent,
	}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := bridge.NewSecurityGate(allowlist, bridge.NewTwilioSignatureVerifier(twilioAuthSecret))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	srv, err := New(Config{
		ProjectRoot:         root,
		Token:               "bearer-should-not-be-required-for-signed-webhooks",
		SkipMCPProbe:        true,
		BridgeSecurity:      gate,
		EgressRouter:        egressRouter,
		BridgeEgressTimeout: 5 * time.Second,
		BridgeReplyHook: func(_ context.Context, msg bridge.IngressMessage, binding bridge.IdentityBinding, eventID string) *bridge.EgressMessage {
			return &bridge.EgressMessage{
				EventID:   eventID,
				Channel:   bridge.ChannelSMS,
				Recipient: msg.FromUser,
				AgentID:   binding.AgentID,
				Body:      "ACK " + eventID + " for " + binding.AccountID,
			}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if srv.EgressRouter() != egressRouter {
		t.Fatal("EgressRouter() did not return configured router")
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Send a signed Twilio SMS webhook POST /v1/bridge/sms.
	form := url.Values{}
	form.Set("From", "+1 (555) 123-4567")
	form.Set("To", twilioFromNum)
	form.Set("Body", "status")
	form.Set("MessageSid", "SM-inbound-42")
	webhookURL := ts.URL + "/v1/bridge/sms"
	sig := signTwilioTestWebhook(twilioAuthSecret, webhookURL, form)

	req, err := http.NewRequest(http.MethodPost, webhookURL, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(bridge.HeaderTwilioSignature, sig)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/bridge/sms: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out[objects.FieldKeyStatus] != objects.ObjectStatusSuccess {
		t.Fatalf("status=%v", out[objects.FieldKeyStatus])
	}
	if out[fieldKeyAccountID] != operatorAccount {
		t.Fatalf("account_id=%v want %s", out[fieldKeyAccountID], operatorAccount)
	}
	if out[objects.FieldKeyPersonaRef] != operatorPersona {
		t.Fatalf("persona_ref=%v want %s", out[objects.FieldKeyPersonaRef], operatorPersona)
	}
	if out[agentfeed.JSONFieldSender] != operatorAccount {
		t.Fatalf("sender=%v want %s", out[agentfeed.JSONFieldSender], operatorAccount)
	}
	if out[agentfeed.JSONFieldAgentID] != operatorAgent {
		t.Fatalf("agent_id=%v want %s", out[agentfeed.JSONFieldAgentID], operatorAgent)
	}
	if out[fieldKeyChannel] != string(bridge.ChannelSMS) {
		t.Fatalf("channel=%v", out[fieldKeyChannel])
	}
	if out[fieldKeyExternalID] != "SM-inbound-42" {
		t.Fatalf("external_id=%v", out[fieldKeyExternalID])
	}
	if out[fieldKeyEgressDispatched] != true {
		t.Fatalf("egress_dispatched=%v (err=%v)", out[fieldKeyEgressDispatched], out[fieldKeyEgressError])
	}

	// Verify outbound Twilio mock received the reply.
	mu.Lock()
	gotCalled, gotUser, gotTo, gotBody := outboundCalled, outboundUser, outboundTo, outboundBody
	mu.Unlock()
	if gotCalled != 1 || gotUser != twilioAccountSID || gotTo != operatorPhone || !strings.Contains(gotBody, operatorAccount) {
		t.Fatalf("unexpected outbound SMS: called=%d user=%q to=%q body=%q", gotCalled, gotUser, gotTo, gotBody)
	}

	// Verify direct DispatchBridgeEgress works too.
	if err := srv.DispatchBridgeEgress(context.Background(), bridge.EgressMessage{
		Channel:   bridge.ChannelSMS,
		Recipient: operatorPhone,
		Body:      "direct outbound notification",
	}); err != nil {
		t.Fatalf("DispatchBridgeEgress: %v", err)
	}
	mu.Lock()
	if outboundCalled != 2 || outboundBody != "direct outbound notification" {
		t.Fatalf("direct dispatch not observed: called=%d body=%q", outboundCalled, outboundBody)
	}
	mu.Unlock()
}

func TestServer_BridgeSecurity_SlackGeneric_PositiveAndFailClosed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-sec-matrix")
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	replay := bridge.ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	}
	const (
		slackSecret   = "slack-signing-secret-test-999"
		genericSecret = "generic-signing-secret-test-888"
		slackAccount  = "ACC-slack-lead"
		genericAcct   = "ACC-generic-bot"
	)

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, "U_ALLOWED", bridge.IdentityBinding{
		AccountID:  slackAccount,
		PersonaRef: "PER-slack-ops",
	}); err != nil {
		t.Fatalf("allow slack: %v", err)
	}
	if err := allowlist.Allow(bridge.ChannelGeneric, "gen_user_1", bridge.IdentityBinding{
		AccountID: genericAcct,
	}); err != nil {
		t.Fatalf("allow generic: %v", err)
	}

	gate, err := bridge.NewSecurityGate(
		allowlist,
		bridge.NewSlackSignatureVerifier(slackSecret, replay),
		bridge.NewGenericHMACVerifier(genericSecret, replay),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	srv, err := New(Config{
		ProjectRoot:    root,
		Token:          "unused-bearer",
		SkipMCPProbe:   true,
		BridgeSecurity: gate,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()
	validTS := strconv.FormatInt(now.Unix(), 10)
	expiredTS := strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)

	// 1. Positive signed Slack webhook -> 200 OK with ACC-* binding.
	slackBody := []byte(`{"type":"event_callback","event_id":"Ev-sec-1","event":{"type":"app_mention","user":"U_ALLOWED","text":"deploy check","channel":"C100","ts":"1700001.1"}}`)
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewReader(slackBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridge.HeaderSlackTimestamp, validTS)
	req.Header.Set(bridge.HeaderSlackSignature, signSlackTestWebhook(slackSecret, validTS, slackBody))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("signed slack: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var slackResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &slackResp); err != nil {
		t.Fatalf("unmarshal slackResp: %v", err)
	}
	if slackResp[fieldKeyAccountID] != slackAccount || slackResp[agentfeed.JSONFieldSender] != slackAccount {
		t.Fatalf("slack binding mismatch: %v", slackResp)
	}
	if slackResp[agentfeed.JSONFieldAgentID] != slackAccount {
		t.Fatalf("expected agent_id fallback to account_id %q, got %v", slackAccount, slackResp[agentfeed.JSONFieldAgentID])
	}

	// 2. Positive signed Generic webhook -> 200 OK with ACC-* binding.
	genBody := []byte(`{"text":"generic signed steer","from_user":"gen_user_1","external_id":"g-99"}`)
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", bytes.NewReader(genBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridge.HeaderZQKTimestamp, validTS)
	req.Header.Set(bridge.HeaderZQKSignature, signGenericTestWebhook(genericSecret, validTS, genBody))
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("signed generic: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var genResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &genResp); err != nil {
		t.Fatalf("unmarshal genResp: %v", err)
	}
	if genResp[fieldKeyAccountID] != genericAcct || genResp[fieldKeyExternalID] != "g-99" {
		t.Fatalf("generic binding mismatch: %v", genResp)
	}

	// 3. Adversarial 401 cases: missing signature, tampered signature, missing/malformed/expired timestamp, unconfigured verifier.
	auth401Cases := []struct {
		name    string
		channel string
		ts      string
		sig     string
		body    []byte
	}{
		{"missing_signature", "slack", validTS, "", slackBody},
		{"tampered_signature", "slack", validTS, "v0=deadbeef", slackBody},
		{"missing_timestamp", "slack", "", signSlackTestWebhook(slackSecret, validTS, slackBody), slackBody},
		{"malformed_timestamp", "slack", "not-a-unix-ts", signSlackTestWebhook(slackSecret, validTS, slackBody), slackBody},
		{"expired_replay_window", "slack", expiredTS, signSlackTestWebhook(slackSecret, expiredTS, slackBody), slackBody},
		{"unconfigured_channel_verifier", "telegram", validTS, "v0=abc", []byte(`{"update_id":1,"message":{"message_id":2,"text":"hi","from":{"id":3}}}`)},
	}
	for _, tc := range auth401Cases {
		req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/"+tc.channel, bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.ts != "" {
			req.Header.Set(bridge.HeaderSlackTimestamp, tc.ts)
		}
		if tc.sig != "" {
			req.Header.Set(bridge.HeaderSlackSignature, tc.sig)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %d (%s)", tc.name, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), slackSecret) || strings.Contains(rr.Body.String(), genericSecret) {
			t.Fatalf("%s: secret leaked in error response!", tc.name)
		}
	}

	// 4. Adversarial 403 case: valid cryptographic signature but unallowlisted sender.
	unlistedBody := []byte(`{"type":"event_callback","event_id":"Ev-unlisted","event":{"type":"app_mention","user":"U_INTRUDER","text":"rm -rf","channel":"C100"}}`)
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewReader(unlistedBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridge.HeaderSlackTimestamp, validTS)
	req.Header.Set(bridge.HeaderSlackSignature, signSlackTestWebhook(slackSecret, validTS, unlistedBody))
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("unallowlisted sender: want 403, got %d (%s)", rr.Code, rr.Body.String())
	}
}

func TestServer_BridgeEgress_NilAndErrorHelpers(t *testing.T) {
	t.Parallel()

	var nilSrv *Server
	if nilSrv.EgressRouter() != nil {
		t.Fatal("nil server EgressRouter() should be nil")
	}
	if err := nilSrv.DispatchBridgeEgress(context.Background(), bridge.EgressMessage{Channel: bridge.ChannelSMS}); err == nil {
		t.Fatal("expected error from nil server DispatchBridgeEgress")
	}

	root := setupFeedTestRoot(t, "AGF-bridge-egress-err")
	emptyRouter := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       bridge.NewEgressRegistry(),
		DisableRetries: true,
	})
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        "tok",
		SkipMCPProbe: true,
		EgressRouter: emptyRouter,
		BridgeReplyHook: func(_ context.Context, _ bridge.IngressMessage, _ bridge.IdentityBinding, _ string) *bridge.EgressMessage {
			return &bridge.EgressMessage{Channel: bridge.ChannelSMS, Body: "will fail unknown channel"}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Trigger reply hook with an unregistered egress channel -> ingress succeeds (200) and reports egress_dispatched=false.
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", bytes.NewBufferString(`{"text":"hello"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out[fieldKeyEgressDispatched] != false || out[fieldKeyEgressError] == "" {
		t.Fatalf("expected egress_dispatched=false with error, got %v", out)
	}

	// Exercise helper edge cases for high coverage.
	if isFormURLEncoded("") || isFormURLEncoded("invalid;;;type") || !isFormURLEncoded("application/x-www-form-urlencoded; charset=utf-8") {
		t.Fatal("isFormURLEncoded edge case failed")
	}
	if resolveBridgeRequestURL(nil) != "" {
		t.Fatal("resolveBridgeRequestURL(nil) should be empty")
	}
	fwdReq := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/sms?x=1", nil)
	fwdReq.URL.Scheme = ""
	fwdReq.URL.Host = ""
	fwdReq.Header.Set(headerXForwardedProto, "https, http")
	fwdReq.Header.Set(headerXForwardedHost, "hooks.zqk.example")
	if got := resolveBridgeRequestURL(fwdReq); got != "http://127.0.0.1/v1/bridge/sms?x=1" {
		t.Fatalf("resolveBridgeRequestURL forwarded=%q", got)
	}
	tlsReq := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/sms", nil)
	tlsReq.URL.Scheme = ""
	tlsReq.URL.Host = ""
	tlsReq.Host = "secure.zqk.local"
	tlsReq.TLS = &tls.ConnectionState{}
	if got := resolveBridgeRequestURL(tlsReq); got != "https://secure.zqk.local/v1/bridge/sms" {
		t.Fatalf("resolveBridgeRequestURL tls=%q", got)
	}

	// Exercise classifyBridgeAuthError remaining sentinel branches.
	for _, sentinel := range []error{bridge.ErrMissingSecret, bridge.ErrMissingRequestURL} {
		status, _ := classifyBridgeAuthError(sentinel)
		if status != http.StatusUnauthorized {
			t.Fatalf("classifyBridgeAuthError(%v) = %d, want 401", sentinel, status)
		}
	}
}
