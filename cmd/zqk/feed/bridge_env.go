package feed

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Environment variable names configuring optional bridge SecurityGate and EgressRouter wiring.
const (
	envBridgeTwilioAuthToken      = "ZQK_BRIDGE_TWILIO_AUTH_TOKEN"      //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackSigningSecret   = "ZQK_BRIDGE_SLACK_SIGNING_SECRET"   //nolint:gosec // env var name, not a hardcoded credential
	envBridgeGenericSigningSecret = "ZQK_BRIDGE_GENERIC_SIGNING_SECRET" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeReplayWindowSeconds  = "ZQK_BRIDGE_REPLAY_WINDOW_SECONDS"
	envBridgeAllowlist            = "ZQK_BRIDGE_ALLOWLIST"

	envBridgeTwilioAccountSID      = "ZQK_BRIDGE_TWILIO_ACCOUNT_SID" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeTwilioFromNumber      = "ZQK_BRIDGE_TWILIO_FROM_NUMBER"
	envBridgeTwilioBaseURL         = "ZQK_BRIDGE_TWILIO_BASE_URL"
	envBridgeSMSEndpointURL        = "ZQK_BRIDGE_SMS_ENDPOINT_URL"
	envBridgeSMSFromNumber         = "ZQK_BRIDGE_SMS_FROM_NUMBER"
	envBridgeSMSBearerToken        = "ZQK_BRIDGE_SMS_BEARER_TOKEN"  //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackWebhookURL       = "ZQK_BRIDGE_SLACK_WEBHOOK_URL" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackBotToken         = "ZQK_BRIDGE_SLACK_BOT_TOKEN"   //nolint:gosec // env var name, not a hardcoded credential
	envBridgeSlackDefaultChannel   = "ZQK_BRIDGE_SLACK_DEFAULT_CHANNEL"
	envBridgeSlackBaseURL          = "ZQK_BRIDGE_SLACK_BASE_URL"
	envBridgeTelegramBotToken      = "ZQK_BRIDGE_TELEGRAM_BOT_TOKEN" //nolint:gosec // env var name, not a hardcoded credential
	envBridgeTelegramDefaultChatID = "ZQK_BRIDGE_TELEGRAM_DEFAULT_CHAT_ID"
	envBridgeTelegramBaseURL       = "ZQK_BRIDGE_TELEGRAM_BASE_URL"
	envBridgeEgressDLQPath         = "ZQK_BRIDGE_EGRESS_DLQ_PATH"

	allowlistEntrySeparator   = ","
	allowlistKVAssigner       = "="
	allowlistChannelSeparator = ":"
	allowlistBindingSeparator = "|"
	envIntBase                = 10
	envIntBitSize             = 64
)

// buildBridgeSecurityFromEnv constructs an optional fail-closed bridge.SecurityGate
// from ZQK_BRIDGE_* environment variables. Returns (nil, nil, nil) when no bridge
// security variables are configured, preserving Bearer-authenticated bridge mode.
func buildBridgeSecurityFromEnv(getenv func(string) string) (*bridge.SecurityGate, []string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	twilioToken := strings.TrimSpace(getenv(envBridgeTwilioAuthToken))
	slackSecret := strings.TrimSpace(getenv(envBridgeSlackSigningSecret))
	genericSecret := strings.TrimSpace(getenv(envBridgeGenericSigningSecret))
	rawAllowlist := strings.TrimSpace(getenv(envBridgeAllowlist))
	rawReplaySecs := strings.TrimSpace(getenv(envBridgeReplayWindowSeconds))

	if twilioToken == "" && slackSecret == "" && genericSecret == "" && rawAllowlist == "" {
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
	if getenv == nil {
		getenv = os.Getenv
	}

	reg := bridge.NewEgressRegistry()
	registered := 0

	// 1. Outbound SMS: Twilio takes precedence when AccountSID is set; otherwise Generic SMS endpoint.
	twilioSID := strings.TrimSpace(getenv(envBridgeTwilioAccountSID))
	genericSMSEndpoint := strings.TrimSpace(getenv(envBridgeSMSEndpointURL))
	switch {
	case twilioSID != "":
		sender, err := bridge.NewTwilioSMSSender(bridge.TwilioSMSConfig{
			AccountSID: twilioSID,
			AuthToken:  strings.TrimSpace(getenv(envBridgeTwilioAuthToken)),
			FromNumber: strings.TrimSpace(getenv(envBridgeTwilioFromNumber)),
			BaseURL:    strings.TrimSpace(getenv(envBridgeTwilioBaseURL)),
		})
		if err != nil {
			return nil, nil, errfmt.Newf("bridge egress twilio sms").Wrap(err)
		}
		if err := reg.Register(bridge.NewSMSEgressAdapter(sender)); err != nil {
			return nil, nil, err
		}
		registered++
	case genericSMSEndpoint != "":
		sender, err := bridge.NewGenericSMSSender(bridge.GenericSMSConfig{
			EndpointURL: genericSMSEndpoint,
			FromNumber:  strings.TrimSpace(getenv(envBridgeSMSFromNumber)),
			BearerToken: strings.TrimSpace(getenv(envBridgeSMSBearerToken)),
		})
		if err != nil {
			return nil, nil, errfmt.Newf("bridge egress generic sms").Wrap(err)
		}
		if err := reg.Register(bridge.NewSMSEgressAdapter(sender)); err != nil {
			return nil, nil, err
		}
		registered++
	}

	// 2. Outbound Slack: Incoming Webhook URL or Bot Token.
	slackWebhook := strings.TrimSpace(getenv(envBridgeSlackWebhookURL))
	slackBotToken := strings.TrimSpace(getenv(envBridgeSlackBotToken))
	if slackWebhook != "" || slackBotToken != "" {
		sender := bridge.NewSlackEgressSender(bridge.SlackEgressConfig{
			WebhookURL:     slackWebhook,
			BotToken:       slackBotToken,
			DefaultChannel: strings.TrimSpace(getenv(envBridgeSlackDefaultChannel)),
			BaseURL:        strings.TrimSpace(getenv(envBridgeSlackBaseURL)),
		})
		if err := reg.Register(bridge.NewSlackEgressAdapter(sender)); err != nil {
			return nil, nil, err
		}
		registered++
	}

	// 3. Outbound Telegram: Bot Token.
	telegramToken := strings.TrimSpace(getenv(envBridgeTelegramBotToken))
	if telegramToken != "" {
		sender := bridge.NewTelegramEgressSender(bridge.TelegramEgressConfig{
			BotToken:      telegramToken,
			DefaultChatID: strings.TrimSpace(getenv(envBridgeTelegramDefaultChatID)),
			BaseURL:       strings.TrimSpace(getenv(envBridgeTelegramBaseURL)),
		})
		if err := reg.Register(bridge.NewTelegramEgressAdapter(sender)); err != nil {
			return nil, nil, err
		}
		registered++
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
