package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	pr3579LifecycleJobID = "SCH-PR3579-LIFECYCLE"
	pr3579MatrixCSV      = "id,status\nBLI-PR3579,open\n"
)

// pr3579BareScheduler is a scheduler without storage, cron, or pools: only the in-memory job cache.
func pr3579BareScheduler(perms ...string) *Scheduler {
	return &Scheduler{
		jobs:   map[string]*ScheduledJob{},
		logger: logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		secCtx: pkgctx.NewSecurityContext("ACC-PR3579", []string{"developer"}, perms),
	}
}

func pr3579TimerJob(id, expr string, nextRun time.Time) *ScheduledJob {
	return &ScheduledJob{ID: id, Enabled: true, TriggerType: TriggerTypeTimer, ScheduleExpr: expr, NextRunAt: &nextRun}
}

func TestTriggerJob_ArchivedCachedJobIsRejected(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler("execute:scheduler_job")
	s.jobs[pr3579LifecycleJobID] = &ScheduledJob{ID: pr3579LifecycleJobID, Enabled: true, Status: objects.ObjectStatusArchived, TriggerType: TriggerTypeManual}

	err := s.TriggerJob(context.Background(), pr3579LifecycleJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "job is archived: "+pr3579LifecycleJobID)
}

func TestTriggerJob_UncachedJobReloadDeniedIsNotFound(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler("execute:scheduler_job")

	err := s.TriggerJob(context.Background(), pr3579LifecycleJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "job not found: "+pr3579LifecycleJobID+" (reload failed")
	assert.Contains(t, err.Error(), "permission denied to load jobs")
}

func TestReconcileStaleTimerJobs_RearmFailureLeavesJobUntouched(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	var nilSched *Scheduler
	assert.Empty(t, nilSched.reconcileStaleTimerJobsWithIDs(context.Background(), now))

	s := pr3579BareScheduler()
	stalePast := now.Add(-time.Hour)
	s.jobs["SCH-PR3579-BADCRON"] = pr3579TimerJob("SCH-PR3579-BADCRON", "not a cron", stalePast)
	s.jobs["SCH-PR3579-FRESH"] = pr3579TimerJob("SCH-PR3579-FRESH", "0 0 1 1 *", time.Now().Add(time.Hour))

	assert.Empty(t, s.reconcileStaleTimerJobsWithIDs(context.Background(), time.Time{}),
		"an unparsable schedule cannot be re-armed and a fresh job needs no repair")
	assert.Equal(t, stalePast, *s.jobs["SCH-PR3579-BADCRON"].NextRunAt, "failed re-arm must not move next_run_at")
}

func TestReconcileOneStaleTimerJob_SkipsIneligibleJobs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	s := pr3579BareScheduler()
	stale := pr3579TimerJob(pr3579LifecycleJobID, "0 * * * *", now.Add(-time.Hour))

	assert.False(t, s.reconcileOneStaleTimerJob(context.Background(), now, nil))
	assert.False(t, s.hasLiveInFlightRunner(nil, now))

	s.onlyManualJobs = true
	assert.False(t, s.reconcileOneStaleTimerJob(context.Background(), now, stale), "jobs_paused must not re-arm timers")
	assert.Equal(t, now.Add(-time.Hour), *stale.NextRunAt)
}

func TestMissedJobDetection_AuditAndCacheEvidence(t *testing.T) {
	t.Parallel()
	s := pr3579BareScheduler()
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	completedAt := time.Date(2026, 12, 27, 10, 1, 0, 0, time.UTC)
	audit := &storagepkg.QueryResult{Objects: []map[string]any{
		{"event_type": "scheduler_job_started", "target_id": pr3579LifecycleJobID, "created_at": completedAt.Format(time.RFC3339)},
		{"event_type": "scheduler_job_completed", "target_id": "", "created_at": completedAt.Format(time.RFC3339)},
		{"event_type": "scheduler_job_completed", "target_id": pr3579LifecycleJobID, "created_at": completedAt.Format(time.RFC3339)},
	}}

	assert.Equal(t, map[string]time.Time{pr3579LifecycleJobID: completedAt}, s.buildCompletionMap(audit))
	assert.True(t, s.hasCompletionEventForTime(pr3579LifecycleJobID, completedAt.Add(-time.Minute), 5*time.Minute, audit, time.Time{}))

	hourly := &ScheduledJob{ID: pr3579LifecycleJobID, ScheduleExpr: "0 * * * *"}
	assert.False(t, s.isJobMissed(&ScheduledJob{ID: pr3579LifecycleJobID, ScheduleExpr: "bogus"}, now, time.Hour, nil, nil))
	oldCompletions := map[string]time.Time{pr3579LifecycleJobID: now.Add(-3 * time.Hour)}
	assert.True(t, s.isJobMissed(hourly, now, time.Hour, oldCompletions, nil), "the 10:00 slot has no completion within its grace window")
	assert.False(t, s.isJobMissed(hourly, now, time.Hour, oldCompletions, audit), "the audited 10:01 completion satisfies the 10:00 slot")

	assert.Equal(t, "Scheduler Health Metric", buildHealthMetricTitle(0, 0, 0, 0))
}

func pr3579WriteMatrixRegistry(t *testing.T, root, registry string) string {
	t.Helper()
	qualityDir := filepath.Join(root, paths.DocsQualityDir)
	require.NoError(t, fileutil.MkdirAll(qualityDir, paths.DirPerm750))
	regPath := filepath.Join(qualityDir, "matrix_registry.yaml")
	require.NoError(t, fileutil.WriteFile(regPath, []byte(registry), paths.FilePerm600))
	return regPath
}

const pr3579MatrixRegistry = `schema_version: "2.0.0"
matrices:
  kind_mismatch:
    csv: m.csv
    profile: p.yaml
    lifecycle_triggers: [{kind: requirement, to_state: complete, match_column: id, set_pairs: ["status=done"]}]
  to_state_mismatch:
    csv: m.csv
    profile: p.yaml
    lifecycle_triggers: [{kind: backlog_item, to_state: archived, match_column: id, set_pairs: ["status=done"]}]
  from_state_mismatch:
    csv: m.csv
    profile: p.yaml
    lifecycle_triggers: [{kind: backlog_item, from_state: planned, to_state: complete, match_column: id, set_pairs: ["status=done"]}]
  no_profile:
    csv: m.csv
    lifecycle_triggers: [{kind: backlog_item, to_state: complete, match_column: id, set_pairs: ["status=done"]}]
  missing_csv:
    csv: absent.csv
    profile: p.yaml
    lifecycle_triggers: [{kind: backlog_item, to_state: complete, match_column: id, set_pairs: ["status=done"]}]
  missing_profile:
    csv: m.csv
    profile: absent.yaml
    lifecycle_triggers: [{kind: backlog_item, to_state: complete, match_column: id, set_pairs: ["status=done"]}]
  no_match_column:
    csv: m.csv
    profile: p.yaml
    lifecycle_triggers: [{kind: backlog_item, from_state: "*", to_state: complete, set_pairs: ["malformed", "status={status}"]}]
`

func TestHandleLifecycleMatrixTriggers_LeavesUnmatchedOrBrokenMatricesUnchanged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pr3579WriteMatrixRegistry(t, root, pr3579MatrixRegistry)
	csvPath := filepath.Join(root, "m.csv")
	require.NoError(t, fileutil.WriteFile(csvPath, []byte(pr3579MatrixCSV), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "p.yaml"), []byte("columns: [id, status]\n"), paths.FilePerm600))

	s := pr3579BareScheduler()
	s.projectRoot = root
	s.handleLifecycleMatrixTriggers(context.Background(), objects.KindBacklogItem, "active", objects.ObjectStatusComplete,
		map[string]any{objects.FieldKeyID: "BLI-PR3579", objects.FieldKeyStatus: objects.ObjectStatusComplete})

	data, err := fileutil.ReadFile(csvPath)
	require.NoError(t, err)
	assert.Equal(t, pr3579MatrixCSV, string(data), "no trigger matched with a usable matrix, so the CSV must be untouched")
}

func TestHandleLifecycleMatrixTriggers_InvalidRegistryIsIgnored(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	regPath := pr3579WriteMatrixRegistry(t, root, "matrices: [not, a, map\n")

	s := pr3579BareScheduler()
	s.projectRoot = root
	s.handleLifecycleMatrixTriggers(context.Background(), objects.KindBacklogItem, "active", objects.ObjectStatusComplete,
		map[string]any{objects.FieldKeyID: "BLI-PR3579"})

	data, err := fileutil.ReadFile(regPath)
	require.NoError(t, err)
	assert.Equal(t, "matrices: [not, a, map\n", string(data), "an unreadable registry is skipped, not rewritten")
}
