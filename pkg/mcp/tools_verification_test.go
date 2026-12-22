package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestHandleAgentTriggerVerificationTool_ExecutionAndCleanup(t *testing.T) {
	server := NewServer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	args := map[string]any{
		objects.FieldKeyTarget: "./pkg/concurrency/...",
	}

	res, err := server.handleAgentTriggerVerificationTool(ctx, args)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	msg, ok := res.(string)
	if !ok || !strings.Contains(msg, "Verification triggered in the background") {
		t.Fatalf("expected background trigger confirmation, got %v", res)
	}

	// Verify ProcessGroupManager deterministically tracks the spawned verification worker.
	pgm := server.GetProcessGroupManager()
	if pgm != nil {
		testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
			gCount, _ := pgm.GetProcessGroupStats()
			return gCount >= 1
		})
		defer func() {
			_ = pgm.Shutdown("test cleanup")
		}()
	}
}

func TestHandleAgentTriggerVerificationTool_ShutdownCleanup(t *testing.T) {
	server := NewServer()

	args := map[string]any{
		objects.FieldKeyTarget: "./pkg/storage/...",
	}

	_, err := server.handleAgentTriggerVerificationTool(context.Background(), args)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Shut down server process group manager once the verification worker has been spawned
	pgm := server.GetProcessGroupManager()
	if pgm != nil {
		testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
			gCount, _ := pgm.GetProcessGroupStats()
			return gCount >= 1
		})
		if err := pgm.Shutdown("test shutdown"); err != nil {
			t.Fatalf("pgm shutdown failed: %v", err)
		}
		// Wait deterministically for subprocesses to be unregistered
		testkit.Eventually(t, 10*time.Second, 20*time.Millisecond, func() bool {
			return pgm.GetStatus().SubprocessCount == 0
		})
	}
}
