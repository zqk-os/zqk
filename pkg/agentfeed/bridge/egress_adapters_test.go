package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEgressAdapters_SMS_Slack_Telegram_AndNilGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Nil adapter guards fail closed.
	var nilSMS *SMSEgressAdapter
	if nilSMS.Channel() != ChannelSMS {
		t.Fatalf("nilSMS.Channel()=%q", nilSMS.Channel())
	}
	if err := nilSMS.Send(ctx, EgressMessage{Body: "hi"}); err == nil {
		t.Fatal("expected error on nil SMSEgressAdapter")
	}
	if err := NewSMSEgressAdapter(nil).Send(ctx, EgressMessage{Body: "hi"}); err == nil {
		t.Fatal("expected error on SMSEgressAdapter with nil sender")
	}

	var nilSlack *SlackEgressAdapter
	if nilSlack.Channel() != ChannelSlack {
		t.Fatalf("nilSlack.Channel()=%q", nilSlack.Channel())
	}
	if err := nilSlack.Send(ctx, EgressMessage{Body: "hi"}); err == nil {
		t.Fatal("expected error on nil SlackEgressAdapter")
	}

	var nilTelegram *TelegramEgressAdapter
	if nilTelegram.Channel() != ChannelTelegram {
		t.Fatalf("nilTelegram.Channel()=%q", nilTelegram.Channel())
	}
	if err := nilTelegram.Send(ctx, EgressMessage{Body: "hi"}); err == nil {
		t.Fatal("expected error on nil TelegramEgressAdapter")
	}

	// Mock HTTP backends for SMS, Slack, and Telegram.
	var gotSMSBody, gotSlackChannel, gotSlackThread, gotTelegramChat string
	smsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]string
		_ = json.NewDecoder(r.Body).Decode(&p)
		gotSMSBody = p["to"] + ":" + p["body"]
		w.WriteHeader(http.StatusOK)
	}))
	defer smsSrv.Close()

	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]string
		_ = json.NewDecoder(r.Body).Decode(&p)
		gotSlackChannel = p["channel"]
		gotSlackThread = p["thread_ts"]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slackSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		if v, ok := p["chat_id"].(string); ok {
			gotTelegramChat = v
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	smsSender, err := NewGenericSMSSender(GenericSMSConfig{
		EndpointURL: smsSrv.URL,
		FromNumber:  "+15550001111",
		HTTPClient:  smsSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGenericSMSSender: %v", err)
	}
	slackSender := NewSlackEgressSender(SlackEgressConfig{
		BotToken:   "test-slack-token",
		BaseURL:    slackSrv.URL,
		HTTPClient: slackSrv.Client(),
	})
	tgSender := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken:   "test-tg-token",
		BaseURL:    tgSrv.URL,
		HTTPClient: tgSrv.Client(),
	})

	reg := NewEgressRegistry()
	for _, adapter := range []EgressAdapter{
		NewSMSEgressAdapter(smsSender),
		NewSlackEgressAdapter(slackSender),
		NewTelegramEgressAdapter(tgSender),
	} {
		if err := reg.Register(adapter); err != nil {
			t.Fatalf("Register %s: %v", adapter.Channel(), err)
		}
	}

	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
	})

	if err := router.Dispatch(ctx, EgressMessage{
		Channel:   ChannelSMS,
		Recipient: "+15559998888",
		Body:      "sms ack",
	}); err != nil {
		t.Fatalf("SMS dispatch: %v", err)
	}
	if gotSMSBody != "+15559998888:sms ack" {
		t.Fatalf("gotSMSBody=%q", gotSMSBody)
	}

	if err := router.Dispatch(ctx, EgressMessage{
		Channel: ChannelSlack,
		Target:  "C123",
		Summary: "slack ack",
		Metadata: map[string]string{
			MetaKeyThreadTS: "1700000.1",
		},
	}); err != nil {
		t.Fatalf("Slack dispatch: %v", err)
	}
	if gotSlackChannel != "C123" || gotSlackThread != "1700000.1" {
		t.Fatalf("slack got channel=%q thread=%q", gotSlackChannel, gotSlackThread)
	}

	if err := router.Dispatch(ctx, EgressMessage{
		Channel: ChannelTelegram,
		Target:  "9001",
		Body:    "tg ack",
		Metadata: map[string]string{
			MetaKeyReplyToMessageID: "42",
		},
	}); err != nil {
		t.Fatalf("Telegram dispatch: %v", err)
	}
	if !strings.EqualFold(gotTelegramChat, "9001") {
		t.Fatalf("gotTelegramChat=%q", gotTelegramChat)
	}
}
