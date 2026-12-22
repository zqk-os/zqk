package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentfeed"
)

func TestPeerAckTimeoutAuditHandler_Execute(t *testing.T) {
	root := t.TempDir()

	// Register a peer ack await in the temporary project root
	_, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID:     "AFE-123",
		FromAgentID: "tester",
		Action:      "wake",
	})
	if err != nil {
		t.Fatalf("failed to register await: %v", err)
	}

	h := NewPeerAckTimeoutAuditHandler(root, nil)
	job := &ScheduledJob{}

	// Execute without enough time passing (should not expire)
	err = h.Execute(context.Background(), job)
	if err != nil {
		t.Fatalf("execute failed: %v", err)
	}

	open, err := agentfeed.ListOpenPeerAckAwaits(root, "tester")
	if err != nil {
		t.Fatalf("list open failed: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("expected 1 open await, got %d", len(open))
	}
}

func TestPeerAckTimeoutAuditHandler_ExpiresWithShortMaxAge(t *testing.T) {
	root := t.TempDir()
	_, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID:     "AFE-expire",
		FromAgentID: "tester",
		Action:      "wake",
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	h := NewPeerAckTimeoutAuditHandlerWithMaxAge(root, nil, time.Millisecond)
	require.Eventually(t, func() bool {
		if err := h.Execute(context.Background(), &ScheduledJob{}); err != nil {
			return false
		}
		open, err := agentfeed.ListOpenPeerAckAwaits(root, "tester")
		return err == nil && len(open) == 0
	}, 2*time.Second, 5*time.Millisecond, "expected peer ack await to expire")
}

func TestPeerAckTimeoutAuditHandler_BatchesWakeByCaller(t *testing.T) {
	root := t.TempDir()
	for _, eid := range []string{"AFE-a", "AFE-b", "AFE-c"} {
		if _, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
			EventID:     eid,
			FromAgentID: "cursor-composer",
			ToAgentID:   "peer-agent-1",
			Action:      "wake",
			WakeMessage: agentfeed.PeerAckPasteStub(eid),
		}); err != nil {
			t.Fatalf("register %s: %v", eid, err)
		}
	}
	h := NewPeerAckTimeoutAuditHandlerWithMaxAge(root, nil, time.Millisecond)
	require.Eventually(t, func() bool {
		if err := h.Execute(context.Background(), &ScheduledJob{}); err != nil {
			return false
		}
		open, err := agentfeed.ListOpenPeerAckAwaits(root, "cursor-composer")
		return err == nil && len(open) == 0
	}, 2*time.Second, 5*time.Millisecond, "expected all peer ack awaits to expire")
}
