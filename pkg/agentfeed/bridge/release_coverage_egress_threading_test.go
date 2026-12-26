package bridge

import (
	"strings"
	"testing"
)

func TestReleaseCoverageAttachReplyThreadContext(t *testing.T) {
	store, err := NewBoundedThreadStore(ThreadStoreConfig{})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}

	if AttachReplyThreadContext(nil, &EgressMessage{Channel: ChannelSlack}, "feed-1") {
		t.Fatal("nil store should not attach thread context")
	}
	if AttachReplyThreadContext(store, nil, "feed-1") {
		t.Fatal("nil message should not attach thread context")
	}
	if AttachReplyThreadContext(store, &EgressMessage{}, "feed-1") {
		t.Fatal("blank channel should not attach thread context")
	}
	if AttachReplyThreadContext(store, &EgressMessage{Channel: ChannelSlack}, "missing-thread") {
		t.Fatal("unknown feed thread should not attach thread context")
	}

	channels := []Channel{ChannelSlack, ChannelDiscord, ChannelTeams, ChannelSMS, ChannelTelegram, ChannelWebChat}
	for _, ch := range channels {
		rec, _, err := store.ResolveOrCreate(string(ch), "ext-"+string(ch), "chan-"+string(ch), "sender", map[string]string{
			MetaKeyDiscordMessageReference: "discord-ref",
			MetaKeyTeamsReplyToID:          "teams-ref",
			MetaKeyReplyToMessageID:        "telegram-ref",
		})
		if err != nil {
			t.Fatalf("ResolveOrCreate(%s): %v", ch, err)
		}
		msg := &EgressMessage{Channel: ch, Body: "hello"}
		if !AttachReplyThreadContext(store, msg, rec.FeedThreadID) {
			t.Fatalf("%s: expected thread context to attach for %s", ch, rec.FeedThreadID)
		}
		if msg.ThreadID != rec.ExternalThreadID {
			t.Errorf("%s: ThreadID = %q, want %q", ch, msg.ThreadID, rec.ExternalThreadID)
		}
		if msg.Metadata[MetaKeyFeedThreadID] != rec.FeedThreadID {
			t.Errorf("%s: feed thread metadata = %q, want %q", ch, msg.Metadata[MetaKeyFeedThreadID], rec.FeedThreadID)
		}
		switch ch {
		case ChannelSlack:
			if msg.Metadata[MetaKeyThreadTS] != rec.ExternalThreadID {
				t.Errorf("slack thread_ts = %q", msg.Metadata[MetaKeyThreadTS])
			}
		case ChannelDiscord:
			if msg.Metadata[MetaKeyDiscordThreadID] != rec.ExternalThreadID {
				t.Errorf("discord thread id = %q", msg.Metadata[MetaKeyDiscordThreadID])
			}
			if msg.Metadata[MetaKeyDiscordMessageReference] != "discord-ref" {
				t.Errorf("discord message reference = %q", msg.Metadata[MetaKeyDiscordMessageReference])
			}
		case ChannelTeams:
			if msg.Metadata[MetaKeyTeamsReplyToID] != "teams-ref" {
				t.Errorf("teams reply id = %q", msg.Metadata[MetaKeyTeamsReplyToID])
			}
		case ChannelSMS:
			token := FormatSMSCorrelationToken(rec.FeedThreadID)
			if token == "" {
				t.Fatal("expected SMS correlation token")
			}
			if !strings.HasPrefix(msg.Body, token+" ") {
				t.Errorf("sms body = %q, want prefix %q", msg.Body, token)
			}
			before := msg.Body
			if !AttachReplyThreadContext(store, msg, rec.FeedThreadID) {
				t.Fatal("second SMS attachment failed")
			}
			if msg.Body != before {
				t.Errorf("SMS token duplicated: %q", msg.Body)
			}
		case ChannelTelegram:
			if msg.Metadata[MetaKeyReplyToMessageID] != "telegram-ref" {
				t.Errorf("telegram reply id = %q", msg.Metadata[MetaKeyReplyToMessageID])
			}
		case ChannelWebChat:
			if msg.Metadata[MetaKeyThreadID] != rec.ExternalThreadID {
				t.Errorf("webchat thread id = %q", msg.Metadata[MetaKeyThreadID])
			}
		}

		other := &EgressMessage{Channel: ChannelSlack}
		if ch != ChannelSlack && AttachReplyThreadContext(store, other, rec.FeedThreadID) {
			t.Errorf("feed thread for %s attached to a slack message", ch)
		}
	}

	rec, _, err := store.ResolveOrCreate(string(ChannelSMS), "sms-summary", "chan-sms", "sender", nil)
	if err != nil {
		t.Fatalf("ResolveOrCreate summary thread: %v", err)
	}
	summary := &EgressMessage{Channel: ChannelSMS, Summary: "summary text"}
	if !AttachReplyThreadContext(store, summary, rec.FeedThreadID) {
		t.Fatal("SMS summary attachment failed")
	}
	token := FormatSMSCorrelationToken(rec.FeedThreadID)
	if !strings.HasPrefix(summary.Summary, token+" ") {
		t.Errorf("SMS summary = %q, want token prefix", summary.Summary)
	}
	empty := &EgressMessage{Channel: ChannelSMS}
	applySMSReplyCorrelationToken(empty, "")
	if len(empty.Metadata) != 0 {
		t.Errorf("empty feed thread added SMS metadata: %+v", empty.Metadata)
	}
}
