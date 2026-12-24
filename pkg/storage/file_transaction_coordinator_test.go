package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/storage/file"
)

type mockLockHandle struct {
	path     string
	released bool
	mu       sync.Mutex
}

func (h *mockLockHandle) Release() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.released = true
	return nil
}

func (h *mockLockHandle) IsLocked() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.released
}

type mockLockStrategy struct {
	failOnPath string
	handles    map[string]*mockLockHandle
	mu         sync.Mutex
}

func newMockLockStrategy() *mockLockStrategy {
	return &mockLockStrategy{
		handles: make(map[string]*mockLockHandle),
	}
}

func (s *mockLockStrategy) AcquireLock(lockPath string, timeout time.Duration) (file.LockHandle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failOnPath != "" && lockPath == s.failOnPath {
		return nil, errors.New("simulated lock acquisition failure")
	}
	handle := &mockLockHandle{path: lockPath}
	s.handles[lockPath] = handle
	return handle, nil
}

func (s *mockLockStrategy) CleanupStaleLocks(lockPath string) error {
	return nil
}

func (s *mockLockStrategy) Name() string {
	return "mock"
}

const auditEventBufferPeriodicFlushFunc = "github.com/zqk-os/zqk/pkg/storage.(*AuditEventBuffer).periodicFlush"

// storageGoleakOptions returns goleak options that tolerate the lazily initialized
// process-wide AuditEventBuffer periodicFlush singleton goroutine while still failing
// closed on any other unexpected goroutine leaks.
func storageGoleakOptions(extra ...goleak.Option) []goleak.Option {
	opts := make([]goleak.Option, 0, len(extra)+1)
	opts = append(opts, goleak.IgnoreTopFunction(auditEventBufferPeriodicFlushFunc))
	opts = append(opts, extra...)
	return opts
}

// newTestCoordinator creates a FileTransactionCoordinator backed by a mockLockStrategy.
func newTestCoordinator(projectRoot string) *FileTransactionCoordinator {
	return NewFileTransactionCoordinator(projectRoot, newMockLockStrategy())
}

// newFailingTestCoordinator creates a FileTransactionCoordinator and its mock strategy configured to fail on failOnPath.
func newFailingTestCoordinator(projectRoot, failOnPath string) (*FileTransactionCoordinator, *mockLockStrategy) {
	strategy := newMockLockStrategy()
	strategy.failOnPath = failOnPath
	return NewFileTransactionCoordinator(projectRoot, strategy), strategy
}

// assertLockedFileCount verifies the coordinator's current locked file count.
func assertLockedFileCount(t *testing.T, coord *FileTransactionCoordinator, want int) {
	t.Helper()
	got := len(coord.GetLockedFiles())
	if got != want {
		t.Fatalf("expected %d locked files, got %d", want, got)
	}
}

// runConcurrentCoordinatorLockCycle runs concurrent AcquireLocks/ReleaseLocks workers on a shared path.
func runConcurrentCoordinatorLockCycle(t *testing.T, coord *FileTransactionCoordinator, ctx context.Context, filePath string, workers int, label string, beforeLock func()) {
	t.Helper()
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine(label, "concurrent file transaction coordinator test").
			StartSimple(func() {
				defer wg.Done()
				if beforeLock != nil {
					beforeLock()
				}
				if err := coord.AcquireLocks(ctx, []string{filePath}, time.Second); err != nil {
					t.Errorf("AcquireLocks failed: %v", err)
				}
				if err := coord.ReleaseLocks(ctx); err != nil {
					t.Errorf("ReleaseLocks failed: %v", err)
				}
			})
	}
	wg.Wait()
}

// TestFileTransactionCoordinator_AcquireAndRelease tests standard happy path locking and unlocking.
func TestFileTransactionCoordinator_AcquireAndRelease(t *testing.T) {
	defer goleak.VerifyNone(t, storageGoleakOptions(goleak.IgnoreCurrent())...)
	coord := newTestCoordinator("/test/project")

	ctx := context.Background()
	files := []string{"/test/project/fileA.json", "/test/project/fileB.json"}

	if err := coord.AcquireLocks(ctx, files, 5*time.Second); err != nil {
		t.Fatalf("AcquireLocks failed unexpectedly: %v", err)
	}
	assertLockedFileCount(t, coord, 2)

	for _, f := range files {
		if !coord.IsLocked(f) {
			t.Errorf("expected file %s to be locked", f)
		}
	}

	if err := coord.ReleaseLocks(ctx); err != nil {
		t.Fatalf("ReleaseLocks failed: %v", err)
	}
	assertLockedFileCount(t, coord, 0)
}

// TestFileTransactionCoordinator_AcquireFailureRollback tests BLI-CEF-CON-001:
// on lock failure, previously acquired locks are released safely under coordinator mutex.
func TestFileTransactionCoordinator_AcquireFailureRollback(t *testing.T) {
	defer goleak.VerifyNone(t, storageGoleakOptions(goleak.IgnoreCurrent())...)
	// Set failure on the second file in sorted order
	coord, strategy := newFailingTestCoordinator("/test/project", "/test/project/fileB.json.txn.lock")

	files := []string{"/test/project/fileA.json", "/test/project/fileB.json"}
	if err := coord.AcquireLocks(context.Background(), files, 5*time.Second); err == nil {
		t.Fatalf("expected AcquireLocks to fail, but succeeded")
	}

	// Verify that fileA's lock was acquired and then rolled back/released
	handleA := strategy.handles["/test/project/fileA.json.txn.lock"]
	if handleA == nil {
		t.Fatalf("expected lock handle for fileA to have been created")
	}
	if !handleA.released {
		t.Errorf("expected handle for fileA to be released on rollback")
	}
	assertLockedFileCount(t, coord, 0)
}

// TestFileTransactionCoordinator_ConcurrentTransactions tests concurrency safety under multiple goroutines.
func TestFileTransactionCoordinator_ConcurrentTransactions(t *testing.T) {
	defer goleak.VerifyNone(t, storageGoleakOptions(goleak.IgnoreCurrent())...)
	tempDir := t.TempDir()
	coord := newTestCoordinator(tempDir)
	runConcurrentCoordinatorLockCycle(t, coord, context.Background(), filepath.Join(tempDir, "shared.json"), 10, "test.concurrent.txn", nil)
}

// TestStorageGoleakOptions_StaticFloor verifies that storageGoleakOptions returns explicit
// options and ignores a freshly spawned AuditEventBuffer periodicFlush goroutine.
func TestStorageGoleakOptions_StaticFloor(t *testing.T) {
	currentLeaks := goleak.IgnoreCurrent()
	baseOpts := storageGoleakOptions()
	if len(baseOpts) != 1 {
		t.Fatalf("expected 1 base goleak option, got %d", len(baseOpts))
	}
	opts := storageGoleakOptions(currentLeaks)
	if len(opts) != 2 {
		t.Fatalf("expected 2 combined goleak options, got %d", len(opts))
	}

	buf := NewAuditEventBuffer(t.TempDir(), nil, DefaultAggregationRules())
	defer func() {
		if err := buf.Shutdown(); err != nil {
			t.Errorf("failed to shut down test audit event buffer: %v", err)
		}
	}()

	if err := goleak.Find(opts...); err != nil {
		t.Fatalf("expected storageGoleakOptions to ignore AuditEventBuffer.periodicFlush, got: %v", err)
	}
}

// TestStorageGoleakOptions_ConcurrentGlobalBuffer verifies that concurrent lock acquisition
// passes goleak verification even when GetGlobalAuditEventBuffer initializes after IgnoreCurrent.
func TestStorageGoleakOptions_ConcurrentGlobalBuffer(t *testing.T) {
	defer goleak.VerifyNone(t, storageGoleakOptions(goleak.IgnoreCurrent())...)
	if buf := GetGlobalAuditEventBuffer(); buf == nil {
		t.Fatal("expected non-nil global audit event buffer")
	}

	tempDir := t.TempDir()
	coord := newTestCoordinator(tempDir)

	runConcurrentCoordinatorLockCycle(
		t,
		coord,
		context.Background(),
		filepath.Join(tempDir, "shared.json"),
		8,
		"test.concurrent.txn.globalbuf",
		func() {
			if buf := GetGlobalAuditEventBuffer(); buf == nil {
				t.Error("expected non-nil global audit event buffer in worker")
			}
		},
	)
}

// TestStorageGoleakOptions_NegativeBoundary_DetectsRealLeak verifies that storageGoleakOptions
// still fails closed when a real non-singleton goroutine leaks.
func TestStorageGoleakOptions_NegativeBoundary_DetectsRealLeak(t *testing.T) {
	currentLeaks := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, storageGoleakOptions(currentLeaks)...)

	started := make(chan struct{})
	done := make(chan struct{})
	exited := make(chan struct{})

	goroutinelabels.NewGoroutine("test.goleak.negative", "intentional leak for negative boundary proof").
		StartSimple(func() {
			close(started)
			<-done
			close(exited)
		})

	<-started
	err := goleak.Find(storageGoleakOptions(currentLeaks)...)
	close(done)
	<-exited

	if err == nil {
		t.Fatal("expected goleak.Find with storageGoleakOptions to detect real leaked goroutine, got nil")
	}
}
