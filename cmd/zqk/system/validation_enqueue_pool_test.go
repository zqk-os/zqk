package system

import (
	stdcontext "context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestEnqueueValidationForObject_DoesNotSpawnOneGoroutinePerCall(t *testing.T) {
	before := runtime.NumGoroutine()
	for i := 0; i < 80; i++ {
		EnqueueValidationForObject("/nonexistent-zqk-thread-cap", fmt.Sprintf("BLI-THREAD-CAP-%d", i), "backlog_item", "")
	}
	after := runtime.NumGoroutine()
	grew := after - before
	// Bounded pool (≤8 workers). One StartSimple per call used to grow by ~80.
	if grew > 24 {
		t.Fatalf("EnqueueValidationForObject spawned too many goroutines: before=%d after=%d grew=%d (want ≤24)", before, after, grew)
	}
}

func TestIncrementalValidationWorkerCount_Capped(t *testing.T) {
	n := incrementalValidationWorkerCount()
	if n < 1 || n > incrementalValidationMaxWorkers {
		t.Fatalf("worker count %d want 1..%d", n, incrementalValidationMaxWorkers)
	}
}

func TestEnqueueValidationForObject_JobsAreJoinableForProjectRoot(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 16; i++ {
		EnqueueValidationForObject(root, fmt.Sprintf("BLI-JOIN-%d", i), "backlog_item", "")
	}
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, WaitIncrementalValidationForProject(ctx, root))
	require.NoError(t, WaitProjectCacheBackgroundWork(ctx, root))
}

func TestWaitIncrementalValidationForProject_UnknownRootReturnsImmediately(t *testing.T) {
	require.NoError(t, WaitIncrementalValidationForProject(stdcontext.Background(), t.TempDir()))
	require.NoError(t, WaitIncrementalValidationForProject(stdcontext.Background(), emptyValue))
}

func TestWaitIncrementalValidationForProject_HonorsContextWhileJobInFlight(t *testing.T) {
	root := t.TempDir()
	inFlight := incrementalValidationStateFor(root)
	inFlight.add(1)
	t.Cleanup(func() { inFlight.add(-1) })

	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 20*time.Millisecond)
	defer cancel()
	err := WaitIncrementalValidationForProject(ctx, root+"/")
	assert.True(t, errors.Is(err, stdcontext.DeadlineExceeded), "want deadline exceeded, got %v", err)
}

// The teardown hook must not return while a validation job for the root is still running: that
// job can start a background object ID cache build that recreates .zqk/wal under the root after
// t.TempDir has begun removing it (TestJoinCommand_* Linux CI flake).
func TestProjectTeardownHook_JoinsInFlightIncrementalValidation(t *testing.T) {
	root := t.TempDir()
	inFlight := incrementalValidationStateFor(root)
	inFlight.add(1)
	released := false
	t.Cleanup(func() {
		if !released {
			inFlight.add(-1)
		}
	})

	joined := make(chan struct{})
	goroutinelabels.NewGoroutine("system_test", "project teardown join").StartSimple(func() {
		joinIncrementalValidationForProjectTeardown(root)
		close(joined)
	})

	select {
	case <-joined:
		t.Fatal("teardown hook returned while an incremental validation job was still in flight")
	case <-time.After(100 * time.Millisecond):
	}

	released = true
	inFlight.add(-1)
	select {
	case <-joined:
	case <-time.After(30 * time.Second):
		t.Fatal("teardown hook did not return after the in-flight job finished")
	}
}
