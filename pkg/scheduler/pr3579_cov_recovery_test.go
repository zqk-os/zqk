package scheduler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

const (
	pr3579RecoveryJobID    = "SCH-PR3579-RECOVERY"
	pr3579MilestoneID      = "MIL-PR3579-UPDATE-FAILS"
	pr3579EveryMinuteCron  = "0 * * * * *"
	pr3579MilestoneUpdated = "milestone update rejected"
)

type pr3579StorageCtx = pkgctx.StorageContext

// pr3579MilestoneStorage serves an empty backlog list and an open milestone, and rejects updates.
type pr3579MilestoneStorage struct {
	storagepkg.ObjectStorageProvider
	updates []map[string]any
}

func (f *pr3579MilestoneStorage) List(context.Context, *pkgctx.SecurityContext, *pr3579StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	return &storagepkg.QueryResult{}, nil
}

func (f *pr3579MilestoneStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: objects.ObjectStatusOpen}, nil
}

func (f *pr3579MilestoneStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
	f.updates = append(f.updates, updates)
	return errfmt.Errorf(pr3579MilestoneUpdated)
}

func TestCheckAndRecoverMissedJobs_RunningSchedulerRecoversOverdueTimerJob(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	s.storage = &pr3579MilestoneStorage{}
	s.SetRunningForTest(true)
	s.jobs[pr3579RecoveryJobID] = &ScheduledJob{ID: pr3579RecoveryJobID, Enabled: true, TriggerType: TriggerTypeTimer, ScheduleExpr: pr3579EveryMinuteCron}

	missed, recovered := s.checkAndRecoverMissedJobs(pkgctx.NewSystemContext())
	assert.Equal(t, 1, missed, "an every-minute job with no completion in the last hour is overdue")
	assert.Equal(t, 1, recovered)

	s.SetOnlyManualJobs(true)
	missed, recovered = s.checkAndRecoverMissedJobs(pkgctx.NewSystemContext())
	assert.Zero(t, missed, "jobs_paused must not recover timer jobs")
	assert.Zero(t, recovered)
}

func TestAutoCompleteMilestones_UpdateFailureLeavesMilestoneOpen(t *testing.T) {
	t.Parallel()
	var nilScheduler *Scheduler
	assert.NotPanics(t, func() {
		nilScheduler.autoCompleteMilestonesForBacklogItem(pkgctx.NewSystemContext(), map[string]any{objects.FieldKeyMilestoneRefs: []string{pr3579MilestoneID}})
	})

	store := &pr3579MilestoneStorage{}
	s := pr3579BareScheduler()
	s.storage = store
	s.autoCompleteMilestonesForBacklogItem(pkgctx.NewSystemContext(), map[string]any{objects.FieldKeyMilestoneRefs: []string{pr3579MilestoneID}})

	require.Len(t, store.updates, 1, "the only child list is empty, so the milestone is due for completion")
	assert.Equal(t, objects.ObjectStatusComplete, store.updates[0][objects.FieldKeyStatus])
}
