package feed

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

type failingSecretStore struct {
	err error
}

func (f failingSecretStore) Get(_ context.Context, _ string) (string, error) {
	return "", f.err
}

func (f failingSecretStore) Set(_ context.Context, _, _ string) error {
	return f.err
}

func (f failingSecretStore) Delete(_ context.Context, _ string) error {
	return f.err
}

func (f failingSecretStore) List(_ context.Context, _ string) ([]string, error) {
	return nil, f.err
}

func newScopedMemoryStore(t *testing.T) secretstore.Store {
	t.Helper()
	store, err := secretstore.WithProjectScope(secretstore.NewMemoryStore(), defaultBridgeSecretProjectID)
	if err != nil {
		t.Fatalf("WithProjectScope: %v", err)
	}
	return store
}

func TestResolveBridgeSecretKeychainPrecedenceAndFallback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := newScopedMemoryStore(t)
	const (
		keychainVal = "keychain-slack-secret-999"
		envVal      = "env-slack-secret-111"
	)
	if err := store.Set(ctx, secretKeyBridgeSlackSigningSecret, keychainVal); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	// 1. Keychain entry takes precedence over env var.
	got, err := resolveBridgeSecret(ctx, store, secretKeyBridgeSlackSigningSecret, envBridgeSlackSigningSecret, mapEnv(map[string]string{
		envBridgeSlackSigningSecret: envVal,
	}))
	if err != nil {
		t.Fatalf("resolveBridgeSecret keychain precedence: %v", err)
	}
	if got != keychainVal {
		t.Fatalf("got=%q want %q", got, keychainVal)
	}

	// 2. Absent keychain entry falls back to env var.
	gotFallback, err := resolveBridgeSecret(ctx, store, secretKeyBridgeTelegramBotToken, envBridgeTelegramBotToken, mapEnv(map[string]string{
		envBridgeTelegramBotToken: "env-tg-token-222",
	}))
	if err != nil {
		t.Fatalf("resolveBridgeSecret env fallback: %v", err)
	}
	if gotFallback != "env-tg-token-222" {
		t.Fatalf("gotFallback=%q want %q", gotFallback, "env-tg-token-222")
	}

	// 3. Store error (non-ErrSecretNotFound) fails closed with secret redacted.
	leaked := "super-secret-value-do-not-leak"
	errStore := failingSecretStore{err: errors.New("backend failure with " + leaked)}
	_, err = resolveBridgeSecret(ctx, errStore, secretKeyBridgeDiscordBotToken, envBridgeDiscordBotToken, mapEnv(map[string]string{}))
	if err == nil {
		t.Fatal("expected error from failingSecretStore")
	}
	if strings.Contains(err.Error(), leaked) {
		t.Fatalf("secret leaked in error: %v", err)
	}
}

func TestBuildBridgeSecurityWithStoreDiscordAndKeychainPrecedence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := newScopedMemoryStore(t)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	discordPubHex := hex.EncodeToString(pub)

	if err := store.Set(ctx, secretKeyBridgeDiscordPublicKey, discordPubHex); err != nil {
		t.Fatalf("store.Set discord public key: %v", err)
	}
	if err := store.Set(ctx, secretKeyBridgeSlackSigningSecret, "keychain-slack-secret"); err != nil {
		t.Fatalf("store.Set slack signing secret: %v", err)
	}

	gate, channels, err := buildBridgeSecurityWithStore(ctx, store, mapEnv(map[string]string{
		envBridgeSlackSigningSecret: "env-slack-secret-overridden",
		envBridgeAllowlist:          "discord:usr-100=ACC-discord-1, slack:U1=ACC-slack-1",
	}))
	if err != nil {
		t.Fatalf("buildBridgeSecurityWithStore: %v", err)
	}
	if gate == nil {
		t.Fatal("expected non-nil SecurityGate")
	}
	wantChannels := []string{"discord", "slack"}
	if !reflect.DeepEqual(channels, wantChannels) {
		t.Fatalf("channels=%v want %v", channels, wantChannels)
	}

	// Verify env-only fallback for Discord public key also wires ChannelDiscord.
	gateEnv, channelsEnv, err := buildBridgeSecurityFromEnv(mapEnv(map[string]string{
		envBridgeDiscordPublicKey: discordPubHex,
		envBridgeAllowlist:        "discord:usr-100=ACC-discord-1",
	}))
	if err != nil {
		t.Fatalf("buildBridgeSecurityFromEnv discord: %v", err)
	}
	if gateEnv == nil || !reflect.DeepEqual(channelsEnv, []string{"discord"}) {
		t.Fatalf("gateEnv=%v channelsEnv=%v", gateEnv, channelsEnv)
	}
}

func TestBuildEgressRouterWithStoreDiscordKeychainAndEnvFallback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var gotAuthHeader string
	var gotBody string
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		buf := make([]byte, 2048)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg-1"}`))
	}))
	defer mockSrv.Close()

	// 1. Keychain bot token takes precedence over env var and dispatches via mock Discord API.
	store := newScopedMemoryStore(t)
	const (
		keychainBotToken = "discord-keychain-bot-token-xyz"
		envBotToken      = "discord-env-bot-token-ignored"
	)
	if err := store.Set(ctx, secretKeyBridgeDiscordBotToken, keychainBotToken); err != nil {
		t.Fatalf("store.Set discord bot token: %v", err)
	}

	router, channels, err := buildEgressRouterWithStore(ctx, store, mapEnv(map[string]string{
		envBridgeDiscordBotToken:         envBotToken,
		envBridgeDiscordDefaultChannelID: "1234567890",
		envBridgeDiscordGuildID:          "9876543210",
		envBridgeDiscordBaseURL:          mockSrv.URL,
	}))
	if err != nil {
		t.Fatalf("buildEgressRouterWithStore discord: %v", err)
	}
	if router == nil || !reflect.DeepEqual(channels, []string{"discord"}) {
		t.Fatalf("router=%v channels=%v", router, channels)
	}

	if err := router.Dispatch(ctx, bridge.EgressMessage{
		Channel: bridge.ChannelDiscord,
		Body:    "hello discord from keychain",
	}); err != nil {
		t.Fatalf("Dispatch discord: %v", err)
	}
	if gotAuthHeader != "Bot "+keychainBotToken {
		t.Fatalf("Authorization=%q want %q", gotAuthHeader, "Bot "+keychainBotToken)
	}
	if !strings.Contains(gotBody, "hello discord from keychain") {
		t.Fatalf("unexpected request body: %s", gotBody)
	}

	// 2. Env fallback with Discord webhook URL works when keychain entry is absent.
	routerWebhook, channelsWebhook, err := buildEgressRouterFromEnv(mapEnv(map[string]string{
		envBridgeDiscordWebhookURL: mockSrv.URL + "/api/webhooks/111/tok",
	}))
	if err != nil {
		t.Fatalf("buildEgressRouterFromEnv discord webhook: %v", err)
	}
	if routerWebhook == nil || !reflect.DeepEqual(channelsWebhook, []string{"discord"}) {
		t.Fatalf("routerWebhook=%v channelsWebhook=%v", routerWebhook, channelsWebhook)
	}

	// 3. Invalid Discord webhook URL fails closed without leaking the secret URL.
	badWebhook := "not-a-valid-url-secret-token-xyz"
	_, _, err = buildEgressRouterWithStore(ctx, store, mapEnv(map[string]string{
		envBridgeDiscordWebhookURL: badWebhook,
	}))
	if err == nil {
		t.Fatal("expected error for invalid discord webhook URL")
	}
	if strings.Contains(err.Error(), badWebhook) {
		t.Fatalf("webhook secret leaked in error: %v", err)
	}
}
