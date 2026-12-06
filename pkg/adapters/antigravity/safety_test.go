package antigravity

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInboxAdapter_BlocksMsgIDTraversalNilReceiverAndCancelledCtx(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "conv-123", ".system_generated", "logs", "transcript.jsonl")
	adapter := &InboxAdapter{TranscriptPath: transcript}

	for _, badID := range []string{"", "   ", ".", "..", "../escape", `a\..\b`, "foo..bar"} {
		if err := adapter.Deliver(context.Background(), "hello", badID, nil); err == nil {
			t.Fatalf("expected Deliver(%q) to fail closed", badID)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := adapter.Deliver(ctx, "hello", "msg-1", nil); err == nil {
		t.Fatal("expected error on cancelled context")
	}

	var nilAdapter *InboxAdapter
	if err := nilAdapter.Deliver(context.Background(), "hello", "msg-1", nil); err == nil {
		t.Fatal("expected error on nil InboxAdapter")
	}

	// Valid delivery with nil context must succeed cleanly.
	if err := adapter.Deliver(nil, "hello", "msg-ok", map[string]string{"k": "v"}); err != nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatalf("Deliver valid msg failed: %v", err)
	}
}
