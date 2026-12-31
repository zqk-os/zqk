package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave3BulkDeleteStubStorage struct {
	mockObjectStorage
	result *BulkResult
	err    error
}

func (s *wave3BulkDeleteStubStorage) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*BulkResult, error) {
	return s.result, s.err
}

type wave3DeleteTxStub struct {
	ObjectTransaction
	deleteErr error
	onDelete  func()
}

func (t *wave3DeleteTxStub) Delete(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ bool) error {
	if t.onDelete != nil {
		t.onDelete()
	}
	return t.deleteErr
}

func waitWave3JobCompleted(t *testing.T, mgr *BulkDeleteJobManager, expectedCompleted int64) {
	t.Helper()
	waitWave3Condition(t, 15*time.Second, func() bool {
		_, completed := mgr.GetJobManagerStats()
		return completed >= expectedCompleted
	}, "bulk delete async job completion")
}

func setupWave3BulkDeleteRefStorage(t *testing.T) (*FileObjectStorage, string) {
	t.Helper()
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() { resetReverseReferenceIndexSyncForTest(t) })

	root := t.TempDir()
	mustEnsureProcessSpecsLayout(t, root)
	BindReverseReferenceIndexProjectRoot(root)

	fos, err := NewFileObjectStorage(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if teardownErr := RunProjectTestTeardown(TempProjectTeardown(root, fos)); teardownErr != nil {
			t.Logf("bulk delete teardown: %v", teardownErr)
		}
	})
	return fos, root
}

func TestStorageWave3_DependencyGraph_OrderCyclesAndLeafCheck(t *testing.T) {
	g := NewDependencyGraph()
	require.NoError(t, g.AddNode("A", objects.KindGoal))
	require.NoError(t, g.AddNode("A", objects.KindGoal)) // duplicate is a no-op
	require.NoError(t, g.AddNode("B", objects.KindMilestone))
	require.NoError(t, g.AddNode("C", objects.KindCriteria))

	// Missing endpoints are safely ignored.
	require.NoError(t, g.AddDependency("MISSING", "A"))
	require.NoError(t, g.AddDependency("A", "MISSING"))

	// B depends on A, C depends on B, plus a cycle A -> C to exercise visited guard.
	require.NoError(t, g.AddDependency("B", "A"))
	require.NoError(t, g.AddDependency("C", "B"))
	require.NoError(t, g.AddDependency("A", "C"))

	order, err := g.GetDeletionOrder([]string{"A", "B", "C", "UNKNOWN-NODE"})
	require.NoError(t, err)
	assert.Len(t, order, 4)
	assert.Contains(t, order, "UNKNOWN-NODE")

	assert.True(t, g.IsLeafNode(objects.KindAuditEvent))
	assert.True(t, g.IsLeafNode(objects.KindSchedulerJob))
	assert.True(t, g.IsLeafNode(objects.KindDocEntry))
	assert.False(t, g.IsLeafNode(objects.KindGoal))
}

func TestStorageWave3_ResolveBulkOrphans_FilterUnlinkAndRefuse(t *testing.T) {
	fos, _ := setupWave3BulkDeleteRefStorage(t)
	ctx := WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Non-blocking audit/change-journal dependents only -> allowed immediately.
	require.NoError(t, fos.resolveBulkOrphansOrRefuse(ctx, secCtx, map[string][]string{
		"GOAL-NB": {PrefixAudit + "001", "CHA-001"},
	}, map[string]bool{"GOAL-NB": true}))

	// 2. Blocking dependent without unlink flag -> deterministic sorted refusal error.
	err := fos.resolveBulkOrphansOrRefuse(ctx, secCtx, map[string][]string{
		"GOAL-B": {"MIL-Z", "MIL-A"},
		"GOAL-A": {"MIL-2", "MIL-1"},
	}, map[string]bool{"GOAL-A": true, "GOAL-B": true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GOAL-A")
	assert.Contains(t, err.Error(), "[MIL-1 MIL-2]")

	// 3. With UnlinkReferencesBeforeDelete: strips reference from surviving non-critical object and succeeds.
	critID := "CRIT-UNLINK-OK-1"
	depID := "QUE-UNLINK-DEP-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          critID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Unlinkable criterion",
		objects.FieldKeyDescription: "Criterion referenced by a surviving question.",
		objects.FieldKeyStatus:      "originated",
	}))
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           depID,
		objects.FieldKeyKind:         objects.KindQuestion,
		objects.FieldKeyTitle:        "Surviving question",
		objects.FieldKeyDescription:  "References criterion before unlink.",
		objects.FieldKeyCriteriaRefs: []string{critID},
	}))
	GetGlobalReverseReferenceIndex().AddReference(depID, critID)

	unlinkCtx := WithUnlinkReferencesBeforeDelete(WithTestHardDelete(pkgctx.NewSystemContext()))
	require.NoError(t, fos.resolveBulkOrphansOrRefuse(unlinkCtx, secCtx, map[string][]string{
		critID: {depID},
	}, map[string]bool{critID: true}))
}

func TestStorageWave3_ResolveBulkOrphans_UnlinkFailureAndSurvivorRefusal(t *testing.T) {
	fos, _ := setupWave3BulkDeleteRefStorage(t)
	ctx := WithUnlinkReferencesBeforeDelete(WithCLIOperation(pkgctx.NewSystemContext()))
	secCtx := pkgctx.NewSystemSecurityContext()

	// Survivor that remains referenced on disk after unlink pass -> still refused with survivor details.
	targetID := "GOAL-SURV-1"
	survDep := "QUE-SURV-DEP-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          survDep,
		objects.FieldKeyKind:        objects.KindQuestion,
		objects.FieldKeyTitle:       "Remaining survivor question",
		objects.FieldKeyDescription: "Holds reference not stripped by the initial unlink list.",
		objects.FieldKeyGoalRefs:    []string{targetID},
	}))
	GetGlobalReverseReferenceIndex().AddReference(survDep, targetID)
	err := fos.resolveBulkOrphansOrRefuse(ctx, secCtx, map[string][]string{
		targetID: {"QUE-NOT-ON-DISK"},
	}, map[string]bool{targetID: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), survDep)

	// Unlink error branch: milestone referencing critID without --reason-code fails unlink.
	critID := "CRIT-ARCH-LOCK-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          critID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Locked criterion",
		objects.FieldKeyDescription: "Criterion referenced by milestone.",
	}))
	doneDep := "MIL-DONE-DEP-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           doneDep,
		objects.FieldKeyKind:         objects.KindMilestone,
		objects.FieldKeyTitle:        "Locked milestone",
		objects.FieldKeyDescription:  "Milestone referencing criterion to exercise unlink error handling.",
		objects.FieldKeyCriteriaRefs: []string{critID},
	}))
	err = fos.resolveBulkOrphansOrRefuse(ctx, secCtx, map[string][]string{
		critID: {doneDep},
	}, map[string]bool{critID: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unlink")
}

func TestStorageWave3_BulkDeleteOptimized_GuardsAndLeafFastPath(t *testing.T) {
	_, fos := setupWave3TempFileStorage(t)
	secCtx := pkgctx.NewSystemSecurityContext()

	// Non-CLI context is refused.
	_, err := fos.BulkDeleteOptimized(context.Background(), secCtx, []string{"DOC-1"}, false, 2)
	require.Error(t, err)

	// 1001 leaf IDs exercise len(ids) > sampleSize (10) and the batchSize (1000) commit rollover.
	cliCtx := WithCLIOperation(pkgctx.NewSystemContext())
	leafIDs := make([]string, 0, 1001)
	for i := 0; i < 1001; i++ {
		leafIDs = append(leafIDs, fmt.Sprintf("AUD-WAVE3-%04d", i))
	}
	res, err := fos.BulkDeleteOptimized(cliCtx, secCtx, leafIDs, false, 2)
	require.NoError(t, err)
	assert.Equal(t, 1001, res.SuccessCount)

	// 12 IDs with a non-leaf at index 11 triggers false in second collectLeafKindsInRange call.
	sysLogger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	mixedIDs := append(append([]string(nil), leafIDs[:11]...), "GOAL-NONLEAF-1")
	allLeaf, leafKinds := fos.detectAllLeafNodeBatch(mixedIDs, NewDependencyGraph(), sysLogger)
	assert.False(t, allLeaf)
	assert.True(t, leafKinds[objects.KindAuditEvent])

	// Nil idValidator safely disables leaf fast-path detection.
	origValidator := fos.idValidator
	fos.idValidator = nil
	allLeafNil, leafKindsNil := fos.detectAllLeafNodeBatch(leafIDs[:2], NewDependencyGraph(), sysLogger)
	fos.idValidator = origValidator
	assert.False(t, allLeafNil)
	assert.Empty(t, leafKindsNil)

	// Closed storage returns ErrStorageClosed immediately.
	fos.closed.Store(true)
	_, err = fos.BulkDeleteOptimized(cliCtx, secCtx, []string{"AUD-CLOSED"}, false, 1)
	assert.ErrorIs(t, err, ErrStorageClosed)
	fos.closed.Store(false)
}

func TestStorageWave3_BulkDeleteOptimized_WorkerPoolAndEnqueueBranches(t *testing.T) {
	fos, _ := setupWave3BulkDeleteRefStorage(t)
	ctx := WithTestHardDelete(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Create two non-leaf objects in the same batch where one references the other, plus a leaf and a missing ID.
	parentID := "GOAL-BATCH-PARENT-1"
	childID := "MIL-BATCH-CHILD-1"
	docID := "DOC-BATCH-LEAF-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          parentID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Batch parent goal",
		objects.FieldKeyDescription: "Parent goal deleted alongside its referencing milestone.",
		objects.FieldKeyStatus:      "proposed",
	}))
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          childID,
		objects.FieldKeyKind:        objects.KindMilestone,
		objects.FieldKeyTitle:       "Batch child milestone",
		objects.FieldKeyDescription: "Child milestone referencing the parent goal in same batch.",
		objects.FieldKeyGoalRefs:    []string{parentID},
	}))
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          docID,
		objects.FieldKeyKind:        objects.KindDocEntry,
		objects.FieldKeyTitle:       "Leaf doc entry",
		objects.FieldKeyDescription: "Leaf doc entry mixed into non-leaf batch.",
	}))
	GetGlobalReverseReferenceIndex().AddReference(childID, parentID)

	// maxWorkers <= 0 defaults to 10 then clamps to len(deletionOrder); missing ID produces FailureCount.
	res, err := fos.BulkDeleteOptimized(ctx, secCtx, []string{parentID, childID, docID, "GOAL-DOES-NOT-EXIST"}, false, 0)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.SuccessCount, 2)
	assert.GreaterOrEqual(t, res.FailureCount, 1)

	// enqueueBulkLeafDelete with empty kind calls tx.Delete (success and error).
	require.NoError(t, enqueueBulkLeafDelete(ctx, secCtx, &wave3DeleteTxStub{}, nil, "OBJ-1", "", false))
	require.Error(t, enqueueBulkLeafDelete(ctx, secCtx, &wave3DeleteTxStub{deleteErr: errors.New("del fail")}, nil, "OBJ-2", "", false))

	// runBulkDeleteWorkerPool cancels mid-flight (hitting worker + sender ctx.Done) and closes results.
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	poolReturned := make(chan struct{})
	jobs := make(chan bulkDeleteJob, 1)
	results := make(chan bulkDeleteWorkerOutcome)
	manyIDs := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		manyIDs = append(manyIDs, fmt.Sprintf("OBJ-C-%d", i))
	}
	runBulkDeleteWorkerPool(cancelCtx, secCtx, &wave3DeleteTxStub{
		onDelete: func() {
			<-poolReturned
			cancel()
		},
	}, false, 1, manyIDs, jobs, results)
	close(poolReturned)
	<-cancelCtx.Done()
	drainWave3Results(t, results, 15*time.Second)
}

func drainWave3Results(t *testing.T, results <-chan bulkDeleteWorkerOutcome, timeout time.Duration) {
	t.Helper()
	drainTimer := time.NewTimer(timeout)
	defer drainTimer.Stop()
	for {
		select {
		case _, ok := <-results:
			if !ok {
				return
			}
		case <-drainTimer.C:
			t.Fatal("timed out waiting for bulk delete worker pool results channel to close")
		}
	}
}

func TestStorageWave3_BulkDeleteWorkerPool_PreCancelledContextClosesResults(t *testing.T) {
	secCtx := pkgctx.NewSystemSecurityContext()
	cancelCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	cancel()

	jobs := make(chan bulkDeleteJob, 1)
	results := make(chan bulkDeleteWorkerOutcome, 1)
	runBulkDeleteWorkerPool(cancelCtx, secCtx, &wave3DeleteTxStub{}, false, 1, []string{"OBJ-PRE-CANCEL"}, jobs, results)
	drainWave3Results(t, results, 5*time.Second)

	// Exercise worker top-of-loop ctx.Done() cancellation with buffered results.
	for i := 0; i < 8; i++ {
		loopCtx, loopCancel := context.WithCancel(pkgctx.NewSystemContext())
		loopJobs := make(chan bulkDeleteJob, 1)
		loopResults := make(chan bulkDeleteWorkerOutcome, 4)
		runBulkDeleteWorkerPool(loopCtx, secCtx, &wave3DeleteTxStub{
			onDelete: loopCancel,
		}, false, 1, []string{"OBJ-L1", "OBJ-L2", "OBJ-L3"}, loopJobs, loopResults)
		drainWave3Results(t, loopResults, 5*time.Second)
		loopCancel()
	}
}

func TestStorageWave3_BulkDeleteOptimized_FindDependentsErrorFailsClosed(t *testing.T) {
	fos, root := setupWave3BulkDeleteRefStorage(t)
	ctx := WithTestHardDelete(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	goalID := "GOAL-DEPERR-1"
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Dependent error test goal",
		objects.FieldKeyDescription: "Used to verify BulkDeleteOptimized fails closed on findDependents error.",
		objects.FieldKeyStatus:      "proposed",
	}))

	// Reset reverse ref index and place a directory at its cache file path so LoadCache fails closed.
	resetReverseReferenceIndexSyncForTest(t)
	cacheDir := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(cacheDir, reverseReferenceIndexFile)))

	_, err := fos.BulkDeleteOptimized(ctx, secCtx, []string{goalID}, false, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot determine dependents")
}

func TestStorageWave3_BulkDeleteAsync_StatusesErrorsAndCleanup(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Nil storage hits nil-storage error path and completes cleanup deterministically.
	nilMgr := NewBulkDeleteJobManager(nil)
	jNil, err := nilMgr.CreateJob(ctx, []string{"OBJ-1"})
	require.NoError(t, err)
	require.NoError(t, nilMgr.ExecuteJob(ctx, secCtx, jNil.ID, false, 1))
	waitWave3JobCompleted(t, nilMgr, 1)
	stNil, err := nilMgr.GetJobStatus(jNil.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, stNil.Progress)
	assert.NotNil(t, stNil.CompletedAt)

	// ExecuteJob rejects unknown job and non-pending job.
	require.Error(t, nilMgr.ExecuteJob(ctx, secCtx, "unknown-job", false, 1))
	require.Error(t, nilMgr.ExecuteJob(ctx, secCtx, jNil.ID, false, 1))
	_, err = nilMgr.CleanupFailedJobs(ctx, secCtx, "unknown-job", 1)
	require.Error(t, err)

	// 2. Non-file stub covering completed, partial, all-failed, nil-result, and exec-error outcomes.
	cases := []struct {
		name         string
		res          *BulkResult
		err          error
		wantStatus   string
		wantProgress int
	}{
		{"completed", &BulkResult{TotalCount: 2, SuccessCount: 2}, nil, bulkDeleteJobStatusCompleted, 2},
		{"partial", &BulkResult{TotalCount: 2, SuccessCount: 1, FailureCount: 1, Errors: []BulkOperationError{{ID: "OBJ-2"}}}, nil, bulkDeleteJobStatusPartial, 2},
		{"all_failed", &BulkResult{TotalCount: 1, SuccessCount: 0, FailureCount: 1}, nil, bulkDeleteJobStatusFailed, 1},
		{"nil_result", nil, nil, bulkDeleteJobStatusCompleted, 0},
		{"exec_error", nil, errors.New("bulk err"), bulkDeleteJobStatusCompleted, 0},
	}
	for _, tc := range cases {
		mgr := NewBulkDeleteJobManager(&wave3BulkDeleteStubStorage{result: tc.res, err: tc.err})
		job, jErr := mgr.CreateJob(ctx, []string{"OBJ-1", "OBJ-2"})
		require.NoError(t, jErr)
		require.NoError(t, mgr.ExecuteJob(ctx, secCtx, job.ID, false, 2))
		waitWave3JobCompleted(t, mgr, 1)
		st, stErr := mgr.GetJobStatus(job.ID)
		require.NoError(t, stErr)
		assert.Equal(t, tc.wantStatus, st.Status, tc.name)
		assert.Equal(t, tc.wantProgress, st.Progress, tc.name)
	}
}

func TestStorageWave3_BulkDeleteAsync_FileObjectStoragePaths(t *testing.T) {
	_, fos := setupWave3TempFileStorage(t)
	secCtx := pkgctx.NewSystemSecurityContext()
	mgr := NewBulkDeleteJobManager(fos)

	// 1. Success path via FileObjectStorage.BulkDeleteOptimized (CLI context + leaf ID).
	jOK, err := mgr.CreateJob(context.Background(), []string{"AUD-ASYNC-OK-1"})
	require.NoError(t, err)
	require.NoError(t, mgr.ExecuteJob(WithCLIOperation(pkgctx.NewSystemContext()), secCtx, jOK.ID, false, 2))
	waitWave3JobCompleted(t, mgr, 1)
	stOK, err := mgr.GetJobStatus(jOK.ID)
	require.NoError(t, err)
	assert.Equal(t, bulkDeleteJobStatusCompleted, stOK.Status)
	assert.Equal(t, 1, stOK.SuccessCount)

	// 2. Failure path via FileObjectStorage.BulkDeleteOptimized (non-CLI context -> refused).
	jFail, err := mgr.CreateJob(context.Background(), []string{"AUD-ASYNC-FAIL-1"})
	require.NoError(t, err)
	require.NoError(t, mgr.ExecuteJob(context.Background(), secCtx, jFail.ID, false, 2))
	waitWave3JobCompleted(t, mgr, 2)
	stFail, err := mgr.GetJobStatus(jFail.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, stFail.Progress)
	assert.Equal(t, 0, stFail.SuccessCount)
}
