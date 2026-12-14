package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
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
