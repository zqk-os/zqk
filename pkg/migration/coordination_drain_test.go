package migration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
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

type blockingAuditStorageProvider struct {
	storage.ObjectStorageProvider
	createEntered chan struct{}
	releaseCreate chan struct{}
	enterOnce     sync.Once
	completed     atomic.Bool
}

func (b *blockingAuditStorageProvider) Create(ctx context.Context, _ *storage.SecurityContext, _ map[string]any) error {
	b.enterOnce.Do(func() { close(b.createEntered) })
	select {
	case <-b.releaseCreate:
	case <-ctx.Done():
		return ctx.Err()
	}
	b.completed.Store(true)
	return nil
}

func TestDrainMigrationEvents_WaitsForCoordinatorAsyncRouters(t *testing.T) {
	// This test verifies that DrainMigrationEvents waits for an in-flight
	// coordinator audit writer. Go tests disable that audit emission by default.
	// The migration emitter runs on its own goroutine, so the inline audit write
	// used by opted-in tests still leaves the writer in flight for drain.
	t.Setenv(metricsrecording.AsyncAuditMetricsEventsEnv(), "1")

	tmpDir := t.TempDir()
	fs, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterTempProjectTeardown(t, tmpDir, fs)
	t.Cleanup(func() { DrainMigrationEvents(tmpDir) })

	blocking := &blockingAuditStorageProvider{
		ObjectStorageProvider: fs,
		createEntered:         make(chan struct{}),
		releaseCreate:         make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(blocking.releaseCreate) }) }
	t.Cleanup(release)

	emitMigrationEventViaCoordinator(
		context.Background(),
		tmpDir,
		blocking,
		"op-block-1",
		"migration_execute",
		"failed",
		"MIG-BLOCK-1",
		map[string]any{"case": "async_audit_router"},
		errors.New("synthetic migration error"),
		5*time.Millisecond,
		"human",
	)

	enterTimer := time.NewTimer(15 * time.Second)
	defer enterTimer.Stop()
	select {
	case <-blocking.createEntered:
	case <-enterTimer.C:
		t.Fatal("timed out waiting for async audit router to enter storage.Create")
	}

	drainDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test_migration_drain", "awaiting DrainMigrationEvents").
		StartSimple(func() {
			defer close(drainDone)
			DrainMigrationEvents(tmpDir)
		})

	holdTimer := time.NewTimer(50 * time.Millisecond)
	defer holdTimer.Stop()
	select {
	case <-drainDone:
		t.Fatal("DrainMigrationEvents returned while coordinator async audit writer was still in-flight")
	case <-holdTimer.C:
	}

	release()

	doneTimer := time.NewTimer(15 * time.Second)
	defer doneTimer.Stop()
	select {
	case <-drainDone:
	case <-doneTimer.C:
		t.Fatal("timed out waiting for DrainMigrationEvents after releasing async audit writer")
	}

	if !blocking.completed.Load() {
		t.Fatal("expected async audit writer to finish before DrainMigrationEvents returned")
	}
	if got := inFlightMigrationEvents(tmpDir); got != 0 {
		t.Fatalf("expected 0 in-flight migration events after DrainMigrationEvents, got %d", got)
	}
}
