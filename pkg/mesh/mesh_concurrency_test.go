package mesh

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestAsyncDispatchQueue_DequeueBatchUnblocksOnMidWaitCancel(t *testing.T) {
	t.Parallel()

	q := NewAsyncDispatchQueue(8)
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("mesh.test", "dequeue wait cancel").StartSimple(func() {
		_, err := q.DequeueBatch(ctx, 4)
		errCh <- err
	})

	// Wait deterministically for consumer to enter sync.Cond.Wait, then cancel context.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for q.waiters.Load() < 1 {
		select {
		case <-tick.C:
		case <-deadline.C:
			cancel()
			t.Fatal("timed out waiting for DequeueBatch to enter wait state")
		}
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DequeueBatch deadlocked after mid-wait context cancellation")
	}
}

func TestAsyncDispatchQueue_ClearsDequeuedBackingSlots(t *testing.T) {
	t.Parallel()

	q := NewAsyncDispatchQueue(8)
	for i := 0; i < 4; i++ {
		if err := q.Enqueue(context.Background(), AsyncMessage{
			ID:       "m",
			Priority: PriorityHigh,
			Payload:  []byte("secret-payload"),
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}

	batch, err := q.DequeueBatch(context.Background(), 2)
	if err != nil || len(batch) != 2 {
		t.Fatalf("DequeueBatch got len=%d err=%v", len(batch), err)
	}

	// Verify shifted tail slots in backing array were zeroed to release Payload references.
	q.mu.Lock()
	fullBacking := q.highQueue[:cap(q.highQueue)]
	tail := fullBacking[len(q.highQueue):]
	q.mu.Unlock()
	for idx, slot := range tail {
		if slot.Payload != nil || slot.ID != "" {
			t.Fatalf("backing slot %d retained dequeued message: %+v", idx, slot)
		}
	}
}

func TestGossipSyncer_ConcurrentSubscribeBroadcastAndIdempotentStop(t *testing.T) {
	t.Parallel()

	s, err := NewGossipSyncer("127.0.0.1:0", nil, nil)
	if err != nil {
		t.Fatalf("NewGossipSyncer: %v", err)
	}
	// Nil handler must be ignored safely.
	s.Subscribe(nil)

	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("mesh.test", "concurrent subscribe").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			s.Subscribe(func(SyncEvent) {})
		}
	})
	goroutinelabels.NewGoroutine("mesh.test", "concurrent broadcast").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_ = s.Broadcast(context.Background(), SyncEvent{NodeID: "n1", Kind: "k", ItemID: "i"})
		}
	})

	wg.Wait()
	if err := s.Stop(); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := s.Stop(); err != nil {
		t.Fatalf("second Stop should be idempotent, got %v", err)
	}
}
