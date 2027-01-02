package feed

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/secretstore"
)

func TestFeedBridgeSecret_WiringAndSpecParity(t *testing.T) {
	feedCmd := NewFeedCmd()
	bsCmd, _, err := feedCmd.Find([]string{"bridge-secret"})
	require.NoError(t, err)
	require.NotNil(t, bsCmd)
	for _, sub := range []string{"set", "delete", "status"} {
		found, _, findErr := feedCmd.Find([]string{"bridge-secret", sub})
		require.NoError(t, findErr, "missing bridge-secret %s", sub)
		assert.Equal(t, sub, found.Name())
	}
}

func TestFeedBridgeSecret_SetStdinEnvPromptDeleteStatus_NeverEchoes(t *testing.T) {
	tempDir, provider := initSeededFeedTestProject(t)
	store := newScopedMemoryStore(t)

	// 1. Store Discord bot token via --from-stdin (exact secretstore key).
	discordSecret := "super-secret-discord-token-98765"
	bsCmd := newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore:  func() secretstore.Store { return store },
		Stdin:      strings.NewReader(discordSecret + "\n"),
		IsStdinTTY: func() bool { return false },
	})
	out, err := executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--from-stdin", "-f", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, discordSecret)
	assert.Contains(t, out, secretKeyBridgeDiscordBotToken)

	got, err := store.Get(stdctx.Background(), secretKeyBridgeDiscordBotToken)
	require.NoError(t, err)
	assert.Equal(t, discordSecret, got)

	// 2. Store Slack bot token via --env (short spec name).
	slackSecret := "xoxb-slack-secret-token-12345"
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
		Getenv: func(k string) string {
			if k == envBridgeSlackBotToken {
				return slackSecret
			}
			return ""
		},
	})
	out, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", "slack_bot_token", "--env", envBridgeSlackBotToken, "-f", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, slackSecret)
	got, err = store.Get(stdctx.Background(), secretKeyBridgeSlackBotToken)
	require.NoError(t, err)
	assert.Equal(t, slackSecret, got)

	// 3. Store Telegram bot token via interactive TTY hidden prompt.
	tgSecret := "123456:telegram-secret-token-xyz"
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore:    func() secretstore.Store { return store },
		IsStdinTTY:   func() bool { return true },
		ReadPassword: func() (string, error) { return tgSecret, nil },
	})
	out, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeTelegramBotToken, "-f", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, tgSecret)
	got, err = store.Get(stdctx.Background(), secretKeyBridgeTelegramBotToken)
	require.NoError(t, err)
	assert.Equal(t, tgSecret, got)

	// 4. Store Signal auth token via --from-stdin.
	signalSecret := "signal-auth-secret-token-abc"
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore:  func() secretstore.Store { return store },
		Stdin:      strings.NewReader(signalSecret),
		IsStdinTTY: func() bool { return false },
	})
	out, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeSignalAuthToken, "--from-stdin", "-f", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, signalSecret)

	// 5. Status reports redacted sources (never secret values) and supports --channel filter.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
		Getenv: func(k string) string {
			if k == envBridgeDiscordWebhookURL {
				return "https://discord.com/api/webhooks/123/secret-hook"
			}
			return ""
		},
	})
	statusOut, err := executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "status", "--channel", "discord", "-f", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, statusOut, discordSecret)
	assert.NotContains(t, statusOut, "secret-hook")

	var statusPayload map[string]any
	require.NoError(t, json.Unmarshal([]byte(statusOut), &statusPayload))
	assert.Equal(t, true, statusPayload["credentials_redacted"])
	assert.Equal(t, true, statusPayload["secretstore_available"])
	assert.Equal(t, float64(1), statusPayload["secretstore_count"])
	assert.Equal(t, float64(1), statusPayload["env_count"])
	assert.Equal(t, float64(1), statusPayload["missing_count"])

	// 6. Delete removes credential from SecretStore.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
	})
	delOut, err := executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "delete", secretKeyBridgeDiscordBotToken, "-f", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, delOut, "deleted")
	_, err = store.Get(stdctx.Background(), secretKeyBridgeDiscordBotToken)
	require.ErrorIs(t, err, secretstore.ErrSecretNotFound)
}

type failingSetStore struct {
	secretstore.Store
	err error
}

func (f *failingSetStore) Set(_ stdctx.Context, _, _ string) error {
	return f.err
}

func TestFeedBridgeSecret_NegativeBoundaries(t *testing.T) {
	tempDir, provider := initSeededFeedTestProject(t)
	store := newScopedMemoryStore(t)

	// Unknown credential key.
	bsCmd := newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
	})
	_, err := executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", "unknown/not_a_bridge_key", "--from-stdin",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown bridge credential")

	// Mutual exclusion: --from-stdin and --env.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--from-stdin", "--env", envBridgeDiscordBotToken,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both")

	// Empty env var.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
		Getenv:    func(string) string { return "" },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--env", envBridgeDiscordBotToken,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unset or empty")

	// Empty stdin.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore:  func() secretstore.Store { return store },
		Stdin:      strings.NewReader("   \n"),
		IsStdinTTY: func() bool { return false },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--from-stdin",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")

	// Locked/unavailable store.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore:  func() secretstore.Store { return nil },
		Stdin:      strings.NewReader("tok"),
		IsStdinTTY: func() bool { return false },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--from-stdin",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unavailable")

	// Store error redacts secret value.
	leakedVal := "very-sensitive-token-value-777"
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store {
			return &failingSetStore{Store: store, err: errors.New("backend failed for " + leakedVal)}
		},
		Stdin:      strings.NewReader(leakedVal),
		IsStdinTTY: func() bool { return false },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "set", secretKeyBridgeDiscordBotToken, "--from-stdin",
	)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), leakedVal)

	// Unknown --channel on status.
	bsCmd = newBridgeSecretCmdWithOptions(bridgeSecretOptions{
		OpenStore: func() secretstore.Store { return store },
	})
	_, err = executeCustomFeedSubcommand(t, tempDir, provider, bsCmd,
		"bridge-secret", "status", "--channel", "nonexistent",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown bridge channel")
}
