package feed

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	bridgeSetupCmdName        = "setup"
	bridgeSetupDiscordCmdName = "discord"

	bridgeFlagBotToken     = "bot-token"
	bridgeFlagWebhookURL   = "webhook-url"
	bridgeFlagPublicKey    = "public-key"
	bridgeFlagGuildID      = "guild-id"
	bridgeFlagChannelID    = "channel-id"
	bridgeFlagBaseURL      = "base-url"
	bridgeFlagGatewayURL   = "gateway-url"
	bridgeFlagSkipVerify   = "skip-verify"
	bridgeFlagProbeGateway = "probe-gateway"

	discordMetaDirName  = "bridge"
	discordMetaFileName = "discord.json"
	discordMetaFileMode = 0o600
	discordMetaDirMode  = 0o700
	maxDiscordMetaBytes = 64 * 1024
)

type discordBridgeMetadata struct {
	GuildID          string `json:"guild_id,omitempty"`
	DefaultChannelID string `json:"default_channel_id,omitempty"`
	BotUserID        string `json:"bot_user_id,omitempty"`
	BotUsername      string `json:"bot_username,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

type discordSetupOptions struct {
	OpenStore        func() (secretstore.Store, error)
	Getenv           func(string) string
	Stdin            io.Reader
	IsStdinTTY       func() bool
	ReadPassword     func() (string, error)
	HTTPClient       *http.Client
	ValidateBotToken func(ctx context.Context, baseURL, botToken string, client *http.Client) (bridge.DiscordBotUser, error)
	ProbeGateway     func(ctx context.Context, botToken, gatewayURL string, intents int) (bridge.DiscordGatewayProbeResult, error)
	Now              func() time.Time
}

func defaultDiscordSetupOptions() discordSetupOptions {
	return discordSetupOptions{
		OpenStore: func() (secretstore.Store, error) {
			return secretstore.ResolveBackend(secretstore.BackendConfig{
				ProjectID: defaultBridgeSecretProjectID,
			})
		},
		Getenv: os.Getenv,
		Stdin:  os.Stdin,
		IsStdinTTY: func() bool {
			return term.IsTerminal(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
		},
		ReadPassword: func() (string, error) {
			raw, err := term.ReadPassword(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
			if err != nil {
				return "", err
			}
			return string(raw), nil
		},
		ValidateBotToken: bridge.ValidateDiscordBotToken,
		ProbeGateway:     bridge.ProbeDiscordGateway,
		Now:              func() time.Time { return time.Now().UTC() },
	}
}

func normalizeDiscordSetupOptions(opts discordSetupOptions) discordSetupOptions {
	def := defaultDiscordSetupOptions()
	if opts.OpenStore == nil {
		opts.OpenStore = def.OpenStore
	}
	if opts.Getenv == nil {
		opts.Getenv = def.Getenv
	}
	if opts.ValidateBotToken == nil {
		opts.ValidateBotToken = def.ValidateBotToken
	}
	if opts.ProbeGateway == nil {
		opts.ProbeGateway = def.ProbeGateway
	}
	if opts.Now == nil {
		opts.Now = def.Now
	}
	return opts
}

// NewBridgeSetupCmd creates the zqk feed bridge setup command group.
func NewBridgeSetupCmd() *cobra.Command {
	return newBridgeSetupCmdWithOptions(defaultDiscordSetupOptions())
}

func newBridgeSetupCmdWithOptions(opts discordSetupOptions) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSetupCommandBuilder()
	cmd.AddCommand(newBridgeSetupDiscordCmdWithOptions(opts))
	return cmd
}

// NewBridgeSetupDiscordCmd creates zqk feed bridge setup discord.
func NewBridgeSetupDiscordCmd() *cobra.Command {
	return newBridgeSetupDiscordCmdWithOptions(defaultDiscordSetupOptions())
}

func newBridgeSetupDiscordCmdWithOptions(opts discordSetupOptions) *cobra.Command {
	opts = normalizeDiscordSetupOptions(opts)
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSetupDiscordCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runFeedBridgeSetupDiscordWithOptions(cmd, args, opts)
	}
	return cmd
}

type discordSetupFlags struct {
	botToken     string
	webhookURL   string
	publicKey    string
	guildID      string
	channelID    string
	baseURL      string
	gatewayURL   string
	skipVerify   bool
	probeGateway bool
}

func parseDiscordSetupFlags(cmd *cobra.Command, opts discordSetupOptions) (discordSetupFlags, error) {
	var flags clipkg.FlagBag
	parsed := discordSetupFlags{
		botToken:     strings.TrimSpace(flags.String(cmd, bridgeFlagBotToken)),
		webhookURL:   strings.TrimSpace(flags.String(cmd, bridgeFlagWebhookURL)),
		publicKey:    strings.TrimSpace(flags.String(cmd, bridgeFlagPublicKey)),
		guildID:      strings.TrimSpace(flags.String(cmd, bridgeFlagGuildID)),
		channelID:    strings.TrimSpace(flags.String(cmd, bridgeFlagChannelID)),
		baseURL:      strings.TrimSpace(flags.String(cmd, bridgeFlagBaseURL)),
		gatewayURL:   strings.TrimSpace(flags.String(cmd, bridgeFlagGatewayURL)),
		skipVerify:   flags.Bool(cmd, bridgeFlagSkipVerify),
		probeGateway: flags.Bool(cmd, bridgeFlagProbeGateway),
	}
	if err := flags.Err(); err != nil {
		return discordSetupFlags{}, err
	}
	isTTY := opts.IsStdinTTY != nil && opts.IsStdinTTY()
	if parsed.botToken == "" && parsed.webhookURL == "" && parsed.publicKey == "" && !cmd.Flags().Changed(bridgeFlagBotToken) && isTTY {
		prompted, err := promptDiscordBotToken(cmd, opts)
		if err != nil {
			return discordSetupFlags{}, err
		}
		parsed.botToken = prompted
	}
	if parsed.botToken == "" && parsed.webhookURL == "" && parsed.publicKey == "" {
		return discordSetupFlags{}, errfmt.Errorf("at least one of --bot-token, --webhook-url, or --public-key is required")
	}
	if err := validateDiscordSetupInputs(parsed.webhookURL, parsed.publicKey); err != nil {
		return discordSetupFlags{}, errfmt.Errorf("invalid discord setup input: %s", redactBridgeSecretsInError(err, parsed.botToken, parsed.webhookURL))
	}
	return parsed, nil
}

func verifyDiscordSetupCredentials(
	ctx context.Context,
	in discordSetupFlags,
	opts discordSetupOptions,
) (bridge.DiscordBotUser, bool, *bridge.DiscordGatewayProbeResult, error) {
	if in.botToken == "" || in.skipVerify {
		return bridge.DiscordBotUser{}, false, nil, nil
	}
	resolvedBase := in.baseURL
	if resolvedBase == "" {
		resolvedBase = strings.TrimSpace(opts.Getenv(envBridgeDiscordBaseURL))
	}
	user, err := opts.ValidateBotToken(ctx, resolvedBase, in.botToken, opts.HTTPClient)
	if err != nil {
		return bridge.DiscordBotUser{}, false, nil, errfmt.Errorf("discord bot token validation failed: %s", redactBridgeSecretsInError(err, in.botToken))
	}
	if !in.probeGateway {
		return user, true, nil, nil
	}
	gwRes, err := opts.ProbeGateway(ctx, in.botToken, in.gatewayURL, bridge.DefaultDiscordGatewayIntents)
	if err != nil {
		return bridge.DiscordBotUser{}, false, nil, errfmt.Errorf("discord gateway probe failed: %s", redactBridgeSecretsInError(err, in.botToken))
	}
	return user, true, &gwRes, nil
}

func runFeedBridgeSetupDiscordWithOptions(cmd *cobra.Command, _ []string, opts discordSetupOptions) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
			return err
		}
		in, err := parseDiscordSetupFlags(cmd, opts)
		if err != nil {
			return err
		}
		botUser, verifiedBot, gwProbe, err := verifyDiscordSetupCredentials(cmd.Context(), in, opts)
		if err != nil {
			return err
		}
		store, err := opts.OpenStore()
		if err != nil {
			return errfmt.Errorf("open secret store for discord setup: %s", redactBridgeSecretsInError(err, in.botToken, in.webhookURL))
		}
		storedKeys, err := persistDiscordSecrets(cmd.Context(), store, in.botToken, in.webhookURL, in.publicKey)
		if err != nil {
			return err
		}
		meta, metaPath, err := persistDiscordMetadataIfSet(proc.ProjectRoot(), in.guildID, in.channelID, botUser, opts.Now())
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, buildDiscordSetupOutput(storedKeys, verifiedBot, botUser, gwProbe, metaPath, meta))
	})(cmd, nil)
}

func buildDiscordSetupOutput(
	storedKeys []string,
	verifiedBot bool,
	botUser bridge.DiscordBotUser,
	gwProbe *bridge.DiscordGatewayProbeResult,
	metaPath string,
	meta discordBridgeMetadata,
) map[string]any {
	out := map[string]any{
		objects.FieldKeyStatus:         objects.ObjectStatusSuccess,
		"provider":                     string(bridge.ChannelDiscord),
		bridgeFieldCredentialsRedacted: true,
		"stored_keys":                  storedKeys,
		"verified":                     verifiedBot,
		"next_steps": []string{
			"Start the feed bridge server: " + paths.CLIUsage("feed", "serve"),
			"Verify Discord & bridge health: " + paths.CLIUsage("feed", "doctor", "--check-discord"),
		},
	}
	if verifiedBot {
		out["bot_user"] = botUser
	}
	if gwProbe != nil {
		out["gateway_probe"] = gwProbe
	}
	if metaPath != "" {
		out["metadata_path"] = metaPath
	}
	if meta.GuildID != "" {
		out["guild_id"] = meta.GuildID
	}
	if meta.DefaultChannelID != "" {
		out["default_channel_id"] = meta.DefaultChannelID
	}
	return out
}

func promptDiscordBotToken(cmd *cobra.Command, opts discordSetupOptions) (string, error) {
	if _, err := fmt.Fprint(cmd.ErrOrStderr(), "Enter Discord Bot Token: "); err != nil {
		return "", err
	}
	readPW := opts.ReadPassword
	if readPW == nil {
		readPW = defaultDiscordSetupOptions().ReadPassword
	}
	raw, err := readPW()
	if _, nlErr := fmt.Fprintln(cmd.ErrOrStderr()); nlErr != nil && err == nil {
		err = nlErr
	}
	if err != nil {
		return "", errfmt.Newf("read discord bot token from terminal").Wrap(err)
	}
	return strings.TrimSpace(raw), nil
}

func validateDiscordSetupInputs(webhookURL, publicKey string) error {
	if webhookURL != "" {
		parsed, err := url.ParseRequestURI(webhookURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errfmt.Errorf("invalid --webhook-url: must be an http or https URL")
		}
	}
	if publicKey != "" {
		raw, err := hex.DecodeString(publicKey)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return errfmt.Errorf("invalid --public-key: must be a %d-byte (%d-char) hex Ed25519 public key", ed25519.PublicKeySize, ed25519.PublicKeySize*2)
		}
	}
	return nil
}

func persistDiscordSecrets(ctx context.Context, store secretstore.Store, botToken, webhookURL, publicKey string) ([]string, error) {
	entries := []struct {
		key string
		val string
	}{
		{key: secretKeyBridgeDiscordBotToken, val: botToken},
		{key: secretKeyBridgeDiscordWebhookURL, val: webhookURL},
		{key: secretKeyBridgeDiscordPublicKey, val: publicKey},
	}
	storedKeys := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.val == "" {
			continue
		}
		if err := store.Set(ctx, entry.key, entry.val); err != nil {
			return nil, errfmt.Errorf("store discord secret %q: %s", entry.key, redactBridgeSecretsInError(err, entry.val))
		}
		storedKeys = append(storedKeys, entry.key)
	}
	return storedKeys, nil
}

func discordBridgeMetadataPath(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return ""
	}
	return filepath.Join(paths.StateDirPath(root), discordMetaDirName, discordMetaFileName)
}

func loadDiscordBridgeMetadata(projectRoot string) discordBridgeMetadata {
	metaPath := discordBridgeMetadataPath(projectRoot)
	if metaPath == "" {
		return discordBridgeMetadata{}
	}
	f, err := fileutil.OpenRead(metaPath)
	if err != nil {
		return discordBridgeMetadata{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxDiscordMetaBytes))
	if err != nil {
		return discordBridgeMetadata{}
	}
	var meta discordBridgeMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return discordBridgeMetadata{}
	}
	return meta
}

func persistDiscordMetadataIfSet(
	projectRoot string,
	guildID string,
	channelID string,
	botUser bridge.DiscordBotUser,
	now time.Time,
) (discordBridgeMetadata, string, error) {
	meta := loadDiscordBridgeMetadata(projectRoot)
	if guildID != "" {
		meta.GuildID = guildID
	}
	if channelID != "" {
		meta.DefaultChannelID = channelID
	}
	if strings.TrimSpace(botUser.ID) != "" {
		meta.BotUserID = strings.TrimSpace(botUser.ID)
	}
	if strings.TrimSpace(botUser.Username) != "" {
		meta.BotUsername = strings.TrimSpace(botUser.Username)
	}
	if meta.GuildID == "" && meta.DefaultChannelID == "" && meta.BotUserID == "" && meta.BotUsername == "" {
		return meta, "", nil
	}
	metaPath := discordBridgeMetadataPath(projectRoot)
	if metaPath == "" {
		return meta, "", nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	meta.UpdatedAt = now.UTC().Format(time.RFC3339)

	if err := fileutil.EnsureDir(filepath.Dir(metaPath)); err != nil {
		return meta, "", errfmt.Newf("create discord metadata directory").Wrap(err)
	}
	payload, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return meta, "", errfmt.Newf("marshal discord metadata").Wrap(err)
	}
	payload = append(payload, '\n')
	if err := fileutil.WriteFileAtomic(metaPath, payload, discordMetaFileMode); err != nil {
		return meta, "", errfmt.Newf("write discord metadata").Wrap(err)
	}
	return meta, metaPath, nil
}

func hasSecretStoreKey(ctx context.Context, store secretstore.Store, key string) (bool, error) {
	if store == nil || key == "" {
		return false, nil
	}
	val, err := store.Get(ctx, key)
	if err == nil {
		return strings.TrimSpace(val) != "", nil
	}
	if errors.Is(err, secretstore.ErrSecretNotFound) {
		return false, nil
	}
	return false, err
}
