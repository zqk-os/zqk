package bridge

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Metadata keys used by outbound EgressAdapter implementations for thread/reply correlation.
const (
	MetaKeyThreadTS                = "thread_ts"
	MetaKeyThreadID                = "thread_id"
	MetaKeyFeedThreadID            = "feed_thread_id"
	MetaKeyReplyToMessageID        = "reply_to_message_id"
	MetaKeyDiscordMessageReference = "message_reference"
	MetaKeyTeamsReplyToID          = "replyToId"
	MetaKeySMSCorrelationToken     = "sms_correlation_token"
)

// Compile-time interface conformance checks for outbound EgressAdapter wrappers.
var (
	_ EgressAdapter = (*SMSEgressAdapter)(nil)
	_ EgressAdapter = (*SlackEgressAdapter)(nil)
	_ EgressAdapter = (*TelegramEgressAdapter)(nil)
)

// SMSEgressAdapter adapts an SMSSender (TwilioSMSSender or GenericSMSSender)
// to the unified EgressAdapter interface used by EgressRouter.
type SMSEgressAdapter struct {
	sender SMSSender
}

// NewSMSEgressAdapter wraps sender as an EgressAdapter for ChannelSMS.
func NewSMSEgressAdapter(sender SMSSender) *SMSEgressAdapter {
	return &SMSEgressAdapter{sender: sender}
}

// Channel returns ChannelSMS.
func (a *SMSEgressAdapter) Channel() Channel {
	if a != nil && a.sender != nil {
		return a.sender.Channel()
	}
	return ChannelSMS
}

// Send dispatches msg to the underlying SMSSender using Recipient/Target and Body/Summary.
func (a *SMSEgressAdapter) Send(ctx context.Context, msg EgressMessage) error {
	if a == nil || a.sender == nil {
		return errfmt.Errorf("sms egress adapter: sender is nil")
	}
	to := firstNonEmpty(msg.Recipient, msg.Target)
	body := firstNonEmpty(msg.Body, msg.Summary)
	return a.sender.Send(ctx, to, body)
}

// SlackEgressAdapter adapts SlackEgressSender to the unified EgressAdapter interface.
type SlackEgressAdapter struct {
	sender *SlackEgressSender
}

// NewSlackEgressAdapter wraps sender as an EgressAdapter for ChannelSlack.
func NewSlackEgressAdapter(sender *SlackEgressSender) *SlackEgressAdapter {
	return &SlackEgressAdapter{sender: sender}
}

// Channel returns ChannelSlack.
func (a *SlackEgressAdapter) Channel() Channel { return ChannelSlack }

// Send dispatches msg to Slack via the underlying SlackEgressSender.
func (a *SlackEgressAdapter) Send(ctx context.Context, msg EgressMessage) error {
	if a == nil || a.sender == nil {
		return errfmt.Errorf("slack egress adapter: sender is nil")
	}
	target := firstNonEmpty(msg.Target, msg.Recipient)
	threadTS := firstNonEmpty(msg.Metadata[MetaKeyThreadTS], msg.Metadata[MetaKeyThreadID], msg.ThreadID)
	text := firstNonEmpty(msg.Body, msg.Summary)
	return a.sender.Send(ctx, target, threadTS, text)
}

// TelegramEgressAdapter adapts TelegramEgressSender to the unified EgressAdapter interface.
type TelegramEgressAdapter struct {
	sender *TelegramEgressSender
}

// NewTelegramEgressAdapter wraps sender as an EgressAdapter for ChannelTelegram.
func NewTelegramEgressAdapter(sender *TelegramEgressSender) *TelegramEgressAdapter {
	return &TelegramEgressAdapter{sender: sender}
}

// Channel returns ChannelTelegram.
func (a *TelegramEgressAdapter) Channel() Channel { return ChannelTelegram }

// Send dispatches msg to Telegram via the underlying TelegramEgressSender.
func (a *TelegramEgressAdapter) Send(ctx context.Context, msg EgressMessage) error {
	if a == nil || a.sender == nil {
		return errfmt.Errorf("telegram egress adapter: sender is nil")
	}
	chatID := firstNonEmpty(msg.Target, msg.Recipient)
	replyTo := firstNonEmpty(msg.Metadata[MetaKeyReplyToMessageID], msg.Metadata[MetaKeyThreadID], msg.ThreadID)
	text := firstNonEmpty(msg.Body, msg.Summary)
	return a.sender.Send(ctx, chatID, replyTo, text)
}
