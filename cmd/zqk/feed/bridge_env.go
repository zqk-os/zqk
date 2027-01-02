package feed

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge/notify"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

// Environment variable names configuring optional bridge SecurityGate and EgressRouter wiring.
const (
	envBridgeTwilioAuthToken      = "ZQK_BRIDGE_TWILIO_AUTH_TOKEN"      //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackSigningSecret   = "ZQK_BRIDGE_SLACK_SIGNING_SECRET"   //nolint:gosec // env var name, not a hardcoded credential
	envBridgeGenericSigningSecret = "ZQK_BRIDGE_GENERIC_SIGNING_SECRET" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeReplayWindowSeconds  = "ZQK_BRIDGE_REPLAY_WINDOW_SECONDS"
	envBridgeAllowlist            = "ZQK_BRIDGE_ALLOWLIST"

	envBridgeTwilioAccountSID         = "ZQK_BRIDGE_TWILIO_ACCOUNT_SID" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeTwilioFromNumber         = "ZQK_BRIDGE_TWILIO_FROM_NUMBER"
	envBridgeTwilioBaseURL            = "ZQK_BRIDGE_TWILIO_BASE_URL"
	envBridgeSMSEndpointURL           = "ZQK_BRIDGE_SMS_ENDPOINT_URL"
	envBridgeSMSFromNumber            = "ZQK_BRIDGE_SMS_FROM_NUMBER"
	envBridgeSMSBearerToken           = "ZQK_BRIDGE_SMS_BEARER_TOKEN"  //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackWebhookURL          = "ZQK_BRIDGE_SLACK_WEBHOOK_URL" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackBotToken            = "ZQK_BRIDGE_SLACK_BOT_TOKEN"   //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackDefaultChannel      = "ZQK_BRIDGE_SLACK_DEFAULT_CHANNEL"
	envBridgeSlackBaseURL             = "ZQK_BRIDGE_SLACK_BASE_URL"
	envBridgeTelegramBotToken         = "ZQK_BRIDGE_TELEGRAM_BOT_TOKEN" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeTelegramDefaultChatID    = "ZQK_BRIDGE_TELEGRAM_DEFAULT_CHAT_ID"
	envBridgeTelegramBaseURL          = "ZQK_BRIDGE_TELEGRAM_BASE_URL"
	envBridgeSignalAuthToken          = "ZQK_BRIDGE_SIGNAL_AUTH_TOKEN"   //nolint:gosec // env var name, not a hardcoded credential
	envBridgeDiscordBotToken          = "ZQK_BRIDGE_DISCORD_BOT_TOKEN"   //nolint:gosec // env var name, not a hardcoded credential
	envDiscordBotTokenAlias           = "ZQK_DISCORD_BOT_TOKEN"          //nolint:gosec // env var name, not a hardcoded credential
	envBridgeDiscordWebhookURL        = "ZQK_BRIDGE_DISCORD_WEBHOOK_URL" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeDiscordPublicKey         = "ZQK_BRIDGE_DISCORD_PUBLIC_KEY"  //nolint:gosec // env var name, not a hardcoded credential
	envBridgeDiscordDefaultChannelID  = "ZQK_BRIDGE_DISCORD_DEFAULT_CHANNEL_ID"
	envBridgeDiscordGuildID           = "ZQK_BRIDGE_DISCORD_GUILD_ID"
	envBridgeDiscordBaseURL           = "ZQK_BRIDGE_DISCORD_BASE_URL"
	envBridgeDiscordGatewayURL        = "ZQK_BRIDGE_DISCORD_GATEWAY_URL"
	envBridgeDiscordAllowedGuildIDs   = "ZQK_BRIDGE_DISCORD_ALLOWED_GUILD_IDS"
	envBridgeDiscordAllowedChannelIDs = "ZQK_BRIDGE_DISCORD_ALLOWED_CHANNEL_IDS"
	envBridgeEgressDLQPath            = "ZQK_BRIDGE_EGRESS_DLQ_PATH"
	envBridgeApproverAllowlist        = "ZQK_BRIDGE_APPROVER_ALLOWLIST"
	envBridgeCommandAllowlist         = "ZQK_BRIDGE_COMMAND_ALLOWLIST"
	envBridgeAlertRulesFile           = "ZQK_BRIDGE_ALERT_RULES_FILE"

	// SecretStore relative keys for bridge provider credentials (keychain-first resolution).
	secretKeyBridgeTwilioAuthToken      = "bridge/twilio/auth_token"      //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeSMSBearerToken       = "bridge/sms/bearer_token"       //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeSlackSigningSecret   = "bridge/slack/signing_secret"   //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeSlackWebhookURL      = "bridge/slack/webhook_url"      //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeSlackBotToken        = "bridge/slack/bot_token"        //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeTelegramBotToken     = "bridge/telegram/bot_token"     //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeSignalAuthToken      = "bridge/signal/auth_token"      //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeGenericSigningSecret = "bridge/generic/signing_secret" //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeDiscordBotToken      = "bridge/discord/bot_token"      //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeDiscordWebhookURL    = "bridge/discord/webhook_url"    //nolint:gosec // secretstore key name, not a hardcoded credential
	secretKeyBridgeDiscordPublicKey     = "bridge/discord/public_key"     //nolint:gosec // secretstore key name, not a hardcoded credential
	defaultBridgeSecretProjectID        = "default"

	allowlistEntrySeparator   = ","
	allowlistKVAssigner       = "="
	allowlistChannelSeparator = ":"
	allowlistBindingSeparator = "|"
	allowlistWildcardToken    = "*"
	envIntBase                = 10
	envIntBitSize             = 64
	bridgeCommandAgentID      = "bridge_command"

	errFmtAllowlistWildcardRefused = "%s refuses wildcard sender entry"
	errFmtAllowlistMissingSender   = "%s channel entry missing sender_id"
	bridgeReplyFmtStatus           = "ZQK bridge status: %s (ingress=%d egress=%d dlq=%d)"
	bridgeReplyFmtWhatsNext        = "ZQK next action: run '%s' to inspect active plan and backlog items."
	bridgeCLIWhatsNextSubcmd       = "workflow whats-next"
	bridgeReplyFmtRejected         = "Rejected %s: %s"
	bridgeReplyMsgPaused           = "Autonomous execution paused"
	bridgeReplyMsgResumed          = "Autonomous execution resumed"
)

// openDefaultBridgeSecretStore attempts to resolve the default OS keychain or
// encrypted vault backend, returning nil if no store backend is unlocked.
func openDefaultBridgeSecretStore() secretstore.Store {
	store, err := secretstore.ResolveBackend(secretstore.BackendConfig{
		ProjectID: defaultBridgeSecretProjectID,
	})
	if err != nil {
		return nil
	}
	return store
}

// resolveBridgeSecret resolves a bridge credential with SecretStore keychain-first
// precedence, falling back to getenv(envVar) when the key is absent or store is nil.
// Errors from the SecretStore are redacted to prevent secret leakage.
func resolveBridgeSecret(
	ctx context.Context,
	store secretstore.Store,
	secretKey string,
	envVar string,
	getenv func(string) string,
) (string, error) {
	return resolveBridgeSecretWithAliases(ctx, store, secretKey, []string{envVar}, getenv)
}

// resolveBridgeSecretWithAliases resolves a bridge credential with SecretStore
// keychain-first precedence, falling back through envVars in order when absent.
// Errors from the SecretStore are redacted to prevent secret leakage.
func resolveBridgeSecretWithAliases(
	ctx context.Context,
	store secretstore.Store,
	secretKey string,
	envVars []string,
	getenv func(string) string,
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if store != nil && secretKey != "" {
		sv, err := secretstore.ResolveSecret(ctx, store, secretKey, "")
		if err == nil {
			if val := strings.TrimSpace(sv.Expose()); val != "" {
				return val, nil
			}
		} else if !errors.Is(err, secretstore.ErrSecretNotFound) {
			var redactedErr *secretstore.RedactedError
			if errors.As(err, &redactedErr) {
				return "", errfmt.Errorf("resolve bridge secret %q: %s", secretKey, redactedErr.Error())
			}
			return "", errfmt.Errorf("resolve bridge secret %q: secret store backend error", secretKey)
		}
	}
	for _, envVar := range envVars {
		if envVar == "" {
			continue
		}
		if val := strings.TrimSpace(getenv(envVar)); val != "" {
			return val, nil
		}
	}
	return "", nil
}

func redactBridgeSecretsInError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := bridge.RedactString(err.Error())
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, secretstore.RedactedPlaceholder)
		}
	}
	return msg
}

// buildBridgeSecurityFromEnv constructs an optional fail-closed bridge.SecurityGate
// from ZQK_BRIDGE_* environment variables. Returns (nil, nil, nil) when no bridge
// security variables are configured, preserving Bearer-authenticated bridge mode.
func buildBridgeSecurityFromEnv(getenv func(string) string) (*bridge.SecurityGate, []string, error) {
	return buildBridgeSecurityWithStore(context.Background(), nil, getenv)
}

// buildBridgeSecurityWithStore constructs an optional fail-closed bridge.SecurityGate
// resolving provider signing secrets from store first, then falling back to getenv.
func buildBridgeSecurityWithStore(ctx context.Context, store secretstore.Store, getenv func(string) string) (*bridge.SecurityGate, []string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	twilioToken, err := resolveBridgeSecret(ctx, store, secretKeyBridgeTwilioAuthToken, envBridgeTwilioAuthToken, getenv)
	if err != nil {
		return nil, nil, err
	}
	slackSecret, err := resolveBridgeSecret(ctx, store, secretKeyBridgeSlackSigningSecret, envBridgeSlackSigningSecret, getenv)
	if err != nil {
		return nil, nil, err
	}
	discordPublicKey, err := resolveBridgeSecret(ctx, store, secretKeyBridgeDiscordPublicKey, envBridgeDiscordPublicKey, getenv)
	if err != nil {
		return nil, nil, err
	}
	genericSecret, err := resolveBridgeSecret(ctx, store, secretKeyBridgeGenericSigningSecret, envBridgeGenericSigningSecret, getenv)
	if err != nil {
		return nil, nil, err
	}
	rawAllowlist := strings.TrimSpace(getenv(envBridgeAllowlist))
	rawReplaySecs := strings.TrimSpace(getenv(envBridgeReplayWindowSeconds))

	if twilioToken == "" && slackSecret == "" && discordPublicKey == "" && genericSecret == "" && rawAllowlist == "" {
		return nil, nil, nil
	}

	replayWindow := bridge.DefaultReplayWindow
	if rawReplaySecs != "" {
		secs, err := strconv.ParseInt(rawReplaySecs, envIntBase, envIntBitSize)
		if err != nil || secs <= 0 {
			return nil, nil, errfmt.Errorf("%s must be a positive integer number of seconds", envBridgeReplayWindowSeconds)
		}
		replayWindow = time.Duration(secs) * time.Second
	}

	allowlist := bridge.NewSenderAllowlist()
	if rawAllowlist != "" {
		if err := populateAllowlistFromEnv(allowlist, rawAllowlist); err != nil {
			return nil, nil, err
		}
	}

	replay := bridge.ReplayWindowValidator{Window: replayWindow}
	var verifiers []bridge.SignatureVerifier
	var channels []string
	if twilioToken != "" {
		verifiers = append(verifiers, bridge.NewTwilioSignatureVerifier(twilioToken))
		channels = append(channels, string(bridge.ChannelSMS))
	}
	if slackSecret != "" {
		verifiers = append(verifiers, bridge.NewSlackSignatureVerifier(slackSecret, replay))
		channels = append(channels, string(bridge.ChannelSlack))
	}
	if discordPublicKey != "" {
		verifiers = append(verifiers, bridge.NewDiscordSignatureVerifier(discordPublicKey, replay))
		channels = append(channels, string(bridge.ChannelDiscord))
	}
	if genericSecret != "" {
		verifiers = append(verifiers, bridge.NewGenericHMACVerifier(genericSecret, replay))
		channels = append(channels, string(bridge.ChannelGeneric))
	}
	sort.Strings(channels)

	gate, err := bridge.NewSecurityGate(allowlist, verifiers...)
	if err != nil {
		return nil, nil, errfmt.Newf("bridge security gate").Wrap(err)
	}
	return gate, channels, nil
}

func populateAllowlistFromEnv(allowlist *bridge.SenderAllowlist, raw string) error {
	for _, item := range strings.Split(raw, allowlistEntrySeparator) {
		entry := strings.TrimSpace(item)
		if entry == "" {
			continue
		}
		kv := strings.SplitN(entry, allowlistKVAssigner, 2)
		if len(kv) != 2 {
			return errfmt.Errorf("%s entry %q must use <channel>:<sender_id>=<account_id> format", envBridgeAllowlist, entry)
		}
		left := strings.TrimSpace(kv[0])
		right := strings.TrimSpace(kv[1])
		colonIdx := strings.Index(left, allowlistChannelSeparator)
		if colonIdx <= 0 || colonIdx >= len(left)-1 {
			return errfmt.Errorf("%s entry %q missing <channel>:<sender_id>", envBridgeAllowlist, entry)
		}
		ch := bridge.Channel(strings.TrimSpace(left[:colonIdx]))
		senderID := strings.TrimSpace(left[colonIdx+1:])

		parts := strings.Split(right, allowlistBindingSeparator)
		binding := bridge.IdentityBinding{
			AccountID: strings.TrimSpace(parts[0]),
		}
		if len(parts) > 1 {
			binding.PersonaRef = strings.TrimSpace(parts[1])
		}
		if len(parts) > 2 {
			binding.AgentID = strings.TrimSpace(parts[2])
		}
		if err := allowlist.Allow(ch, senderID, binding); err != nil {
			return errfmt.Newf("%s entry for channel %q", envBridgeAllowlist, ch).Wrap(err)
		}
	}
	return nil
}

// buildEgressRouterFromEnv constructs an optional isolated bridge.EgressRouter
// from ZQK_BRIDGE_* environment variables. Returns (nil, nil, nil) when no outbound
// channel credentials are configured.
func buildEgressRouterFromEnv(getenv func(string) string) (*bridge.EgressRouter, []string, error) {
	return buildEgressRouterWithStore(context.Background(), nil, getenv)
}

// buildEgressRouterWithStore constructs an optional isolated bridge.EgressRouter
// resolving provider credentials from store first, then falling back to getenv.
func buildEgressRouterWithStore(ctx context.Context, store secretstore.Store, getenv func(string) string) (*bridge.EgressRouter, []string, error) {
	return buildEgressRouterWithStoreAndRoot(ctx, store, "", getenv)
}

// buildEgressRouterWithStoreAndRoot constructs an optional isolated bridge.EgressRouter
// resolving provider credentials from store first, then falling back to getenv and
// non-secret project bridge metadata under .zqk/state/bridge/.
func buildEgressRouterWithStoreAndRoot(ctx context.Context, store secretstore.Store, projectRoot string, getenv func(string) string) (*bridge.EgressRouter, []string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	reg := bridge.NewEgressRegistry()
	registrars := []func(context.Context, secretstore.Store, func(string) string, *bridge.EgressRegistry) (bool, error){
		registerSMSEgress,
		registerSlackEgress,
		registerTelegramEgress,
		func(ctx context.Context, store secretstore.Store, getenv func(string) string, reg *bridge.EgressRegistry) (bool, error) {
			return registerDiscordEgressWithRoot(ctx, store, projectRoot, getenv, reg)
		},
	}

	registered := 0
	for _, fn := range registrars {
		ok, err := fn(ctx, store, getenv, reg)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			registered++
		}
	}

	if registered == 0 {
		return nil, nil, nil
	}

	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry: reg,
		DLQPath:  strings.TrimSpace(getenv(envBridgeEgressDLQPath)),
	})
	rawChannels := reg.ListChannels()
	channels := make([]string, 0, len(rawChannels))
	for _, ch := range rawChannels {
		channels = append(channels, string(ch))
	}
	return router, channels, nil
}

func registerSMSEgress(ctx context.Context, store secretstore.Store, getenv func(string) string, reg *bridge.EgressRegistry) (bool, error) {
	twilioSID := strings.TrimSpace(getenv(envBridgeTwilioAccountSID))
	genericSMSEndpoint := strings.TrimSpace(getenv(envBridgeSMSEndpointURL))
	switch {
	case twilioSID != "":
		twilioAuthToken, err := resolveBridgeSecret(ctx, store, secretKeyBridgeTwilioAuthToken, envBridgeTwilioAuthToken, getenv)
		if err != nil {
			return false, err
		}
		sender, err := bridge.NewTwilioSMSSender(bridge.TwilioSMSConfig{
			AccountSID: twilioSID,
			AuthToken:  twilioAuthToken,
			FromNumber: strings.TrimSpace(getenv(envBridgeTwilioFromNumber)),
			BaseURL:    strings.TrimSpace(getenv(envBridgeTwilioBaseURL)),
		})
		if err != nil {
			return false, errfmt.Errorf("bridge egress twilio sms: %s", redactBridgeSecretsInError(err, twilioAuthToken))
		}
		if err := reg.Register(bridge.NewSMSEgressAdapter(sender)); err != nil {
			return false, err
		}
		return true, nil
	case genericSMSEndpoint != "":
		smsBearer, err := resolveBridgeSecret(ctx, store, secretKeyBridgeSMSBearerToken, envBridgeSMSBearerToken, getenv)
		if err != nil {
			return false, err
		}
		sender, err := bridge.NewGenericSMSSender(bridge.GenericSMSConfig{
			EndpointURL: genericSMSEndpoint,
			FromNumber:  strings.TrimSpace(getenv(envBridgeSMSFromNumber)),
			BearerToken: smsBearer,
		})
		if err != nil {
			return false, errfmt.Errorf("bridge egress generic sms: %s", redactBridgeSecretsInError(err, smsBearer))
		}
		if err := reg.Register(bridge.NewSMSEgressAdapter(sender)); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, nil
	}
}

func registerSlackEgress(ctx context.Context, store secretstore.Store, getenv func(string) string, reg *bridge.EgressRegistry) (bool, error) {
	slackWebhook, err := resolveBridgeSecret(ctx, store, secretKeyBridgeSlackWebhookURL, envBridgeSlackWebhookURL, getenv)
	if err != nil {
		return false, err
	}
	slackBotToken, err := resolveBridgeSecret(ctx, store, secretKeyBridgeSlackBotToken, envBridgeSlackBotToken, getenv)
	if err != nil {
		return false, err
	}
	if slackWebhook == "" && slackBotToken == "" {
		return false, nil
	}
	sender := bridge.NewSlackEgressSender(bridge.SlackEgressConfig{
		WebhookURL:     slackWebhook,
		BotToken:       slackBotToken,
		DefaultChannel: strings.TrimSpace(getenv(envBridgeSlackDefaultChannel)),
		BaseURL:        strings.TrimSpace(getenv(envBridgeSlackBaseURL)),
	})
	if err := reg.Register(bridge.NewSlackEgressAdapter(sender)); err != nil {
		return false, err
	}
	return true, nil
}

func registerTelegramEgress(ctx context.Context, store secretstore.Store, getenv func(string) string, reg *bridge.EgressRegistry) (bool, error) {
	telegramToken, err := resolveBridgeSecret(ctx, store, secretKeyBridgeTelegramBotToken, envBridgeTelegramBotToken, getenv)
	if err != nil {
		return false, err
	}
	if telegramToken == "" {
		return false, nil
	}
	sender := bridge.NewTelegramEgressSender(bridge.TelegramEgressConfig{
		BotToken:      telegramToken,
		DefaultChatID: strings.TrimSpace(getenv(envBridgeTelegramDefaultChatID)),
		BaseURL:       strings.TrimSpace(getenv(envBridgeTelegramBaseURL)),
	})
	if err := reg.Register(bridge.NewTelegramEgressAdapter(sender)); err != nil {
		return false, err
	}
	return true, nil
}

func registerDiscordEgressWithRoot(ctx context.Context, store secretstore.Store, projectRoot string, getenv func(string) string, reg *bridge.EgressRegistry) (bool, error) {
	discordWebhook, err := resolveBridgeSecret(ctx, store, secretKeyBridgeDiscordWebhookURL, envBridgeDiscordWebhookURL, getenv)
	if err != nil {
		return false, err
	}
	discordBotToken, err := resolveBridgeSecretWithAliases(ctx, store, secretKeyBridgeDiscordBotToken, []string{envBridgeDiscordBotToken, envDiscordBotTokenAlias}, getenv)
	if err != nil {
		return false, err
	}
	if discordWebhook == "" && discordBotToken == "" {
		return false, nil
	}
	defaultChannelID := strings.TrimSpace(getenv(envBridgeDiscordDefaultChannelID))
	if defaultChannelID == "" && strings.TrimSpace(projectRoot) != "" {
		defaultChannelID = strings.TrimSpace(loadDiscordBridgeMetadata(projectRoot).DefaultChannelID)
	}
	adapter, err := bridge.NewDiscordEgressAdapter(bridge.DiscordEgressConfig{
		WebhookURL:       discordWebhook,
		BotToken:         discordBotToken,
		DefaultChannelID: defaultChannelID,
		BaseURL:          strings.TrimSpace(getenv(envBridgeDiscordBaseURL)),
	})
	if err != nil {
		return false, errfmt.Errorf("bridge egress discord: %s", redactBridgeSecretsInError(err, discordWebhook, discordBotToken))
	}
	if err := reg.Register(adapter); err != nil {
		return false, err
	}
	return true, nil
}

type bridgeCommandEnvSummary struct {
	ApproverCount int
	OperatorCount int
}

// buildCommandDispatcherFromEnv constructs an optional vendor-neutral bridge.CommandDispatcher
// from ZQK_BRIDGE_APPROVER_ALLOWLIST and ZQK_BRIDGE_COMMAND_ALLOWLIST.
// Returns (nil, zero, nil) when neither variable is configured.
// When ZQK_BRIDGE_APPROVER_ALLOWLIST is empty, ApprovalGate fails closed on all privileged commands.
func buildCommandDispatcherFromEnv(projectRoot string, getenv func(string) string) (*bridge.CommandDispatcher, bridgeCommandEnvSummary, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	rawApprovers := strings.TrimSpace(getenv(envBridgeApproverAllowlist))
	rawOperators := strings.TrimSpace(getenv(envBridgeCommandAllowlist))
	if rawApprovers == "" && rawOperators == "" {
		return nil, bridgeCommandEnvSummary{}, nil
	}

	approversByCh, globalApprovers, approverCount, err := parseBridgeCommandSenderList(envBridgeApproverAllowlist, rawApprovers)
	if err != nil {
		return nil, bridgeCommandEnvSummary{}, err
	}
	operatorsByCh, globalOperators, operatorCount, err := parseBridgeCommandSenderList(envBridgeCommandAllowlist, rawOperators)
	if err != nil {
		return nil, bridgeCommandEnvSummary{}, err
	}

	policy := bridge.CommandAuthPolicy{
		ApproverAllowlist: approversByCh,
		GlobalApprovers:   globalApprovers,
		OperatorAllowlist: operatorsByCh,
		GlobalOperators:   globalOperators,
	}
	gate := bridge.NewApprovalGate(policy, bridge.DefaultMaxTrackedDecisions)
	dispatcher := bridge.NewCommandDispatcher(bridge.CommandDispatcherConfig{
		Gate:     gate,
		Handlers: buildDefaultBridgeCommandHandlers(projectRoot),
	})
	return dispatcher, bridgeCommandEnvSummary{
		ApproverCount: approverCount,
		OperatorCount: operatorCount,
	}, nil
}

func isKnownBridgeChannel(raw string) bool {
	switch bridge.Channel(strings.ToLower(strings.TrimSpace(raw))) {
	case bridge.ChannelSMS, bridge.ChannelSlack, bridge.ChannelDiscord,
		bridge.ChannelTeams, bridge.ChannelTelegram, bridge.ChannelSignal,
		bridge.ChannelGeneric:
		return true
	default:
		return false
	}
}

func parseBridgeCommandSenderList(envName, raw string) (map[bridge.Channel][]string, []string, int, error) {
	trimmedRaw := strings.TrimSpace(raw)
	if trimmedRaw == "" {
		return nil, nil, 0, nil
	}
	byChannel := make(map[bridge.Channel][]string)
	var global []string
	seen := make(map[string]struct{})
	count := 0

	for _, item := range strings.Split(trimmedRaw, allowlistEntrySeparator) {
		entry := strings.TrimSpace(item)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, allowlistWildcardToken) {
			return nil, nil, 0, errfmt.Errorf(errFmtAllowlistWildcardRefused, envName)
		}
		if colonIdx := strings.Index(entry, allowlistChannelSeparator); colonIdx > 0 {
			prefix := strings.ToLower(strings.TrimSpace(entry[:colonIdx]))
			if isKnownBridgeChannel(prefix) {
				sender := strings.TrimSpace(entry[colonIdx+1:])
				if sender == "" {
					return nil, nil, 0, errfmt.Errorf(errFmtAllowlistMissingSender, envName)
				}
				ch := bridge.Channel(prefix)
				dedupKey := prefix + allowlistChannelSeparator + sender
				if _, dup := seen[dedupKey]; !dup {
					seen[dedupKey] = struct{}{}
					byChannel[ch] = append(byChannel[ch], sender)
					count++
				}
				continue
			}
		}
		if _, dup := seen[entry]; !dup {
			seen[entry] = struct{}{}
			global = append(global, entry)
			count++
		}
	}
	if len(byChannel) == 0 {
		byChannel = nil
	}
	return byChannel, global, count, nil
}

func buildDefaultBridgeCommandHandlers(projectRoot string) bridge.CommandHandlers {
	root := strings.TrimSpace(projectRoot)
	recordFeedNote := func(req bridge.CommandRequest, note string) {
		if root == "" {
			return
		}
		sender := agentfeed.FeedSenderHTTPAPI
		if req.Identity != nil && strings.TrimSpace(req.Identity.AccountID) != "" {
			sender = strings.TrimSpace(req.Identity.AccountID)
		}
		if _, appendErr := agentfeed.AppendEvent(agentfeed.AppendEventInput{
			ProjectRoot: root,
			Message:     note,
			AgentID:     bridgeCommandAgentID,
			Sender:      sender,
			EventType:   agentfeed.FeedEventTypeMeshStatus,
			SelfACK:     true,
		}); appendErr != nil {
			return
		}
	}

	return bridge.CommandHandlers{
		OnStatus: func(_ context.Context, _ bridge.CommandRequest, _ bridge.ParsedCommand) (string, error) {
			st := bridge.InspectBridgeStatus(bridge.DefaultDLQPath(root), bridgeEgressRegistryProvider())
			state := bridgeStatusHealthy
			if !st.Healthy {
				state = bridgeStatusDegraded
			}
			return fmt.Sprintf(bridgeReplyFmtStatus,
				state, len(st.IngressChannels), len(st.EgressChannels), st.DLQCount), nil
		},
		OnWhatsNext: func(_ context.Context, _ bridge.CommandRequest, _ bridge.ParsedCommand) (string, error) {
			return fmt.Sprintf(bridgeReplyFmtWhatsNext, paths.CLIUsage(bridgeCLIWhatsNextSubcmd)), nil
		},
		OnApprove: func(_ context.Context, req bridge.CommandRequest, cmd bridge.ParsedCommand) (string, error) {
			reply := fmt.Sprintf("Approved %s", cmd.TargetID)
			if cmd.Note != "" {
				reply = fmt.Sprintf("%s (%s)", reply, cmd.Note)
			}
			recordFeedNote(req, "[bridge /approve] "+reply)
			return reply, nil
		},
		OnReject: func(_ context.Context, req bridge.CommandRequest, cmd bridge.ParsedCommand) (string, error) {
			reply := fmt.Sprintf(bridgeReplyFmtRejected, cmd.TargetID, cmd.Reason)
			recordFeedNote(req, "[bridge /reject] "+reply)
			return reply, nil
		},
		OnPause: func(_ context.Context, req bridge.CommandRequest, cmd bridge.ParsedCommand) (string, error) {
			reply := bridgeReplyMsgPaused
			if cmd.Reason != "" {
				reply = fmt.Sprintf("%s: %s", reply, cmd.Reason)
			}
			recordFeedNote(req, "[bridge /pause] "+reply)
			return reply, nil
		},
		OnResume: func(_ context.Context, req bridge.CommandRequest, cmd bridge.ParsedCommand) (string, error) {
			reply := bridgeReplyMsgResumed
			if cmd.Note != "" {
				reply = fmt.Sprintf("%s: %s", reply, cmd.Note)
			}
			recordFeedNote(req, "[bridge /resume] "+reply)
			return reply, nil
		},
		OnHelp: func(_ context.Context, _ bridge.CommandRequest, _ bridge.ParsedCommand) (string, error) {
			return bridge.DefaultHelpText, nil
		},
	}
}

func resolveAlertRulesPath(override string, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	p := strings.TrimSpace(override)
	if p == "" {
		p = strings.TrimSpace(getenv(envBridgeAlertRulesFile))
	}
	if strings.ContainsRune(p, '\x00') {
		return "", errfmt.Errorf("invalid alert rules file path: contains NUL byte")
	}
	return p, nil
}

// buildAlertRouterFromEnv constructs an optional notify.AlertRouter from an explicit
// --alert-rules-file override or ZQK_BRIDGE_ALERT_RULES_FILE environment variable.
// Returns (nil, 0, nil) when no alert rules file is configured, and fails closed on
// missing, unreadable, or invalid alert rule files.
func buildAlertRouterFromEnv(rulesFileOverride string, egressRouter *bridge.EgressRouter, getenv func(string) string) (*notify.AlertRouter, int, error) {
	rulesPath, err := resolveAlertRulesPath(rulesFileOverride, getenv)
	if err != nil {
		return nil, 0, err
	}
	if rulesPath == "" {
		return nil, 0, nil
	}
	rs, err := notify.LoadRuleSet(rulesPath)
	if err != nil {
		return nil, 0, errfmt.Errorf("bridge alert rules: %s", bridge.RedactString(err.Error()))
	}
	router, err := notify.NewAlertRouter(notify.AlertRouterConfig{
		Rules:      rs,
		Dispatcher: notify.NewEgressRouterDispatcher(egressRouter),
	})
	if err != nil {
		return nil, 0, errfmt.Errorf("bridge alert router: %s", bridge.RedactString(err.Error()))
	}
	return router, len(rs.Rules), nil
}

type discordGatewayEnvSummary struct {
	GatewayURL        string
	AllowedGuildIDs   []string
	AllowedChannelIDs []string
	AllowlistFiltered bool
}

func parseCommaSeparatedIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, allowlistEntrySeparator)
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		if id := strings.TrimSpace(part); id != "" {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func resolveDiscordGatewayFilterIDs(
	multiEnvVar string,
	singleEnvVar string,
	metaFallback string,
	getenv func(string) string,
) []string {
	if ids := parseCommaSeparatedIDs(getenv(multiEnvVar)); len(ids) > 0 {
		return ids
	}
	if single := strings.TrimSpace(getenv(singleEnvVar)); single != "" {
		return []string{single}
	}
	if fallback := strings.TrimSpace(metaFallback); fallback != "" {
		return []string{fallback}
	}
	return nil
}

// buildDiscordGatewayWithStoreAndRoot constructs an optional Discord Gateway v10
// WebSocket ingress client when a Discord bot token is configured via SecretStore
// or ZQK_BRIDGE_DISCORD_BOT_TOKEN. Returns (nil, zero, nil) when no bot token is set.
func buildDiscordGatewayWithStoreAndRoot(
	ctx context.Context,
	store secretstore.Store,
	projectRoot string,
	securityGate *bridge.SecurityGate,
	egressRouter *bridge.EgressRouter,
	cmdDispatcher *bridge.CommandDispatcher,
	threadStore bridge.ThreadStore,
	getenv func(string) string,
) (*bridge.DiscordGatewayClient, discordGatewayEnvSummary, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	botToken, err := resolveBridgeSecretWithAliases(ctx, store, secretKeyBridgeDiscordBotToken, []string{envBridgeDiscordBotToken, envDiscordBotTokenAlias}, getenv)
	if err != nil {
		return nil, discordGatewayEnvSummary{}, err
	}
	if botToken == "" {
		return nil, discordGatewayEnvSummary{}, nil
	}

	var meta discordBridgeMetadata
	if strings.TrimSpace(projectRoot) != "" {
		meta = loadDiscordBridgeMetadata(projectRoot)
	}
	allowedGuilds := resolveDiscordGatewayFilterIDs(envBridgeDiscordAllowedGuildIDs, envBridgeDiscordGuildID, meta.GuildID, getenv)
	allowedChannels := resolveDiscordGatewayFilterIDs(envBridgeDiscordAllowedChannelIDs, envBridgeDiscordDefaultChannelID, meta.DefaultChannelID, getenv)
	gwURL := strings.TrimSpace(getenv(envBridgeDiscordGatewayURL))

	onMessage := newDiscordGatewayMessageHandler(projectRoot, securityGate, egressRouter, cmdDispatcher, threadStore)
	client, err := bridge.NewDiscordGateway(bridge.DiscordGatewayConfig{
		BotToken:          botToken,
		GatewayURL:        gwURL,
		AllowedGuildIDs:   allowedGuilds,
		AllowedChannelIDs: allowedChannels,
		SecurityGate:      securityGate,
		ProjectRoot:       projectRoot,
		OnMessage:         onMessage,
	})
	if err != nil {
		return nil, discordGatewayEnvSummary{}, errfmt.Errorf("discord gateway: %s", redactBridgeSecretsInError(err, botToken))
	}

	resolvedURL := gwURL
	if resolvedURL == "" {
		resolvedURL = bridge.DefaultDiscordGatewayURL
	}
	return client, discordGatewayEnvSummary{
		GatewayURL:        resolvedURL,
		AllowedGuildIDs:   allowedGuilds,
		AllowedChannelIDs: allowedChannels,
		AllowlistFiltered: securityGate != nil,
	}, nil
}

const discordGatewayEgressTimeout = 10 * time.Second

func newDiscordGatewayMessageHandler(
	projectRoot string,
	securityGate *bridge.SecurityGate,
	egressRouter *bridge.EgressRouter,
	cmdDispatcher *bridge.CommandDispatcher,
	threadStore bridge.ThreadStore,
) func(context.Context, bridge.IngressMessage) error {
	root := strings.TrimSpace(projectRoot)
	return func(ctx context.Context, msg bridge.IngressMessage) error {
		var binding bridge.IdentityBinding
		if securityGate != nil {
			resolved, err := securityGate.ResolveSender(bridge.ChannelDiscord, msg.FromUser)
			if err == nil {
				binding = resolved
			}
		}

		if cmdDispatcher != nil {
			if _, isCmd, parseCmdErr := bridge.ParseCommand(msg.Text); isCmd || parseCmdErr != nil {
				var identityPtr *bridge.IdentityBinding
				if binding.AccountID != "" {
					bCopy := binding
					identityPtr = &bCopy
				}
				cmdReq := bridge.NewCommandRequestFromIngress(msg, true, identityPtr)
				cmdRes, dispatchErr := cmdDispatcher.Dispatch(ctx, cmdReq)
				if dispatchErr != nil && strings.TrimSpace(cmdRes.ReplyText) == "" {
					cmdRes.ReplyText = dispatchErr.Error()
				}
				replyText := bridge.RedactString(cmdRes.ReplyText)
				if egressRouter != nil && strings.TrimSpace(replyText) != "" {
					reply := cmdRes.Reply
					reply.Text = replyText
					egressMsg := reply.ToEgressMessage(cmdRes.AuditEntry.TargetID)
					if egressMsg.Target == "" {
						egressMsg.Target = strings.TrimSpace(msg.Metadata[bridge.MetaKeyDiscordChannelID])
					}
					dCtx, cancel := context.WithTimeout(ctx, discordGatewayEgressTimeout)
					defer cancel()
					if derr := egressRouter.Dispatch(dCtx, egressMsg); derr != nil {
						return errfmt.Errorf("discord gateway command egress: %s", bridge.RedactString(derr.Error()))
					}
				}
				return nil
			}
		}

		in, err := bridge.ToSteerInput(root, msg)
		if err != nil {
			return err
		}
		if binding.AccountID != "" {
			in.Sender = binding.AccountID
			if binding.PersonaRef != "" {
				in.PersonaRef = binding.PersonaRef
			}
		}
		if threadStore != nil && strings.TrimSpace(msg.ThreadID) != "" {
			rec, created, terr := threadStore.ResolveOrCreate(
				string(bridge.ChannelDiscord),
				msg.ThreadID,
				msg.ExternalID,
				msg.FromUser,
				msg.Metadata,
			)
			if terr != nil {
				return terr
			}
			in.FeedThreadID = rec.FeedThreadID
			feedMeta := map[string]any{
				agentfeed.JSONFieldFeedThreadID:  rec.FeedThreadID,
				agentfeed.JSONFieldThreadCreated: created,
				"channel":                        rec.Channel,
				"thread_id":                      rec.ExternalThreadID,
			}
			for k, v := range rec.ReplyMetadata {
				if _, reserved := feedMeta[k]; !reserved {
					feedMeta[k] = v
				}
			}
			in.Metadata = feedMeta
		}

		_, err = agentfeed.AppendEvent(in)
		return err
	}
}
