package infrastructure

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestBufferedSpine_ConcurrentPublishAndDoubleClose(t *testing.T) {
	t.Parallel()

	inner := &extraSpine{}
	spine := NewBufferedSpine(inner, 8)

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("buffered_spine_pub_race", "concurrent publish vs close test").
			StartSimple(func() {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					_ = spine.Publish(ctx, Event{ObjectID: "OBJ-RACE", Kind: "test", Op: "create"})
				}
			})
	}

	if err := spine.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := spine.Close(); err != nil {
		t.Fatalf("second Close must be idempotent, got: %v", err)
	}
	wg.Wait()

	if err := spine.Publish(ctx, Event{ObjectID: "OBJ-AFTER"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after Close, got: %v", err)
	}
}

func TestBufferedSpine_NegativeBufferAndNilGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	spine := NewBufferedSpine(nil, -5)
	if err := spine.Publish(ctx, Event{ObjectID: "OBJ-NEG"}); err != nil {
		t.Fatalf("Publish on nil-inner spine failed: %v", err)
	}
	if err := spine.Subscribe(ctx, "k", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on nil-inner Subscribe, got: %v", err)
	}
	if err := spine.Replay(ctx, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on nil-inner Replay, got: %v", err)
	}
	if err := spine.Close(); err != nil {
		t.Fatalf("Close on nil-inner spine failed: %v", err)
	}

	var nilSpine *BufferedSpine
	if err := nilSpine.Publish(ctx, Event{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on nil Publish, got: %v", err)
	}
	if err := nilSpine.Close(); err != nil {
		t.Fatalf("expected nil error on nil Close, got: %v", err)
	}
}
