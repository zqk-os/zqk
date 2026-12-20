package bridge

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/agentfeed"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func generateDiscordTestKeypair(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 keypair: %v", err)
	}
	return hex.EncodeToString(pub), priv
}

func signDiscordTest(priv ed25519.PrivateKey, ts string, body []byte) string {
	payload := buildSignedPayload(ts, body)
	sig := ed25519.Sign(priv, payload)
	return hex.EncodeToString(sig)
}

func TestDiscordAdapter_ParsePing(t *testing.T) {
	t.Parallel()
	payload := []byte(`{"type":1,"id":"inter-ping-1","application_id":"app-1"}`)
	msg, err := Parse("discord", payload)
	if err != nil {
		t.Fatalf("Parse ping failed: %v", err)
	}
	if msg.Channel != ChannelDiscord {
		t.Fatalf("expected channel %q, got %q", ChannelDiscord, msg.Channel)
	}
	if !IsDiscordPing(msg) {
		t.Fatalf("expected IsDiscordPing to return true, got metadata %+v", msg.Metadata)
	}
	if msg.ExternalID != "inter-ping-1" {
		t.Fatalf("expected external_id inter-ping-1, got %q", msg.ExternalID)
	}
	if msg.Text != discordPingText {
		t.Fatalf("expected ping text %q, got %q", discordPingText, msg.Text)
	}
}

func TestDiscordAdapter_ParseApplicationCommand(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"type": 2,
		"id": "inter-cmd-42",
		"channel_id": "chan-100",
		"guild_id": "guild-200",
		"member": {"user": {"id": "usr-777", "username": "alice"}},
		"data": {
			"name": "zqk",
			"options": [
				{
					"name": "steer",
					"options": [
						{"name": "target", "value": "worker-1"},
						{"name": "count", "value": 3},
						{"name": "force", "value": true},
						{"name": "flag"}
					]
				}
			]
		}
	}`)
	msg, err := Parse("discord", payload)
	if err != nil {
		t.Fatalf("Parse application command failed: %v", err)
	}
	if msg.Channel != ChannelDiscord {
		t.Fatalf("expected channel discord, got %q", msg.Channel)
	}
	if msg.FromUser != "usr-777" {
		t.Fatalf("expected FromUser usr-777, got %q", msg.FromUser)
	}
	if msg.ThreadID != "chan-100" {
		t.Fatalf("expected ThreadID chan-100, got %q", msg.ThreadID)
	}
	if msg.ExternalID != "inter-cmd-42" {
		t.Fatalf("expected ExternalID inter-cmd-42, got %q", msg.ExternalID)
	}
	wantText := "/zqk steer worker-1 3 true flag"
	if msg.Text != wantText {
		t.Fatalf("expected text %q, got %q", wantText, msg.Text)
	}
	if msg.Metadata[MetaKeyDiscordCommand] != "zqk" || msg.Metadata[MetaKeyDiscordGuildID] != "guild-200" {
		t.Fatalf("unexpected metadata: %+v", msg.Metadata)
	}
	if IsDiscordPing(msg) {
		t.Fatal("application command must not be classified as ping")
	}
}

func TestDiscordAdapter_ParseMessageComponent(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"type": 3,
		"id": "inter-comp-9",
		"channel_id": "chan-300",
		"user": {"id": "usr-dm-5", "username": "bob"},
		"data": {
			"custom_id": "approve:BLI-99",
			"component_type": 3,
			"values": ["confirm", "fast"]
		}
	}`)
	msg, err := Parse("discord", payload)
	if err != nil {
		t.Fatalf("Parse message component failed: %v", err)
	}
	if msg.FromUser != "usr-dm-5" {
		t.Fatalf("expected FromUser usr-dm-5, got %q", msg.FromUser)
	}
	if msg.Text != "approve:BLI-99 confirm fast" {
		t.Fatalf("unexpected component text: %q", msg.Text)
	}
	if msg.Metadata[MetaKeyDiscordCustomID] != "approve:BLI-99" {
		t.Fatalf("unexpected metadata: %+v", msg.Metadata)
	}

	// Fallback to nested message.content when data has empty custom_id
	fallbackPayload := []byte(`{
		"type": 3,
		"id": "inter-comp-10",
		"data": {"component_type": 2},
		"message": {"id": "m-1", "content": "button fallback text"}
	}`)
	msgFallback, err := Parse("discord", fallbackPayload)
	if err != nil {
		t.Fatalf("Parse component fallback failed: %v", err)
	}
	if msgFallback.Text != "button fallback text" {
		t.Fatalf("expected fallback text, got %q", msgFallback.Text)
	}

	// Fallback when data is nil but message is present
	nilDataPayload := []byte(`{
		"type": 3,
		"id": "inter-comp-11",
		"message": {"id": "m-2", "content": "nil data fallback"}
	}`)
	msgNilData, err := Parse("discord", nilDataPayload)
	if err != nil {
		t.Fatalf("Parse component nil data fallback failed: %v", err)
	}
	if msgNilData.Text != "nil data fallback" {
		t.Fatalf("expected nil data fallback text, got %q", msgNilData.Text)
	}
}

func TestDiscordAdapter_ParseRelayMessageAndSteerMapping(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"id": "msg-555",
		"channel_id": "chan-900",
		"thread_id": "thread-901",
		"guild_id": "guild-902",
		"content": "ship v0.20.0 now",
		"author": {"id": "author-123", "username": "carol"}
	}`)
	msg, err := Parse("discord", payload)
	if err != nil {
		t.Fatalf("Parse relay message failed: %v", err)
	}
	if msg.FromUser != "author-123" || msg.ThreadID != "thread-901" || msg.Text != "ship v0.20.0 now" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	if msg.Metadata[MetaKeyDiscordThreadID] != "thread-901" || msg.Metadata[MetaKeyDiscordChannelID] != "chan-900" {
		t.Fatalf("unexpected metadata: %+v", msg.Metadata)
	}

	in, err := ToSteerInput("/repo", msg)
	if err != nil {
		t.Fatalf("ToSteerInput failed: %v", err)
	}
	if in.Sender != agentfeed.FeedSenderMessagingBridge+"_discord" {
		t.Fatalf("expected sender %q, got %q", agentfeed.FeedSenderMessagingBridge+"_discord", in.Sender)
	}
	if in.InReplyTo != "ext:discord:msg-555" {
		t.Fatalf("expected InReplyTo ext:discord:msg-555, got %q", in.InReplyTo)
	}

	// Nested thread object + username fallback when IDs are absent
	nestedPayload := []byte(`{
		"id": "msg-556",
		"channel_id": "chan-900",
		"thread": {"id": "nested-thread-7"},
		"content": "nested thread hello",
		"author": {"username": "dave"}
	}`)
	msgNested, err := Parse("discord", nestedPayload)
	if err != nil {
		t.Fatalf("Parse nested thread failed: %v", err)
	}
	if msgNested.ThreadID != "nested-thread-7" || msgNested.FromUser != "dave" {
		t.Fatalf("unexpected nested msg: %+v", msgNested)
	}
}

func TestDiscordAdapter_ParseErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		payload []byte
	}{
		{name: "empty", payload: []byte("   ")},
		{name: "invalid_json", payload: []byte("{bad-json")},
		{name: "missing_text", payload: []byte(`{"id":"1","channel_id":"c1"}`)},
		{name: "slash_without_data", payload: []byte(`{"type":2,"id":"2"}`)},
		{name: "component_without_text", payload: []byte(`{"type":3,"id":"3","data":{}}`)},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse("discord", tc.payload); err == nil {
				t.Fatalf("expected error for case %s", tc.name)
			}
		})
	}
}

func TestVerifyDiscordEd25519_ValidAndAdversarial(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	pubHex, priv := generateDiscordTestKeypair(t)
	otherPubHex, _ := generateDiscordTestKeypair(t)
	body := []byte(`{"type":2,"id":"inter-1","data":{"name":"status"}}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := signDiscordTest(priv, ts, body)

	// Valid signature
	if err := VerifyDiscordEd25519(pubHex, ts, sig, body, now, DefaultReplayWindow); err != nil {
		t.Fatalf("expected valid Ed25519 verification, got: %v", err)
	}

	// Default now and default maxAge
	liveTS := strconv.FormatInt(time.Now().Unix(), 10)
	liveSig := signDiscordTest(priv, liveTS, body)
	if err := VerifyDiscordEd25519(pubHex, liveTS, liveSig, body, time.Time{}, 0); err != nil {
		t.Fatalf("expected valid default clock/window verification, got: %v", err)
	}

	// Tampered body
	if err := VerifyDiscordEd25519(pubHex, ts, sig, []byte(`{"type":2,"id":"tampered"}`), now, DefaultReplayWindow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered body, got: %v", err)
	}

	// Wrong public key
	if err := VerifyDiscordEd25519(otherPubHex, ts, sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got: %v", err)
	}

	// Missing public key
	if err := VerifyDiscordEd25519("", ts, sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret for empty key, got: %v", err)
	}

	// Malformed hex public key
	if err := VerifyDiscordEd25519("zzzz", ts, sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret for malformed hex key, got: %v", err)
	}

	// Short public key
	if err := VerifyDiscordEd25519("aabbccdd", ts, sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret for short key, got: %v", err)
	}

	// Missing signature
	if err := VerifyDiscordEd25519(pubHex, ts, "", body, now, DefaultReplayWindow); !errors.Is(err, ErrMissingSignature) {
		t.Fatalf("expected ErrMissingSignature for empty signature, got: %v", err)
	}

	// Malformed hex signature
	if err := VerifyDiscordEd25519(pubHex, ts, "not-hex!", body, now, DefaultReplayWindow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for malformed hex sig, got: %v", err)
	}

	// Short signature
	if err := VerifyDiscordEd25519(pubHex, ts, "deadbeef", body, now, DefaultReplayWindow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for short sig, got: %v", err)
	}

	// Missing timestamp
	if err := VerifyDiscordEd25519(pubHex, "", sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrMissingTimestamp) {
		t.Fatalf("expected ErrMissingTimestamp, got: %v", err)
	}

	// Bad timestamp
	if err := VerifyDiscordEd25519(pubHex, "abc", sig, body, now, DefaultReplayWindow); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp, got: %v", err)
	}

	// Expired timestamp
	expiredTS := strconv.FormatInt(now.Add(-DefaultReplayWindow-time.Second).Unix(), 10)
	expiredSig := signDiscordTest(priv, expiredTS, body)
	if err := VerifyDiscordEd25519(pubHex, expiredTS, expiredSig, body, now, DefaultReplayWindow); !errors.Is(err, ErrReplayWindowExpired) {
		t.Fatalf("expected ErrReplayWindowExpired for expired ts, got: %v", err)
	}

	// Future timestamp
	futureTS := strconv.FormatInt(now.Add(DefaultReplayWindow+time.Second).Unix(), 10)
	futureSig := signDiscordTest(priv, futureTS, body)
	if err := VerifyDiscordEd25519(pubHex, futureTS, futureSig, body, now, DefaultReplayWindow); !errors.Is(err, ErrReplayWindowExpired) {
		t.Fatalf("expected ErrReplayWindowExpired for future ts, got: %v", err)
	}
}

func TestSecurityGate_DiscordAuthorizationE2E(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	pubHex, priv := generateDiscordTestKeypair(t)

	allowlist := NewSenderAllowlist()
	if err := allowlist.Allow(ChannelDiscord, "usr-777", IdentityBinding{
		AccountID:  "ACC-DISCORD-01",
		PersonaRef: "operator",
		AgentID:    "tpm",
	}); err != nil {
		t.Fatalf("allowlist.Allow failed: %v", err)
	}

	gate, err := NewSecurityGate(allowlist)
	if err != nil {
		t.Fatalf("NewSecurityGate failed: %v", err)
	}
	if err := gate.RegisterDiscordVerifier(pubHex, ReplayWindowValidator{
		Window: DefaultReplayWindow,
		Now:    func() time.Time { return now },
	}); err != nil {
		t.Fatalf("RegisterDiscordVerifier failed: %v", err)
	}

	body := []byte(`{"type":2,"id":"inter-1","member":{"user":{"id":"usr-777"}},"data":{"name":"status"}}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	headers := http.Header{}
	headers.Set(HeaderDiscordTimestamp, ts)
	headers.Set(HeaderDiscordSignature, signDiscordTest(priv, ts, body))

	// Authorized request
	binding, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelDiscord,
		Headers:  headers,
		Body:     body,
		SenderID: "usr-777",
	})
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if binding.AccountID != "ACC-DISCORD-01" || binding.AgentID != "tpm" {
		t.Fatalf("unexpected binding: %+v", binding)
	}

	// Unallowlisted sender fails closed even with valid signature
	if _, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelDiscord,
		Headers:  headers,
		Body:     body,
		SenderID: "usr-evil",
	}); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected ErrSenderNotAllowed, got: %v", err)
	}

	// Tampered signature fails closed
	badHeaders := headers.Clone()
	badHeaders.Set(HeaderDiscordSignature, strings.Repeat("00", ed25519.SignatureSize))
	if _, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelDiscord,
		Headers:  badHeaders,
		Body:     body,
		SenderID: "usr-777",
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got: %v", err)
	}
}

func TestDiscordEgressAdapter_ConfigAndValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := NewDiscordEgressAdapter(DiscordEgressConfig{}); err == nil {
		t.Fatal("expected error when both webhook_url and bot_token are empty")
	}
	if _, err := NewDiscordEgressAdapter(DiscordEgressConfig{WebhookURL: "ftp://invalid.example/hook"}); err == nil {
		t.Fatal("expected error for non-http webhook scheme")
	}
	if _, err := NewDiscordEgressAdapter(DiscordEgressConfig{WebhookURL: "not-a-url"}); err == nil {
		t.Fatal("expected error for malformed webhook URL")
	}

	var nilAdapter *DiscordEgressAdapter
	if err := nilAdapter.Send(context.Background(), EgressMessage{Body: "hi"}); err == nil {
		t.Fatal("expected error on nil adapter")
	}

	adapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{BotToken: "discord-stub-token"})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter failed: %v", err)
	}
	if adapter.Channel() != ChannelDiscord {
		t.Fatalf("expected ChannelDiscord, got %q", adapter.Channel())
	}
	if err := adapter.Send(context.Background(), EgressMessage{}); err == nil {
		t.Fatal("expected error for empty content")
	}
	if err := adapter.Send(context.Background(), EgressMessage{Body: "hello"}); err == nil {
		t.Fatal("expected error when target channel_id is missing in bot mode")
	}
}

func TestDiscordEgressAdapter_WebhookDeliveryAndChunking(t *testing.T) {
	t.Parallel()

	var (
		mu          sync.Mutex
		gotPayloads []discordOutboundPayload
		gotThreadID string
		gotAuth     string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p discordOutboundPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		mu.Lock()
		gotPayloads = append(gotPayloads, p)
		gotThreadID = r.URL.Query().Get(discordThreadIDQueryParam)
		gotAuth = r.Header.Get(headerAuthorization)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	adapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{
		WebhookURL: srv.URL + "/api/webhooks/123/secret-hook-token",
		Username:   "ZQK Bot",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter failed: %v", err)
	}

	// Build a multi-byte UTF-8 message exceeding 2000 runes with newlines and spaces
	longBody := strings.Repeat("status-✅ ", 260) + "\n" + strings.Repeat("x", 2100)
	if err := adapter.Send(context.Background(), EgressMessage{
		Summary:  "Release Summary",
		Body:     longBody,
		Metadata: map[string]string{MetaKeyDiscordThreadID: "thread-42"},
	}); err != nil {
		t.Fatalf("webhook Send failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "" {
		t.Fatalf("expected no Authorization header for webhook, got %q", gotAuth)
	}
	if gotThreadID != "thread-42" {
		t.Fatalf("expected thread_id=thread-42, got %q", gotThreadID)
	}
	if len(gotPayloads) < 3 {
		t.Fatalf("expected at least 3 chunks, got %d", len(gotPayloads))
	}
	for i, p := range gotPayloads {
		if !utf8.ValidString(p.Content) {
			t.Fatalf("chunk %d contains invalid UTF-8", i)
		}
		if utf8.RuneCountInString(p.Content) > MaxDiscordMessageLength {
			t.Fatalf("chunk %d exceeds %d runes: got %d", i, MaxDiscordMessageLength, utf8.RuneCountInString(p.Content))
		}
		if p.Username != "ZQK Bot" {
			t.Fatalf("expected username ZQK Bot, got %q", p.Username)
		}
	}
}

func TestDiscordEgressAdapter_BotAPIDeliveryAndRouterE2E(t *testing.T) {
	t.Parallel()

	var (
		gotPath string
		gotAuth string
		gotBody discordOutboundPayload
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get(headerAuthorization)
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode bot api payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"discord-msg-1"}`))
	}))
	defer srv.Close()

	adapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{
		BotToken:         "discord-bot-secret-999",
		DefaultChannelID: "chan-default-7",
		BaseURL:          srv.URL,
		HTTPClient:       srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter failed: %v", err)
	}

	reg := NewEgressRegistry()
	if err := reg.Register(adapter); err != nil {
		t.Fatalf("reg.Register failed: %v", err)
	}
	router := NewEgressRouter(EgressRouterConfig{
		DisableRetries: true,
		Registry:       reg,
	})

	if err := router.Dispatch(context.Background(), EgressMessage{
		Channel: ChannelDiscord,
		Summary: "All green",
		Body:    "All green",
	}); err != nil {
		t.Fatalf("router.Dispatch failed: %v", err)
	}

	if gotPath != "/channels/chan-default-7/messages" {
		t.Fatalf("unexpected bot api path: %q", gotPath)
	}
	if gotAuth != "Bot discord-bot-secret-999" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotBody.Content != "All green" {
		t.Fatalf("expected deduplicated summary/body 'All green', got %q", gotBody.Content)
	}
}

func TestDiscordEgressAdapter_ErrorHandlingAndSecretRedaction(t *testing.T) {
	t.Parallel()

	secretToken := "super-secret-discord-bot-token-xyz"
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"401 Unauthorized for ` + secretToken + `"}`))
	}))
	defer srv401.Close()

	botAdapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{
		BotToken:         secretToken,
		DefaultChannelID: "chan-1",
		BaseURL:          srv401.URL,
		HTTPClient:       srv401.Client(),
	})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter failed: %v", err)
	}

	err = botAdapter.Send(context.Background(), EgressMessage{Body: "test"})
	if err == nil {
		t.Fatal("expected HTTP 401 error")
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected HTTP 401 in error, got: %v", err)
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error leaked raw bot token: %v", err)
	}
	if !strings.Contains(err.Error(), redactedSecretToken) {
		t.Fatalf("expected redacted token marker in error, got: %v", err)
	}

	// Empty 500 body
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv500.Close()

	srv500Adapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{
		WebhookURL: srv500.URL + "/webhooks/1/secret-hook",
		HTTPClient: srv500.Client(),
	})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter 500 failed: %v", err)
	}
	err = srv500Adapter.Send(nilContext, EgressMessage{Summary: "only summary"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got: %v", err)
	}

	// Closed server transport error redacts webhook URL
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	closedURL := closedSrv.URL + "/webhooks/99/very-secret-webhook-token"
	closedSrv.Close()

	closedAdapter, err := NewDiscordEgressAdapter(DiscordEgressConfig{
		WebhookURL: closedURL,
		HTTPClient: closedSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewDiscordEgressAdapter closed failed: %v", err)
	}
	err = closedAdapter.Send(context.Background(), EgressMessage{Body: "unreachable"})
	if err == nil {
		t.Fatal("expected transport error for closed server")
	}
	if strings.Contains(err.Error(), "very-secret-webhook-token") {
		t.Fatalf("transport error leaked webhook secret: %v", err)
	}

	// Cancelled context aborts before HTTP call
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := botAdapter.Send(ctx, EgressMessage{Body: "cancelled"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestChunkDiscordContent_Boundaries(t *testing.T) {
	t.Parallel()

	// Zero maxRunes defaults to MaxDiscordMessageLength
	short := chunkDiscordContent("hello", 0)
	if len(short) != 1 || short[0] != "hello" {
		t.Fatalf("unexpected short chunks: %+v", short)
	}

	// Newline boundary preferred over space
	nlText := strings.Repeat("a", 7) + "\n" + strings.Repeat("b", 5)
	nlChunks := chunkDiscordContent(nlText, 10)
	if len(nlChunks) != 2 || nlChunks[0] != strings.Repeat("a", 7) || nlChunks[1] != strings.Repeat("b", 5) {
		t.Fatalf("unexpected newline chunks: %+v", nlChunks)
	}

	// Hard split when no whitespace in second half
	hardText := strings.Repeat("z", 25)
	hardChunks := chunkDiscordContent(hardText, 10)
	if len(hardChunks) != 3 || len(hardChunks[0]) != 10 || len(hardChunks[1]) != 10 || len(hardChunks[2]) != 5 {
		t.Fatalf("unexpected hard-split chunks: %+v", hardChunks)
	}
}
