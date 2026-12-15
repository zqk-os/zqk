package httpapi

import (
	"errors"
	"maps"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
)

const (
	errMsgThreadControlChar = "invalid bridge thread identifier: prohibited control character"
	errMsgThreadOversized   = "invalid bridge thread identifier: exceeds maximum length"
	errMsgThreadBlank       = "invalid bridge thread identifier: blank identifier"
	errMsgThreadRejected    = "invalid bridge thread identifier"
)

// AttachReplyThreadContext delegates to bridge.AttachReplyThreadContext to resolve
// feedThreadID from store with strict cross-channel isolation and populate outbound
// reply thread fields and channel-native metadata.
func AttachReplyThreadContext(store bridge.ThreadStore, msg *bridge.EgressMessage, feedThreadID string) bool {
	return bridge.AttachReplyThreadContext(store, msg, feedThreadID)
}

func resolveBridgeIngressThread(
	store bridge.ThreadStore,
	msg bridge.IngressMessage,
) (bridge.ThreadRecord, bool, bool, error) {
	if store == nil {
		return bridge.ThreadRecord{}, false, false, nil
	}

	replyMeta := buildIngressReplyMetadata(msg)
	chName := string(msg.Channel)

	if msg.Channel == bridge.ChannelSMS {
		if tok, hasTok := bridge.ParseSMSCorrelationToken(msg.Text); hasTok {
			if existing, found, lookupErr := store.LookupByFeedThread(tok, chName); lookupErr == nil && found {
				rec, created, err := store.ResolveOrCreate(chName, existing.ExternalThreadID, msg.ExternalID, msg.FromUser, replyMeta)
				if err != nil {
					return bridge.ThreadRecord{}, false, false, err
				}
				return rec, true, created, nil
			}
			rec, created, err := store.ResolveOrCreate(chName, tok, msg.ExternalID, msg.FromUser, replyMeta)
			if err != nil {
				return bridge.ThreadRecord{}, false, false, err
			}
			return rec, true, created, nil
		}
	}

	if msg.ThreadID == "" {
		return bridge.ThreadRecord{}, false, false, nil
	}

	rec, created, err := store.ResolveOrCreate(chName, msg.ThreadID, msg.ExternalID, msg.FromUser, replyMeta)
	if err != nil {
		return bridge.ThreadRecord{}, false, false, err
	}
	return rec, true, created, nil
}

func buildIngressReplyMetadata(msg bridge.IngressMessage) map[string]string {
	meta := maps.Clone(msg.Metadata)
	if meta == nil {
		meta = make(map[string]string)
	}
	switch msg.Channel {
	case bridge.ChannelSlack:
		if msg.ThreadID != "" {
			meta[bridge.MetaKeyThreadTS] = msg.ThreadID
		}
	case bridge.ChannelTeams:
		if _, exists := meta[bridge.MetaKeyTeamsReplyToID]; !exists && msg.ThreadID != "" {
			meta[bridge.MetaKeyTeamsReplyToID] = msg.ThreadID
		}
	case bridge.ChannelWebChat:
		if msg.ThreadID != "" {
			meta[bridge.MetaKeyThreadID] = msg.ThreadID
		}
	}
	return meta
}

func buildIngressFeedMetadata(rec bridge.ThreadRecord, created bool) map[string]any {
	meta := map[string]any{
		agentfeed.JSONFieldFeedThreadID:  rec.FeedThreadID,
		agentfeed.JSONFieldThreadCreated: created,
		fieldKeyChannel:                  rec.Channel,
		fieldKeyThreadID:                 rec.ExternalThreadID,
	}
	for k, v := range rec.ReplyMetadata {
		if _, reserved := meta[k]; !reserved {
			meta[k] = v
		}
	}
	return meta
}

func classifyBridgeThreadError(err error) string {
	switch {
	case errors.Is(err, bridge.ErrControlCharIdentifier):
		return errMsgThreadControlChar
	case errors.Is(err, bridge.ErrOversizedThreadIdentifier):
		return errMsgThreadOversized
	case errors.Is(err, bridge.ErrBlankThreadIdentifier):
		return errMsgThreadBlank
	default:
		return errMsgThreadRejected
	}
}
