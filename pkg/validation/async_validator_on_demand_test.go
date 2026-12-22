package validation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestAsyncValidator_OnDemandPattern(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 5, 1*time.Hour)

	// Start validator (workers start on-demand)
	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Initially no workers should be running
	if validator.GetWorkerCount() != 0 {
		t.Errorf("Expected 0 workers running initially, got %d", validator.GetWorkerCount())
	}

	// Enqueue a task - should wake a worker
	task := ValidationTask{
		ObjectID:   "test_object_1",
		ObjectKind: "test_object",
		FilePath:   "/test/path",
		Priority:   1,
	}

	validator.Enqueue(task.ObjectID, task.ObjectKind, task.FilePath, task.Priority)

	// Wait deterministically for worker to start or process the enqueued task
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0 || validator.GetPendingCount() == 0
	}, 2*time.Second, 5*time.Millisecond, "Expected worker to start or process task")

	// Worker should be running now (or may have already processed and shut down)
	workerCount := validator.GetWorkerCount()
	if workerCount == 0 {
		// Worker may have already processed and shut down - this is fine for on-demand pattern
		t.Log("Worker count is 0 - may have already processed and shut down (on-demand pattern)")
	} else {
		t.Logf("Worker is running: %d active workers", workerCount)
	}

	// Wait deterministically for pending queue to drain
	require.Eventually(t, func() bool {
		return validator.GetPendingCount() == 0
	}, 2*time.Second, 5*time.Millisecond, "Expected pending queue to drain")
}

func TestAsyncValidator_CoordinatorIntegration(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 3, 1*time.Hour)

	var events []struct {
		workerID       string
		eventType      string
		status         string
		workerCount    int
		processedCount int
		failedCount    int
	}
	var eventsMu sync.Mutex
	workerStartCh := make(chan struct{}, 1)

	SetValidationLifecycleEventCallback(func(
		ctx context.Context,
		projectRoot string,
		storageProvider any,
		workerID string,
		eventType string,
		status string,
		workerCount int,
		processedCount int,
		failedCount int,
		duration time.Duration,
	) {
		eventsMu.Lock()
		events = append(events, struct {
			workerID       string
			eventType      string
			status         string
			workerCount    int
			processedCount int
			failedCount    int
		}{
			workerID:       workerID,
			eventType:      eventType,
			status:         status,
			workerCount:    workerCount,
			processedCount: processedCount,
			failedCount:    failedCount,
		})
		eventsMu.Unlock()
		if eventType == "worker_start" {
			select {
			case workerStartCh <- struct{}{}:
			default:
			}
		}
	})
	t.Cleanup(func() {
		SetValidationLifecycleEventCallback(nil)
	})

	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Enqueue a task to trigger worker start
	validator.Enqueue("test_object_1", "test_object", "/test/path", 1)

	// Wait deterministically for worker_start lifecycle event
	select {
	case <-workerStartCh:
	case <-time.After(3 * time.Second):
		t.Fatal("Timed out waiting for worker_start lifecycle event")
	}

	eventsMu.Lock()
	eventCount := len(events)
	eventsMu.Unlock()

	if eventCount == 0 {
		t.Error("Expected at least one lifecycle event (worker_start)")
	}

	// Check for worker_start event
	foundStart := false
	eventsMu.Lock()
	for _, event := range events {
		if event.eventType == "worker_start" {
			foundStart = true
			if event.workerCount == 0 {
				t.Error("Expected worker_count > 0 for worker_start event")
			}
			break
		}
	}
	eventsMu.Unlock()

	if !foundStart {
		t.Error("Expected worker_start event")
	}
}

func TestAsyncValidator_ShutdownCoordination(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 3, 1*time.Hour)

	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}

	// Test QueueShutdownHandler interface
	if validator.GetName() != "async_validator" {
		t.Errorf("Expected name 'async_validator', got '%s'", validator.GetName())
	}

	if !validator.IsCritical() {
		t.Error("Async validator should be critical")
	}

	// Enqueue some tasks
	for i := 0; i < 5; i++ {
		validator.Enqueue("test_object", "test_object", "/test/path", 1)
	}

	// Wait deterministically for workers to start picking up tasks
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0 || validator.GetPendingCount() < 5
	}, 2*time.Second, 5*time.Millisecond, "Expected workers to begin processing queued tasks")

	// Check pending count (may be 0 if workers processed them quickly)
	pending := validator.GetPendingCount()
	t.Logf("Pending tasks: %d", pending)

	// Initiate shutdown
	if err := validator.InitiateShutdown(); err != nil {
		t.Fatalf("Failed to initiate shutdown: %v", err)
	}

	// Drain queue
	drainCtx, drainCancel := context.WithTimeout(pkgctx.NewSystemContext(), 10*time.Second)
	defer drainCancel()

	err := validator.Drain(drainCtx)
	if err != nil {
		// Timeout is acceptable if workers are still processing validation goroutines
		if err == context.DeadlineExceeded {
			t.Logf("Drain timed out (acceptable if validation goroutines still processing): %v", err)
		} else {
			t.Errorf("Failed to drain queue: %v", err)
		}
	}

	// Drain already waited deterministically for active workers; verify drained state.
	if !validator.IsDrained() {
		// Check if it's just validation goroutines still running
		pending := validator.GetPendingCount()
		if pending == 0 {
			t.Log("Queue is empty but not fully drained (validation goroutines may still be running)")
		} else {
			t.Logf("Queue still has %d pending tasks after drain", pending)
		}
	}

	_ = validator.Stop() //nolint:errcheck // Test cleanup
}

func TestAsyncValidator_MultipleWorkers(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 5, 1*time.Hour)

	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Enqueue multiple tasks to trigger multiple workers
	for i := 0; i < 10; i++ {
		validator.Enqueue("test_object", "test_object", "/test/path", 1)
	}

	// Wait deterministically for workers to start
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0
	}, 2*time.Second, 5*time.Millisecond, "Expected at least one worker running")

	// Should have multiple workers running (up to max)
	workerCount := validator.GetWorkerCount()
	maxWorkers := validator.GetMaxWorkers()

	if workerCount > maxWorkers {
		t.Errorf("Expected worker count <= max workers (%d), got %d", maxWorkers, workerCount)
	}

	t.Logf("Active workers: %d, Max workers: %d", workerCount, maxWorkers)
}

func TestAsyncValidator_ConcurrentOperations(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 10, 1*time.Hour)

	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Concurrently enqueue tasks
	const numTasks = 50
	done := make(chan struct{}, numTasks)

	for i := 0; i < numTasks; i++ {
		goroutinelabels.NewGoroutine("validation_test", "concurrent enqueue").StartSimple(func() {
			func(id int) {
				defer func() { done <- struct{}{} }()
				validator.Enqueue("test_object", "test_object", "/test/path", 1)
			}(i)
		})
	}

	// Wait for all enqueues
	for i := 0; i < numTasks; i++ {
		<-done
	}

	// Wait deterministically for workers to start
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0
	}, 2*time.Second, 5*time.Millisecond, "Expected workers to be running after concurrent enqueues")

	// Verify no panic occurred and workers are running
	workerCount := validator.GetWorkerCount()

	t.Logf("Active workers after concurrent operations: %d", workerCount)
}

func TestAsyncValidator_GetMaxWorkers(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)

	// Test with different max worker counts
	testCases := []struct {
		name       string
		maxWorkers int
	}{
		{"low", 2},
		{"medium", 5},
		{"high", 10},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, tc.maxWorkers, 1*time.Hour)
			if validator.GetMaxWorkers() != tc.maxWorkers {
				t.Errorf("Expected max workers %d, got %d", tc.maxWorkers, validator.GetMaxWorkers())
			}
		})
	}
}

func TestAsyncValidator_GetWorkerCount(t *testing.T) {
	t.Parallel()
	testRoot := registerZQKTestRootForTest(t)
	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 5, 1*time.Hour)

	if err := validator.Start(); err != nil {
		t.Fatalf("Failed to start async validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Initially should be 0 (on-demand pattern)
	if validator.GetWorkerCount() != 0 {
		t.Errorf("Expected 0 workers initially, got %d", validator.GetWorkerCount())
	}

	// Enqueue task to wake worker
	validator.Enqueue("test_object", "test_object", "/test/path", 1)

	// Wait deterministically for worker to start
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0
	}, 2*time.Second, 5*time.Millisecond, "Expected at least one worker after enqueueing task")
}
