package asynccheck

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type blockingLoggingRouter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingLoggingRouter) Emit(_ context.Context, _ *coordination.EventContext) error {
	r.once.Do(func() {
		close(r.started)
	})
	<-r.release
	return nil
}

func TestExtractIDFromContentWithSem_ContentionAndCancelBoundaries(t *testing.T) {
	tmpDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")
	casHash := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	casFile := filepath.Join(tmpDir, casHash+".yaml")
	require.NoError(t, fileutil.WriteFile(casFile, []byte("id: CAS-CONTENDED-001\n"), paths.FilePerm600))

	// Saturate extractObjectIDReadSem to force deterministic contention and cancel paths.
	capSem := cap(extractObjectIDReadSem)
	for i := 0; i < capSem; i++ {
		extractObjectIDReadSem <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < capSem; i++ {
			<-extractObjectIDReadSem
		}
	})

	// 1. Cancelled context aborts immediately while waiting for semaphore slot.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	gotCancel := ExtractObjectIDFromFileWithContext(cancelCtx, casFile, "criteria", logger)
	assert.Empty(t, gotCancel)

	// 2. Non-cancelled context hits the 50ms contention timer and logs first skipped read.
	prevSkipped := atomic.SwapUint64(&extractObjectIDSkippedReads, 0)
	t.Cleanup(func() {
		atomic.StoreUint64(&extractObjectIDSkippedReads, prevSkipped)
	})

	gotContended := ExtractObjectIDFromFileWithContext(context.Background(), casFile, "criteria", logger)
	assert.Empty(t, gotContended)
	assert.GreaterOrEqual(t, atomic.LoadUint64(&extractObjectIDSkippedReads), uint64(1))
}

func TestDiscovery_BudgetEnabledEmptyIDsReadDirErrorsAndWalkCancel(t *testing.T) {
	prevBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 128}))
	t.Cleanup(func() {
		goroutinelabels.SetDefaultBudget(prevBudget)
	})

	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	logger := logging.GetLoggerFromProfile("system")

	// 1. ExtractObjectIDFromFileWithContext with active default budget.
	casHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	casFile := filepath.Join(tmpDir, casHash+".yaml")
	require.NoError(t, fileutil.WriteFile(casFile, []byte("id: GOAL-BUDGET-1\n"), paths.FilePerm600))
	assert.Equal(t, "GOAL-BUDGET-1", ExtractObjectIDFromFileWithContext(context.Background(), casFile, "goal", logger))

	// 2. DeduplicateFilesByObjectID preserves entries with empty ObjectID while dropping duplicates.
	deduped := DeduplicateFilesByObjectID([]ScannedFile{
		{ObjectID: "", Kind: "goal", Path: "/empty/1"},
		{ObjectID: "GOAL-1", Kind: "goal", Path: "/a/1"},
		{ObjectID: "GOAL-1", Kind: "goal", Path: "/a/dup"},
		{ObjectID: "", Kind: "goal", Path: "/empty/2"},
	}, logger)
	require.Len(t, deduped, 3)
	assert.Empty(t, deduped[0].ObjectID)
	assert.Equal(t, "GOAL-1", deduped[1].ObjectID)
	assert.Empty(t, deduped[2].ObjectID)

	// 3. indexFileExists with active budget for missing and existing index paths.
	idxPath := filepath.Join(tmpDir, ".goal.index")
	exists, idxErr := indexFileExists(context.Background(), idxPath)
	require.NoError(t, idxErr)
	assert.False(t, exists)
	require.NoError(t, fileutil.WriteFile(idxPath, []byte("{}"), paths.FilePerm600))
	exists, idxErr = indexFileExists(context.Background(), idxPath)
	require.NoError(t, idxErr)
	assert.True(t, exists)

	// 4. readDateBucketDirs missing dir returns empty slice, cancelled ctx returns context.Canceled.
	buckets, bucketErr := readDateBucketDirs(context.Background(), filepath.Join(tmpDir, "missing-dir"))
	require.NoError(t, bucketErr)
	assert.Empty(t, buckets)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, cancelledErr := readDateBucketDirs(cancelledCtx, tmpDir)
	require.ErrorIs(t, cancelledErr, context.Canceled)

	// 5. scanFromFilesystemWalk skips CAS yaml files with no id field and exercises budget hooks.
	walkDir := filepath.Join(tmpDir, "walk_target")
	require.NoError(t, fileutil.MkdirAll(walkDir, paths.DirPerm750))
	noIDHash := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	require.NoError(t, fileutil.WriteFile(filepath.Join(walkDir, noIDHash+".yaml"), []byte("title: missing id\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(walkDir, "GOAL-VALID.yaml"), []byte("id: GOAL-VALID\n"), paths.FilePerm600))

	walkFiles, walkErr := scanFromFilesystemWalk(context.Background(), walkDir, "goal", logger)
	require.NoError(t, walkErr)
	require.Len(t, walkFiles, 1)
	assert.Equal(t, "GOAL-VALID", walkFiles[0].ObjectID)

	// 6. scanFromFilesystemWalk with cancelled context hits timeout/cancel handling branch.
	_, walkCancelErr := scanFromFilesystemWalk(cancelledCtx, walkDir, "goal", logger)
	require.ErrorIs(t, walkCancelErr, context.Canceled)
}

type stubStorageProvider struct {
	storage.ObjectStorageProvider
}

func newTempProjectRoot(t *testing.T) string {
	t.Helper()
	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpDir), paths.DirPerm750))
	return tmpDir
}

func TestProgressAndCoordinator_NilCtxAndCancelledEmitters(t *testing.T) {
	tmpDir := newTempProjectRoot(t)

	// Nil context defaults to context.Background() without panicking.
	var nilCtx context.Context
	require.NotPanics(t, func() {
		EmitCheckProgressEventViaCoordinator(
			nilCtx, tmpDir, nil, "op-nil-ctx", ProgressEventTypeProgress,
			1, 4, 1, 0, 3, "nil ctx check", "system",
		)
	})

	// Cancelled context exercises emitErr != nil branches across all three emitters.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NotPanics(t, func() {
		EmitCheckProgressEventViaCoordinator(
			cancelledCtx, tmpDir, nil, "op-cancelled", ProgressEventTypeProgress,
			2, 10, 2, 0, 8, "cancelled progress", "system",
		)
		EmitAsyncRouterEventViaCoordinator(
			cancelledCtx, tmpDir, nil, "worker-cancelled", "worker_batch",
			"success", 2, 5, 0, time.Second,
		)
		EmitAsyncValidatorEventViaCoordinator(
			cancelledCtx, tmpDir, nil, "op-val-cancelled", "validation_warn",
			"GOAL-1", "cancelled validator", nil, SeverityMedium, "system",
		)
	})

	require.NoError(t, DrainCoordinatorsForProject(tmpDir, 5*time.Second))
}

func TestProgressAndCoordinator_ConcurrentSlotInitialization(t *testing.T) {
	tmpDir := newTempProjectRoot(t)
	var sp storage.ObjectStorageProvider = &stubStorageProvider{}

	raceRoot := filepath.Join(tmpDir, "race_root")
	const workers = 8
	startCh := make(chan struct{})
	runCtx := context.Background()
	var wg sync.WaitGroup
	withResults := make([]*coordination.Coordinator, workers)
	withoutResults := make([]*coordination.Coordinator, workers)

	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(2)
		goroutinelabels.NewGoroutine("asynccheck_test", "concurrent coordinator with storage").
			WithContext(runCtx).
			StartSimple(func() {
				defer wg.Done()
				<-startCh
				withResults[idx] = newCoordinatorForProject(raceRoot, sp)
			})
		goroutinelabels.NewGoroutine("asynccheck_test", "concurrent coordinator without storage").
			WithContext(runCtx).
			StartSimple(func() {
				defer wg.Done()
				<-startCh
				withoutResults[idx] = newCoordinatorForProject(raceRoot, nil)
			})
	}
	close(startCh)
	wg.Wait()

	require.NotNil(t, withResults[0])
	require.NotNil(t, withoutResults[0])
	for i := 1; i < workers; i++ {
		assert.Same(t, withResults[0], withResults[i])
		assert.Same(t, withoutResults[0], withoutResults[i])
	}

	// Empty projectRoot drains all tracked coordinators across both slots.
	require.NoError(t, DrainCoordinatorsForProject("", 5*time.Second))
}

func TestProgressAndCoordinator_DrainTimeoutPropagation(t *testing.T) {
	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	blockRouter := &blockingLoggingRouter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	blockCoord := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter: blockRouter,
	})
	blockRoot := filepath.Join(tmpDir, "blocked_drain_root")
	blockKey := filepath.Clean(blockRoot)

	projectCoordinatorsMu.Lock()
	projectCoordinators[blockKey] = &projectCoordinatorSlot{
		withoutStorage: blockCoord,
	}
	projectCoordinatorsMu.Unlock()

	t.Cleanup(func() {
		close(blockRouter.release)
		if drainErr := blockCoord.Drain(5 * time.Second); drainErr != nil {
			t.Errorf("blocked coordinator cleanup drain failed: %v", drainErr)
		}
	})

	EmitCheckProgressEventViaCoordinator(
		context.Background(), blockRoot, nil, "op-block", ProgressEventTypeProgress,
		1, 2, 1, 0, 1, "blocking drain test", "system",
	)
	select {
	case <-blockRouter.started:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking logging router did not start")
	}

	require.Error(t, DrainCoordinatorsForProject(blockRoot, 10*time.Millisecond))
}
