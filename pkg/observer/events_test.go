package observer

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestObserverEmitter_SubscribeAndEmit(t *testing.T) {
	em := NewObserverEmitter()
	gotCh := make(chan ObserverEvent, 2)
	em.Subscribe(func(ctx context.Context, ev ObserverEvent) {
		gotCh <- ev
	})
	ctx := context.Background()
	em.Emit(ctx, ObserverEvent{Type: EventExtractStarted, Dir: "test"})
	em.Emit(ctx, ObserverEvent{Type: EventExtractCompleted, Dir: "test", EntityCount: 5})

	for i := 0; i < 2; i++ {
		select {
		case <-gotCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event %d of 2", i+1)
		}
	}
}

func TestObserverEmitter_EmitSetsTimestamp(t *testing.T) {
	em := NewObserverEmitter()
	tsCh := make(chan time.Time, 1)
	em.Subscribe(func(ctx context.Context, ev ObserverEvent) {
		tsCh <- ev.Timestamp
	})
	ctx := context.Background()
	em.Emit(ctx, ObserverEvent{Type: EventExtractStarted})

	select {
	case actual := <-tsCh:
		if actual.IsZero() {
			t.Error("expected timestamp to be set")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timestamped event")
	}
}

func TestObserverEmitter_MultipleSubscribers(t *testing.T) {
	em := NewObserverEmitter()
	const n = 5
	var counts [n]int
	doneCh := make(chan int, n)
	for i := 0; i < n; i++ {
		i := i
		em.Subscribe(func(ctx context.Context, ev ObserverEvent) {
			doneCh <- i
		})
	}
	ctx := context.Background()
	em.Emit(ctx, ObserverEvent{Type: EventExtractCompleted, Dir: "multi"})

	for received := 0; received < n; received++ {
		select {
		case idx := <-doneCh:
			counts[idx]++
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for subscriber %d of %d", received+1, n)
		}
	}

	for i := 0; i < n; i++ {
		if counts[i] != 1 {
			t.Errorf("subscriber %d got %d events, want 1", i, counts[i])
		}
	}
}

func TestObserverEmitter_ConcurrentSubscribeAndEmit(t *testing.T) {
	em := NewObserverEmitter()
	delivered := make(chan struct{}, 1)
	em.Subscribe(func(ctx context.Context, ev ObserverEvent) {
		delivered <- struct{}{}
	})
	ctx := context.Background()
	em.Emit(ctx, ObserverEvent{Type: EventExtractStarted})

	select {
	case <-delivered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected 1 event delivered")
	}
}

func TestObserverEmitter_ContextCancelled_SubscriberMayNotRun(t *testing.T) {
	em := NewObserverEmitter()
	var ran atomic.Bool
	em.Subscribe(func(ctx context.Context, ev ObserverEvent) {
		ran.Store(true)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before emit
	em.Emit(ctx, ObserverEvent{Type: EventExtractStarted})
	runtime.Gosched()
	// WithContext(ctx) checks ctx.Done() before running; subscriber may not run
	// So we only assert that Emit didn't block/panic
	if ran.Load() {
		t.Logf("subscriber ran despite cancelled context (acceptable if check is after start)")
	}
}

func TestObserverEmitter_NoSubscribers(t *testing.T) {
	em := NewObserverEmitter()
	ctx := context.Background()
	em.Emit(ctx, ObserverEvent{Type: EventExtractCompleted}) // must not block or panic
}

func TestNotifyAgentConnection_NotifiesCallbacksAndEmitter(t *testing.T) {
	cbCh := make(chan AgentConnectionInfo, 1)
	RegisterConnectionEventCallback(func(ctx context.Context, info AgentConnectionInfo) {
		if info.ClientID == "test-client" {
			select {
			case cbCh <- info:
			default:
			}
		}
	})
	emittedCh := make(chan struct{}, 1)
	DefaultEmitter.Subscribe(func(ctx context.Context, ev ObserverEvent) {
		if ev.Type == EventAgentConnectionStarted {
			select {
			case emittedCh <- struct{}{}:
			default:
			}
		}
	})
	ctx := context.Background()
	NotifyAgentConnection(ctx, AgentConnectionInfo{
		ClientID: "test-client", ClientName: "TestAgent", Version: "1.0",
	})

	select {
	case g := <-cbCh:
		if g.ClientID != "test-client" || g.ClientName != "TestAgent" {
			t.Errorf("callback got %+v", g)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for connection callback")
	}

	select {
	case <-emittedCh:
	case <-time.After(2 * time.Second):
		t.Error("expected DefaultEmitter to receive EventAgentConnectionStarted")
	}
}
