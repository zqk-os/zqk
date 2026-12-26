package accumulator

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type mockSubscriber struct {
	started atomic.Bool
}

func (m *mockSubscriber) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	m.started.Store(true)
}

func TestAccumulatorRegistry(t *testing.T) {
	mock1 := &mockSubscriber{}
	mock2 := &mockSubscriber{}

	RegisterSubscriber("mock_1", func(projectRoot string) WALSubscriber {
		if projectRoot != "/test/project" {
			t.Errorf("expected projectRoot /test/project, got %s", projectRoot)
		}
		return mock1
	})

	RegisterSubscriber("mock_2", func(projectRoot string) WALSubscriber {
		return mock2
	})
	t.Cleanup(func() {
		UnregisterSubscriber("mock_1")
		UnregisterSubscriber("mock_2")
	})

	registered := RegisteredSubscribers()
	hasMock1 := false
	hasMock2 := false
	for _, name := range registered {
		if name == "mock_1" {
			hasMock1 = true
		}
		if name == "mock_2" {
			hasMock2 = true
		}
	}
	if !hasMock1 || !hasMock2 {
		t.Fatalf("expected registered to include mock_1 and mock_2, got %v", registered)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	subs := StartAllSubscribers(ctx, "/test/project")
	if len(subs) < 2 {
		t.Fatalf("expected at least 2 subscribers started, got %d", len(subs))
	}

	if !mock1.started.Load() {
		t.Errorf("expected mock1 to be started")
	}
	if !mock2.started.Load() {
		t.Errorf("expected mock2 to be started")
	}

	// Nil or empty projectRoot should return nil
	emptySubs := StartAllSubscribers(ctx, "")
	if emptySubs != nil {
		t.Errorf("expected nil for empty projectRoot, got %v", emptySubs)
	}
}

type mockWaitableSubscriber struct {
	started atomic.Bool
	exited  atomic.Bool
	done    chan struct{}
}

func (m *mockWaitableSubscriber) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	m.started.Store(true)
	StartTrackedWALSubscriber(
		ctx,
		nil,
		"mock-waitable-subscriber",
		"observe context cancellation in registry test",
		func() {
			<-ctx.Done()
			m.exited.Store(true)
			close(m.done)
		},
	)
}

func (m *mockWaitableSubscriber) WaitBackgroundWALSubscribers() {
	if m == nil || !m.started.Load() {
		return
	}
	<-m.done
}

func TestWaitAllSubscribers_ThreeFoldProof(t *testing.T) {
	// Static Floor: Engine[T] implements WaitableWALSubscriber.
	var _ WaitableWALSubscriber = (*Engine[SamplePayload])(nil)

	// Operational Dynamic Proof: WaitAllSubscribers blocks until waitable mock and real Engine subscribers exit.
	sub := &mockWaitableSubscriber{done: make(chan struct{})}
	RegisterSubscriber("waitable_three_fold_mock", func(projectRoot string) WALSubscriber {
		return sub
	})
	RegisterSubscriber("waitable_engine_mock", func(projectRoot string) WALSubscriber {
		eng, err := NewEngine[SamplePayload](AccumulatorSpec{
			Name:         "waitable_engine_mock",
			ProjectRoot:  projectRoot,
			PollInterval: 5 * time.Millisecond,
		}, NewMockAccumulator("waitable_engine_mock"))
		if err != nil {
			t.Errorf("NewEngine failed: %v", err)
			return nil
		}
		return eng
	})
	t.Cleanup(func() {
		UnregisterSubscriber("waitable_three_fold_mock")
		UnregisterSubscriber("waitable_engine_mock")
	})

	tempDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	subs := StartAllSubscribers(ctx, tempDir)
	if len(subs) < 2 {
		t.Fatalf("expected waitable mock and engine subscribers to start, got %d", len(subs))
	}
	cancel()
	WaitAllSubscribers(subs)
	if !sub.exited.Load() {
		t.Fatalf("expected waitable subscriber goroutine to have exited before WaitAllSubscribers returned")
	}
	if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
		t.Fatalf("CloseLifecycleWAL(%s) failed: %v", tempDir, err)
	}

	// Negative Adversarial Boundary: nil/non-waitable slices, nil engine, and pre-canceled ctx.
	WaitAllSubscribers(nil)
	WaitAllSubscribers([]WALSubscriber{nil, &mockSubscriber{}})
	var nilEngine *Engine[SamplePayload]
	nilEngine.WaitBackgroundWALSubscribers()
	nilEngine.StartBackgroundWALSubscriber(context.Background(), nil)

	canceledDir := t.TempDir()
	canceledCtx, canceledFn := context.WithCancel(context.Background())
	canceledFn()
	if got := StartAllSubscribers(canceledCtx, canceledDir); got != nil {
		t.Fatalf("expected nil for already-canceled ctx, got %v", got)
	}
	if got := StartAllSubscribers(nil, canceledDir); got != nil { //nolint:staticcheck // intentional nil-context negative boundary proof
		t.Fatalf("expected nil for nil ctx, got %v", got)
	}
	eng, err := NewEngine[SamplePayload](AccumulatorSpec{
		Name:        "pre_canceled_engine",
		ProjectRoot: canceledDir,
	}, NewMockAccumulator("pre_canceled_engine"))
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	eng.SubscribeWAL(canceledCtx, nil)
	eng.StartBackgroundWALSubscriber(canceledCtx, nil)
	eng.WaitBackgroundWALSubscribers()

	walDir := filepath.Join(canceledDir, paths.ProjectDataDir, "wal")
	if _, err := fileutil.Stat(walDir); err == nil {
		t.Fatalf("expected no WAL directory created for canceled/nil context, found %s", walDir)
	}
}
