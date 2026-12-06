package events

import (
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestRouter_ConcurrentPublishAndSubscribeWithCascade(t *testing.T) {
	t.Parallel()

	router := NewRouter()
	router.SubscribeWithCascade(nil, router) // nil inspector is a safe no-op

	const workers = 4
	const iterations = 50
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("events_router_sub_test", "concurrent cascade subscription test").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				pi := NewPolicyInspector(PolicyInspectorConfig{
					Kind:               "goal",
					DisallowedStatuses: []string{"suspended"},
				})
				router.SubscribeWithCascade(pi, router)
			}
		})

		wg.Add(1)
		goroutinelabels.NewGoroutine("events_router_pub_test", "concurrent router publish test").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				router.Publish(Shape{
					Type:     EventTypeObjectMutated,
					TargetID: "GOAL-1",
					Kind:     "goal",
					Status:   "active",
				})
			}
		})
	}

	wg.Wait()
}

func TestRouter_UnsubscribeDeletesEmptyInspectorEntry(t *testing.T) {
	t.Parallel()

	router := NewRouter()
	insp := NewBitmaskInspector(EventTypeObjectMutated)
	ch1 := make(chan Shape, 1)
	ch2 := make(chan Shape, 1)

	router.Subscribe(insp, ch1)
	router.Subscribe(insp, ch2)

	router.Unsubscribe(insp, ch1)
	router.mu.RLock()
	if got := len(router.subscribers[insp]); got != 1 {
		router.mu.RUnlock()
		t.Fatalf("expected 1 remaining subscriber, got %d", got)
	}
	router.mu.RUnlock()

	router.Unsubscribe(insp, ch2)
	router.mu.RLock()
	if _, exists := router.subscribers[insp]; exists {
		router.mu.RUnlock()
		t.Fatal("expected empty inspector entry to be deleted from subscribers map")
	}
	router.mu.RUnlock()
}
