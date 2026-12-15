package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge/notify"
	"github.com/zqk-os/zqk/pkg/agentfeed/httpapi"
)

func mapEnv(vals map[string]string) func(string) string {
	return func(k string) string {
		return vals[k]
	}
}

func TestBuildBridgeSecurityFromEnv(t *testing.T) {
	t.Parallel()

	// 1. Empty env -> disabled (nil, nil, nil).
	gate, channels, err := buildBridgeSecurityFromEnv(mapEnv(map[string]string{}))
	if err != nil || gate != nil || len(channels) != 0 {
		t.Fatalf("empty env: gate=%v channels=%v err=%v", gate, channels, err)
	}

	// 2. Configured env -> verifiers + allowlist wired cleanly without leaking secrets.
	const (
		twilioSecret  = "env-twilio-secret-xyz"
		slackSecret   = "env-slack-secret-xyz"
		genericSecret = "env-generic-secret-xyz"
	)
	gate, channels, err = buildBridgeSecurityFromEnv(mapEnv(map[string]string{
		envBridgeTwilioAuthToken:      twilioSecret,
		envBridgeSlackSigningSecret:   slackSecret,
		envBridgeGenericSigningSecret: genericSecret,
		envBridgeReplayWindowSeconds:  "120",
		envBridgeAllowlist:            "sms:+15551234567=ACC-sms-1|PER-ops|sms_agent, slack:U999=ACC-slack-1",
	}))
	if err != nil {
		t.Fatalf("configured security env: %v", err)
	}
	if gate == nil {
		t.Fatal("expected non-nil SecurityGate")
	}
	wantChannels := []string{"generic", "slack", "sms"}
	if !reflect.DeepEqual(channels, wantChannels) {
		t.Fatalf("channels=%v want %v", channels, wantChannels)
	}

	// 3. Invalid replay window fails closed.
	if _, _, err := buildBridgeSecurityFromEnv(mapEnv(map[string]string{
		envBridgeSlackSigningSecret:  slackSecret,
		envBridgeReplayWindowSeconds: "-5",
	})); err == nil || strings.Contains(err.Error(), slackSecret) {
		t.Fatalf("invalid replay window: err=%v", err)
	}

	// 4. Malformed allowlist entries fail closed without leaking secrets.
	badAllowlists := []string{
		"missing_equals",
		"missing_colon=ACC-1",
		"sms:*=ACC-1",
		"sms:+15551234567=NOT_ACC_PREFIX",
	}
	for _, raw := range badAllowlists {
		if _, _, err := buildBridgeSecurityFromEnv(mapEnv(map[string]string{
			envBridgeAllowlist: raw,
		})); err == nil {
			t.Fatalf("allowlist %q should have failed", raw)
		}
	}
}

func TestBuildEgressRouterFromEnv(t *testing.T) {
	t.Parallel()

	// 1. Empty env -> disabled (nil, nil, nil).
	router, channels, err := buildEgressRouterFromEnv(mapEnv(map[string]string{}))
	if err != nil || router != nil || len(channels) != 0 {
		t.Fatalf("empty env: router=%v channels=%v err=%v", router, channels, err)
	}

	// 2. Twilio SMS + Slack Bot + Telegram wired against mock HTTP servers.
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockSrv.Close()

	const (
		twilioToken = "twilio-egress-secret-123"
		slackToken  = "slack-egress-secret-456"
		tgToken     = "telegram-egress-secret-789"
	)
	router, channels, err = buildEgressRouterFromEnv(mapEnv(map[string]string{
		envBridgeTwilioAccountSID:      "AC12345",
		envBridgeTwilioAuthToken:       twilioToken,
		envBridgeTwilioFromNumber:      "+15550001111",
		envBridgeTwilioBaseURL:         mockSrv.URL,
		envBridgeSlackBotToken:         slackToken,
		envBridgeSlackDefaultChannel:   "C123",
		envBridgeSlackBaseURL:          mockSrv.URL,
		envBridgeTelegramBotToken:      tgToken,
		envBridgeTelegramDefaultChatID: "999",
		envBridgeTelegramBaseURL:       mockSrv.URL,
	}))
	if err != nil {
		t.Fatalf("configured egress env: %v", err)
	}
	if router == nil {
		t.Fatal("expected non-nil EgressRouter")
	}
	wantChannels := []string{"slack", "sms", "telegram"}
	if !reflect.DeepEqual(channels, wantChannels) {
		t.Fatalf("channels=%v want %v", channels, wantChannels)
	}

	ctx := context.Background()
	for _, msg := range []bridge.EgressMessage{
		{Channel: bridge.ChannelSMS, Recipient: "+15552223333", Body: "hello sms"},
		{Channel: bridge.ChannelSlack, Body: "hello slack"},
		{Channel: bridge.ChannelTelegram, Body: "hello tg"},
	} {
		if err := router.Dispatch(ctx, msg); err != nil {
			t.Fatalf("Dispatch %s: %v", msg.Channel, err)
		}
	}

	// 3. Generic SMS + Slack Webhook variant.
	router2, channels2, err := buildEgressRouterFromEnv(mapEnv(map[string]string{
		envBridgeSMSEndpointURL:  mockSrv.URL,
		envBridgeSMSFromNumber:   "+15550002222",
		envBridgeSlackWebhookURL: mockSrv.URL,
	}))
	if err != nil {
		t.Fatalf("generic sms + slack webhook: %v", err)
	}
	if router2 == nil || !reflect.DeepEqual(channels2, []string{"slack", "sms"}) {
		t.Fatalf("router2=%v channels2=%v", router2, channels2)
	}

	// 4. Incomplete Twilio SMS config fails closed without leaking secrets.
	if _, _, err := buildEgressRouterFromEnv(mapEnv(map[string]string{
		envBridgeTwilioAccountSID: "AC12345",
		envBridgeTwilioAuthToken:  twilioToken,
		// Missing ZQK_BRIDGE_TWILIO_FROM_NUMBER
	})); err == nil || strings.Contains(err.Error(), twilioToken) {
		t.Fatalf("incomplete twilio config: err=%v", err)
	}
}

func TestBuildAlertRouterFromEnv(t *testing.T) {
	t.Parallel()

	// 1. Empty env and override -> disabled (nil, 0, nil).
	ar, count, err := buildAlertRouterFromEnv("", nil, mapEnv(map[string]string{}))
	if err != nil || ar != nil || count != 0 {
		t.Fatalf("empty env: ar=%v count=%d err=%v", ar, count, err)
	}

	// 2. Valid rules file via env var + mock egress router.
	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "alert-rules.yaml")
	rs := &notify.RuleSet{
		Version:       1,
		DigestEnabled: true,
		Rules: []notify.AlertRule{
			{
				ID:          "RULE-1",
				Name:        "Gate Blocked",
				Enabled:     true,
				EventKinds:  []notify.EventKind{notify.EventKindGateBlocked},
				MinSeverity: notify.SeverityWarning,
				Channels:    []bridge.Channel{bridge.ChannelSlack},
			},
		},
	}
	if err := notify.SaveRuleSet(rulesPath, rs); err != nil {
		t.Fatalf("save ruleset: %v", err)
	}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockSrv.Close()

	egress, _, err := buildEgressRouterFromEnv(mapEnv(map[string]string{
		envBridgeSlackWebhookURL: mockSrv.URL,
	}))
	if err != nil || egress == nil {
		t.Fatalf("build egress: egress=%v err=%v", egress, err)
	}

	ar, count, err = buildAlertRouterFromEnv("", egress, mapEnv(map[string]string{
		envBridgeAlertRulesFile: rulesPath,
	}))
	if err != nil || ar == nil || count != 1 {
		t.Fatalf("env alert router: ar=%v count=%d err=%v", ar, count, err)
	}

	rep := ar.Evaluate(context.Background(), notify.AlertEvent{
		ID:       "EVT-ENV-1",
		Kind:     notify.EventKindGateBlocked,
		Severity: notify.SeverityCritical,
		Title:    "Gate blocked",
	})
	if rep.MatchedRules != 1 || rep.Sent != 1 || rep.Failed != 0 {
		t.Fatalf("unexpected dispatch report: %+v", rep)
	}

	// Verify httpapi.Server wires AlertRouter cleanly.
	srv, err := httpapi.New(httpapi.Config{
		ProjectRoot:  dir,
		ListenAddr:   "127.0.0.1:0",
		Token:        "test-token",
		SkipMCPProbe: true,
		EgressRouter: egress,
		AlertRouter:  ar,
	})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	if srv.AlertRouter() != ar {
		t.Fatalf("expected srv.AlertRouter() == ar")
	}

	// 3. Flag override takes precedence over env var.
	ar2, count2, err := buildAlertRouterFromEnv(rulesPath, egress, mapEnv(map[string]string{
		envBridgeAlertRulesFile: filepath.Join(dir, "nonexistent.yaml"),
	}))
	if err != nil || ar2 == nil || count2 != 1 {
		t.Fatalf("override alert router: ar=%v count=%d err=%v", ar2, count2, err)
	}

	// 4. Missing file fails closed.
	if _, _, err := buildAlertRouterFromEnv(filepath.Join(dir, "missing.yaml"), egress, mapEnv(map[string]string{})); err == nil {
		t.Fatal("expected error for missing alert rules file")
	}

	// 5. NUL byte path fails closed.
	if _, _, err := buildAlertRouterFromEnv("bad\x00path.yaml", egress, mapEnv(map[string]string{})); err == nil {
		t.Fatal("expected error for NUL byte path")
	}
}
