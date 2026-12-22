package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	defaultChatOpsHTTPTimeout = 10 * time.Second
	maxChatOpsResponseBytes   = 64 * 1024 // 64 KiB cap for outbound API response bodies

	defaultSlackAPIBaseURL    = "https://slack.com/api"
	defaultTelegramAPIBaseURL = "https://api.telegram.org"

	slackChatPostMessagePath  = "/chat.postMessage"
	telegramBotPathPrefix     = "/bot"
	telegramSendMessageSuffix = "/sendMessage"

	headerContentType   = "Content-Type"
	headerAuthorization = "Authorization"
	contentTypeJSONUTF8 = "application/json; charset=utf-8"
	bearerAuthPrefix    = "Bearer "
	slackWebhookOKBody  = "ok"
	redactedSecretToken = "[REDACTED]"
)

// SlackEgressConfig configures outbound Slack delivery via either an Incoming
// Webhook URL or the Slack Web API (chat.postMessage).
// Secrets (WebhookURL, BotToken) must be loaded from environment variables at runtime.
type SlackEgressConfig struct {
	// WebhookURL, when non-empty, dispatches via Slack Incoming Webhooks.
	WebhookURL string
	// BotToken is the Slack Bot OAuth token used for Bearer auth against chat.postMessage.
	BotToken string
	// DefaultChannel is the fallback Slack channel ID or name when channelID is empty.
	DefaultChannel string
	// BaseURL overrides the Slack Web API base URL (defaults to https://slack.com/api).
	BaseURL string
	// HTTPClient optionally overrides the HTTP client (defaults to a bounded timeout client).
	HTTPClient *http.Client
}

// SlackEgressSender delivers outbound replies to Slack via Incoming Webhooks or chat.postMessage.
type SlackEgressSender struct {
	cfg SlackEgressConfig
}

// NewSlackEgressSender constructs a Slack outbound egress adapter.
func NewSlackEgressSender(cfg SlackEgressConfig) *SlackEgressSender {
	return &SlackEgressSender{cfg: cfg}
}

// Channel returns the Slack bridge channel identifier.
func (s *SlackEgressSender) Channel() Channel { return ChannelSlack }

type slackWebhookPayload struct {
	Text     string `json:"text"`
	ThreadTS string `json:"thread_ts,omitempty"`
}

type slackPostMessagePayload struct {
	Channel  string `json:"channel"`
	Text     string `json:"text"`
	ThreadTS string `json:"thread_ts,omitempty"`
}

type slackAPIResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Send dispatches an outbound text reply to Slack.
// If WebhookURL is configured, it posts to the Incoming Webhook URL; otherwise it calls
// Slack Web API chat.postMessage using BotToken and the resolved target channel.
func (s *SlackEgressSender) Send(ctx context.Context, channelID, threadTS, text string) error {
	if s == nil {
		return errfmt.Errorf("slack egress: sender is nil")
	}
	trimmedText := strings.TrimSpace(text)
	if trimmedText == "" {
		return errfmt.Errorf("slack egress: message text is required")
	}
	trimmedThread := strings.TrimSpace(threadTS)

	if webhookURL := strings.TrimSpace(s.cfg.WebhookURL); webhookURL != "" {
		return s.sendWebhook(ctx, webhookURL, trimmedThread, trimmedText)
	}
	return s.sendWebAPI(ctx, channelID, trimmedThread, trimmedText)
}

func (s *SlackEgressSender) sendWebhook(ctx context.Context, webhookURL, threadTS, text string) error {
	payload := slackWebhookPayload{
		Text:     text,
		ThreadTS: threadTS,
	}
	status, body, err := postJSONWithAuth(ctx, s.cfg.HTTPClient, webhookURL, "", payload)
	if err != nil {
		return errfmt.Newf("slack webhook egress").Wrap(err)
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return errfmt.Errorf("slack webhook egress failed with HTTP %d", status)
	}
	trimmedBody := strings.TrimSpace(string(body))
	if strings.EqualFold(trimmedBody, slackWebhookOKBody) {
		return nil
	}
	return verifySlackAPIResponse(body)
}

func (s *SlackEgressSender) sendWebAPI(ctx context.Context, channelID, threadTS, text string) error {
	botToken := strings.TrimSpace(s.cfg.BotToken)
	if botToken == "" {
		return errfmt.Errorf("slack egress: webhook URL or bot token is required")
	}
	target := firstNonEmpty(channelID, s.cfg.DefaultChannel)
	if target == "" {
		return errfmt.Errorf("slack egress: target channel is required")
	}
	baseURL := firstNonEmpty(s.cfg.BaseURL, defaultSlackAPIBaseURL)
	endpoint := strings.TrimRight(baseURL, "/") + slackChatPostMessagePath

	payload := slackPostMessagePayload{
		Channel:  target,
		Text:     text,
		ThreadTS: threadTS,
	}
	status, body, err := postJSONWithAuth(ctx, s.cfg.HTTPClient, endpoint, botToken, payload)
	if err != nil {
		return errfmt.Newf("slack web api egress").Wrap(err)
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return errfmt.Errorf("slack web api egress failed with HTTP %d", status)
	}
	return verifySlackAPIResponse(body)
}

func verifySlackAPIResponse(body []byte) error {
	var apiResp slackAPIResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return errfmt.Newf("slack egress: invalid API response JSON").Wrap(err)
	}
	if !apiResp.OK {
		reason := firstNonEmpty(apiResp.Error, "unknown_error")
		return errfmt.Errorf("slack egress: API rejected message (%s)", reason)
	}
	return nil
}

// TelegramEgressConfig configures outbound Telegram Bot API delivery via sendMessage.
// BotToken must be loaded from environment variables at runtime, never hardcoded.
type TelegramEgressConfig struct {
	// BotToken is the Telegram Bot API token issued by @BotFather.
	BotToken string
	// DefaultChatID is the fallback chat_id when chatID is empty.
	DefaultChatID string
	// BaseURL overrides the Telegram Bot API base URL (defaults to https://api.telegram.org).
	BaseURL string
	// HTTPClient optionally overrides the HTTP client (defaults to a bounded timeout client).
	HTTPClient *http.Client
}

// TelegramEgressSender delivers outbound replies to Telegram via Bot API sendMessage.
type TelegramEgressSender struct {
	cfg TelegramEgressConfig
}

// NewTelegramEgressSender constructs a Telegram outbound egress adapter.
func NewTelegramEgressSender(cfg TelegramEgressConfig) *TelegramEgressSender {
	return &TelegramEgressSender{cfg: cfg}
}

// Channel returns the Telegram bridge channel identifier.
func (t *TelegramEgressSender) Channel() Channel { return ChannelTelegram }

type telegramSendMessagePayload struct {
	ChatID           string `json:"chat_id"`
	Text             string `json:"text"`
	ReplyToMessageID int64  `json:"reply_to_message_id,omitempty"`
}

type telegramAPIResponse struct {
	OK          bool   `json:"ok"`
	ErrorCode   int    `json:"error_code,omitempty"`
	Description string `json:"description,omitempty"`
}

// Send dispatches an outbound text reply to a Telegram chat via Bot API sendMessage.
// replyToMessageID is optional; when non-empty it must be a positive base-10 integer.
func (t *TelegramEgressSender) Send(ctx context.Context, chatID, replyToMessageID, text string) error {
	if t == nil {
		return errfmt.Errorf("telegram egress: sender is nil")
	}
	botToken := strings.TrimSpace(t.cfg.BotToken)
	if botToken == "" {
		return errfmt.Errorf("telegram egress: bot token is required")
	}
	trimmedText := strings.TrimSpace(text)
	if trimmedText == "" {
		return errfmt.Errorf("telegram egress: message text is required")
	}
	target := firstNonEmpty(chatID, t.cfg.DefaultChatID)
	if target == "" {
		return errfmt.Errorf("telegram egress: chat_id is required")
	}
	replyID, err := parseOptionalTelegramReplyID(replyToMessageID)
	if err != nil {
		return err
	}

	baseURL := firstNonEmpty(t.cfg.BaseURL, defaultTelegramAPIBaseURL)
	endpoint := strings.TrimRight(baseURL, "/") + telegramBotPathPrefix + botToken + telegramSendMessageSuffix
	payload := telegramSendMessagePayload{
		ChatID:           target,
		Text:             trimmedText,
		ReplyToMessageID: replyID,
	}

	status, body, err := postJSONWithAuth(ctx, t.cfg.HTTPClient, endpoint, "", payload)
	if err != nil {
		return redactSecretError("telegram egress", err, botToken)
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return errfmt.Errorf("telegram egress failed with HTTP %d", status)
	}
	return verifyTelegramAPIResponse(body)
}

func parseOptionalTelegramReplyID(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return 0, errfmt.Errorf("telegram egress: invalid reply_to_message_id %q", trimmed)
	}
	return id, nil
}

func verifyTelegramAPIResponse(body []byte) error {
	var apiResp telegramAPIResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return errfmt.Newf("telegram egress: invalid API response JSON").Wrap(err)
	}
	if !apiResp.OK {
		desc := firstNonEmpty(apiResp.Description, "unknown_error")
		return errfmt.Errorf("telegram egress: API rejected message (%s)", desc)
	}
	return nil
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

func redactSecretError(prefix string, err error, secret string) error {
	if err == nil {
		return nil
	}
	sanitized := strings.ReplaceAll(err.Error(), secret, redactedSecretToken)
	return newRedactedError(prefix, sanitized, err)
}

func postJSONWithAuth(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	bearerToken string,
	payload any,
) (int, []byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, errfmt.Newf("chatops egress marshal payload").Wrap(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, nil, errfmt.Newf("chatops egress build request").Wrap(err)
	}
	req.Header.Set(headerContentType, contentTypeJSONUTF8)
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		req.Header.Set(headerAuthorization, bearerAuthPrefix+tok)
	}

	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultChatOpsHTTPTimeout}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, errfmt.Newf("chatops egress http post").Wrap(err)
	}
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxChatOpsResponseBytes))
	closeErr := drainAndCloseBody(resp.Body)
	if readErr != nil {
		return resp.StatusCode, nil, errfmt.Newf("chatops egress read response").Wrap(readErr)
	}
	if closeErr != nil {
		return resp.StatusCode, respBody, errfmt.Newf("chatops egress close response").Wrap(closeErr)
	}
	return resp.StatusCode, respBody, nil
}

func drainAndCloseBody(body io.ReadCloser) error {
	if body == nil {
		return nil
	}
	_, copyErr := io.Copy(io.Discard, io.LimitReader(body, maxChatOpsResponseBytes))
	closeErr := body.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func newRedactedError(prefix, sanitized string, err error) error {
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		cause = urlErr.Err
	}
	return &redactedError{
		msg:   prefix + ": " + sanitized,
		cause: cause,
	}
}
