package storage

import (
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

// TestHashRegistry_TimerVsContext tests if context cancellation is seen when waiting on timer
func TestHashRegistry_TimerVsContext(t *testing.T) {
	tmpDir := t.TempDir()
	kindDir := tmpDir

	ctx := pkgctx.NewSystemContext()
	registry := NewHashRegistry(ctx, "test_kind", kindDir)

	// Start a save to trigger worker; Save() returns once the initial batch has flushed
	// and the worker transitions back to waiting on the idle timer and context cancellation.
	registry.SetHash("test.yaml", "hash123")
	if err := registry.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Verify worker is running
	if registry.workerRunning.Load() == 0 {
		t.Fatal("Worker should be running")
	}

	// Cancel context while worker is waiting on idle timer (5 minutes)
	if err := registry.InitiateShutdown(); err != nil {
		t.Fatalf("InitiateShutdown failed: %v", err)
	}

	// Worker should exit immediately, not wait 5 minutes
	exitTimer := time.NewTimer(500 * time.Millisecond)
	defer exitTimer.Stop()
	exitTicker := time.NewTicker(10 * time.Millisecond)
	defer exitTicker.Stop()
	for {
		if registry.workerRunning.Load() == 0 {
			t.Log("Worker exited successfully within 500ms")
			return
		}
		select {
		case <-exitTimer.C:
			t.Fatal("Worker did not exit within 500ms - it's waiting on the 5-minute idle timer instead of seeing context cancellation")
		case <-exitTicker.C:
		}
	}
}
