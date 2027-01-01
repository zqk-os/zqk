package bridge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// Discord Interaction type discriminators defined by the Discord Interactions API.
const (
	DiscordInteractionPing               = 1
	DiscordInteractionApplicationCommand = 2
	DiscordInteractionMessageComponent   = 3
)

// Normalized Discord interaction kind labels stored in IngressMessage.Metadata.
const (
	DiscordInteractionKindPing               = "ping"
	DiscordInteractionKindApplicationCommand = "application_command"
	DiscordInteractionKindMessageComponent   = "message_component"
	DiscordInteractionKindMessage            = "message"
)

// Metadata keys populated on IngressMessage by DiscordAdapter.Parse.
const (
	MetaKeyDiscordInteractionType = "discord_interaction_type"
	MetaKeyDiscordCommand         = "discord_command"
	MetaKeyDiscordCustomID        = "discord_custom_id"
	MetaKeyDiscordChannelID       = "discord_channel_id"
	MetaKeyDiscordThreadID        = "discord_thread_id"
	MetaKeyDiscordGuildID         = "discord_guild_id"
)

// Outbound Discord transport defaults and protocol limits.
const (
	DefaultDiscordAPIBaseURL  = "https://discord.com/api/v10"
	DefaultDiscordHTTPTimeout = 10 * time.Second
	// MaxDiscordMessageLength enforces Discord's 2000-character message content limit.
	MaxDiscordMessageLength = 2000

	discordChannelsPathPrefix = "/channels/"
	discordMessagesPathSuffix = "/messages"
	discordBotAuthPrefix      = "Bot "
	discordThreadIDQueryParam = "thread_id"
	discordSlashPrefix        = "/"
	discordPingText           = "[discord:ping]"
	maxDiscordResponseBytes   = 64 * 1024
	httpSchemeHTTP            = "http"
	httpSchemeHTTPS           = "https"
)

func init() {
	MustRegister(NewDiscordAdapter())
}

// Compile-time interface conformance checks.
var (
	_ Adapter           = (*DiscordAdapter)(nil)
	_ SignatureVerifier = (*DiscordSignatureVerifier)(nil)
	_ EgressAdapter     = (*DiscordEgressAdapter)(nil)
)

// DiscordAdapter parses Discord Interactions webhooks (PING, APPLICATION_COMMAND,
// MESSAGE_COMPONENT) and bot/relay message JSON payloads into IngressMessage envelopes.
type DiscordAdapter struct{}

// NewDiscordAdapter returns a new DiscordAdapter instance.
func NewDiscordAdapter() *DiscordAdapter { return &DiscordAdapter{} }

// Channel returns ChannelDiscord.
func (a *DiscordAdapter) Channel() Channel { return ChannelDiscord }

type discordUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type discordMember struct {
	User *discordUser `json:"user"`
}

type discordThread struct {
	ID string `json:"id"`
}

type discordCommandOption struct {
	Name    string                 `json:"name"`
	Value   any                    `json:"value"`
	Options []discordCommandOption `json:"options"`
}

type discordInteractionData struct {
	Name          string                 `json:"name"`
	CustomID      string                 `json:"custom_id"`
	ComponentType int                    `json:"component_type"`
	Values        []string               `json:"values"`
	Options       []discordCommandOption `json:"options"`
}

type discordNestedMessage struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type discordMessageReference struct {
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id,omitempty"`
	GuildID   string `json:"guild_id,omitempty"`
}

type discordPayload struct {
	Type             int                      `json:"type"`
	ID               string                   `json:"id"`
	ChannelID        string                   `json:"channel_id"`
	ThreadID         string                   `json:"thread_id"`
	GuildID          string                   `json:"guild_id"`
	Content          string                   `json:"content"`
	Text             string                   `json:"text"`
	Author           *discordUser             `json:"author"`
	User             *discordUser             `json:"user"`
	Member           *discordMember           `json:"member"`
	Thread           *discordThread           `json:"thread"`
	MessageReference *discordMessageReference `json:"message_reference"`
	Data             *discordInteractionData  `json:"data"`
	Message          *discordNestedMessage    `json:"message"`
}

// Parse normalizes a Discord Interactions webhook or bot relay JSON payload into IngressMessage.
func (a *DiscordAdapter) Parse(payload []byte) (IngressMessage, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return IngressMessage{}, errfmt.Errorf("discord bridge payload is empty")
	}

	var p discordPayload
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return IngressMessage{}, errfmt.Newf("discord bridge payload").Wrap(err)
	}

	senderID := extractDiscordSenderID(&p)
	threadID := extractDiscordThreadID(&p)
	meta := buildDiscordBaseMetadata(&p)

	msg := IngressMessage{
		Channel:    ChannelDiscord,
		ExternalID: strings.TrimSpace(p.ID),
		FromUser:   senderID,
		ThreadID:   threadID,
		Metadata:   meta,
	}

	switch p.Type {
	case DiscordInteractionPing:
		meta[MetaKeyDiscordInteractionType] = DiscordInteractionKindPing
		msg.Text = discordPingText
		return msg, nil

	case DiscordInteractionApplicationCommand:
		meta[MetaKeyDiscordInteractionType] = DiscordInteractionKindApplicationCommand
		if p.Data != nil {
			if cmdName := strings.TrimSpace(p.Data.Name); cmdName != "" {
				meta[MetaKeyDiscordCommand] = cmdName
			}
			msg.Text = formatDiscordCommandText(p.Data)
		}

	case DiscordInteractionMessageComponent:
		meta[MetaKeyDiscordInteractionType] = DiscordInteractionKindMessageComponent
		if p.Data != nil {
			if customID := strings.TrimSpace(p.Data.CustomID); customID != "" {
				meta[MetaKeyDiscordCustomID] = customID
			}
			msg.Text = formatDiscordComponentText(p.Data, p.Message)
		} else if p.Message != nil {
			msg.Text = strings.TrimSpace(p.Message.Content)
		}

	default:
		meta[MetaKeyDiscordInteractionType] = DiscordInteractionKindMessage
		msg.Text = firstNonEmpty(p.Content, p.Text)
	}

	if strings.TrimSpace(msg.Text) == "" {
		return IngressMessage{}, errfmt.Errorf("discord bridge payload missing text")
	}
	return msg, nil
}

// IsDiscordPing reports whether msg represents a Discord Interaction PING handshake.
func IsDiscordPing(msg IngressMessage) bool {
	return normalizeChannel(msg.Channel) == ChannelDiscord &&
		msg.Metadata != nil &&
		msg.Metadata[MetaKeyDiscordInteractionType] == DiscordInteractionKindPing
}

func extractDiscordSenderID(p *discordPayload) string {
	var authorID, memberUserID, userID string
	var authorName, memberUserName, userName string
	if p.Author != nil {
		authorID = p.Author.ID
		authorName = p.Author.Username
	}
	if p.Member != nil && p.Member.User != nil {
		memberUserID = p.Member.User.ID
		memberUserName = p.Member.User.Username
	}
	if p.User != nil {
		userID = p.User.ID
		userName = p.User.Username
	}
	return firstNonEmpty(authorID, memberUserID, userID, authorName, memberUserName, userName)
}

func extractDiscordThreadID(p *discordPayload) string {
	var nestedThreadID, refMsgID string
	if p.Thread != nil {
		nestedThreadID = p.Thread.ID
	}
	if p.MessageReference != nil {
		refMsgID = p.MessageReference.MessageID
	}
	return firstNonEmpty(p.ThreadID, nestedThreadID, refMsgID, p.ChannelID)
}

func buildDiscordBaseMetadata(p *discordPayload) map[string]string {
	meta := make(map[string]string)
	if chID := strings.TrimSpace(p.ChannelID); chID != "" {
		meta[MetaKeyDiscordChannelID] = chID
	}
	var nestedThreadID string
	if p.Thread != nil {
		nestedThreadID = p.Thread.ID
	}
	if thID := firstNonEmpty(p.ThreadID, nestedThreadID); thID != "" {
		meta[MetaKeyDiscordThreadID] = thID
	}
	if p.MessageReference != nil {
		if refID := strings.TrimSpace(p.MessageReference.MessageID); refID != "" {
			meta[MetaKeyDiscordMessageReference] = refID
		}
	}
	if gID := strings.TrimSpace(p.GuildID); gID != "" {
		meta[MetaKeyDiscordGuildID] = gID
	}
	return meta
}

func formatDiscordCommandText(data *discordInteractionData) string {
	if data == nil {
		return ""
	}
	var parts []string
	if name := strings.TrimSpace(data.Name); name != "" {
		parts = append(parts, discordSlashPrefix+name)
	}
	collectDiscordOptionTokens(data.Options, &parts)
	return strings.TrimSpace(strings.Join(parts, " "))
}

func collectDiscordOptionTokens(options []discordCommandOption, out *[]string) {
	for _, opt := range options {
		if len(opt.Options) > 0 {
			if name := strings.TrimSpace(opt.Name); name != "" {
				*out = append(*out, name)
			}
			collectDiscordOptionTokens(opt.Options, out)
			continue
		}
		if val := formatDiscordOptionValue(opt.Value); val != "" {
			*out = append(*out, val)
		} else if name := strings.TrimSpace(opt.Name); name != "" {
			*out = append(*out, name)
		}
	}
}

func formatDiscordOptionValue(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(val)
	case bool:
		return strconv.FormatBool(val)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return ""
	}
}

func formatDiscordComponentText(data *discordInteractionData, nested *discordNestedMessage) string {
	var parts []string
	if customID := strings.TrimSpace(data.CustomID); customID != "" {
		parts = append(parts, customID)
	}
	for _, v := range data.Values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	if nested != nil {
		return strings.TrimSpace(nested.Content)
	}
	return ""
}

// VerifyDiscordEd25519 verifies a Discord Interaction Ed25519 signature over
// timestamp + string(body) with bounded replay-window enforcement.
// Fails closed on missing/malformed hex public key, invalid signature length,
// bad/expired/future timestamp, or cryptographic mismatch.
func VerifyDiscordEd25519(
	publicKeyHex, timestamp, signatureHex string,
	body []byte,
	now time.Time,
	maxAge time.Duration,
) error {
	trimmedKey := strings.TrimSpace(publicKeyHex)
	if trimmedKey == "" {
		return ErrMissingSecret
	}
	pubKeyBytes, err := hex.DecodeString(trimmedKey)
	if err != nil || len(pubKeyBytes) != ed25519.PublicKeySize {
		return errfmt.Newf("invalid discord ed25519 public key").Wrap(ErrMissingSecret)
	}

	nowFn := time.Now
	if !now.IsZero() {
		fixedNow := now
		nowFn = func() time.Time { return fixedNow }
	}
	validator := ReplayWindowValidator{
		Window: maxAge,
		Now:    nowFn,
	}
	if err := validator.ValidateUnixSeconds(timestamp); err != nil {
		return err
	}

	trimmedSig := strings.TrimSpace(signatureHex)
	if trimmedSig == "" {
		return ErrMissingSignature
	}
	sigBytes, err := hex.DecodeString(trimmedSig)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errfmt.Newf("decode discord ed25519 signature").Wrap(ErrInvalidSignature)
	}

	signedPayload := buildSignedPayload(strings.TrimSpace(timestamp), body)
	if !ed25519.Verify(ed25519.PublicKey(pubKeyBytes), signedPayload, sigBytes) {
		return ErrInvalidSignature
	}
	return nil
}

// DiscordSignatureVerifier verifies Discord Interactions webhooks signed with Ed25519
// over X-Signature-Timestamp + raw body.
type DiscordSignatureVerifier struct {
	publicKeyHex string
	replay       ReplayWindowValidator
}

// NewDiscordSignatureVerifier constructs a fail-closed Discord Ed25519 webhook verifier.
func NewDiscordSignatureVerifier(publicKeyHex string, replay ReplayWindowValidator) *DiscordSignatureVerifier {
	return &DiscordSignatureVerifier{
		publicKeyHex: publicKeyHex,
		replay:       replay,
	}
}

// Channel returns ChannelDiscord.
func (v *DiscordSignatureVerifier) Channel() Channel { return ChannelDiscord }

// Verify checks the Discord replay timestamp and X-Signature-Ed25519 header.
func (v *DiscordSignatureVerifier) Verify(req WebhookVerifyInput) error {
	var now time.Time
	if v.replay.Now != nil {
		now = v.replay.Now()
	}
	return VerifyDiscordEd25519(
		v.publicKeyHex,
		headerValue(req.Headers, HeaderDiscordTimestamp),
		headerValue(req.Headers, HeaderDiscordSignature),
		req.Body,
		now,
		v.replay.Window,
	)
}

// DiscordEgressConfig configures outbound Discord delivery via either a Discord
// Webhook URL or the Discord Bot REST API (POST /channels/{channel_id}/messages).
// Secrets (WebhookURL, BotToken) must be loaded from environment variables at runtime.
type DiscordEgressConfig struct {
	// WebhookURL, when non-empty, dispatches via Discord Webhook execution.
	WebhookURL string
	// BotToken is the Discord Bot token used with "Bot <token>" authorization.
	BotToken string
	// DefaultChannelID is the fallback channel ID for Bot API sends when msg.Target is empty.
	DefaultChannelID string
	// BaseURL overrides the Discord REST API base URL (defaults to https://discord.com/api/v10).
	BaseURL string
	// Username optionally overrides the webhook display name (Webhook mode only).
	Username string
	// HTTPClient optionally overrides the HTTP client (defaults to a bounded timeout client).
	HTTPClient *http.Client
}

// DiscordEgressAdapter delivers normalized EgressMessages to Discord via Webhook or Bot API.
type DiscordEgressAdapter struct {
	webhookURL       string
	botToken         string
	defaultChannelID string
	baseURL          string
	username         string
	client           *http.Client
}

// NewDiscordEgressAdapter validates configuration fail-closed and constructs a DiscordEgressAdapter.
func NewDiscordEgressAdapter(cfg DiscordEgressConfig) (*DiscordEgressAdapter, error) {
	webhookURL := strings.TrimSpace(cfg.WebhookURL)
	botToken := strings.TrimSpace(cfg.BotToken)
	if webhookURL == "" && botToken == "" {
		return nil, errfmt.Errorf("discord egress config requires webhook_url or bot_token")
	}
	if webhookURL != "" {
		parsed, err := url.ParseRequestURI(webhookURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != httpSchemeHTTP && parsed.Scheme != httpSchemeHTTPS) {
			return nil, errfmt.Errorf("discord egress config has invalid webhook_url")
		}
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultDiscordAPIBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultDiscordHTTPTimeout}
	}

	return &DiscordEgressAdapter{
		webhookURL:       webhookURL,
		botToken:         botToken,
		defaultChannelID: strings.TrimSpace(cfg.DefaultChannelID),
		baseURL:          baseURL,
		username:         strings.TrimSpace(cfg.Username),
		client:           client,
	}, nil
}

// Channel returns ChannelDiscord.
func (a *DiscordEgressAdapter) Channel() Channel { return ChannelDiscord }

type discordOutboundPayload struct {
	Content          string                   `json:"content"`
	Username         string                   `json:"username,omitempty"`
	MessageReference *discordMessageReference `json:"message_reference,omitempty"`
}

// Send formats and dispatches msg to Discord, safely chunking content to respect
// Discord's 2000-character message limit and redacting credentials from errors.
func (a *DiscordEgressAdapter) Send(ctx context.Context, msg EgressMessage) error {
	if a == nil {
		return errfmt.Errorf("discord egress: adapter is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	content := formatDiscordEgressContent(msg)
	if content == "" {
		return errfmt.Errorf("discord egress: message content is required")
	}

	chunks := chunkDiscordContent(content, MaxDiscordMessageLength)
	for _, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.webhookURL != "" {
			if err := a.sendWebhookChunk(ctx, msg, chunk); err != nil {
				return err
			}
		} else {
			if err := a.sendBotAPIChunk(ctx, msg, chunk); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *DiscordEgressAdapter) sendWebhookChunk(ctx context.Context, msg EgressMessage, content string) error {
	endpoint := a.webhookURL
	if threadID := resolveDiscordWebhookThreadID(msg); threadID != "" {
		if parsed, err := url.Parse(endpoint); err == nil {
			q := parsed.Query()
			q.Set(discordThreadIDQueryParam, threadID)
			parsed.RawQuery = q.Encode()
			endpoint = parsed.String()
		}
	}
	payload := discordOutboundPayload{
		Content:  content,
		Username: a.username,
	}
	return a.postDiscordJSON(ctx, endpoint, "", payload, a.webhookURL)
}

func (a *DiscordEgressAdapter) sendBotAPIChunk(ctx context.Context, msg EgressMessage, content string) error {
	channelID := firstNonEmpty(msg.Target, msg.Recipient, a.defaultChannelID)
	if channelID == "" {
		return errfmt.Errorf("discord egress: target channel_id is required for bot API delivery")
	}
	endpoint := a.baseURL + discordChannelsPathPrefix + url.PathEscape(channelID) + discordMessagesPathSuffix
	payload := discordOutboundPayload{
		Content: content,
	}
	if msg.Metadata != nil {
		if refID := strings.TrimSpace(msg.Metadata[MetaKeyDiscordMessageReference]); refID != "" {
			payload.MessageReference = &discordMessageReference{MessageID: refID}
		}
	}
	return a.postDiscordJSON(ctx, endpoint, discordBotAuthPrefix+a.botToken, payload, a.botToken)
}

func (a *DiscordEgressAdapter) postDiscordJSON(
	ctx context.Context,
	endpointURL string,
	authHeader string,
	payload discordOutboundPayload,
	secretToRedact string,
) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return errfmt.Newf("discord egress marshal payload").Wrap(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return redactSecretError("discord egress build request", err, secretToRedact)
	}
	req.Header.Set(headerContentType, contentTypeJSONUTF8)
	if authHeader != "" {
		req.Header.Set(headerAuthorization, authHeader)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return redactSecretError("discord egress http post", err, secretToRedact)
	}
	defer func() {
		if _, copyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiscordResponseBytes)); copyErr != nil {
			logging.LogSwallowedError(copyErr)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscordResponseBytes))
		if readErr != nil {
			logging.LogSwallowedError(readErr)
		}
		sanitized := strings.TrimSpace(string(snippet))
		if secretToRedact != "" {
			sanitized = strings.ReplaceAll(sanitized, secretToRedact, redactedSecretToken)
		}
		if sanitized == "" {
			return errfmt.Errorf("discord egress failed with HTTP %d", resp.StatusCode)
		}
		return errfmt.Errorf("discord egress failed with HTTP %d: %s", resp.StatusCode, sanitized)
	}
	return nil
}

func resolveDiscordWebhookThreadID(msg EgressMessage) string {
	if msg.Metadata != nil {
		if th := firstNonEmpty(msg.Metadata[MetaKeyDiscordThreadID], msg.Metadata[MetaKeyThreadID]); th != "" {
			return th
		}
	}
	return strings.TrimSpace(msg.ThreadID)
}

func formatDiscordEgressContent(msg EgressMessage) string {
	summary := strings.TrimSpace(msg.Summary)
	body := strings.TrimSpace(msg.Body)
	switch {
	case summary != "" && body != "" && summary != body:
		return summary + "\n" + body
	case body != "":
		return body
	default:
		return summary
	}
}

// chunkDiscordContent splits content into UTF-8-safe chunks of at most maxRunes runes,
// preferring newline or whitespace boundaries when available.
func chunkDiscordContent(content string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = MaxDiscordMessageLength
	}
	if utf8.RuneCountInString(content) <= maxRunes {
		return []string{content}
	}

	runes := []rune(content)
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= maxRunes {
			chunks = append(chunks, string(runes))
			break
		}
		splitAt := findDiscordSplitPoint(runes, maxRunes)
		chunks = append(chunks, string(runes[:splitAt]))
		runes = trimLeadingDiscordSpaces(runes[splitAt:])
	}
	return chunks
}

func findDiscordSplitPoint(runes []rune, maxRunes int) int {
	for i := maxRunes; i > maxRunes/2; i-- {
		if runes[i-1] == '\n' {
			return i - 1
		}
	}
	for i := maxRunes; i > maxRunes/2; i-- {
		if unicode.IsSpace(runes[i-1]) {
			return i - 1
		}
	}
	return maxRunes
}

func trimLeadingDiscordSpaces(runes []rune) []rune {
	i := 0
	for i < len(runes) && (runes[i] == '\n' || runes[i] == ' ' || runes[i] == '\t') {
		i++
	}
	return runes[i:]
}

// DiscordBotUser describes the authenticated bot identity returned by Discord GET /users/@me.
type DiscordBotUser struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	Discriminator string `json:"discriminator,omitempty"`
	GlobalName    string `json:"global_name,omitempty"`
	Bot           bool   `json:"bot,omitempty"`
}

// ValidateDiscordBotToken verifies a Discord Bot token against GET <baseURL>/users/@me
// using bounded timeouts and redacts the token from any returned error.
func ValidateDiscordBotToken(ctx context.Context, baseURL, botToken string, client *http.Client) (DiscordBotUser, error) {
	token := strings.TrimSpace(botToken)
	if token == "" {
		return DiscordBotUser{}, errfmt.Errorf("discord bot token is required")
	}
	resolvedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if resolvedBase == "" {
		resolvedBase = DefaultDiscordAPIBaseURL
	}
	parsed, err := url.ParseRequestURI(resolvedBase)
	if err != nil || parsed.Host == "" || (parsed.Scheme != httpSchemeHTTP && parsed.Scheme != httpSchemeHTTPS) {
		return DiscordBotUser{}, errfmt.Errorf("invalid discord API base URL")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultDiscordHTTPTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolvedBase+"/users/@me", nil)
	if err != nil {
		return DiscordBotUser{}, errfmt.Errorf("build discord /users/@me request: %s", strings.ReplaceAll(err.Error(), token, redactedSecretToken))
	}
	req.Header.Set("Authorization", discordBotAuthPrefix+token)

	resp, err := httpClient.Do(req)
	if err != nil {
		return DiscordBotUser{}, errfmt.Errorf("discord /users/@me request failed: %s", strings.ReplaceAll(err.Error(), token, redactedSecretToken))
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscordResponseBytes))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet := strings.TrimSpace(strings.ReplaceAll(string(body), token, redactedSecretToken))
		if snippet == "" {
			return DiscordBotUser{}, errfmt.Errorf("discord /users/@me returned HTTP %d", resp.StatusCode)
		}
		return DiscordBotUser{}, errfmt.Errorf("discord /users/@me returned HTTP %d: %s", resp.StatusCode, snippet)
	}
	if readErr != nil {
		return DiscordBotUser{}, errfmt.Errorf("read discord /users/@me response: %s", strings.ReplaceAll(readErr.Error(), token, redactedSecretToken))
	}

	var user DiscordBotUser
	if err := json.Unmarshal(body, &user); err != nil {
		return DiscordBotUser{}, errfmt.Newf("decode discord /users/@me response").Wrap(err)
	}
	if strings.TrimSpace(user.ID) == "" {
		return DiscordBotUser{}, errfmt.Errorf("discord /users/@me response missing user id")
	}
	return user, nil
}
