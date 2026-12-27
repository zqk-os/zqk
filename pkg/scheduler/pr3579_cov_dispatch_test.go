package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const pr3579DispatchJobID = "SCH-PR3579-DISPATCH"

type pr3579NoTxStorage struct {
	storagepkg.ObjectStorageProvider
}

func (pr3579NoTxStorage) BeginTransaction(context.Context) (storagepkg.ObjectTransaction, error) {
	return nil, errfmt.Errorf("transactions unavailable")
}

type pr3579NoopHandler struct{}

func (pr3579NoopHandler) Execute(context.Context, *ScheduledJob) error { return nil }

func TestNormalizeJobTimeoutOrCancelError_ExpiredDeadlineNamesRuntimeLimit(t *testing.T) {
	t.Parallel()
	expired, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	job := &ScheduledJob{ID: pr3579DispatchJobID, JobType: jobTypeRunWrapper, Command: "/bin/sh", CommandArgs: []string{"-c", "true"}, MaxRuntimeSeconds: 5}

	err := normalizeJobTimeoutOrCancelError(expired, job, time.Now(), context.DeadlineExceeded, pr3579BareScheduler().logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "job exceeded max_runtime_seconds (5)")

	assert.False(t, isRecoverableJobError(nil))
	assert.False(t, isRecoverableJobError(context.DeadlineExceeded))
	assert.True(t, isRecoverableJobError(errfmt.Errorf("hash mismatch on read")))
}

func TestStartTransactionalHandlerIfNeeded_FallsBackWhenTransactionsUnavailable(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	s.storage = pr3579NoTxStorage{}
	handler := pr3579NoopHandler{}

	got, committer := s.startTransactionalHandlerIfNeeded(context.Background(), &ScheduledJob{ID: pr3579DispatchJobID, Transactional: true}, handler)
	assert.Equal(t, handler, got, "the job still runs with its plain handler")
	assert.Nil(t, committer, "no transaction to commit or roll back")
}

func pr3579BlockedQueue(t *testing.T) *JobTriggerQueue {
	t.Helper()
	root := t.TempDir()
	queueDir := filepath.Join(root, paths.ProjectDataDir, TriggerQueueDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(queueDir), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(queueDir, []byte("not a directory"), paths.FilePerm600))
	q, ok := NewJobTriggerQueue(root).(*JobTriggerQueue)
	require.True(t, ok)
	return q
}

func TestJobTriggerQueue_UnlockableQueueRejectsEnqueue(t *testing.T) {
	t.Parallel()
	q := pr3579BlockedQueue(t)

	require.Error(t, q.EnqueueLifecycleTrigger(objects.KindBacklogItem, "active", objects.ObjectStatusComplete, nil))
	require.Error(t, q.EnqueueTriggerRequestWithOrigin(pr3579DispatchJobID, TriggerOriginCLISubmit))
	require.Error(t, q.EnqueueTriggerRequests([]string{pr3579DispatchJobID}, emptyValue))
	pr3579RequirePendingCheckFails(t, q)
}

func pr3579RequirePendingCheckFails(t *testing.T, q *JobTriggerQueue) {
	t.Helper()
	found, err := q.HasPendingTriggerWithOrigin(pr3579DispatchJobID, emptyValue)
	require.Error(t, err)
	assert.False(t, found)
}

func TestJobTriggerQueue_CorruptQueueFileIsReported(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	q, ok := NewJobTriggerQueue(root).(*JobTriggerQueue)
	require.True(t, ok)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(q.queueFile), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(q.queueFile, []byte("{not a queue}"), paths.FilePerm600))

	_, err := q.PeekTriggerRequests()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse queue file")
	pr3579RequirePendingCheckFails(t, q)

	var nilQueue *JobTriggerQueue
	found, err := nilQueue.HasPendingTriggerWithOrigin(pr3579DispatchJobID, emptyValue)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestTriggerClassification_RetryAndDeferralReasons(t *testing.T) {
	t.Parallel()
	assert.True(t, triggerWarrantsCacheMissRetry(JobTriggerRequest{JobID: "SCH-1798367600414269000-cd70b9fa"}), "CAS instance ids can lag the list index")
	assert.True(t, triggerWarrantsCacheMissRetry(JobTriggerRequest{JobID: "SCH-1798367600"}), "test-runner unix-second ids can lag the list index")
	assert.False(t, triggerWarrantsCacheMissRetry(JobTriggerRequest{JobID: "SCH-named-job"}))

	for err, want := range map[error]string{
		context.DeadlineExceeded:        "deadline_exceeded",
		context.Canceled:                "canceled",
		errfmt.Errorf("pool saturated"): "pool_full",
	} {
		_, reason := classifyDeferralError(err)
		assert.Equal(t, want, reason, "error %v", err)
	}
}

func TestJobDefinitionRefresh_GuardsKeepSnapshotUnchanged(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	snapshot := &ScheduledJob{ID: pr3579DispatchJobID, CommandArgs: []string{"v1"}}

	snapshot.applyDefinitionFrom(nil)
	s.syncJobDefinition(snapshot, &ScheduledJob{ID: "SCH-PR3579-OTHER", CommandArgs: []string{"v2"}})
	assert.Equal(t, []string{"v1"}, snapshot.CommandArgs, "a nil or foreign definition must not be applied")

	assert.False(t, s.adoptLiveJobDefinition(nil))
	assert.False(t, s.adoptLiveJobDefinition(&ScheduledJob{}))

	parallel := &ScheduledJob{ID: "SCH-PR3579-UNCACHED", AllowParallelExecution: true}
	assert.False(t, s.adoptLiveJobDefinition(parallel), "uncached jobs are left to ReloadJobs")
	assert.True(t, parallel.ConcurrentAllowed, "allow_parallel_execution grants concurrency")

	var nilCtx context.Context
	assert.Nil(t, contextWithJobDefinition(nilCtx, snapshot))
	_, stamped := jobDefinitionFromContext(nilCtx)
	assert.False(t, stamped)
}

func TestAdoptLiveJobDefinition_WithoutCronKeepsJobDisarmed(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	s.jobs[pr3579DispatchJobID] = &ScheduledJob{ID: pr3579DispatchJobID, Enabled: true, TriggerType: TriggerTypeTimer, ScheduleExpr: "0 0 1 1 *", CommandArgs: []string{"v1"}, CronEntryID: 7}
	live := s.jobs[pr3579DispatchJobID].cloneSnapshot()
	live.CommandArgs = []string{"v2"}

	require.True(t, s.adoptLiveJobDefinition(live))
	adopted, ok := s.lookupJobInCache(pr3579DispatchJobID)
	require.True(t, ok)
	assert.Equal(t, []string{"v2"}, adopted.CommandArgs)
	assert.Zero(t, adopted.CronEntryID, "without a cron runner the replaced entry stays unarmed")
}

func TestHydrateLiveDefinition_RejectsUnusableReads(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	s.jobLoader = NewJobLoader(nil, s.secCtx, s.logger, nil)
	job := &ScheduledJob{ID: pr3579DispatchJobID, JobType: jobTypeRunWrapper}

	assert.Nil(t, s.hydrateLiveDefinition(job, map[string]any{objects.FieldKeyJobType: jobTypeRunWrapper}), "a read without an id cannot hydrate")
	assert.Nil(t, s.hydrateLiveDefinition(job, map[string]any{
		objects.FieldKeyID: pr3579DispatchJobID, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyTriggerType: TriggerTypeManual,
	}), "a job_type change needs a different handler than this dispatch holds")

	live := s.hydrateLiveDefinition(job, map[string]any{
		objects.FieldKeyID: pr3579DispatchJobID, objects.FieldKeyJobType: jobTypeRunWrapper, objects.FieldKeyTriggerType: TriggerTypeManual,
		objects.FieldKeyEnabled: false, objects.FieldKeyUpdatedAt: "2026-12-27T10:00:00Z",
	})
	require.NotNil(t, live)
	assert.False(t, live.Enabled)
	assert.Equal(t, time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC), live.UpdatedAt.UTC())
}
