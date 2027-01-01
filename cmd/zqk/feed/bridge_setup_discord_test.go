package feed

import (
	"bytes"
	stdctx "context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/storage"
)

func executeCustomFeedSubcommand(
	t *testing.T,
	projectRoot string,
	provider storage.ObjectStorageProvider,
	subCmd *cobra.Command,
	args ...string,
) (string, error) {
	t.Helper()
	rootCmd := clitool.NewCommandBuilder("zqk").Build()
	if rootCmd.PersistentFlags().Lookup("format") == nil {
		rootCmd.PersistentFlags().String("format", "table", "Output format")
	}
	feedCmd := NewFeedCmd()
	if subCmd != nil {
		// Replace matching child command (e.g. "doctor" or "bridge") with injected test command.
		for _, existing := range feedCmd.Commands() {
			if existing.Name() == subCmd.Name() {
				feedCmd.RemoveCommand(existing)
				break
			}
		}
		feedCmd.AddCommand(subCmd)
	}
	rootCmd.AddCommand(feedCmd)
	rootCmd.SetArgs(append([]string{"feed"}, args...))

	var buf bytes.Buffer
	testCtx := setFeedCLIContext(t, rootCmd, projectRoot, provider, stdctx.Background())
	testCtx = pkgctx.WithCommandOutputWriter(testCtx, &buf)
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetContext(testCtx)

	var propagate func(c *cobra.Command)
	propagate = func(c *cobra.Command) {
		c.SetContext(testCtx)
		c.SetOut(&buf)
		c.SetErr(&buf)
		for _, child := range c.Commands() {
			propagate(child)
		}
	}
	propagate(rootCmd)

	err := rootCmd.ExecuteContext(testCtx)
	return buf.String(), err
}

func TestFeedBridgeSetupDiscord_Wiring(t *testing.T) {
	feedCmd := NewFeedCmd()
	var setupFound, discordFound bool
	for _, c := range feedCmd.Commands() {
		if c.Name() == bridgeCmdName {
			for _, sc := range c.Commands() {
				if sc.Name() == bridgeSetupCmdName {
					setupFound = true
					for _, ssc := range sc.Commands() {
						if ssc.Name() == bridgeSetupDiscordCmdName {
							discordFound = true
						}
					}
				}
			}
		}
	}
	if !setupFound || !discordFound {
		t.Fatalf("missing feed bridge setup discord wiring: setupFound=%v discordFound=%v", setupFound, discordFound)
	}
}

func TestFeedBridgeSetupDiscord_VerifyStoreMetadataAndRedaction(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	store := newScopedMemoryStore(t)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	pubHex := hex.EncodeToString(pub)
	const (
		botToken   = "discord-bot-secret-token-98765"
		webhookURL = "https://discord.com/api/webhooks/111222/super-secret-hook"
	)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/@me" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bot "+botToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bot-12345","username":"zqk-discord-bot","bot":true}`))
	}))
	defer apiSrv.Close()

	bridgeForTest := NewBridgeCmd()
	for _, sc := range bridgeForTest.Commands() {
		if sc.Name() == bridgeSetupCmdName {
			bridgeForTest.RemoveCommand(sc)
			break
		}
	}
	bridgeForTest.AddCommand(newBridgeSetupCmdWithOptions(discordSetupOptions{
		OpenStore:  func() (secretstore.Store, error) { return store, nil },
		Getenv:     mapEnv(map[string]string{}),
		IsStdinTTY: func() bool { return false },
		HTTPClient: apiSrv.Client(),
		ProbeGateway: func(_ stdctx.Context, tok, gwURL string, intents int) (bridge.DiscordGatewayProbeResult, error) {
			if tok != botToken {
				return bridge.DiscordGatewayProbeResult{}, errors.New("unexpected token")
			}
			return bridge.DiscordGatewayProbeResult{
				Reachable:     true,
				GatewayURL:    gwURL,
				SelfBotUserID: "bot-12345",
				SessionID:     "ses-test-1",
				Intents:       intents,
				Latency:       12 * time.Millisecond,
			}, nil
		},
	}))

	out, err := executeCustomFeedSubcommand(
		t, root, provider, bridgeForTest,
		"bridge", "setup", "discord",
		"--bot-token", botToken,
		"--webhook-url", webhookURL,
		"--public-key", pubHex,
		"--guild-id", "guild-777",
		"--channel-id", "chan-888",
		"--base-url", apiSrv.URL,
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("setup discord failed: %v (out=%s)", err, out)
	}
	if strings.Contains(out, botToken) || strings.Contains(out, webhookURL) {
		t.Fatalf("raw secret leaked in setup output: %s", out)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal setup output: %v (out=%s)", err, out)
	}
	if parsed["status"] != "success" || parsed["verified"] != true || parsed["credentials_redacted"] != true {
		t.Fatalf("unexpected setup output: %+v", parsed)
	}

	// Verify secrets were persisted in secretstore.
	gotTok, err := store.Get(stdctx.Background(), secretKeyBridgeDiscordBotToken)
	if err != nil || gotTok != botToken {
		t.Fatalf("stored bot token=%q err=%v", gotTok, err)
	}
	gotHook, err := store.Get(stdctx.Background(), secretKeyBridgeDiscordWebhookURL)
	if err != nil || gotHook != webhookURL {
		t.Fatalf("stored webhook=%q err=%v", gotHook, err)
	}
	gotPub, err := store.Get(stdctx.Background(), secretKeyBridgeDiscordPublicKey)
	if err != nil || gotPub != pubHex {
		t.Fatalf("stored public key=%q err=%v", gotPub, err)
	}

	// Verify non-secret metadata was persisted and feeds into egress router fallback.
	meta := loadDiscordBridgeMetadata(root)
	if meta.GuildID != "guild-777" || meta.DefaultChannelID != "chan-888" || meta.BotUserID != "bot-12345" {
		t.Fatalf("unexpected persisted metadata: %+v", meta)
	}
	router, channels, err := buildEgressRouterWithStoreAndRoot(stdctx.Background(), store, root, mapEnv(map[string]string{
		envBridgeDiscordBaseURL: apiSrv.URL,
	}))
	if err != nil || router == nil || len(channels) != 1 || channels[0] != "discord" {
		t.Fatalf("buildEgressRouterWithStoreAndRoot: router=%v channels=%v err=%v", router, channels, err)
	}
}

func TestFeedBridgeSetupDiscord_FailClosedValidationAndSkipVerify(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	store := newScopedMemoryStore(t)
	newSetupBridge := func() *cobra.Command {
		b := NewBridgeCmd()
		for _, sc := range b.Commands() {
			if sc.Name() == bridgeSetupCmdName {
				b.RemoveCommand(sc)
				break
			}
		}
		b.AddCommand(newBridgeSetupCmdWithOptions(discordSetupOptions{
			OpenStore:  func() (secretstore.Store, error) { return store, nil },
			Getenv:     mapEnv(map[string]string{}),
			IsStdinTTY: func() bool { return false },
			ValidateBotToken: func(_ stdctx.Context, _, tok string, _ *http.Client) (bridge.DiscordBotUser, error) {
				return bridge.DiscordBotUser{}, errors.New("401 unauthorized " + tok)
			},
		}))
		return b
	}

	// 1. Invalid public key fails closed before storing anything.
	_, err := executeCustomFeedSubcommand(
		t, root, provider, newSetupBridge(),
		"bridge", "setup", "discord",
		"--public-key", "not-hex",
		"--skip-verify",
	)
	if err == nil {
		t.Fatal("expected error for invalid --public-key")
	}

	// 2. Failed /users/@me validation redacts token and does not persist token.
	const badTok = "bad-bot-token-secret-111"
	_, err = executeCustomFeedSubcommand(
		t, root, provider, newSetupBridge(),
		"bridge", "setup", "discord",
		"--bot-token", badTok,
	)
	if err == nil {
		t.Fatal("expected error for failed bot token verification")
	}
	if strings.Contains(err.Error(), badTok) {
		t.Fatalf("bot token leaked in error: %v", err)
	}
	if _, getErr := store.Get(stdctx.Background(), secretKeyBridgeDiscordBotToken); !errors.Is(getErr, secretstore.ErrSecretNotFound) {
		t.Fatalf("invalid token must not be stored, got err=%v", getErr)
	}

	// 3. --skip-verify stores token without calling ValidateBotToken.
	out, err := executeCustomFeedSubcommand(
		t, root, provider, newSetupBridge(),
		"bridge", "setup", "discord",
		"--bot-token", "offline-token-abc",
		"--skip-verify",
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("skip-verify setup failed: %v (out=%s)", err, out)
	}
	got, err := store.Get(stdctx.Background(), secretKeyBridgeDiscordBotToken)
	if err != nil || got != "offline-token-abc" {
		t.Fatalf("expected stored token with --skip-verify, got=%q err=%v", got, err)
	}
}

func TestFeedDoctor_DiscordHealthChecks(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()
	seedFeedSupportObjects(t, provider)

	// 1. Env-only Discord configuration surfaces env-only warning.
	docEnv := newDoctorCmdWithOptions(doctorDiscordOptions{
		OpenStore: func() secretstore.Store { return newScopedMemoryStore(t) },
		Getenv: mapEnv(map[string]string{
			envBridgeDiscordBotToken: "env-only-discord-token",
		}),
	})
	outEnv, err := executeCustomFeedSubcommand(t, root, provider, docEnv, "doctor", "-f", "json")
	if err != nil {
		t.Fatalf("doctor env-only err = %v (out=%s)", err, outEnv)
	}
	if strings.Contains(outEnv, "env-only-discord-token") {
		t.Fatalf("raw env token leaked in doctor output: %s", outEnv)
	}
	var resEnv map[string]any
	if err := json.Unmarshal([]byte(outEnv), &resEnv); err != nil {
		t.Fatalf("unmarshal doctor env-only JSON: %v", err)
	}
	issuesEnv, _ := resEnv["issues"].([]any)
	foundEnvWarn := false
	for _, item := range issuesEnv {
		if strings.Contains(item.(string), "discord_env_only_credentials") {
			foundEnvWarn = true
		}
	}
	if !foundEnvWarn {
		t.Fatalf("expected discord_env_only_credentials issue, got %v", issuesEnv)
	}

	// 2. Keychain-backed Discord + metadata + --check-discord live probe passes cleanly.
	store := newScopedMemoryStore(t)
	if err := store.Set(stdctx.Background(), secretKeyBridgeDiscordBotToken, "kc-discord-token-xyz"); err != nil {
		t.Fatalf("store.Set: %v", err)
	}
	if _, _, err := persistDiscordMetadataIfSet(root, "guild-1", "chan-1", bridge.DiscordBotUser{}, time.Now()); err != nil {
		t.Fatalf("persistDiscordMetadataIfSet: %v", err)
	}
	docKC := newDoctorCmdWithOptions(doctorDiscordOptions{
		OpenStore: func() secretstore.Store { return store },
		Getenv: mapEnv(map[string]string{
			envBridgeAllowlist: "discord:user-1=ACC-1",
		}),
		ValidateBotToken: func(_ stdctx.Context, _, tok string, _ *http.Client) (bridge.DiscordBotUser, error) {
			return bridge.DiscordBotUser{ID: "bot-kc-1", Username: "zqk-bot", Bot: true}, nil
		},
		ProbeGateway: func(_ stdctx.Context, _, _ string, intents int) (bridge.DiscordGatewayProbeResult, error) {
			return bridge.DiscordGatewayProbeResult{Reachable: true, SelfBotUserID: "bot-kc-1", Intents: intents}, nil
		},
	})
	outKC, err := executeCustomFeedSubcommand(t, root, provider, docKC, "doctor", "--check-discord", "-f", "json")
	if err != nil {
		t.Fatalf("doctor keychain --check-discord err = %v (out=%s)", err, outKC)
	}
	if strings.Contains(outKC, "kc-discord-token-xyz") {
		t.Fatalf("keychain token leaked in doctor output: %s", outKC)
	}
	var resKC map[string]any
	if err := json.Unmarshal([]byte(outKC), &resKC); err != nil {
		t.Fatalf("unmarshal doctor keychain JSON: %v", err)
	}
	discordMap, _ := resKC["discord_bridge"].(map[string]any)
	if discordMap["configured"] != true || discordMap["env_only_credentials"] != false ||
		discordMap["rest_ok"] != true || discordMap["gateway_ok"] != true ||
		discordMap["channel_configured"] != true || discordMap["guild_configured"] != true ||
		discordMap["allowlist_configured"] != true {
		t.Fatalf("unexpected discord_bridge summary: %+v", discordMap)
	}
}
