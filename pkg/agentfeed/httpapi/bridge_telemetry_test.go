package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingEgressAdapter struct {
	ch  bridge.Channel
	err error
}

func (a *failingEgressAdapter) Channel() bridge.Channel { return a.ch }

func (a *failingEgressAdapter) Send(_ context.Context, _ bridge.EgressMessage) error {
	return a.err
}

func newTelemetryTestRequest(method, target, token string) *http.Request {
	req := newLoopbackRequest(method, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestBridgeTelemetry_RequiresBearerAuthEvenWithBridgeSecurity(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-telemetry-auth")
	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, "U100", bridge.IdentityBinding{AccountID: "ACC-ops-1"}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := bridge.NewSecurityGate(allowlist, bridge.NewSlackSignatureVerifier("slack-signing-secret-auth-test", bridge.ReplayWindowValidator{}))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	srv, err := New(Config{
		ProjectRoot:    root,
		Token:          "telemetry-bearer-secret-99",
		SkipMCPProbe:   true,
		BridgeSecurity: gate,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, ep := range []string{pathBridgeStatus, pathBridgeDLQ, pathBridgeMetrics} {
		// Missing Authorization header must fail closed with 401.
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, ep, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without token: expected 401, got %d (%s)", ep, rec.Code, rec.Body.String())
		}

		// Wrong Bearer token must fail closed with 401.
		recWrong := httptest.NewRecorder()
		srv.Handler().ServeHTTP(recWrong, newTelemetryTestRequest(http.MethodGet, ep, "wrong-bearer-token"))
		if recWrong.Code != http.StatusUnauthorized {
			t.Fatalf("%s wrong token: expected 401, got %d (%s)", ep, recWrong.Code, recWrong.Body.String())
		}
	}
}

func TestBridgeTelemetry_MethodNotAllowed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-telemetry-405")
	const token = "telemetry-method-token"
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        token,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, ep := range []string{pathBridgeStatus, pathBridgeDLQ, pathBridgeMetrics} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(method, ep, token))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s: expected 405, got %d (%s)", method, ep, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestBridgeStatus_UnconfiguredBridges(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-status-empty")
	const token = "telemetry-unconfigured-token"
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        token,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, pathBridgeStatus, token))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	var got BridgeStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != bridgeStatusOK {
		t.Fatalf("expected status=%q, got %q", bridgeStatusOK, got.Status)
	}
	if got.SecurityEnabled || got.EgressEnabled || got.DLQPathConfigured || got.DLQDepth != 0 {
		t.Fatalf("unexpected unconfigured status: %+v", got)
	}
	if got.IngressChannels == nil || len(got.IngressChannels) != 0 {
		t.Fatalf("expected empty non-nil ingress_channels, got %#v", got.IngressChannels)
	}
	if got.EgressChannels == nil || len(got.EgressChannels) != 0 {
		t.Fatalf("expected empty non-nil egress_channels, got %#v", got.EgressChannels)
	}
}

func TestBridgeStatus_ConfiguredWithSecurityEgressAndDLQ_ZeroSecretLeakage(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-status-configured")
	const (
		bearerToken     = "bearer-status-secret-alpha"
		slackSignSecret = "slack-sign-secret-bravo"
		genericSecret   = "generic-hmac-secret-charlie"
		twilioAuthToken = "twilio-auth-secret-delta"
		telegramToken   = "987654321:telegram-bot-secret-echo"
		slackWebhookURL = "https://hooks.example.test/services/T000/B000/secret-foxtrot"
	)

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, "U-OPS", bridge.IdentityBinding{AccountID: "ACC-ops-2"}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := bridge.NewSecurityGate(
		allowlist,
		bridge.NewSlackSignatureVerifier(slackSignSecret, bridge.ReplayWindowValidator{}),
		bridge.NewTwilioSignatureVerifier(twilioAuthToken),
		bridge.NewGenericHMACVerifier(genericSecret, bridge.ReplayWindowValidator{}),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	dlqPath := filepath.Join(t.TempDir(), "bridge_dlq.jsonl")
	reg := bridge.NewEgressRegistry()
	for _, adapter := range []bridge.EgressAdapter{
		&failingEgressAdapter{ch: bridge.ChannelTelegram, err: errfmt.Errorf("post https://api.telegram.org/bot%s/sendMessage failed", telegramToken)},
		&failingEgressAdapter{ch: bridge.ChannelSlack, err: errfmt.Errorf("post webhook_url=%s failed", slackWebhookURL)},
		&failingEgressAdapter{ch: bridge.ChannelSMS, err: errfmt.Errorf("sms transport error")},
	} {
		if err := reg.Register(adapter); err != nil {
			t.Fatalf("reg.Register(%s): %v", adapter.Channel(), err)
		}
	}
	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
		DLQPath:        dlqPath,
	})

	_ = router.Dispatch(context.Background(), bridge.EgressMessage{
		EventID: "EVT-1",
		Channel: bridge.ChannelSlack,
		Body:    "deploy notice",
	})
	_ = router.Dispatch(context.Background(), bridge.EgressMessage{
		EventID: "EVT-2",
		Channel: bridge.ChannelTelegram,
		Body:    "incident alert",
	})

	srv, err := New(Config{
		ProjectRoot:    root,
		Token:          bearerToken,
		SkipMCPProbe:   true,
		BridgeSecurity: gate,
		EgressRouter:   router,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, pathBridgeStatus, bearerToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	rawBody := rec.Body.String()
	for _, secret := range []string{bearerToken, slackSignSecret, genericSecret, twilioAuthToken, telegramToken, slackWebhookURL, dlqPath} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("status response leaked sensitive value %q in body: %s", secret, rawBody)
		}
	}

	var got BridgeStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if got.Status != bridgeStatusOK || !got.SecurityEnabled || !got.EgressEnabled || !got.DLQPathConfigured {
		t.Fatalf("unexpected status flags: %+v", got)
	}
	if got.DLQDepth != 2 {
		t.Fatalf("expected dlq_depth=2, got %d", got.DLQDepth)
	}
	wantIngress := []string{"generic", "slack", "sms"}
	if !reflect.DeepEqual(got.IngressChannels, wantIngress) {
		t.Fatalf("ingress_channels=%v, want %v", got.IngressChannels, wantIngress)
	}
	wantEgress := []string{"slack", "sms", "telegram"}
	if !reflect.DeepEqual(got.EgressChannels, wantEgress) {
		t.Fatalf("egress_channels=%v, want %v", got.EgressChannels, wantEgress)
	}
}

func TestBridgeDLQ_EmptyMissingAndPopulatedFilterLimitRedaction(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-dlq")
	const (
		bearerToken   = "bearer-dlq-secret-omega"
		outboundToken = "outbound-api-bearer-secret-9911"
		telegramToken = "123456789:AAFakeTelegramBotSecretToken99"
		signingSecret = "super-secret-signing-key-44"
		basicPass     = "basic-pass-secret-77"
		metaSecret    = "meta-webhook-secret-88"
	)

	// Case 1: unconfigured router returns empty slice gracefully.
	srvEmpty, err := New(Config{
		ProjectRoot:  root,
		Token:        bearerToken,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New empty: %v", err)
	}
	recEmpty := httptest.NewRecorder()
	srvEmpty.Handler().ServeHTTP(recEmpty, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ, bearerToken))
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty DLQ: expected 200, got %d (%s)", recEmpty.Code, recEmpty.Body.String())
	}
	var emptyResp BridgeDLQResponse
	if err := json.Unmarshal(recEmpty.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("decode empty DLQ: %v", err)
	}
	if emptyResp.Entries == nil || len(emptyResp.Entries) != 0 || emptyResp.Total != 0 || emptyResp.Returned != 0 || emptyResp.Truncated {
		t.Fatalf("unexpected empty DLQ response: %+v", emptyResp)
	}

	// Case 2: configured DLQ path that does not exist yet returns empty slice gracefully.
	dlqPath := filepath.Join(t.TempDir(), "nested", "bridge_dlq.jsonl")
	reg := bridge.NewEgressRegistry()
	if err := reg.Register(&failingEgressAdapter{
		ch:  bridge.ChannelSlack,
		err: errfmt.Errorf("Authorization: Bearer %s signing_secret=%s server=%s", outboundToken, signingSecret, bearerToken),
	}); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	if err := reg.Register(&failingEgressAdapter{
		ch:  bridge.ChannelTelegram,
		err: errfmt.Errorf("POST https://botuser:%s@api.telegram.org/bot%s/sendMessage failed", basicPass, telegramToken),
	}); err != nil {
		t.Fatalf("register telegram: %v", err)
	}
	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
		DLQPath:        dlqPath,
	})
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        bearerToken,
		SkipMCPProbe: true,
		EgressRouter: router,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	recMissing := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recMissing, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ, bearerToken))
	if recMissing.Code != http.StatusOK {
		t.Fatalf("missing DLQ file: expected 200, got %d (%s)", recMissing.Code, recMissing.Body.String())
	}

	// Populate 3 Slack + 2 Telegram DLQ entries.
	for i := 1; i <= 3; i++ {
		_ = router.Dispatch(context.Background(), bridge.EgressMessage{
			EventID: "EVT-SLACK-" + strconv.Itoa(i),
			Channel: bridge.ChannelSlack,
			Summary: "slack dispatch token=" + outboundToken,
			Body:    "body with Bearer " + outboundToken,
			Metadata: map[string]string{
				"webhook_url": "https://hooks.example.test/" + metaSecret,
				"safe_note":   "ok-value",
			},
		})
	}
	for i := 1; i <= 2; i++ {
		_ = router.Dispatch(context.Background(), bridge.EgressMessage{
			EventID: "EVT-TG-" + strconv.Itoa(i),
			Channel: bridge.ChannelTelegram,
			Body:    "telegram body",
		})
	}

	// Full list with strict redaction check.
	recAll := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAll, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ, bearerToken))
	if recAll.Code != http.StatusOK {
		t.Fatalf("all DLQ: expected 200, got %d (%s)", recAll.Code, recAll.Body.String())
	}
	rawAll := recAll.Body.String()
	for _, secret := range []string{bearerToken, outboundToken, telegramToken, signingSecret, basicPass, metaSecret} {
		if strings.Contains(rawAll, secret) {
			t.Fatalf("DLQ response leaked secret %q in body: %s", secret, rawAll)
		}
	}
	var allResp BridgeDLQResponse
	if err := json.Unmarshal(recAll.Body.Bytes(), &allResp); err != nil {
		t.Fatalf("decode all DLQ: %v", err)
	}
	if allResp.Status != bridgeStatusOK || allResp.Total != 5 || allResp.Returned != 5 || allResp.Truncated {
		t.Fatalf("unexpected all DLQ counts: %+v", allResp)
	}
	if allResp.Entries[0].Message.Metadata["webhook_url"] != redactedTokenValue {
		t.Fatalf("expected sensitive metadata key to be redacted, got %q", allResp.Entries[0].Message.Metadata["webhook_url"])
	}
	if allResp.Entries[0].Message.Metadata["safe_note"] != "ok-value" {
		t.Fatalf("expected non-sensitive metadata preserved, got %q", allResp.Entries[0].Message.Metadata["safe_note"])
	}

	// Channel filter: ?channel=slack
	recSlack := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recSlack, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ+"?channel=slack", bearerToken))
	if recSlack.Code != http.StatusOK {
		t.Fatalf("channel=slack: expected 200, got %d (%s)", recSlack.Code, recSlack.Body.String())
	}
	var slackResp BridgeDLQResponse
	if err := json.Unmarshal(recSlack.Body.Bytes(), &slackResp); err != nil {
		t.Fatalf("decode slack DLQ: %v", err)
	}
	if slackResp.Total != 3 || slackResp.Returned != 3 || slackResp.Truncated {
		t.Fatalf("unexpected slack DLQ counts: %+v", slackResp)
	}
	for _, entry := range slackResp.Entries {
		if entry.Channel != bridge.ChannelSlack {
			t.Fatalf("expected only slack entries, got %q", entry.Channel)
		}
	}

	// Truncation: ?limit=2
	recLimit := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recLimit, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ+"?limit=2", bearerToken))
	if recLimit.Code != http.StatusOK {
		t.Fatalf("limit=2: expected 200, got %d (%s)", recLimit.Code, recLimit.Body.String())
	}
	var limitResp BridgeDLQResponse
	if err := json.Unmarshal(recLimit.Body.Bytes(), &limitResp); err != nil {
		t.Fatalf("decode limit DLQ: %v", err)
	}
	if limitResp.Total != 5 || limitResp.Returned != 2 || !limitResp.Truncated || len(limitResp.Entries) != 2 {
		t.Fatalf("unexpected limit=2 response: %+v", limitResp)
	}
}

func TestBridgeDLQ_MalformedQueryParamsFailClosed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-dlq-invalid")
	const token = "telemetry-invalid-query-token"
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        token,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	badQueries := []string{
		"?limit=-1",
		"?limit=0",
		"?limit=201",
		"?limit=9999",
		"?limit=abc",
		"?channel=../etc",
		"?channel=slack/evil",
		"?channel=-flag",
	}
	for _, q := range badQueries {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, pathBridgeDLQ+q, token))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s%s: expected 400, got %d (%s)", pathBridgeDLQ, q, rec.Code, rec.Body.String())
		}
	}
}

func TestBridgeTelemetry_DLQReadErrorFailsClosed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-dlq-ioerr")
	const token = "telemetry-ioerr-token"

	corruptDLQ := filepath.Join(t.TempDir(), "corrupt_dlq.jsonl")
	if err := fileutil.WriteStandardFile(corruptDLQ, []byte("{not-valid-json\n")); err != nil {
		t.Fatalf("write corrupt DLQ: %v", err)
	}
	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       bridge.NewEgressRegistry(),
		DisableRetries: true,
		DLQPath:        corruptDLQ,
	})
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        token,
		SkipMCPProbe: true,
		EgressRouter: router,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, ep := range []string{pathBridgeStatus, pathBridgeDLQ} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, ep, token))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s with corrupt DLQ: expected 500, got %d (%s)", ep, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), corruptDLQ) {
			t.Fatalf("%s error leaked filesystem path: %s", ep, rec.Body.String())
		}
	}
}

func TestBridgeTelemetry_IngressRoutingNoRegression(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-routing-noreg")
	const (
		bearerToken = "routing-bearer-token"
		slackSecret = "routing-slack-signing-secret"
	)
	now := time.Now().UTC()

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, "U-ROUTE", bridge.IdentityBinding{
		AccountID: "ACC-route-1",
		AgentID:   "slack_route_agent",
	}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := bridge.NewSecurityGate(allowlist, bridge.NewSlackSignatureVerifier(slackSecret, bridge.ReplayWindowValidator{
		Now: func() time.Time { return now },
	}))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	srv, err := New(Config{
		ProjectRoot:    root,
		Token:          bearerToken,
		SkipMCPProbe:   true,
		BridgeSecurity: gate,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// POST /v1/bridge/slack still routes to handleBridgeIngress without Bearer token.
	slackBody := []byte(`{"type":"event_callback","event_id":"Ev-Route-1","event":{"type":"app_mention","user":"U-ROUTE","text":"status check","channel":"C-OPS","ts":"1700000000.1"}}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewReader(slackBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridge.HeaderSlackTimestamp, ts)
	req.Header.Set(bridge.HeaderSlackSignature, signSlackTestWebhook(slackSecret, ts, slackBody))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/bridge/slack regression: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// GET /v1/bridge/status with Bearer token returns 200 OK.
	recStatus := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStatus, newTelemetryTestRequest(http.MethodGet, pathBridgeStatus, bearerToken))
	if recStatus.Code != http.StatusOK {
		t.Fatalf("GET /v1/bridge/status: expected 200, got %d (%s)", recStatus.Code, recStatus.Body.String())
	}
}

func TestBridgeTelemetry_OpenAPIDocumentsEndpoints(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-openapi")
	srv, err := New(Config{Token: "test-token",
		ProjectRoot:  root,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newLoopbackRequest(http.MethodGet, pathOpenAPI, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json: expected 200, got %d", rec.Code)
	}

	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode openapi: %v", err)
	}
	for _, p := range []string{pathBridgeStatus, pathBridgeDLQ, pathBridgeMetrics} {
		if _, ok := doc.Paths[p]; !ok {
			t.Fatalf("OpenAPI spec missing path %q", p)
		}
	}
}

func TestBridgeMetrics_UnconfiguredAndConfiguredWithRedaction(t *testing.T) {
	t.Parallel()

	const bearerToken = "metrics-server-secret-token-77"

	// 1. Unconfigured EgressRouter returns 200 with configured=false and credentials_redacted=true.
	rootEmpty := setupFeedTestRoot(t, "AGF-bridge-metrics-empty")
	srvEmpty, err := New(Config{
		ProjectRoot:  rootEmpty,
		Token:        bearerToken,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New(empty): %v", err)
	}
	recEmpty := httptest.NewRecorder()
	srvEmpty.Handler().ServeHTTP(recEmpty, newTelemetryTestRequest(http.MethodGet, pathBridgeMetrics, bearerToken))
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("GET %s (unconfigured): expected 200, got %d (%s)", pathBridgeMetrics, recEmpty.Code, recEmpty.Body.String())
	}
	var emptyResp BridgeMetricsResponse
	if err := json.Unmarshal(recEmpty.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("unmarshal unconfigured metrics: %v", err)
	}
	if emptyResp.Status != "success" || emptyResp.Configured || !emptyResp.CredentialsRedacted {
		t.Fatalf("unexpected unconfigured metrics response: %+v", emptyResp)
	}
	if len(emptyResp.Metrics.Channels) != 0 {
		t.Fatalf("expected 0 channels when unconfigured, got %+v", emptyResp.Metrics.Channels)
	}

	// 2. Configured EgressRouter with DeliveryReceiptStore + BridgeMetrics.
	root := setupFeedTestRoot(t, "AGF-bridge-metrics-live")
	receiptsPath := filepath.Join(root, "delivery_receipts.jsonl")
	metrics := bridge.NewBridgeMetrics()
	store, err := bridge.NewDeliveryReceiptStore(bridge.DeliveryReceiptStoreConfig{
		Path:    receiptsPath,
		BaseDir: root,
		Metrics: metrics,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore: %v", err)
	}

	reg := bridge.NewEgressRegistry()
	if err := reg.Register(&failingEgressAdapter{ch: bridge.ChannelSlack, err: nil}); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	if err := reg.Register(&failingEgressAdapter{
		ch:  bridge.ChannelTelegram,
		err: errfmt.Errorf("telegram 502 Bearer %s /bot112233:AAFakeSecretVal/sendMessage", bearerToken),
	}); err != nil {
		t.Fatalf("register telegram: %v", err)
	}

	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		Receipts:       store,
		Metrics:        metrics,
		DisableRetries: true,
	})

	// Deliver 1 slack message + 1 duplicate (dedup) + 1 failing telegram message.
	slackMsg := bridge.EgressMessage{
		EventID:   "EVT-M1",
		InReplyTo: "ext:slack:m1",
		Channel:   bridge.ChannelSlack,
		Recipient: "C100",
		Body:      "ok",
	}
	if err := router.Dispatch(context.Background(), slackMsg); err != nil {
		t.Fatalf("slack dispatch 1: %v", err)
	}
	if err := router.Dispatch(context.Background(), slackMsg); err != nil {
		t.Fatalf("slack duplicate dispatch: %v", err)
	}
	if err := router.Dispatch(context.Background(), bridge.EgressMessage{
		EventID:   "EVT-M2",
		InReplyTo: "ext:telegram:m2",
		Channel:   bridge.ChannelTelegram,
		Recipient: "chat-9",
		Body:      "fail",
	}); err == nil {
		t.Fatal("expected telegram failure")
	}

	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        bearerToken,
		SkipMCPProbe: true,
		EgressRouter: router,
	})
	if err != nil {
		t.Fatalf("New(live): %v", err)
	}

	// Request without receipts_limit omits receipts.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, pathBridgeMetrics, bearerToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: expected 200, got %d (%s)", pathBridgeMetrics, rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	for _, secret := range []string{bearerToken, "112233:AAFakeSecretVal"} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("secret %q leaked in %s response: %s", secret, pathBridgeMetrics, rawBody)
		}
	}
	var resp BridgeMetricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal live metrics: %v", err)
	}
	if resp.Status != "success" || !resp.Configured || !resp.CredentialsRedacted {
		t.Fatalf("unexpected live metrics envelope: %+v", resp)
	}
	if resp.Metrics.Totals.Sent != 1 || resp.Metrics.Totals.Failed != 1 || resp.Metrics.Totals.Deduplicated != 1 {
		t.Fatalf("unexpected metrics totals: %+v", resp.Metrics.Totals)
	}
	if len(resp.Receipts) != 0 {
		t.Fatalf("expected receipts omitted without receipts_limit, got %d", len(resp.Receipts))
	}

	// Request with ?receipts_limit=1 returns only 1 most recent redacted receipt.
	recLimit := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recLimit, newTelemetryTestRequest(http.MethodGet, pathBridgeMetrics+"?receipts_limit=1", bearerToken))
	if recLimit.Code != http.StatusOK {
		t.Fatalf("GET %s?receipts_limit=1: expected 200, got %d (%s)", pathBridgeMetrics, recLimit.Code, recLimit.Body.String())
	}
	limitBody := recLimit.Body.String()
	for _, secret := range []string{bearerToken, "112233:AAFakeSecretVal"} {
		if strings.Contains(limitBody, secret) {
			t.Fatalf("secret %q leaked in receipts response: %s", secret, limitBody)
		}
	}
	var limitResp BridgeMetricsResponse
	if err := json.Unmarshal(recLimit.Body.Bytes(), &limitResp); err != nil {
		t.Fatalf("unmarshal receipts_limit response: %v", err)
	}
	if len(limitResp.Receipts) != 1 || limitResp.Receipts[0].InReplyTo != "ext:telegram:m2" {
		t.Fatalf("expected 1 most recent receipt (ext:telegram:m2), got %+v", limitResp.Receipts)
	}
}

func TestBridgeMetrics_InvalidReceiptsLimitFailsClosed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-metrics-bad-limit")
	const token = "metrics-bad-limit-token"
	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        token,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, query := range []string{
		"?receipts_limit=",
		"?receipts_limit=0",
		"?receipts_limit=-5",
		"?receipts_limit=abc",
		"?receipts_limit=" + strconv.Itoa(maxBridgeReceiptsLimit+1),
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, newTelemetryTestRequest(http.MethodGet, pathBridgeMetrics+query, token))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s%s: expected 400, got %d (%s)", pathBridgeMetrics, query, rec.Code, rec.Body.String())
		}
	}
}
