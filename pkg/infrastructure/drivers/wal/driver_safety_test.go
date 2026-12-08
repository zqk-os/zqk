package wal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
)

func TestWALSpine_CloseIdempotentAndPublishAfterClose(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "wal", "spine.log")
	spine, err := NewWALSpine(ctx, path, "")
	if err != nil {
		t.Fatalf("NewWALSpine: %v", err)
	}

	if err := spine.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := spine.Close(); err != nil {
		t.Fatalf("second Close must be idempotent, got: %v", err)
	}
	if err := spine.Publish(ctx, infrastructure.Event{ObjectID: "OBJ-AFTER"}); err == nil {
		t.Fatal("expected error when publishing after Close")
	}
}

func TestWALSpine_NilGuardsAndContextCancel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilSpine *WALSpine
	if err := nilSpine.Publish(ctx, infrastructure.Event{}); err == nil {
		t.Fatal("expected error on nil Publish")
	}
	if err := nilSpine.Replay(ctx, 0, func(context.Context, infrastructure.Event) error { return nil }); err == nil {
		t.Fatal("expected error on nil Replay")
	}
	if err := nilSpine.Close(); err != nil {
		t.Fatalf("expected nil on nil Close, got: %v", err)
	}

	path := filepath.Join(t.TempDir(), "wal", "spine.log")
	spine, err := NewWALSpine(ctx, path, "")
	if err != nil {
		t.Fatalf("NewWALSpine: %v", err)
	}
	t.Cleanup(func() { _ = spine.Close() })

	if err := spine.Replay(ctx, 0, nil); err == nil {
		t.Fatal("expected error for nil replay handler")
	}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := spine.Publish(cancelledCtx, infrastructure.Event{ObjectID: "OBJ-C"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Publish, got: %v", err)
	}
	if err := spine.Replay(cancelledCtx, 0, func(context.Context, infrastructure.Event) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Replay, got: %v", err)
	}
}
