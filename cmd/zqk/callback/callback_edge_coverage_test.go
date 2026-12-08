package callback

import (
	"testing"
)

func TestCallbackEdgeCoverage_FlowControlWireAndQueueErrors(t *testing.T) {
	t.Parallel()

	// QueueError.Error
	if got := ErrQueueFull.Error(); got != "queue is full" {
		t.Fatalf("expected 'queue is full', got %q", got)
	}

	// PooledBuffer.Bytes
	pb := &PooledBuffer{Buf: []byte("wire-frame")}
	if got := string(pb.Bytes()); got != "wire-frame" {
		t.Fatalf("expected 'wire-frame', got %q", got)
	}

	// FlowControlManager Limiter(), DRRQueue(), and DeficitRoundRobinQueue.Deficit()
	mgr, err := NewFlowControlManager(FlowControlConfig{
		Limiter: TokenBucketConfig{
			Capacity:   10,
			RefillRate: 100,
		},
		Queue: DeficitRoundRobinConfig{
			DefaultQuantum: 64,
		},
	})
	if err != nil {
		t.Fatalf("NewFlowControlManager: %v", err)
	}
	if mgr.Limiter() == nil || mgr.DRRQueue() == nil {
		t.Fatalf("expected non-nil Limiter and DRRQueue")
	}
	if d := mgr.DRRQueue().Deficit("missing-sub"); d != 0 {
		t.Fatalf("expected 0 deficit for missing subscriber, got %d", d)
	}
	_ = mgr.DRRQueue().RegisterSubscriber("sub-1", 64, 256, 10)
	if d := mgr.DRRQueue().Deficit("sub-1"); d != 0 {
		t.Fatalf("expected initial deficit 0 for sub-1, got %d", d)
	}
	_ = mgr.DRRQueue().Close()

	// NodeMetadata.Clone deep-copies Metadata map.
	m := NodeMetadata{
		ID:       "node-1",
		Addr:     "127.0.0.1:9000",
		Metadata: map[string]string{"role": "worker"},
	}
	cloned := m.Clone()
	if cloned.ID != "node-1" || cloned.Metadata["role"] != "worker" {
		t.Fatalf("unexpected cloned NodeMetadata: %+v", cloned)
	}
	cloned.Metadata["role"] = "mutated"
	if m.Metadata["role"] != "worker" {
		t.Fatalf("expected deep-copied Metadata map in Clone")
	}
}
