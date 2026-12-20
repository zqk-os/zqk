package agentfeed

import (
	"errors"
	"strings"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ErrPeerAckSeatMismatch is returned when --agent-id does not match the
// parent event's to_agent_id (cross-seat impersonation).
var ErrPeerAckSeatMismatch = errors.New("peer_ack agent_id does not match parent to_agent_id (seat impersonation denied)")

// ErrReservedAgentIdentity is returned when a caller attempts to spoof a reserved
// kernel or operator identity via --agent-id or HTTP agent_id (#1965).
var ErrReservedAgentIdentity = errors.New("reserved agent_id cannot be supplied by caller")

// ErrPeerAckParentNotFound is returned when peer_ack references a nonexistent event_id (#1965).
var ErrPeerAckParentNotFound = errors.New("peer_ack parent event not found")

// ValidateCallerAgentID rejects reserved kernel/operator identities and unsafe control/path characters.
func ValidateCallerAgentID(agentID string) error {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsAny(trimmed, "\r\n") || strings.Contains(trimmed, "..") || strings.Contains(trimmed, "/") || strings.Contains(trimmed, `\`) {
		return errfmt.Errorf("invalid agent_id %q: newlines and path separators are prohibited", trimmed)
	}
	lower := strings.ToLower(trimmed)
	if lower == FeedKernelAgentID || lower == "operator" {
		return errfmt.Newf("agent_id %q is reserved and cannot be spoofed by callers", trimmed).Wrap(ErrReservedAgentIdentity)
	}
	return nil
}

// ValidateFeedEventID rejects malformed event IDs containing path traversal, separators, or whitespace/newlines.
func ValidateFeedEventID(eventID string) error {
	trimmed := strings.TrimSpace(eventID)
	if trimmed == "" {
		return errfmt.Errorf("event_id is required")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") || strings.Contains(trimmed, "..") || strings.Contains(trimmed, "/") || strings.Contains(trimmed, `\`) {
		return errfmt.Errorf("invalid event_id %q: whitespace, newlines, and path traversal sequences are prohibited", trimmed)
	}
	return nil
}

// ValidateExpectedFeedID verifies that the configured agent_chat_channel feed_id matches wantFeedID
// before any event is appended (#1965). Empty wantFeedID is a no-op.
func ValidateExpectedFeedID(projectRoot, wantFeedID string) error {
	want := strings.TrimSpace(wantFeedID)
	if want == "" {
		return nil
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return errfmt.Newf("read agent chat channel config for --feed-id validation").Wrap(err)
	}
	got := strings.TrimSpace(cfg.FeedID)
	if got != want {
		return errfmt.Errorf("lite feed_id %q does not match --feed-id %q (rematerialize agent_chat_channel)", got, want)
	}
	return nil
}

// HasExistingPeerAck reports whether ackingAgentID has already recorded a peer_ack for inReplyTo.
// Returns the existing peer_ack event_id when found so repeated acks are idempotent (#1965).
func HasExistingPeerAck(projectRoot, ackingAgentID, inReplyTo string) (string, bool, error) {
	acking := strings.TrimSpace(ackingAgentID)
	parentID := strings.TrimSpace(inReplyTo)
	if acking == "" || parentID == "" {
		return "", false, nil
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return "", false, errfmt.Errorf("read agent chat channel config: %w", err)
	}
	path := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	events, err := readJSONLEvents(path)
	if err != nil {
		logging.LogSwallowedError(err)
		return "", false, nil
	}
	for _, ev := range events {
		if eventTypeOf(ev) != FeedEventTypePeerAck {
			continue
		}
		if strings.TrimSpace(objects.StringField(ev, JSONFieldInReplyTo)) != parentID {
			continue
		}
		if strings.TrimSpace(objects.StringField(ev, JSONFieldAgentID)) == acking {
			return objects.StringField(ev, JSONFieldEventID), true, nil
		}
	}
	return "", false, nil
}

// AuthorizePeerAck fails closed when the parent event does not exist, uses an invalid ID,
// uses a reserved caller identity, or when the parent steer is directed (to_agent_id set)
// and ackingAgentID is not that seat (aliases denied).
// Undirected parents (no to_agent_id) remain ackable by any non-reserved seat.
func AuthorizePeerAck(projectRoot, ackingAgentID, inReplyTo string) error {
	acking := strings.TrimSpace(ackingAgentID)
	parentID := strings.TrimSpace(inReplyTo)
	if acking == "" {
		return errfmt.Errorf("agent_id is required for peer_ack")
	}
	if err := ValidateCallerAgentID(acking); err != nil {
		return err
	}
	if err := ValidateFeedEventID(parentID); err != nil {
		return errfmt.Newf("in_reply_to invalid for peer_ack").Wrap(err)
	}
	parent, ok, err := LookupFeedEvent(projectRoot, parentID)
	if err != nil {
		return err
	}
	if !ok {
		return errfmt.Newf("peer_ack denied: event %q not found in agent feed", parentID).Wrap(ErrPeerAckParentNotFound)
	}
	to := strings.TrimSpace(objects.StringField(parent, JSONFieldToAgentID))
	if to == "" {
		return nil
	}
	if to == acking {
		return nil
	}
	return errfmt.Newf(
		"peer_ack denied: parent %s is addressed to %q but ack stamped agent_id=%q — only the addressed seat may peer_ack (aliases denied)",
		parentID, to, acking,
	).Wrap(ErrPeerAckSeatMismatch)
}

// LookupFeedEvent returns the first JSONL row with matching event_id.
func LookupFeedEvent(projectRoot, eventID string) (map[string]any, bool, error) {
	eid := strings.TrimSpace(eventID)
	if eid == "" {
		return nil, false, nil
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return nil, false, errfmt.Errorf("read agent chat channel config: %w", err)
	}
	path := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	events, err := readJSONLEvents(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, ev := range events {
		if objects.StringField(ev, JSONFieldEventID) == eid {
			return ev, true, nil
		}
	}
	return nil, false, nil
}

// PeerAckSatisfiesParent reports whether a peer_ack from ackAgent clears a
// parent event for correspondence / await completion.
func PeerAckSatisfiesParent(parent map[string]any, ackAgentID string) bool {
	to := strings.TrimSpace(objects.StringField(parent, JSONFieldToAgentID))
	ack := strings.TrimSpace(ackAgentID)
	if ack == "" || ack == FeedKernelAgentID {
		return false
	}
	if to == "" {
		return true
	}
	return seatMatchesAgent(Seat{AgentID: to}, ack)
}
