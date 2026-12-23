package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/accumulator"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
)

type testSchedulerSubscriber struct {
	started bool
	stopped chan struct{}
}

func (s *testSchedulerSubscriber) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	s.started = true
	goroutinelabels.NewGoroutine("test_scheduler_subscriber", "observe context cancellation in accumulator test").
		StartSimple(func() {
			<-ctx.Done()
			close(s.stopped)
		})
}

func TestStartSupervisedAccumulators(t *testing.T) {
	tempDir := t.TempDir()

	sub := &testSchedulerSubscriber{stopped: make(chan struct{})}
	accumulator.RegisterSubscriber("scheduler_test_subscriber", func(projectRoot string) accumulator.WALSubscriber {
		if projectRoot != tempDir {
			return nil
		}
		return sub
	})
	defer accumulator.UnregisterSubscriber("scheduler_test_subscriber")
	t.Cleanup(func() {
		accumulator.UnregisterSubscriber("scheduler_test_subscriber")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	subscribers := StartSupervisedAccumulators(ctx, tempDir)
	if len(subscribers) == 0 {
		t.Fatalf("expected subscribers to be started")
	}

	if !sub.started {
		t.Errorf("expected test subscriber to be started by StartSupervisedAccumulators")
	}

	cancel()
	select {
	case <-sub.stopped:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for test subscriber to observe context cancellation")
	}
	if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
		t.Errorf("CloseLifecycleWAL(%s) returned unexpected error: %v", tempDir, err)
	}
}
