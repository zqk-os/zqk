package events

import (
	"context"
	"errors"
	"testing"
)

func TestTopicBus_UnsubscribeRemovesHandlerDeterministically(t *testing.T) {
	bus := NewTopicBus(0)
	if bus.maxHistory != 500 {
		t.Fatalf("expected default maxHistory=500 for non-positive input, got %d", bus.maxHistory)
	}

	var topicA, topicB, allA, allB int
	unsubTopicA := bus.Subscribe("alpha", func(_ context.Context, _ string, _ any) error {
		topicA++
		return nil
	})
	t.Cleanup(bus.Subscribe("alpha", func(_ context.Context, _ string, _ any) error {
		topicB++
		return nil
	}))
	unsubAllA := bus.SubscribeAll(func(_ context.Context, _ string, _ any) error {
		allA++
		return nil
	})
	t.Cleanup(bus.SubscribeAll(func(_ context.Context, _ string, _ any) error {
		allB++
		return nil
	}))

	if err := bus.Publish(context.Background(), "alpha", "first"); err != nil {
		t.Fatalf("first publish failed: %v", err)
	}
	if topicA != 1 || topicB != 1 || allA != 1 || allB != 1 {
		t.Fatalf("unexpected counts before unsubscribe: topicA=%d topicB=%d allA=%d allB=%d", topicA, topicB, allA, allB)
	}

	// Unsubscribe topicA and allA (and verify idempotent double-call).
	unsubTopicA()
	unsubTopicA()
	unsubAllA()
	unsubAllA()

	if err := bus.Publish(context.Background(), "alpha", "second"); err != nil {
		t.Fatalf("second publish failed: %v", err)
	}
	if topicA != 1 || allA != 1 {
		t.Fatalf("expected unsubscribed handlers to stop firing, got topicA=%d allA=%d", topicA, allA)
	}
	if topicB != 2 || allB != 2 {
		t.Fatalf("expected remaining sibling handlers to keep firing, got topicB=%d allB=%d", topicB, allB)
	}
}

func TestTopicBus_PublishPropagatesHandlerError(t *testing.T) {
	bus := NewTopicBus(10)
	wantErr := errors.New("handler boom")
	t.Cleanup(bus.Subscribe("err.topic", func(_ context.Context, _ string, _ any) error {
		return wantErr
	}))
	if err := bus.Publish(context.Background(), "err.topic", nil); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}
