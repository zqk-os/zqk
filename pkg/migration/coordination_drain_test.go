package migration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestDrainMigrationEvents_DrainsAsyncWritersBeforeTempDirCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	fs, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterTempProjectTeardown(t, tmpDir, fs)
	t.Cleanup(func() { DrainMigrationEvents(tmpDir) })

	ctx := context.Background()
	for i := 0; i < 12; i++ {
		var emitErr error
		status := "completed"
		if i%3 == 0 {
			emitErr = errors.New("synthetic migration error")
			status = "failed"
		}
		emitMigrationEventViaCoordinator(
			ctx,
			tmpDir,
			fs,
			fmt.Sprintf("op-drain-%d", i),
			"migration_execute",
			status,
			fmt.Sprintf("MIG-DRAIN-%d", i),
			map[string]any{"iteration": i},
			emitErr,
			5*time.Millisecond,
			"human",
		)
	}

	DrainMigrationEvents(tmpDir)
	if got := inFlightMigrationEvents(tmpDir); got != 0 {
		t.Fatalf("expected 0 in-flight migration events after DrainMigrationEvents, got %d", got)
	}
}

func TestExecutorDrain_NilSafeAndDrainsAfterExecute(t *testing.T) {
	var nilExec *Executor
	nilExec.Drain()
	DrainMigrationEvents("")
	DrainAllMigrationEvents()

	tmpDir := t.TempDir()
	fs, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterTempProjectTeardown(t, tmpDir, fs)

	logger := logging.GetLoggerFromProfile("test")
	exec := NewExecutor(fs, tmpDir, logger)
	t.Cleanup(exec.Drain)

	spec := &Spec{
		SchemaVersion: "2.0.0",
		ID:            "MIG-DRAIN-EXEC",
		Name:          "Drain Regression Spec",
		Steps: []Step{
			{
				ID:     "scan",
				Type:   "scan_files",
				Config: map[string]any{"directory": "."},
			},
		},
	}

	if _, err := exec.Execute(context.Background(), spec, ExecutionOptions{}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	exec.Drain()
	if got := inFlightMigrationEvents(tmpDir); got != 0 {
		t.Fatalf("expected 0 in-flight migration events after Executor.Drain, got %d", got)
	}
}
