package storage

import (
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// TestHashRegistry_ContextCancellationTiming tests deterministic context cancellation behavior
// for both an in-flight save waiting in the batch window and a pre-cancelled registry.
func TestHashRegistry_ContextCancellationTiming(t *testing.T) {
	t.Run("in_flight_save_cancelled_during_batch_wait", func(t *testing.T) {
		tmpDir := t.TempDir()

		ctx := pkgctx.NewSystemContext()
		registry := NewHashRegistry(ctx, "test_kind", tmpDir)
		// Override the default 5ms batch timeout so CI scheduling jitter cannot flush
		// the batch and complete Save() before InitiateShutdown() cancels the context.
		registry.batchTimeout = 10 * time.Second

		// Start a save to trigger worker
		registry.SetHash("test.yaml", "hash123")

		// Start save in goroutine so we can cancel while it's waiting in the batch window
		saveDone := make(chan error, 1)
		goroutinelabels.NewGoroutine("storage_test", "background save during cancellation test").StartSimple(func() {
			saveDone <- registry.Save()
		})

		// Wait deterministically for worker to start
		startTimer := time.NewTimer(1 * time.Second)
		defer startTimer.Stop()
		startTicker := time.NewTicker(time.Millisecond)
		defer startTicker.Stop()
		for registry.workerRunning.Load() == 0 {
			select {
			case <-startTimer.C:
				t.Fatal("Worker should be running")
			case <-startTicker.C:
			}
		}

		// Cancel context (simulates InitiateShutdown)
		_ = registry.InitiateShutdown() //nolint:errcheck // Test helper - error handling not needed

		// Wait for save to fail promptly due to context cancellation
		select {
		case err := <-saveDone:
			if err == nil {
				t.Error("Save should fail when context is cancelled")
			}
			t.Logf("Save returned: %v", err)
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Save did not return within 500ms - worker is stuck!")
		}

		// Wait deterministically for worker to exit cleanly
		exitTimer := time.NewTimer(500 * time.Millisecond)
		defer exitTimer.Stop()
		exitTicker := time.NewTicker(5 * time.Millisecond)
		defer exitTicker.Stop()
		for {
			if registry.workerRunning.Load() == 0 {
				t.Log("Worker exited successfully")
				return
			}
			select {
			case <-exitTimer.C:
				t.Error("Worker did not exit within 500ms after context cancellation")
				return
			case <-exitTicker.C:
			}
		}
	})

	t.Run("pre_cancelled_context_fails_immediately", func(t *testing.T) {
		tmpDir := t.TempDir()

		ctx := pkgctx.NewSystemContext()
		registry := NewHashRegistry(ctx, "test_kind_precancelled", tmpDir)
		registry.SetHash("test.yaml", "hash123")

		_ = registry.InitiateShutdown() //nolint:errcheck // Test helper - error handling not needed

		if err := registry.Save(); err == nil {
			t.Error("Save should fail immediately when context is already cancelled")
		}
		if registry.workerRunning.Load() != 0 {
			t.Error("Worker should not be started when context is already cancelled")
		}
	})
}
