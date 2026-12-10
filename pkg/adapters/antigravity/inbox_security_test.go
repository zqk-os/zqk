package antigravity

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInboxAdapter_Deliver_SecurityAndGuards(t *testing.T) {
	tmp := t.TempDir()
	transcript := filepath.Join(tmp, "conv-123", ".system_generated", "logs", "transcript.jsonl")
	adapter := &InboxAdapter{TranscriptPath: transcript}

	t.Run("nil receiver fails closed", func(t *testing.T) {
		var nilAdapter *InboxAdapter
		if err := nilAdapter.Deliver(context.Background(), "hi", "msg-1", nil); err == nil {
			t.Fatal("expected error for nil InboxAdapter")
		}
	})

	t.Run("cancelled context fails closed", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := adapter.Deliver(ctx, "hi", "msg-1", nil); err == nil {
			t.Fatal("expected error for cancelled context")
		}
	})

	t.Run("traversal and invalid msgID rejected", func(t *testing.T) {
		badIDs := []string{"", "   ", ".", "..", "../escape", "sub/dir", `sub\dir`}
		for _, id := range badIDs {
			if err := adapter.Deliver(context.Background(), "hi", id, nil); err == nil {
				t.Fatalf("expected error for invalid msgID %q", id)
			}
		}
	})

	t.Run("ConversationID trims whitespace", func(t *testing.T) {
		if got := ConversationID("   "); got != "" {
			t.Fatalf("expected empty ConversationID for whitespace, got %q", got)
		}
		if got := ConversationID("  /tmp/conv-abc  "); got != "conv-abc" {
			t.Fatalf("expected conv-abc, got %q", got)
		}
	})
}
