package events

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type noopCascade struct{}

func (noopCascade) Publish(Shape) {}

func TestRouter_ConcurrentCascadePublishAndUnsubscribeCleanup(t *testing.T) {
	t.Parallel()

	var nilRouter *Router
	nilRouter.Subscribe(NewBitmaskInspector(EventTypeObjectMutated), make(chan Shape, 1))
	nilRouter.Publish(Shape{})
	nilRouter.Unsubscribe(NewBitmaskInspector(EventTypeObjectMutated), make(chan Shape, 1))
	nilRouter.SubscribeWithCascade(nil, nil)

	var nilBitmask *BitmaskInspector
	if nilBitmask.Inspect(Shape{Type: EventTypeObjectMutated}) {
		t.Fatal("expected false on nil BitmaskInspector")
	}
	var nilPolicy *PolicyInspector
	if nilPolicy.Inspect(Shape{}) {
		t.Fatal("expected false on nil PolicyInspector")
	}

	r := NewRouter()
	insp := NewBitmaskInspector(EventTypeObjectMutated)
	ch := make(chan Shape, 1)
	r.Subscribe(insp, ch)
	r.Unsubscribe(insp, ch)
	if len(r.subscribers) != 0 {
		t.Fatalf("expected empty subscribers map after unsubscribing last channel, got %d", len(r.subscribers))
	}

	// Concurrent SubscribeWithCascade and Publish must be race-free.
	pi := NewPolicyInspector(PolicyInspectorConfig{Kind: "goal", DisallowedStatuses: []string{"blocked"}})
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "concurrent router cascade").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				r.SubscribeWithCascade(pi, noopCascade{})
				r.Publish(Shape{Type: EventTypeObjectMutated, Kind: "goal", Status: "blocked"})
			}
		})
	}
	wg.Wait()
}

func TestTopicBus_BoundedHistoryCapacityAndNilGuards(t *testing.T) {
	t.Parallel()

	var nilBus *TopicBus
	nilBus.Subscribe("t", nil)()
	nilBus.SubscribeAll(nil)()
	if err := nilBus.Publish(context.Background(), "t", "x"); err != nil {
		t.Fatalf("unexpected error on nil TopicBus.Publish: %v", err)
	}
	if len(nilBus.History("")) != 0 {
		t.Fatal("expected empty history on nil TopicBus")
	}
	nilBus.ClearHistory()

	bus := NewTopicBus(4)
	// Nil handler must be ignored safely without panicking on Publish.
	bus.Subscribe("t", nil)()
	unsub := bus.Subscribe("t", func(context.Context, string, any) error { return nil })
	unsub()
	if len(bus.handlers) != 0 {
		t.Fatalf("expected empty topic entry to be pruned from handlers map, got %d", len(bus.handlers))
	}

	for i := 0; i < 100; i++ {
		if err := bus.Publish(context.Background(), "t", i); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	hist := bus.History("t")
	if len(hist) != 4 || hist[0].Payload != 96 || hist[3].Payload != 99 {
		t.Fatalf("expected last 4 records [96..99], got %+v", hist)
	}
	if cap(bus.history) > 16 {
		t.Fatalf("expected bounded history backing array, got cap=%d", cap(bus.history))
	}
}
