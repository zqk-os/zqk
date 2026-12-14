package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSlackEgressSender_WebhookSuccess(t *testing.T) {
	t.Parallel()

	var gotBody slackWebhookPayload
	var gotAuth string
	var gotContentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get(headerAuthorization)
		gotContentType = r.Header.Get(headerContentType)
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode webhook payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	sender := NewSlackEgressSender(SlackEgressConfig{
		WebhookURL: srv.URL,
		HTTPClient: srv.Client(),
	})
	if sender.Channel() != ChannelSlack {
		t.Fatalf("expected channel %q, got %q", ChannelSlack, sender.Channel())
	}

	if err := sender.Send(context.Background(), "", "1710000000.000100", "  deploy complete  "); err != nil {
		t.Fatalf("webhook Send failed: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("expected no Authorization header on webhook, got %q", gotAuth)
	}
	if !strings.Contains(gotContentType, "application/json") {
		t.Fatalf("expected JSON Content-Type, got %q", gotContentType)
	}
	if gotBody.Text != "deploy complete" || gotBody.ThreadTS != "1710000000.000100" {
		t.Fatalf("unexpected webhook payload: %+v", gotBody)
	}
}

func TestSlackEgressSender_WebhookJSONAndErrors(t *testing.T) {
	t.Parallel()

	// JSON {"ok": true} response on webhook endpoint
	srvJSONOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srvJSONOK.Close()

	sOK := NewSlackEgressSender(SlackEgressConfig{WebhookURL: srvJSONOK.URL, HTTPClient: srvJSONOK.Client()})
	if err := sOK.Send(context.Background(), "", "", "ping"); err != nil {
		t.Fatalf("expected JSON ok webhook to succeed, got: %v", err)
	}

	// HTTP 500 on webhook endpoint
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal_error"))
	}))
	defer srv500.Close()

	s500 := NewSlackEgressSender(SlackEgressConfig{WebhookURL: srv500.URL, HTTPClient: srv500.Client()})
	if err := s500.Send(context.Background(), "", "", "ping"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got: %v", err)
	}

	// Unparseable non-"ok" webhook response fails closed
	srvBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("invalid_payload"))
	}))
	defer srvBad.Close()

	sBad := NewSlackEgressSender(SlackEgressConfig{WebhookURL: srvBad.URL, HTTPClient: srvBad.Client()})
	if err := sBad.Send(context.Background(), "", "", "ping"); err == nil {
		t.Fatal("expected error for non-ok webhook body")
	}
}

func TestSlackEgressSender_WebAPISuccess(t *testing.T) {
	t.Parallel()

	var gotPath string
	var gotAuth string
	var gotBody slackPostMessagePayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get(headerAuthorization)
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode web api payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	sender := NewSlackEgressSender(SlackEgressConfig{
		BotToken:       "slack-stub-token",
		DefaultChannel: "C_DEFAULT",
		BaseURL:        srv.URL,
		HTTPClient:     srv.Client(),
	})

	if err := sender.Send(context.Background(), "", "1710000001.000200", "status: green"); err != nil {
		t.Fatalf("web api Send failed: %v", err)
	}
	if gotPath != slackChatPostMessagePath {
		t.Fatalf("expected path %q, got %q", slackChatPostMessagePath, gotPath)
	}
	if gotAuth != "Bearer slack-stub-token" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotBody.Channel != "C_DEFAULT" || gotBody.Text != "status: green" || gotBody.ThreadTS != "1710000001.000200" {
		t.Fatalf("unexpected web api payload: %+v", gotBody)
	}
}

func TestSlackEgressSender_WebAPIErrorsAndValidation(t *testing.T) {
	t.Parallel()

	// API ok: false fail-closed
	srvNotOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
	}))
	defer srvNotOK.Close()

	sNotOK := NewSlackEgressSender(SlackEgressConfig{
		BotToken:   "slack-stub-token",
		BaseURL:    srvNotOK.URL,
		HTTPClient: srvNotOK.Client(),
	})
	if err := sNotOK.Send(context.Background(), "C_MISSING", "", "hello"); err == nil || !strings.Contains(err.Error(), "channel_not_found") {
		t.Fatalf("expected channel_not_found error, got: %v", err)
	}

	// HTTP 500 fail-closed
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv500.Close()

	s500 := NewSlackEgressSender(SlackEgressConfig{
		BotToken:   "slack-stub-token",
		BaseURL:    srv500.URL,
		HTTPClient: srv500.Client(),
	})
	if err := s500.Send(context.Background(), "C123", "", "hello"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got: %v", err)
	}

	// Validation fail-closed cases
	var nilSender *SlackEgressSender
	if err := nilSender.Send(context.Background(), "C1", "", "hi"); err == nil {
		t.Fatal("expected error on nil SlackEgressSender")
	}
	sNoAuth := NewSlackEgressSender(SlackEgressConfig{})
	if err := sNoAuth.Send(context.Background(), "C1", "", "hi"); err == nil {
		t.Fatal("expected error when both WebhookURL and BotToken are missing")
	}
	sNoChan := NewSlackEgressSender(SlackEgressConfig{BotToken: "slack-stub-token"})
	if err := sNoChan.Send(context.Background(), "", "", "hi"); err == nil {
		t.Fatal("expected error when target channel is missing")
	}
	if err := sNoChan.Send(context.Background(), "C1", "", "   "); err == nil {
		t.Fatal("expected error when message text is empty")
	}
}

func TestTelegramEgressSender_SendMessageSuccess(t *testing.T) {
	t.Parallel()

	const botToken = "123456:TEST_TOKEN_VALUE"
	var gotPath string
	var gotBody telegramSendMessagePayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode telegram payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	sender := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken:      botToken,
		DefaultChatID: "-1001234567890",
		BaseURL:       srv.URL,
		HTTPClient:    srv.Client(),
	})
	if sender.Channel() != ChannelTelegram {
		t.Fatalf("expected channel %q, got %q", ChannelTelegram, sender.Channel())
	}

	if err := sender.Send(context.Background(), "", "42", "  approved  "); err != nil {
		t.Fatalf("telegram Send failed: %v", err)
	}
	expectedPath := "/bot" + botToken + "/sendMessage"
	if gotPath != expectedPath {
		t.Fatalf("expected path %q, got %q", expectedPath, gotPath)
	}
	if gotBody.ChatID != "-1001234567890" || gotBody.Text != "approved" || gotBody.ReplyToMessageID != 42 {
		t.Fatalf("unexpected telegram payload: %+v", gotBody)
	}
}

func TestTelegramEgressSender_ErrorsAndCancellation(t *testing.T) {
	t.Parallel()

	// ok: false fail-closed
	srvNotOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
	}))
	defer srvNotOK.Close()

	sNotOK := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken:   "123:ABC",
		BaseURL:    srvNotOK.URL,
		HTTPClient: srvNotOK.Client(),
	})
	if err := sNotOK.Send(context.Background(), "999", "", "hi"); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("expected chat not found error, got: %v", err)
	}

	// HTTP 401 fail-closed
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
	}))
	defer srv401.Close()

	s401 := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken:   "123:BAD",
		BaseURL:    srv401.URL,
		HTTPClient: srv401.Client(),
	})
	if err := s401.Send(context.Background(), "999", "", "hi"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected HTTP 401 error, got: %v", err)
	}

	// Invalid JSON response fail-closed
	srvBadJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer srvBadJSON.Close()

	sBadJSON := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken:   "123:ABC",
		BaseURL:    srvBadJSON.URL,
		HTTPClient: srvBadJSON.Client(),
	})
	if err := sBadJSON.Send(context.Background(), "999", "", "hi"); err == nil {
		t.Fatal("expected error for invalid JSON response")
	}

	// Context cancellation & secret redaction in transport errors
	const secretToken = "999999:SUPER_SECRET_BOT_TOKEN"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	sCanceled := NewTelegramEgressSender(TelegramEgressConfig{
		BotToken: secretToken,
		BaseURL:  srvNotOK.URL,
		// Leave HTTPClient nil to exercise bounded default client path as well.
	})
	err := sCanceled.Send(ctx, "999", "", "hi")
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled in error chain, got: %v", err)
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("bot token leaked in error message: %s", err.Error())
	}
}

func TestTelegramEgressSender_ValidationFailClosed(t *testing.T) {
	t.Parallel()

	var nilSender *TelegramEgressSender
	if err := nilSender.Send(context.Background(), "1", "", "hi"); err == nil {
		t.Fatal("expected error on nil TelegramEgressSender")
	}

	noToken := NewTelegramEgressSender(TelegramEgressConfig{})
	if err := noToken.Send(context.Background(), "1", "", "hi"); err == nil {
		t.Fatal("expected error when bot token is empty")
	}

	withToken := NewTelegramEgressSender(TelegramEgressConfig{BotToken: "123:TOK"})
	if err := withToken.Send(context.Background(), "1", "", "   "); err == nil {
		t.Fatal("expected error when text is empty")
	}
	if err := withToken.Send(context.Background(), "", "", "hi"); err == nil {
		t.Fatal("expected error when chat_id is empty")
	}
	if err := withToken.Send(context.Background(), "1", "not-a-number", "hi"); err == nil {
		t.Fatal("expected error for non-numeric reply_to_message_id")
	}
	if err := withToken.Send(context.Background(), "1", "-5", "hi"); err == nil {
		t.Fatal("expected error for negative reply_to_message_id")
	}
}
