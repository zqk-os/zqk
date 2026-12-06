package agentfeed

import (
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
)

func TestValidateCallerAgentID_RejectsReservedAndUnsafeIDs_Issue1965(t *testing.T) {
	t.Parallel()
	for _, reserved := range []string{"kernel", "KERNEL", "operator", "Operator"} {
		err := ValidateCallerAgentID(reserved)
		if !errors.Is(err, ErrReservedAgentIdentity) {
			t.Fatalf("ValidateCallerAgentID(%q) = %v, want ErrReservedAgentIdentity", reserved, err)
		}
	}
	for _, unsafe := range []string{"../evil", "seat/a", `seat\b`, "seat\ninjected"} {
		if err := ValidateCallerAgentID(unsafe); err == nil {
			t.Fatalf("expected unsafe agent_id %q to be rejected", unsafe)
		}
	}
	for _, valid := range []string{"", "peer-agent-1", "claude-code", "worker-42"} {
		if err := ValidateCallerAgentID(valid); err != nil {
			t.Fatalf("expected valid agent_id %q to pass, got %v", valid, err)
		}
	}
}

func TestPeerAck_RejectsNonexistentAndMalformedIDsAndDeduplicates_Issue1965(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        "AGF-sec-1965",
	}); err != nil {
		t.Fatal(err)
	}

	// Nonexistent event ID must fail closed
	if _, err := AppendPeerAck(root, "seat-1", "PER-DEFAULT-AGENT", "AFE-DOESNOTEXIST", "ack"); !errors.Is(err, ErrPeerAckParentNotFound) {
		t.Fatalf("expected ErrPeerAckParentNotFound, got %v", err)
	}

	// Malformed IDs with traversal or newlines must fail closed
	for _, badID := range []string{"../escape", "AFE-1/bad", "AFE-1\nfake"} {
		if _, err := AppendPeerAck(root, "seat-1", "PER-DEFAULT-AGENT", badID, "ack"); err == nil {
			t.Fatalf("expected malformed in_reply_to %q to fail", badID)
		}
	}

	// Append a real parent event
	parent, err := AppendEvent(AppendEventInput{
		ProjectRoot: root,
		Message:     "real steering event",
		AgentID:     "coord",
		ToAgentID:   "seat-1",
		Sender:      FeedSenderHumanSteer,
		EventType:   FeedEventTypeSteering,
		SelfACK:     false,
	})
	if err != nil {
		t.Fatalf("AppendEvent failed: %v", err)
	}

	// First peer_ack succeeds
	ack1, err := AppendPeerAck(root, "seat-1", "PER-DEFAULT-AGENT", parent.EventID, "ack 1")
	if err != nil {
		t.Fatalf("first AppendPeerAck failed: %v", err)
	}

	// Second identical peer_ack is idempotent (returns existing EventID, appends no duplicate)
	ack2, err := AppendPeerAck(root, "seat-1", "PER-DEFAULT-AGENT", parent.EventID, "ack 2")
	if err != nil {
		t.Fatalf("second AppendPeerAck failed: %v", err)
	}
	if ack2.EventID != ack1.EventID {
		t.Fatalf("expected idempotent EventID %q, got %q", ack1.EventID, ack2.EventID)
	}

	events, err := readJSONLEvents(parent.EventPath)
	if err != nil {
		t.Fatalf("readJSONLEvents failed: %v", err)
	}
	peerAckCount := 0
	for _, ev := range events {
		if eventTypeOf(ev) == FeedEventTypePeerAck {
			peerAckCount++
		}
	}
	if peerAckCount != 1 {
		t.Fatalf("expected exactly 1 peer_ack row after duplicate ack, got %d", peerAckCount)
	}
}

func TestValidateExpectedFeedID_EnforcesEvenWhenConfiguredFeedIDEmpty_Issue1965(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        "",
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateExpectedFeedID(root, "nonexistent"); err == nil {
		t.Fatalf("expected --feed-id nonexistent to fail when configured feed_id is empty")
	}
	if err := ValidateExpectedFeedID(root, ""); err != nil {
		t.Fatalf("expected empty wantFeedID to be a no-op, got %v", err)
	}
}
