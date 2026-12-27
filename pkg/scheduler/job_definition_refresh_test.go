package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

const (
	gh3558JobID        = "SCH-gh3558-edit-then-trigger"
	gh3558CronSchedule = "0 0 1 1 *"
	gh3558RunTimeout   = 10 * time.Second
)

type recordedRun struct {
	commandArgs []string
	revision    string
}

type recordingRunWrapperHandler struct {
	runs chan recordedRun
}

func (h *recordingRunWrapperHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	run := recordedRun{commandArgs: append([]string(nil), job.CommandArgs...)}
	if stamp, ok := jobDefinitionFromContext(ctx); ok {
		run.revision = stamp.Revision
	}
	h.runs <- run
	return nil
}

func (h *recordingRunWrapperHandler) next(t *testing.T) recordedRun {
	t.Helper()
	select {
	case run := <-h.runs:
		return run
	case <-time.After(gh3558RunTimeout):
		t.Fatal("timed out waiting for run_wrapper execution")
		return recordedRun{}
	}
}

func installRecordingRunWrapper(t *testing.T) *recordingRunWrapperHandler {
	t.Helper()
	rec := &recordingRunWrapperHandler{runs: make(chan recordedRun, 4)}
	setJobTypeHandlerOverlay(map[string]jobTypeHandlerBuilder{
		jobTypeRunWrapper: func(_ *HandlerFactory, _ *ScheduledJob) JobHandler { return rec },
	})
	t.Cleanup(func() { setJobTypeHandlerOverlay(nil) })
	return rec
}

func setJobCommandArgs(t *testing.T, sched *Scheduler, jobID string, args ...string) {
	t.Helper()
	anyArgs := make([]any, 0, len(args))
	for _, a := range args {
		anyArgs = append(anyArgs, a)
	}
	require.NoError(t, sched.storage.Update(pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), jobID, map[string]any{
		objects.FieldKeyCommand:     "/bin/sh",
		objects.FieldKeyCommandArgs: anyArgs,
	}))
	require.NoError(t, caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 2*time.Second))
}

// setupLoadedRunWrapperJob mirrors GH #3558: an active timer run_wrapper job loaded into the
// scheduler cache with command_args v1, then edited in storage to v2 without a ReloadJobs.
func setupLoadedRunWrapperJob(t *testing.T) (*Scheduler, string, *recordingRunWrapperHandler) {
	t.Helper()
	rec := installRecordingRunWrapper(t)
	sched, testRoot, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	sched.SetSecurityContext(pkgctx.NewSecurityContext("ACC-TEST", []string{"developer"}, []string{"read:scheduler_job", "execute:scheduler_job"}))

	createTestJob(t, sched.storage, gh3558JobID, jobTypeRunWrapper, TriggerTypeTimer, gh3558CronSchedule)
	setJobCommandArgs(t, sched, gh3558JobID, "-c", "echo v1")
	require.NoError(t, sched.loadAndScheduleJobs(pkgctx.NewSystemContext(), false))
	cached, ok := sched.lookupJobInCache(gh3558JobID)
	require.True(t, ok)
	require.Equal(t, []string{"-c", "echo v1"}, cached.CommandArgs)

	setJobCommandArgs(t, sched, gh3558JobID, "-c", "echo v2")
	return sched, testRoot, rec
}

func requireRanEditedDefinition(t *testing.T, sched *Scheduler, rec *recordingRunWrapperHandler) {
	t.Helper()
	run := rec.next(t)
	require.Equal(t, []string{"-c", "echo v2"}, run.commandArgs, "trigger must run the stored command_args, not the cached ones")
	cached, ok := sched.lookupJobInCache(gh3558JobID)
	require.True(t, ok)
	require.Equal(t, []string{"-c", "echo v2"}, cached.CommandArgs, "cache entry must adopt the edited definition")
	require.Equal(t, cached.DefinitionRevision(), run.revision, "run must be stamped with the executed revision")
	waitForJobFinalized(t, sched, gh3558JobID, 5*time.Second)
}

func TestTriggerJob_EditThenTriggerRunsStoredCommandArgs(t *testing.T) {
	// No t.Parallel(): setupTestScheduler sets ZQK_TEST_ROOT and the handler overlay is process-global.
	sched, _, rec := setupLoadedRunWrapperJob(t)

	opCB := &schedulerTestOpCallback{done: make(chan error, 1)}
	require.NoError(t, sched.TriggerJobWithCallback(pkgctx.NewSystemContext(), gh3558JobID, concurrency.OperationCallback(opCB)))
	requireRanEditedDefinition(t, sched, rec)
	require.NoError(t, waitForSchedulerOpCallback(opCB.done, gh3558RunTimeout))
}

func TestTriggerQueue_EditThenTriggerWithinCASDebounceRunsStoredCommandArgs(t *testing.T) {
	// No t.Parallel(): setupTestScheduler sets ZQK_TEST_ROOT and the handler overlay is process-global.
	sched, testRoot, rec := setupLoadedRunWrapperJob(t)

	queue := NewJobTriggerQueue(testRoot).(*JobTriggerQueue)
	queue.SetCASDebounceInterval(time.Hour)
	queue.markCASReconciled()
	reconciledAt := queue.lastCASReconcileAt
	require.NoError(t, queue.EnqueueTriggerRequestWithOrigin(gh3558JobID, TriggerOriginCLISubmit))

	queue.drainAndProcessTriggerBatch(pkgctx.NewSystemContext(), sched)
	requireRanEditedDefinition(t, sched, rec)

	queue.mu.Lock()
	defer queue.mu.Unlock()
	require.True(t, queue.lastCASReconcileAt.Equal(reconciledAt), "fix must not depend on the debounced CAS reconcile / full reload")
}

func TestAdoptLiveJobDefinition_RearmsCronAndIgnoresUnchanged(t *testing.T) {
	// No t.Parallel(): setupTestScheduler sets ZQK_TEST_ROOT and the handler overlay is process-global.
	sched, _, rec := setupLoadedRunWrapperJob(t)
	cached, ok := sched.lookupJobInCache(gh3558JobID)
	require.True(t, ok)
	oldEntry := cached.CronEntryID
	require.NotZero(t, oldEntry, "timer job should be armed in cron after load")

	require.False(t, sched.adoptLiveJobDefinition(cached.cloneSnapshot()), "unchanged definition must not replace the entry")

	live := cached.cloneSnapshot()
	live.CommandArgs = []string{"-c", "echo v3"}
	require.True(t, sched.adoptLiveJobDefinition(live))

	adopted, ok := sched.lookupJobInCache(gh3558JobID)
	require.True(t, ok)
	require.Equal(t, live.DefinitionRevision(), adopted.DefinitionRevision())
	require.NotZero(t, adopted.CronEntryID)
	require.NotEqual(t, oldEntry, adopted.CronEntryID)
	require.False(t, sched.cron.Entry(oldEntry).Valid(), "stale cron closure must be removed")
	require.True(t, sched.cron.Entry(adopted.CronEntryID).Valid())
	require.Empty(t, rec.runs, "adopting a definition must re-arm cron without dispatching a run")
}

func TestAdoptLiveJobDefinition_IgnoresUncachedJob(t *testing.T) {
	t.Parallel()
	sched := &Scheduler{jobs: map[string]*ScheduledJob{}}
	require.False(t, sched.adoptLiveJobDefinition(&ScheduledJob{ID: "SCH-not-cached", JobType: jobTypeRunWrapper}))
	_, ok := sched.lookupJobInCache("SCH-not-cached")
	require.False(t, ok, "per-ID refresh must not admit jobs; that stays with ReloadJobs/AdmitJobFromStorage")
}

func TestDefinitionRevision_TracksExecutionFieldsOnly(t *testing.T) {
	t.Parallel()
	base := &ScheduledJob{
		ID:           gh3558JobID,
		JobType:      jobTypeRunWrapper,
		TriggerType:  TriggerTypeTimer,
		ScheduleExpr: gh3558CronSchedule,
		Enabled:      true,
		Command:      "/bin/sh",
		CommandArgs:  []string{"-c", "echo v1"},
	}
	rev := base.DefinitionRevision()
	require.Len(t, rev, definitionRevisionHexLen)
	require.Equal(t, rev, base.cloneSnapshot().DefinitionRevision())

	runtime := base.cloneSnapshot()
	now := time.Now()
	runtime.LastRunAt, runtime.NextRunAt, runtime.UpdatedAt, runtime.CronEntryID = &now, &now, now, 42
	require.Equal(t, rev, runtime.DefinitionRevision(), "run bookkeeping must not change the revision")

	edited := base.cloneSnapshot()
	edited.CommandArgs = []string{"-c", "echo v2"}
	require.NotEqual(t, rev, edited.DefinitionRevision())

	var nilJob *ScheduledJob
	require.Empty(t, nilJob.DefinitionRevision())
}

func TestAddJobDefinitionMetadata_StampsRevisionAndUpdatedAt(t *testing.T) {
	t.Parallel()
	job := &ScheduledJob{ID: gh3558JobID, CommandArgs: []string{"x"}, UpdatedAt: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)}
	metadata := map[string]any{}
	addJobDefinitionMetadata(contextWithJobDefinition(context.Background(), job), metadata)
	require.Equal(t, job.DefinitionRevision(), metadata[KeyDefinitionRevision])
	require.Equal(t, "2026-12-26T10:00:00Z", metadata[KeyDefinitionUpdatedAt])

	unstamped := map[string]any{}
	addJobDefinitionMetadata(context.Background(), unstamped)
	require.Empty(t, unstamped)
}
