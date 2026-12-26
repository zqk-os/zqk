package scheduler

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func TestReleaseCoverageExtraPreserveMissingTimerJobs(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	jobs := []map[string]any{
		{
			"id": "SCH-preserve-timer", "kind": "scheduler_job", "title": "Preserved timer", "job_type": "lifecycle_check",
			"enabled": true, "status": "active", "trigger": map[string]any{"type": "timer", "schedule": "0 * * * *"},
		},
		{
			"id": "SCH-preserve-manual", "kind": "scheduler_job", "title": "Manual job", "job_type": "lifecycle_check",
			"enabled": true, "status": "active", "trigger": map[string]any{"type": "manual"},
		},
		{
			"id": "SCH-preserve-disabled", "kind": "scheduler_job", "title": "Disabled timer", "job_type": "lifecycle_check",
			"enabled": false, "status": "active", "trigger": map[string]any{"type": "timer", "schedule": "0 * * * *"},
		},
	}
	for _, job := range jobs {
		if err := store.Create(ctx, secCtx, job); err != nil {
			t.Fatalf("create job %v: %v", job["id"], err)
		}
	}

	sched := NewSchedulerWithProjectRoot(store, nil, nil, root, nil).(*Scheduler)
	sched.preserveMissingTimerJobsOnReload(ctx, nil)
	var nilSched *Scheduler
	nilSched.preserveMissingTimerJobsOnReload(ctx, []*ScheduledJob{{ID: "SCH-preserve-timer"}})

	lastRun := time.Now().Add(-time.Hour)
	missing := []*ScheduledJob{
		nil,
		{ID: ""},
		{ID: "SCH-preserve-absent"},
		{ID: "SCH-preserve-manual"},
		{ID: "SCH-preserve-disabled"},
		{ID: "SCH-preserve-timer", LastRunAt: &lastRun},
	}
	sched.preserveMissingTimerJobsOnReload(ctx, missing)
	if _, ok := sched.jobs["SCH-preserve-manual"]; ok {
		t.Fatal("manual job was preserved as a missing timer job")
	}
	if _, ok := sched.jobs["SCH-preserve-disabled"]; ok {
		t.Fatal("disabled job was preserved")
	}

	sched.preserveMissingTimerJobsOnReload(ctx, []*ScheduledJob{{ID: "SCH-preserve-timer"}})
	sched.onlyManualJobs = true
	delete(sched.jobs, "SCH-preserve-timer")
	sched.preserveMissingTimerJobsOnReload(ctx, []*ScheduledJob{{ID: "SCH-preserve-timer"}})
}
