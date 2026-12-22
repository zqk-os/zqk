package validation

// Tests that set ZQK_TEST_ROOT must not use t.Parallel(): the env var is process-global.
// BLI-177483 inventory: registerZQKTestRootForTest → RunIsolatedRootStrip (zqk_test_root_teardown_test.go).

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// TestAsyncValidator_Stop_NoDeadlock tests that Stop() doesn't deadlock
// even when called concurrently with other operations
func TestAsyncValidator_Stop_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 4, time.Hour)
	validator.SetTimeouts(2*time.Second, 1*time.Second) // Short timeouts for testing

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}

	// Enqueue many tasks to create realistic load
	for i := 0; i < 100; i++ {
		_ = validator.Enqueue(
			"TEST-"+filepath.Base(t.TempDir())+"-"+string(rune(i)),
			"test_object",
			"test.yaml",
			1,
		)
	}

	// Wait deterministically for workers to start processing
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0 || validator.GetPendingCount() < 100
	}, 2*time.Second, 5*time.Millisecond, "validator workers did not start processing")

	// Test concurrent Stop() calls - should be idempotent and not deadlock
	stopDone := make(chan error, 3)
	var wg sync.WaitGroup

	// Call Stop() from multiple goroutines concurrently
	for i := 0; i < 3; i++ {
		i := i
		goroutinelabels.NewGoroutine(fmt.Sprintf("test_validator_stop_%d", i), fmt.Sprintf("stopping validator %d in deadlock test", i)).
			WithWaitGroup(&wg).
			StartSimple(func() {
				// Stop should be idempotent and not deadlock
				err := validator.Stop()
				stopDone <- err
			})
	}

	// Also try concurrent operations while stopping
	goroutinelabels.NewGoroutine("test_validator_stats", "getting validator stats during stop in deadlock test").
		WithWaitGroup(&wg).
		StartSimple(func() {
			// Try to get stats while stopping
			for i := 0; i < 10; i++ {
				_, _, _, _ = validator.GetValidationStats()
				runtime.Gosched()
			}
		})

	// Wait for all goroutines with timeout
	done := make(chan struct{})
	goroutinelabels.StartTestGoroutine("test_wait_collector", "waiting for test goroutines in deadlock test", func() {
		wg.Wait()
		close(done)
	})

	select {
	case <-done:
		// All goroutines completed - no deadlock
		t.Log("✅ No deadlock detected - all goroutines completed")
	case <-time.After(5 * time.Second):
		t.Fatal("❌ DEADLOCK DETECTED: Stop() or concurrent operations hung for >5 seconds")
	}

	// Check that Stop() returned successfully
	// Note: Stop() uses sync.Once, so all concurrent calls should return quickly
	// but only one actually performs the stop operation
	stopCount := 0
	timeout := time.After(3 * time.Second)
	for stopCount < 3 {
		select {
		case err := <-stopDone:
			if err != nil {
				t.Errorf("Stop() returned error: %v", err)
			}
			stopCount++
		case <-timeout:
			t.Errorf("Only %d Stop() calls completed within timeout (expected 3)", stopCount)
			return
		}
	}
	if stopCount != 3 {
		t.Errorf("Expected 3 Stop() calls to complete, got %d", stopCount)
	}
}

// TestAsyncValidator_ProgressChannel_NoDeadlock tests that progress channel
// operations don't deadlock with concurrent access
func TestAsyncValidator_ProgressChannel_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 4, time.Hour)

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	// Enqueue many tasks
	for i := 0; i < 200; i++ {
		_ = validator.Enqueue(
			"TEST-"+filepath.Base(t.TempDir())+"-"+string(rune(i)),
			"test_object",
			"test.yaml",
			1,
		)
	}

	// Start multiple goroutines reading from progress channel
	// This simulates the drain goroutine + ticker loop scenario
	ctx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), 3*time.Second)
	defer cancel()

	progressChan := validator.GetProgress()
	var wg sync.WaitGroup
	readers := 3

	// Multiple readers (simulating ticker loop checking progress)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("validation_test", "progress reader").StartSimple(func() {
			func(readerID int) {
				defer wg.Done()
				readCount := 0
				for {
					select {
					case <-ctx.Done():
						t.Logf("Reader %d: context done, read %d messages", readerID, readCount)
						return
					case progress, ok := <-progressChan:
						if !ok {
							t.Logf("Reader %d: channel closed, read %d messages", readerID, readCount)
							return
						}
						readCount++
						// Simulate some processing
						_ = progress.Status
						_ = progress.CurrentObject
					}
				}
			}(i)
		})
	}

	// Wait for readers with timeout
	done := make(chan struct{})
	goroutinelabels.StartTestGoroutine("test_wait_collector", "waiting for readers in deadlock test", func() {
		wg.Wait()
		close(done)
	})

	select {
	case <-done:
		t.Log("✅ No deadlock detected - all progress readers completed")
	case <-time.After(5 * time.Second):
		t.Fatal("❌ DEADLOCK DETECTED: Progress channel readers hung for >5 seconds")
	}
}

// TestAsyncValidator_ConcurrentOperations_NoDeadlock tests that concurrent
// operations (Enqueue, GetCachedState, GetValidationStats) don't deadlock
func TestAsyncValidator_ConcurrentOperations_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 4, time.Hour)

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}
	defer func() { _ = validator.Stop() }() //nolint:errcheck // Test cleanup

	ctx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), 2*time.Second)
	defer cancel()

	var wg sync.WaitGroup

	// Concurrent Enqueue operations
	goroutinelabels.NewGoroutine("test_concurrent_enqueue", "enqueuing tasks concurrently in deadlock test").
		WithWaitGroup(&wg).
		StartWithContext(ctx, func(ctx context.Context) error {
			for i := 0; i < 100; i++ {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
					_ = validator.Enqueue(
						"TEST-ENQ-"+string(rune(i)),
						"test_object",
						"test.yaml",
						1,
					)
					runtime.Gosched()
				}
			}
			return nil
		})

	// Concurrent GetCachedState operations
	wg.Add(1)
	goroutinelabels.NewGoroutine("validation_test", "concurrent get cached state").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			select {
			case <-ctx.Done():
				return
			default:
				_, _ = validator.GetCachedState("TEST-ENQ-" + string(rune(i)))
				runtime.Gosched()
			}
		}
	})

	// Concurrent GetValidationStats operations
	wg.Add(1)
	goroutinelabels.NewGoroutine("validation_test", "concurrent get validation stats").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			select {
			case <-ctx.Done():
				return
			default:
				_, _, _, _ = validator.GetValidationStats()
				runtime.Gosched()
			}
		}
	})

	// Concurrent GetAllCachedStates operations
	wg.Add(1)
	goroutinelabels.NewGoroutine("validation_test", "concurrent get all cached states").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			select {
			case <-ctx.Done():
				return
			default:
				_ = validator.GetAllCachedStates()
				runtime.Gosched()
			}
		}
	})

	// Wait for all operations with timeout
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("validation_test", "wait for completion").StartSimple(func() {
		wg.Wait()
		close(done)
	})

	select {
	case <-done:
		t.Log("✅ No deadlock detected - all concurrent operations completed")
	case <-time.After(5 * time.Second):
		t.Fatal("❌ DEADLOCK DETECTED: Concurrent operations hung for >5 seconds")
	}
}

// TestAsyncValidator_Stop_WithActiveWorkers_NoDeadlock tests that Stop()
// doesn't deadlock when workers are actively processing
func TestAsyncValidator_Stop_WithActiveWorkers_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 4, time.Hour)
	validator.SetTimeouts(2*time.Second, 1*time.Second) // Short timeouts for testing

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}

	// Enqueue many tasks to keep workers busy
	for i := 0; i < 500; i++ {
		_ = validator.Enqueue(
			"TEST-"+filepath.Base(t.TempDir())+"-"+string(rune(i)),
			"test_object",
			"test.yaml",
			1,
		)
	}

	// Wait deterministically for workers to start processing
	require.Eventually(t, func() bool {
		return validator.GetWorkerCount() > 0 || validator.GetPendingCount() < 500
	}, 2*time.Second, 5*time.Millisecond, "validator workers did not start processing")

	// Stop while workers are active - should not deadlock
	stopStart := time.Now()
	stopErr := validator.Stop()
	stopDuration := time.Since(stopStart)

	if stopErr != nil {
		t.Errorf("Stop() returned error: %v", stopErr)
	}

	// Stop should complete within timeout (2s worker timeout + 1s cache timeout + buffer)
	maxExpectedDuration := 4 * time.Second
	if stopDuration > maxExpectedDuration {
		t.Errorf("❌ Stop() took too long (%v), possible deadlock or hang", stopDuration)
	} else {
		t.Logf("✅ Stop() completed in %v (expected < %v)", stopDuration, maxExpectedDuration)
	}
}

// TestAsyncValidator_MultipleStopCalls_NoDeadlock tests that calling Stop()
// multiple times doesn't deadlock (should be idempotent)
func TestAsyncValidator_MultipleStopCalls_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 4, time.Hour)
	validator.SetTimeouts(1*time.Second, 500*time.Millisecond)

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}

	// Stop once
	err1 := validator.Stop()
	if err1 != nil {
		t.Errorf("First Stop() returned error: %v", err1)
	}

	// Stop again (should be idempotent)
	err2 := validator.Stop()
	if err2 != nil {
		t.Errorf("Second Stop() returned error: %v", err2)
	}

	// Stop a third time
	err3 := validator.Stop()
	if err3 != nil {
		t.Errorf("Third Stop() returned error: %v", err3)
	}

	// All should complete quickly (no deadlock)
	t.Log("✅ Multiple Stop() calls completed without deadlock")
}

// TestAsyncValidator_ProgressChannelClose_NoDeadlock tests that closing
// the progress channel doesn't cause deadlocks in readers
func TestAsyncValidator_ProgressChannelClose_NoDeadlock(t *testing.T) {
	testRoot := registerZQKTestRootForTest(t)

	validator := NewAsyncValidator(pkgctx.NewSystemContext(), testRoot, 2, time.Hour)

	// Start validator
	if err := validator.Start(); err != nil {
		t.Fatalf("failed to start validator: %v", err)
	}

	progressChan := validator.GetProgress()
	validatorCtx := validator.GetContext() // Get context to detect Stop()

	// Start multiple readers and wait until all are active before stopping
	var wg sync.WaitGroup
	var readersReady sync.WaitGroup
	readers := 5
	readersReady.Add(readers)

	for i := 0; i < readers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("validation_test", "progress reader close test").StartSimple(func() {
			func(readerID int) {
				defer wg.Done()
				readCount := 0
				readersReady.Done()

				for {
					select {
					case progress, ok := <-progressChan:
						if !ok {
							// Channel closed - should exit gracefully
							t.Logf("Reader %d: channel closed after %d reads", readerID, readCount)
							return
						}
						readCount++
						_ = progress
					case <-validatorCtx.Done():
						// Validator context cancelled (Stop() was called) - exit
						// Channel should be closed soon, but don't wait for it
						t.Logf("Reader %d: validator stopped after %d reads", readerID, readCount)
						return
					}
				}
			}(i)
		})
	}

	// Wait deterministically for all readers to be ready, then stop (which closes the channel)
	readersReady.Wait()
	stopStart := time.Now()
	stopErr := validator.Stop()
	stopDuration := time.Since(stopStart)

	if stopErr != nil {
		t.Errorf("Stop() returned error: %v", stopErr)
	}

	// Wait for all readers to finish (should exit when channel closes)
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("validation_test", "wait for readers").StartSimple(func() {
		wg.Wait()
		close(done)
	})

	select {
	case <-done:
		t.Logf("✅ All readers exited gracefully after channel close (Stop took %v)", stopDuration)
	case <-time.After(3 * time.Second):
		t.Fatal("❌ DEADLOCK DETECTED: Readers didn't exit after channel close")
	}
}
