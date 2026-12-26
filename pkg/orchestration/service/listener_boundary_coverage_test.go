package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
)

func TestClampSynthesisIntentWorkers_Boundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   int
		want int
	}{
		{in: -5, want: 1},
		{in: 0, want: 1},
		{in: 1, want: 1},
		{in: 4, want: 4},
		{in: 8, want: 8},
		{in: 9, want: 8},
		{in: 64, want: 8},
	}
	for _, tc := range cases {
		if got := clampSynthesisIntentWorkers(tc.in); got != tc.want {
			t.Errorf("clampSynthesisIntentWorkers(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeRunContext_Boundaries(t *testing.T) {
	t.Parallel()

	var nilCtx context.Context
	if got := normalizeRunContext(nilCtx); got == nil {
		t.Fatal("expected non-nil default context when input context is nil")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got := normalizeRunContext(ctx); got != ctx {
		t.Fatal("expected normalizeRunContext to preserve non-nil context")
	}
}

func TestStopAndDrainTimer_Boundaries(t *testing.T) {
	t.Parallel()

	t.Run("ActiveTimerStoppedCleanly", func(t *testing.T) {
		tm := time.NewTimer(time.Hour)
		stopAndDrainTimer(tm)
	})

	t.Run("ExpiredAlreadyDrainedTimerHitsDefaultBranch", func(t *testing.T) {
		tm := time.NewTimer(0)
		<-tm.C
		stopAndDrainTimer(tm)
	})

	t.Run("ExpiredUndrainedTimerStoppedCleanly", func(t *testing.T) {
		tm := time.NewTimer(time.Nanosecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		<-ctx.Done()
		stopAndDrainTimer(tm)
	})
}

func TestHandleReplayEvent_Boundaries(t *testing.T) {
	t.Parallel()

	tck := ticker.NewActivityTicker()
	svc := NewSynthesisService(nil, nil, tck)

	t.Run("NilEventIgnoredWithoutIncrementingDelivered", func(t *testing.T) {
		delivered := 0
		intentCh := make(chan orchestration.RawIntent, 1)
		if err := svc.handleReplayEvent(context.Background(), intentCh, nil, &delivered); err != nil {
			t.Fatalf("unexpected error for nil event: %v", err)
		}
		if delivered != 0 {
			t.Fatalf("expected delivered=0 for nil event, got %d", delivered)
		}
		if len(intentCh) != 0 {
			t.Fatalf("expected no intent queued for nil event, got %d", len(intentCh))
		}
	})

	t.Run("NonIntentEventIncrementsDeliveredOnly", func(t *testing.T) {
		delivered := 0
		intentCh := make(chan orchestration.RawIntent, 1)
		ev := &lifecycle.LifecycleEvent{ID: "EVT-1", EventType: "other_event"}
		if err := svc.handleReplayEvent(context.Background(), intentCh, ev, &delivered); err != nil {
			t.Fatalf("unexpected error for non-intent event: %v", err)
		}
		if delivered != 1 {
			t.Fatalf("expected delivered=1, got %d", delivered)
		}
		if len(intentCh) != 0 {
			t.Fatalf("expected no intent queued, got %d", len(intentCh))
		}
	})

	t.Run("IntentEventQueuedWithTicker", func(t *testing.T) {
		delivered := 0
		intentCh := make(chan orchestration.RawIntent, 1)
		ev := &lifecycle.LifecycleEvent{
			ID:        "INTENT-UNIT-1",
			EventType: orchestration.LogKeyIntentSubmission,
			Scope:     map[string]string{"env": "test"},
		}
		if err := svc.handleReplayEvent(context.Background(), intentCh, ev, &delivered); err != nil {
			t.Fatalf("unexpected error for intent event: %v", err)
		}
		if delivered != 1 {
			t.Fatalf("expected delivered=1, got %d", delivered)
		}
		got := <-intentCh
		if got.Signature != "INTENT-UNIT-1" {
			t.Fatalf("expected signature INTENT-UNIT-1, got %q", got.Signature)
		}
	})

	t.Run("CanceledContextFailsClosedWhenQueueFull", func(t *testing.T) {
		delivered := 0
		intentCh := make(chan orchestration.RawIntent) // unbuffered, no receiver
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		ev := &lifecycle.LifecycleEvent{
			ID:        "INTENT-CANCEL-1",
			EventType: orchestration.LogKeyIntentSubmission,
		}
		err := svc.handleReplayEvent(ctx, intentCh, ev, &delivered)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if delivered != 1 {
			t.Fatalf("expected delivered=1, got %d", delivered)
		}
	})
}
