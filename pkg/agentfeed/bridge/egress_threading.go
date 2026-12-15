package bridge

import "strings"

const smsTokenSpaceSep = " "

// AttachReplyThreadContext resolves feedThreadID from store while enforcing strict
// cross-channel isolation against msg.Channel, and populates msg.ThreadID plus
// channel-native reply metadata (Slack thread_ts, Discord message_reference/thread_id,
// Teams replyToId, SMS [#t:<id>] token prefix, WebChat thread_id, Telegram reply_to_message_id).
// Returns false without mutating msg if store/msg is nil, channel is blank, or lookup fails.
func AttachReplyThreadContext(store ThreadStore, msg *EgressMessage, feedThreadID string) bool {
	if store == nil || msg == nil {
		return false
	}
	ch := normalizeChannel(msg.Channel)
	if ch == "" {
		return false
	}
	rec, ok, err := store.LookupByFeedThread(feedThreadID, string(ch))
	if err != nil || !ok {
		return false
	}

	msg.ThreadID = rec.ExternalThreadID
	if msg.Metadata == nil {
		msg.Metadata = make(map[string]string)
	}
	msg.Metadata[MetaKeyFeedThreadID] = rec.FeedThreadID
	msg.Metadata[MetaKeyThreadID] = rec.ExternalThreadID

	switch ch {
	case ChannelSlack:
		msg.Metadata[MetaKeyThreadTS] = rec.ExternalThreadID
	case ChannelDiscord:
		msg.Metadata[MetaKeyDiscordThreadID] = rec.ExternalThreadID
		if refID := firstNonEmpty(rec.ReplyMetadata[MetaKeyDiscordMessageReference], rec.ExternalChannelID, rec.ExternalThreadID); refID != "" {
			msg.Metadata[MetaKeyDiscordMessageReference] = refID
		}
	case ChannelTeams:
		if replyTo := firstNonEmpty(rec.ReplyMetadata[MetaKeyTeamsReplyToID], rec.ExternalChannelID, rec.ExternalThreadID); replyTo != "" {
			msg.Metadata[MetaKeyTeamsReplyToID] = replyTo
		}
	case ChannelSMS:
		applySMSReplyCorrelationToken(msg, rec.FeedThreadID)
	case ChannelTelegram:
		if replyID := firstNonEmpty(rec.ReplyMetadata[MetaKeyReplyToMessageID], rec.ExternalChannelID, rec.ExternalThreadID); replyID != "" {
			msg.Metadata[MetaKeyReplyToMessageID] = replyID
		}
	case ChannelWebChat:
		msg.Metadata[MetaKeyThreadID] = rec.ExternalThreadID
	}

	return true
}

func applySMSReplyCorrelationToken(msg *EgressMessage, feedThreadID string) {
	tok := FormatSMSCorrelationToken(feedThreadID)
	if tok == "" {
		return
	}
	msg.Metadata[MetaKeySMSCorrelationToken] = tok

	if body := strings.TrimSpace(msg.Body); body != "" {
		if !strings.Contains(body, tok) {
			msg.Body = tok + smsTokenSpaceSep + body
		}
		return
	}
	if summary := strings.TrimSpace(msg.Summary); summary != "" {
		if !strings.Contains(summary, tok) {
			msg.Summary = tok + smsTokenSpaceSep + summary
		}
	}
}
