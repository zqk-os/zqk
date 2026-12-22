package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestCRIT9039_CoordinationChannel_PublishAndWatch(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cc := NewCoordinationChannel(tmpDir)

	sub := cc.Subscribe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watchReady := make(chan struct{})
	cc.(*CoordinationChannel).onWatchReady = func() { close(watchReady) }

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("scheduler_test", "watch coordination events").StartSimple(func() {
		errCh <- cc.WatchEvents(ctx)
	})
	// Wait deterministically for watcher to open file, seek to end, and arm fsnotify before publishing.
	select {
	case <-watchReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coordination watcher to arm")
	}

	want := Event{
		Type:        "job_execution_started",
		JobID:       "SCH-1",
		ExecutionID: "exec-1",
		ProcessID:   42,
	}
	if err := cc.PublishEvent(want); err != nil {
		t.Fatalf("PublishEvent failed: %v", err)
	}

	var got Event
	recvErr := testkit.RunNamedTestSteps(context.Background(), "scheduler.coordination_channel_wait",
		testkit.NamedTestStep{
			Name: "WAIT_SUBSCRIBER_EVENT",
			Fn: func() error {
				select {
				case got = <-sub:
					return nil
				case <-time.After(2 * time.Second):
					return context.DeadlineExceeded
				}
			},
		},
	)
	if recvErr != nil {
		t.Fatalf("timed out waiting for event")
	}

	{
		if got.Type != want.Type {
			t.Fatalf("expected Type=%q, got %q", want.Type, got.Type)
		}
		if got.JobID != want.JobID {
			t.Fatalf("expected JobID=%q, got %q", want.JobID, got.JobID)
		}
		if got.ExecutionID != want.ExecutionID {
			t.Fatalf("expected ExecutionID=%q, got %q", want.ExecutionID, got.ExecutionID)
		}
		if got.ProcessID != want.ProcessID {
			t.Fatalf("expected ProcessID=%d, got %d", want.ProcessID, got.ProcessID)
		}
	}

	cancel()
	stopErr := testkit.RunNamedTestSteps(context.Background(), "scheduler.coordination_channel_stop_wait",
		testkit.NamedTestStep{
			Name: "WAIT_WATCH_EVENTS_STOP",
			Fn: func() error {
				select {
				case err := <-errCh:
					return err
				case <-time.After(2 * time.Second):
					return context.DeadlineExceeded
				}
			},
		},
	)
	if stopErr != nil && !errors.Is(stopErr, context.Canceled) {
		if errors.Is(stopErr, context.DeadlineExceeded) {
			t.Fatalf("timed out waiting for WatchEvents to stop")
		}
		t.Fatalf("WatchEvents returned error: %v", stopErr)
	}
}

func TestEventLogEOFRetryDelay_Constant(t *testing.T) {
	if eventLogEOFRetryDelay < time.Second {
		t.Errorf("expected eventLogEOFRetryDelay >= 1s to avoid idle CPU busy-wake, got %v", eventLogEOFRetryDelay)
	}
}
