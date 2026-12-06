package kafka

import (
	"context"
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
)

func TestKafkaSpines_ClosedStateCtxAndInputGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	if _, err := NewKafkaSpine(ctx, "   ", ""); err == nil {
		t.Fatal("expected error for blank endpoint in NewKafkaSpine")
	}
	if _, err := NewKafkaSpine(canceledCtx, "localhost:9092", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from NewKafkaSpine, got %v", err)
	}
	if _, err := NewHardenedKafkaSpine(ctx, "   ", ""); err == nil {
		t.Fatal("expected error for blank endpoint in NewHardenedKafkaSpine")
	}
	if _, err := NewHardenedKafkaSpine(canceledCtx, "localhost:9092", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from NewHardenedKafkaSpine, got %v", err)
	}

	spine, err := NewKafkaSpine(ctx, "localhost:9092", "")
	if err != nil {
		t.Fatalf("NewKafkaSpine: %v", err)
	}
	if err := spine.Publish(canceledCtx, infrastructure.Event{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from KafkaSpine.Publish, got %v", err)
	}
	if err := spine.Subscribe(canceledCtx, "goal", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from KafkaSpine.Subscribe, got %v", err)
	}
	if err := spine.Replay(canceledCtx, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from KafkaSpine.Replay, got %v", err)
	}
	if err := spine.Replay(ctx, -1, nil); err == nil {
		t.Fatal("expected error for negative appliedSeq in KafkaSpine.Replay")
	}

	hardened, err := NewHardenedKafkaSpine(ctx, "localhost:9092", "")
	if err != nil {
		t.Fatalf("NewHardenedKafkaSpine: %v", err)
	}
	if err := hardened.Publish(canceledCtx, infrastructure.Event{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from HardenedKafkaSpine.Publish, got %v", err)
	}
	if err := hardened.Subscribe(canceledCtx, "goal", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from HardenedKafkaSpine.Subscribe, got %v", err)
	}
	if err := hardened.Replay(canceledCtx, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from HardenedKafkaSpine.Replay, got %v", err)
	}
	if err := hardened.Replay(ctx, -1, nil); err == nil {
		t.Fatal("expected error for negative appliedSeq in HardenedKafkaSpine.Replay")
	}

	if err := hardened.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := hardened.Subscribe(ctx, "goal", nil); err == nil {
		t.Fatal("expected error from HardenedKafkaSpine.Subscribe after Close")
	}
	if err := hardened.Replay(ctx, 0, nil); err == nil {
		t.Fatal("expected error from HardenedKafkaSpine.Replay after Close")
	}
}

func TestKafkaSpines_NilReceivers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var nilStub *KafkaSpine
	if err := nilStub.Publish(ctx, infrastructure.Event{}); err == nil {
		t.Fatal("expected error on nil KafkaSpine.Publish")
	}
	if err := nilStub.Subscribe(ctx, "goal", nil); err == nil {
		t.Fatal("expected error on nil KafkaSpine.Subscribe")
	}
	if err := nilStub.Replay(ctx, 0, nil); err == nil {
		t.Fatal("expected error on nil KafkaSpine.Replay")
	}
	if err := nilStub.Close(); err != nil {
		t.Fatalf("expected nil on nil KafkaSpine.Close, got %v", err)
	}

	var nilHardened *HardenedKafkaSpine
	if err := nilHardened.Publish(ctx, infrastructure.Event{}); err == nil {
		t.Fatal("expected error on nil HardenedKafkaSpine.Publish")
	}
	if err := nilHardened.Subscribe(ctx, "goal", nil); err == nil {
		t.Fatal("expected error on nil HardenedKafkaSpine.Subscribe")
	}
	if err := nilHardened.Replay(ctx, 0, nil); err == nil {
		t.Fatal("expected error on nil HardenedKafkaSpine.Replay")
	}
	if err := nilHardened.Close(); err != nil {
		t.Fatalf("expected nil on nil HardenedKafkaSpine.Close, got %v", err)
	}
}
