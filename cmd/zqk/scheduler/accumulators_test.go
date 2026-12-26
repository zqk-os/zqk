package scheduler

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/accumulator"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type testSchedulerSubscriber struct {
	started atomic.Bool
	stopped chan struct{}
}

func (s *testSchedulerSubscriber) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	s.started.Store(true)
	goroutinelabels.NewGoroutine("test_scheduler_subscriber", "observe context cancellation in accumulator test").
		StartSimple(func() {
			<-ctx.Done()
			close(s.stopped)
		})
}

func (s *testSchedulerSubscriber) WaitBackgroundWALSubscribers() {
	if s == nil || !s.started.Load() {
		return
	}
	<-s.stopped
}

var _ accumulator.WaitableWALSubscriber = (*testSchedulerSubscriber)(nil)

type nonWaitableSchedulerSubscriber struct {
	started atomic.Bool
}

func (s *nonWaitableSchedulerSubscriber) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	s.started.Store(true)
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

	if !sub.started.Load() {
		t.Errorf("expected test subscriber to be started by StartSupervisedAccumulators")
	}

	cancel()
	WaitSupervisedAccumulators(subscribers)
	select {
	case <-sub.stopped:
	default:
		t.Fatalf("expected WaitSupervisedAccumulators to return only after test subscriber exited")
	}
	if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
		t.Errorf("CloseLifecycleWAL(%s) returned unexpected error: %v", tempDir, err)
	}
}

func TestStartSupervisedAccumulators_DeterministicTeardownStress(t *testing.T) {
	const iterations = 5
	for i := 0; i < iterations; i++ {
		tempDir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		subscribers := StartSupervisedAccumulators(ctx, tempDir)
		cancel()
		WaitSupervisedAccumulators(subscribers)
		if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
			t.Fatalf("iteration %d: CloseLifecycleWAL(%s) failed: %v", i, tempDir, err)
		}
	}
}

func TestWaitSupervisedAccumulators_NegativeBoundary(t *testing.T) {
	// Nil slice, empty slice, nil entries, and non-waitable subscribers must not panic.
	WaitSupervisedAccumulators(nil)
	WaitSupervisedAccumulators([]accumulator.WALSubscriber{})
	WaitSupervisedAccumulators([]accumulator.WALSubscriber{nil, &nonWaitableSchedulerSubscriber{}})

	// Already-canceled context must return cleanly without launching subscribers or creating WAL files.
	tempDir := t.TempDir()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	subs := StartSupervisedAccumulators(canceledCtx, tempDir)
	if len(subs) != 0 {
		t.Fatalf("expected 0 subscribers started for already-canceled context, got %d", len(subs))
	}
	WaitSupervisedAccumulators(subs)

	walDir := filepath.Join(tempDir, paths.ProjectDataDir, "wal")
	if _, err := fileutil.Stat(walDir); err == nil {
		t.Fatalf("expected no WAL directory created for already-canceled context, found %s", walDir)
	}
}
