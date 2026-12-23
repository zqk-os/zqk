package system

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestReleaseDiscoverySemaphoreIfAcquired(t *testing.T) {
	t.Parallel()

	sem := make(chan struct{}, 1)

	// Case 1: not acquired => release is a no-op and must not block.
	var notAcquired int32
	releaseDiscoverySemaphoreIfAcquired(&notAcquired, sem)
	if len(sem) != 0 {
		t.Fatalf("expected semaphore length 0 for not-acquired case, got %d", len(sem))
	}

	// Case 2: acquired => release should consume one slot.
	var acquired int32
	atomic.StoreInt32(&acquired, 1)
	sem <- struct{}{}
	if len(sem) != 1 {
		t.Fatalf("expected semaphore length 1 before release, got %d", len(sem))
	}
	releaseDiscoverySemaphoreIfAcquired(&acquired, sem)
	if len(sem) != 0 {
		t.Fatalf("expected semaphore length 0 after release, got %d", len(sem))
	}
}

// TestAsyncValidation_ValidationFunctionErrors tests error handling in the validation function
func TestAsyncValidation_ValidationFunctionErrors(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir
	t.Cleanup(func() {
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Test 1: File read error
	t.Run("FileReadError", func(t *testing.T) {
		// Create a fresh validator for this test
		testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

		validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
			return nil, fmt.Errorf("failed to read file: %w", fileutil.ErrNotExist)
		}
		testValidator.SetValidationFunc(validationFunc)

		if err := testValidator.Start(); err != nil {
			t.Fatalf("failed to start validator: %v", err)
		}
		defer func() {
			if err := testValidator.Stop(); err != nil {
				t.Logf("failed to stop validator: %v", err)
			}
		}()

		progressChan := testValidator.GetProgress()
		var errorReceived atomic.Bool
		goroutinelabels.StartTestGoroutine("test_file_read_error_progress", "monitoring progress for file read error test", func() {
			for progress := range progressChan {
				if progress.Status == "error" {
					errorReceived.Store(true)
				}
			}
		})

		// Enqueue a task with a non-existent file
		testValidator.Enqueue("TEST-001", "backlog_item", "/nonexistent/file.yaml", 1)

		// Wait deterministically for error progress and queue drain after retries
		require.Eventually(t, func() bool {
			return errorReceived.Load()
		}, 5*time.Second, 20*time.Millisecond, "expected error progress for missing file")

		require.Eventually(t, func() bool {
			_, _, _, finalQueueSize := testValidator.GetValidationStats()
			return finalQueueSize == 0
		}, 5*time.Second, 20*time.Millisecond, "expected failed task to drain from queue after max retries")
	})

	// Test 2: Parse error
	t.Run("ParseError", func(t *testing.T) {
		// Create a fresh validator for this test
		testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

		var attempts atomic.Int32
		validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
			attempts.Add(1)
			return nil, fmt.Errorf("failed to parse YAML: invalid syntax")
		}
		testValidator.SetValidationFunc(validationFunc)

		if err := testValidator.Start(); err != nil {
			t.Fatalf("failed to start validator: %v", err)
		}
		defer func() {
			if err := testValidator.Stop(); err != nil {
				t.Logf("failed to stop validator: %v", err)
			}
		}()

		badFile := filepath.Join(t.TempDir(), "test2.yaml")
		require.NoError(t, fileutil.WriteFile(badFile, []byte("id: TEST-002\nkind: [invalid\n"), paths.FilePerm644))
		testValidator.Enqueue("TEST-002", "backlog_item", badFile, 1)

		require.Eventually(t, func() bool {
			return attempts.Load() >= 1
		}, 5*time.Second, 10*time.Millisecond, "expected validationFunc to handle parse error")

		// Should handle parse error gracefully
		_, _, _, queueSize := testValidator.GetValidationStats()
		t.Logf("After parse error: queueSize=%d, attempts=%d", queueSize, attempts.Load())
	})

	// Test 3: Validation error (object has issues)
	t.Run("ValidationError", func(t *testing.T) {
		// Create a fresh validator for this test
		testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

		validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
			// Return validation state with issues (not an error, but validation found problems)
			return &validation.ValidationState{
				ObjectID:      objectID,
				ObjectKind:    objectKind,
				FilePath:      filePath,
				LastValidated: time.Now(),
				Issues: []validation.ValidationIssue{
					{
						Tier:        1,
						Category:    "registration",
						Message:     "Object not registered",
						AutoFixable: false,
						DetectedAt:  time.Now(),
					},
				},
			}, nil
		}
		testValidator.SetValidationFunc(validationFunc)

		if err := testValidator.Start(); err != nil {
			t.Fatalf("failed to start validator: %v", err)
		}
		defer func() {
			if err := testValidator.Stop(); err != nil {
				t.Logf("failed to stop validator: %v", err)
			}
		}()

		// Create a test file so file read doesn't fail
		testContent := "id: TEST-003\nkind: backlog_item\ntitle: Test"
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)

		testValidator.Enqueue("TEST-003", "backlog_item", testFile, 1)

		// Wait for processing with timeout
		timeout := time.After(3 * time.Second)
		tick := time.Tick(100 * time.Millisecond)

		for {
			select {
			case <-timeout:
				t.Fatal("Timeout waiting for validation to complete")
			case <-tick:
				state, ok := testValidator.GetCachedState("TEST-003")
				if ok && state != nil {
					// Check that state was cached with issues
					if len(state.Issues) == 0 {
						t.Error("Expected validation issues but found none")
					}
					if state.Issues[0].Tier != 1 {
						t.Errorf("Expected tier 1 issue, got tier %d", state.Issues[0].Tier)
					}
					return // Success
				}
			}
		}
	})
}

// TestAsyncValidation_RetryLogic tests retry behavior
func TestAsyncValidation_RetryLogic(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 1, time.Hour)

	var attemptCount atomic.Int32
	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		attempt := attemptCount.Add(1)
		if attempt < 3 {
			// Fail first 2 attempts
			return nil, fmt.Errorf("temporary error (attempt %d)", attempt)
		}
		// Succeed on 3rd attempt
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues:        []validation.ValidationIssue{},
		}, nil
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		if err := asyncValidator.Stop(); err != nil {
			t.Logf("failed to stop validator: %v", err)
		}
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create a test file so file read doesn't fail
	testContent := "id: TEST-RETRY\nkind: backlog_item\ntitle: Test"
	testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)

	asyncValidator.Enqueue("TEST-RETRY", "backlog_item", testFile, 1)

	// Wait deterministically for retries to succeed and cache state
	var state *validation.ValidationState
	require.Eventually(t, func() bool {
		var ok bool
		state, ok = asyncValidator.GetCachedState("TEST-RETRY")
		return ok && state != nil
	}, 10*time.Second, 20*time.Millisecond, "Timeout waiting for retry to succeed")
	if got := attemptCount.Load(); got != 3 {
		t.Errorf("Expected 3 attempts, got %d", got)
	}
}

// TestAsyncValidation_MaxRetriesExceeded tests behavior when max retries are exceeded
func TestAsyncValidation_MaxRetriesExceeded(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 1, time.Hour)

	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		// Always fail
		return nil, errors.New("persistent error")
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Monitor progress channel
	progressChan := asyncValidator.GetProgress()
	var errorReceived atomic.Bool

	goroutinelabels.StartTestGoroutine("test_progress_monitor", "monitoring progress in async check test", func() {
		for progress := range progressChan {
			if progress.Status == "error" {
				errorReceived.Store(true)
			}
		}
	})

	asyncValidator.Enqueue("TEST-MAX-RETRY", "backlog_item", "test-max-retry.yaml", 1)

	// Assert error progress is received upon retry exhaustion
	require.Eventually(t, func() bool {
		return errorReceived.Load()
	}, 5*time.Second, 50*time.Millisecond, "expected error progress to be received on retry exhaustion")

	// Task should be removed from queue after max retries
	require.Eventually(t, func() bool {
		_, _, _, queueSize := asyncValidator.GetValidationStats()
		return queueSize == 0
	}, 5*time.Second, 50*time.Millisecond, "expected task to be removed from queue after max retries")
}

// TestAsyncValidation_ProgressReporting tests progress channel behavior
func TestAsyncValidation_ProgressReporting(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues:        []validation.ValidationIssue{},
		}, nil
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create test files
	tasks := []string{"TEST-001", "TEST-002", "TEST-003", "TEST-004", "TEST-005"}
	for _, taskID := range tasks {
		testContent := fmt.Sprintf("id: %s\nkind: backlog_item\ntitle: Test", taskID)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		asyncValidator.Enqueue(taskID, "backlog_item", testFile, 1)
	}

	// Monitor progress
	progressChan := asyncValidator.GetProgress()
	completed := make(map[string]bool)

	timeout := time.After(5 * time.Second)
	tick := time.Tick(100 * time.Millisecond)

	for {
		select {
		case <-timeout:
			t.Fatalf("Timeout waiting for progress updates. Completed: %d/%d", len(completed), len(tasks))
		case progress, ok := <-progressChan:
			if !ok {
				// Channel closed
				if len(completed) != len(tasks) {
					t.Errorf("Expected %d completed tasks, got %d", len(tasks), len(completed))
				}
				return
			}
			if progress.Status == "completed" && progress.CurrentObject != emptyValue {
				completed[progress.CurrentObject] = true
				t.Logf("Progress: %s completed (%d/%d)", progress.CurrentObject, len(completed), len(tasks))
			}
			if len(completed) == len(tasks) {
				// All tasks completed
				return
			}
		case <-tick:
			// Check stats periodically
			_, _, _, queueSize := asyncValidator.GetValidationStats()
			if queueSize == 0 && len(completed) == len(tasks) {
				return
			}
		}
	}
}

// TestAsyncValidation_CompletionDetection tests queue-based completion detection
func TestAsyncValidation_CompletionDetection(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		// Yield cooperatively across workers without wall-clock sleep
		runtime.Gosched()
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues:        []validation.ValidationIssue{},
		}, nil
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create test files and enqueue tasks
	numTasks := 10
	for i := 0; i < numTasks; i++ {
		testContent := fmt.Sprintf("id: TEST-%03d\nkind: backlog_item\ntitle: Test", i)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		asyncValidator.Enqueue(fmt.Sprintf("TEST-%03d", i), "backlog_item", testFile, 1)
	}

	// Wait for completion by checking queue size
	timeout := time.After(5 * time.Second)
	tick := time.Tick(100 * time.Millisecond)

	for {
		select {
		case <-timeout:
			t.Fatal("Timeout waiting for completion")
		case <-tick:
			_, _, _, queueSize := asyncValidator.GetValidationStats()
			allStates := asyncValidator.GetAllCachedStates()

			if queueSize == 0 && len(allStates) >= numTasks {
				// All tasks completed
				t.Logf("All %d tasks completed, %d states cached", numTasks, len(allStates))
				return
			}
			t.Logf("Queue: %d, Cached: %d/%d", queueSize, len(allStates), numTasks)
		}
	}
}

// TestAsyncValidation_ResultConversion tests conversion between ValidationState and CheckResult
func TestAsyncValidation_ResultConversion(t *testing.T) {
	t.Parallel()
	// Test convertValidationStateToCheckResult
	state := &validation.ValidationState{
		ObjectID:      "TEST-001",
		ObjectKind:    "backlog_item",
		FilePath:      "/path/to/test.yaml",
		LastValidated: time.Now(),
		Issues: []validation.ValidationIssue{
			{
				Tier:        1,
				Category:    "registration",
				Message:     "Object not registered",
				AutoFixable: false,
				DetectedAt:  time.Now(),
			},
			{
				Tier:        2,
				Category:    "lifecycle",
				Message:     "Invalid state transition",
				AutoFixable: true,
				DetectedAt:  time.Now(),
			},
		},
	}

	result := convertValidationStateToCheckResult(state)

	if result.ObjectID != state.ObjectID {
		t.Errorf("ObjectID mismatch: got %s, want %s", result.ObjectID, state.ObjectID)
	}
	if result.ObjectKind != state.ObjectKind {
		t.Errorf("ObjectKind mismatch: got %s, want %s", result.ObjectKind, state.ObjectKind)
	}
	if result.FilePath != state.FilePath {
		t.Errorf("FilePath mismatch: got %s, want %s", result.FilePath, state.FilePath)
	}
	if len(result.Issues) != len(state.Issues) {
		t.Fatalf("Issues count mismatch: got %d, want %d", len(result.Issues), len(state.Issues))
	}

	for i, issue := range result.Issues {
		stateIssue := state.Issues[i]
		if issue.Tier != stateIssue.Tier {
			t.Errorf("Issue %d Tier mismatch: got %d, want %d", i, issue.Tier, stateIssue.Tier)
		}
		if issue.Category != stateIssue.Category {
			t.Errorf("Issue %d Category mismatch: got %s, want %s", i, issue.Category, stateIssue.Category)
		}
		if issue.Message != stateIssue.Message {
			t.Errorf("Issue %d Message mismatch: got %s, want %s", i, issue.Message, stateIssue.Message)
		}
		if issue.AutoFixable != stateIssue.AutoFixable {
			t.Errorf("Issue %d AutoFixable mismatch: got %v, want %v", i, issue.AutoFixable, stateIssue.AutoFixable)
		}
	}
}

// TestAsyncValidation_EmptyQueue tests behavior with empty queue
func TestAsyncValidation_EmptyQueue(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Check stats with empty queue
	_, _, _, queueSize := asyncValidator.GetValidationStats()
	if queueSize != 0 {
		t.Errorf("Expected empty queue, got size %d", queueSize)
	}

	// GetAllCachedStates should return empty slice
	allStates := asyncValidator.GetAllCachedStates()
	if len(allStates) != 0 {
		t.Errorf("Expected no cached states, got %d", len(allStates))
	}
}

// TestAsyncValidation_ValidationFunctionNotSet tests fallback behavior when validation function is not set
func TestAsyncValidation_ValidationFunctionNotSet(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	// Create a test file
	testContent := "id: TEST-001\nkind: backlog_item\ntitle: Test"
	testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 1, time.Hour)

	// Don't set validation function - should use fallback
	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	asyncValidator.Enqueue("TEST-001", "backlog_item", testFile, 1)

	// Wait deterministically for processing (poll to avoid flakiness under load)
	var (
		state *validation.ValidationState
		ok    bool
	)
	require.Eventually(t, func() bool {
		state, ok = asyncValidator.GetCachedState("TEST-001")
		return ok && state != nil
	}, 5*time.Second, 10*time.Millisecond, "Expected validation state to be cached (even if placeholder)")
	if state.ObjectID != "TEST-001" {
		t.Errorf("Expected ObjectID TEST-001, got %s", state.ObjectID)
	}
	// Fallback should create state with no issues
	if len(state.Issues) != 0 {
		t.Errorf("Expected no issues in fallback state, got %d", len(state.Issues))
	}
}

// TestAsyncValidation_ConcurrentValidation tests concurrent validation of multiple objects
func TestAsyncValidation_ConcurrentValidation(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 4, time.Hour) // 4 workers

	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		// Yield cooperatively so all 4 workers interleave without wall-clock sleeps
		runtime.Gosched()
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues:        []validation.ValidationIssue{},
		}, nil
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create test files and enqueue many tasks
	numTasks := 20
	for i := 0; i < numTasks; i++ {
		testContent := fmt.Sprintf("id: TEST-%03d\nkind: backlog_item\ntitle: Test", i)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		asyncValidator.Enqueue(fmt.Sprintf("TEST-%03d", i), "backlog_item", testFile, 1)
	}

	// Wait for all to complete
	timeout := time.After(10 * time.Second)
	tick := time.Tick(200 * time.Millisecond)

	for {
		select {
		case <-timeout:
			t.Fatal("Timeout waiting for concurrent validation")
		case <-tick:
			_, _, _, queueSize := asyncValidator.GetValidationStats()
			allStates := asyncValidator.GetAllCachedStates()

			if queueSize == 0 && len(allStates) >= numTasks {
				// All tasks completed
				t.Logf("All %d concurrent tasks completed", numTasks)
				return
			}
		}
	}
}

// TestAsyncValidation_ProgressChannelFull tests behavior when progress channel is full
func TestAsyncValidation_ProgressChannelFull(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues:        []validation.ValidationIssue{},
		}, nil
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = asyncValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create test files and enqueue many tasks quickly to fill progress channel
	// Progress channel has buffer of 100, so enqueue more than that
	numTasks := 150
	for i := 0; i < numTasks; i++ {
		testContent := fmt.Sprintf("id: TEST-%03d\nkind: backlog_item\ntitle: Test", i)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		asyncValidator.Enqueue(fmt.Sprintf("TEST-%03d", i), "backlog_item", testFile, 1)
	}

	// Don't read from progress channel - let it fill up and verify all tasks still drain deterministically.
	// (workers skip sending progress updates when channel is full)
	require.Eventually(t, func() bool {
		_, _, _, queueSize := asyncValidator.GetValidationStats()
		allStates := asyncValidator.GetAllCachedStates()
		return queueSize == 0 && len(allStates) >= numTasks
	}, 10*time.Second, 10*time.Millisecond, "expected all %d tasks to finish even when progress channel is full", numTasks)
}

// TestAsyncValidation_ContextCancellation tests behavior when context is cancelled
func TestAsyncValidation_ContextCancellation(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir
	t.Cleanup(func() {
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	asyncValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	started := make(chan struct{}, 5)
	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		// Block until Stop() cancels ctx so cancellation path is deterministically exercised
		<-ctx.Done()
		return nil, ctx.Err()
	}
	asyncValidator.SetValidationFunc(validationFunc)

	if err := asyncValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}

	// Enqueue some tasks
	for i := 0; i < 5; i++ {
		testContent := fmt.Sprintf("id: TEST-%03d\nkind: backlog_item\ntitle: Test", i)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		asyncValidator.Enqueue(fmt.Sprintf("TEST-%03d", i), "backlog_item", testFile, 1)
	}

	// Wait deterministically for at least one worker to enter validationFunc before cancelling
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for worker to begin validation before cancellation")
	}

	// Stop validator (cancels context and synchronously waits for workers to exit)
	if err := asyncValidator.Stop(); err != nil {
		t.Fatalf("failed to stop validator: %v", err)
	}

	// Some tasks may have completed before stop, some may be incomplete
	allStates := asyncValidator.GetAllCachedStates()
	t.Logf("After cancellation: %d states cached", len(allStates))
}

// TestConvertCheckResultToValidationState tests the reverse conversion
func TestConvertCheckResultToValidationState(t *testing.T) {
	t.Parallel()
	result := CheckResult{
		ObjectID:   "TEST-001",
		ObjectKind: "backlog_item",
		FilePath:   "/path/to/test.yaml",
		Issues: []Issue{
			{
				Tier:        1,
				Category:    "registration",
				Message:     "Object not registered",
				AutoFixable: false,
			},
			{
				Tier:        2,
				Category:    "lifecycle",
				Message:     "Invalid state transition",
				AutoFixable: true,
			},
		},
		AutoFixed: []string{"field1", "field2"},
	}

	state := convertCheckResultToValidationState(&result)

	if state.ObjectID != result.ObjectID {
		t.Errorf("ObjectID mismatch: got %s, want %s", state.ObjectID, result.ObjectID)
	}
	if state.ObjectKind != result.ObjectKind {
		t.Errorf("ObjectKind mismatch: got %s, want %s", state.ObjectKind, result.ObjectKind)
	}
	if state.FilePath != result.FilePath {
		t.Errorf("FilePath mismatch: got %s, want %s", state.FilePath, result.FilePath)
	}
	if len(state.Issues) != len(result.Issues) {
		t.Fatalf("Issues count mismatch: got %d, want %d", len(state.Issues), len(result.Issues))
	}

	for i, issue := range state.Issues {
		resultIssue := result.Issues[i]
		if issue.Tier != resultIssue.Tier {
			t.Errorf("Issue %d Tier mismatch: got %d, want %d", i, issue.Tier, resultIssue.Tier)
		}
		if issue.Category != resultIssue.Category {
			t.Errorf("Issue %d Category mismatch: got %s, want %s", i, issue.Category, resultIssue.Category)
		}
		if issue.Message != resultIssue.Message {
			t.Errorf("Issue %d Message mismatch: got %s, want %s", i, issue.Message, resultIssue.Message)
		}
		if issue.AutoFixable != resultIssue.AutoFixable {
			t.Errorf("Issue %d AutoFixable mismatch: got %v, want %v", i, issue.AutoFixable, resultIssue.AutoFixable)
		}
	}

	// Note: AutoFixed is not stored in ValidationState (by design)
}

// TestAsyncValidation_ErrorHandling tests error handling with ErrAlreadyRunning
func TestAsyncValidation_ErrorHandling(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	// Start validator
	if err := testValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = testValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Try to start again - should return ErrAlreadyRunning
	err := testValidator.Start()
	if err == nil {
		t.Error("Start() expected error when already running, got nil")
	}
	if !errors.Is(err, validation.ErrAlreadyRunning) {
		t.Errorf("Start() expected ErrAlreadyRunning, got %v", err)
	}
}

// TestAsyncValidation_FailedValidationTracking tests that failed validations are tracked
func TestAsyncValidation_FailedValidationTracking(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	// Set validation function that always fails
	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		return nil, fmt.Errorf("validation failed for %s", objectID)
	}
	testValidator.SetValidationFunc(validationFunc)

	if err := testValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = testValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Get progress channel BEFORE enqueuing so we don't miss notifications
	progressChan := testValidator.GetProgress()

	// Write standalone test file so readValidationInput succeeds and validationFunc executes
	testFile := testkit.WriteTestObjectStandalone(t, projectRoot, "id: TEST-FAIL\nkind: backlog_item\ntitle: Test Fail")

	// Enqueue a task that will fail validation
	testValidator.Enqueue("TEST-FAIL", "backlog_item", testFile, 1)

	// Wait for error progress with channel signaling and timeout
	timeout := time.After(5 * time.Second)
	errorReceived := false
loop:
	for {
		select {
		case progress, ok := <-progressChan:
			if !ok {
				break loop
			}
			if progress.Status == "error" && progress.CurrentObject == "TEST-FAIL" {
				errorReceived = true
				break loop
			}
		case <-timeout:
			break loop
		}
	}

	if !errorReceived {
		t.Error("Expected error progress for TEST-FAIL, but was not received within timeout")
	}

	// Verify that queue is eventually drained
	testValidator.WaitForValidationCompletion(5 * time.Second)
}

// TestAsyncValidation_MetricsCapture tests that metrics are properly captured
func TestAsyncValidation_MetricsCapture(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	projectRoot := tmpDir

	testValidator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), projectRoot, 2, time.Hour)

	// Set validation function that succeeds
	validationFunc := func(ctx context.Context, objectID, objectKind, filePath string, content []byte) (*validation.ValidationState, error) {
		return &validation.ValidationState{
			ObjectID:      objectID,
			ObjectKind:    objectKind,
			FilePath:      filePath,
			LastValidated: time.Now(),
			Issues: []validation.ValidationIssue{
				{
					Tier:        1,
					Category:    "test",
					Message:     "Test issue",
					AutoFixable: false,
					DetectedAt:  time.Now(),
				},
			},
		}, nil
	}
	testValidator.SetValidationFunc(validationFunc)

	// Set result callback to signal completion of tasks deterministically
	taskDone := make(chan struct{}, 5)
	testValidator.SetResultCallback(func(state *validation.ValidationState, err error) {
		taskDone <- struct{}{}
	})

	if err := testValidator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	t.Cleanup(func() {
		_ = testValidator.Stop()
		testkit.ScrubProjectRootForTempCleanup(tmpDir, 40, 25*time.Millisecond)
	})

	// Create test files and enqueue multiple tasks
	const numTasks = 5
	for i := 0; i < numTasks; i++ {
		testContent := fmt.Sprintf("id: TEST-%d\nkind: backlog_item\ntitle: Test %d", i, i)
		testFile := testkit.WriteTestObjectStandalone(t, projectRoot, testContent)
		testValidator.Enqueue(fmt.Sprintf("TEST-%d", i), "backlog_item", testFile, 1)
	}

	// Wait for processing via channel signaling with resilient timeout
	timeout := time.After(5 * time.Second)
	for i := 0; i < numTasks; i++ {
		select {
		case <-taskDone:
		case <-timeout:
			t.Fatalf("timed out waiting for task %d to complete under runner load", i)
		}
	}

	// Check that all tasks were processed
	total, _, _, queueSize := testValidator.GetValidationStats()
	t.Logf("Validation stats: total=%d, queueSize=%d", total, queueSize)

	if queueSize != 0 {
		t.Errorf("Expected queueSize=0, got %d", queueSize)
	}
	if total != numTasks {
		t.Errorf("Expected total=%d, got %d", numTasks, total)
	}

	// Verify cached states are present and populated
	allStates := testValidator.GetAllCachedStates()
	if len(allStates) != numTasks {
		t.Errorf("Expected %d cached states, got %d", numTasks, len(allStates))
	}
}
