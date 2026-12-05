// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package scheduler

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCronIntervalForExpr(t *testing.T) {
	t.Parallel()
	ref := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	d5, err := CronIntervalForExpr("*/5 * * * *", ref)
	if err != nil {
		t.Fatalf("CronIntervalForExpr(5-field): %v", err)
	}
	if d5 != 5*time.Minute {
		t.Fatalf("expected 5m interval, got %v", d5)
	}

	d6, err := CronIntervalForExpr("0 */2 * * * *", ref)
	if err != nil {
		t.Fatalf("CronIntervalForExpr(6-field): %v", err)
	}
	if d6 != 2*time.Minute {
		t.Fatalf("expected 2m interval, got %v", d6)
	}

	if _, err := CronIntervalForExpr("", ref); err == nil {
		t.Fatalf("expected error for empty cron expression")
	}
}

func TestReadLastJobStartedAt(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	diagPath := SchedulerDiagnosticsPath(tmpDir)
	if err := fileutil.EnsureDir(filepath.Dir(diagPath)); err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 5, 10, 35, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 5, 10, 40, 0, 0, time.UTC)
	other := time.Date(2026, 12, 5, 10, 55, 0, 0, time.UTC)

	lines := []map[string]any{
		{"event_type": "scheduler_job_started", "job_id": CapHeartbeatJobID, "timestamp": t1.Format(time.RFC3339)},
		{"event_type": "scheduler_job_completed", "job_id": CapHeartbeatJobID, "timestamp": t2.Add(7 * time.Second).Format(time.RFC3339)},
		{"event_type": "scheduler_job_started", "job_id": CapHeartbeatJobID, "timestamp": t2.Format(time.RFC3339)},
		{"event_type": "scheduler_job_started", "job_id": "SCH-evag", "timestamp": other.Format(time.RFC3339)},
	}
	var buf []byte
	for _, rec := range lines {
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	if err := fileutil.WriteSecureFile(diagPath, buf); err != nil {
		t.Fatal(err)
	}

	got, ok := ReadLastJobStartedAt(tmpDir, CapHeartbeatJobID)
	if !ok {
		t.Fatalf("expected to find last started timestamp for %s", CapHeartbeatJobID)
	}
	if !got.Equal(t2) {
		t.Fatalf("expected %v, got %v", t2, got)
	}

	if _, ok := ReadLastJobStartedAt(tmpDir, "SCH-nonexistent"); ok {
		t.Fatalf("expected no match for nonexistent job")
	}
}

func TestScheduler_UpdateJobInStorage_RearmsLostCronEntryAndSyncsLiveCache(t *testing.T) {
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 2*time.Second) //nolint:errcheck
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, sched.projectRoot); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 5*time.Second) //nolint:errcheck

	if err := sched.loadAndScheduleJobs(ctx, false); err != nil {
		t.Fatalf("loadAndScheduleJobs: %v", err)
	}

	// Simulate the job's cron entry being lost while a cloned snapshot finishes a run.
	pastNext := time.Now().UTC().Add(-15 * time.Minute)
	sched.jobsMu.Lock()
	liveJob := sched.jobs[CapHeartbeatJobID]
	if liveJob == nil {
		sched.jobsMu.Unlock()
		t.Fatalf("expected %s in s.jobs", CapHeartbeatJobID)
	}
	if liveJob.CronEntryID != 0 {
		sched.cron.Remove(liveJob.CronEntryID)
		liveJob.CronEntryID = 0
	}
	liveJob.NextRunAt = &pastNext
	snapshot := liveJob.cloneSnapshot()
	sched.jobsMu.Unlock()

	runAt := time.Now().UTC()
	snapshot.LastRunAt = &runAt

	sched.updateJobInStorage(ctx, snapshot)

	sched.jobsMu.RLock()
	reloadedLive := sched.jobs[CapHeartbeatJobID]
	entryID := reloadedLive.CronEntryID
	liveNext := reloadedLive.NextRunAt
	liveLast := reloadedLive.LastRunAt
	sched.jobsMu.RUnlock()

	if entryID == 0 || !sched.cron.Entry(entryID).Valid() {
		t.Fatalf("expected updateJobInStorage to re-arm missing cron entry; got entryID=%d valid=%v", entryID, sched.cron.Entry(entryID).Valid())
	}
	if liveNext == nil || !liveNext.After(time.Now().UTC().Add(-time.Second)) {
		t.Fatalf("expected live s.jobs NextRunAt to advance into future, got %v", liveNext)
	}
	if liveLast == nil || liveLast.IsZero() {
		t.Fatalf("expected live s.jobs LastRunAt to sync from completed snapshot, got %v", liveLast)
	}
}

func TestScheduler_ReconcileStalledTimerJobs_RearmsPastNextRunAndMissedSlots(t *testing.T) {
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 2*time.Second) //nolint:errcheck
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, sched.projectRoot); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 5*time.Second) //nolint:errcheck

	if err := sched.loadAndScheduleJobs(ctx, false); err != nil {
		t.Fatalf("loadAndScheduleJobs: %v", err)
	}
	sched.runningMu.Lock()
	sched.running = true
	sched.runningMu.Unlock()

	// Case 1: NextRunAt stuck in the past (e.g. >10 minutes ago) with no in-flight execution.
	now := time.Now().UTC()
	pastNext := now.Add(-12 * time.Minute)
	pastLast := now.Add(-17 * time.Minute)

	sched.jobsMu.Lock()
	liveJob := sched.jobs[CapHeartbeatJobID]
	oldEntryID := liveJob.CronEntryID
	liveJob.NextRunAt = &pastNext
	liveJob.LastRunAt = &pastLast
	sched.jobsMu.Unlock()

	rearmed := sched.reconcileStalledTimerJobs(ctx, now)
	if rearmed < 1 {
		t.Fatalf("expected at least 1 stalled timer job re-armed, got %d", rearmed)
	}

	sched.jobsMu.RLock()
	newEntryID := liveJob.CronEntryID
	newNext := liveJob.NextRunAt
	sched.jobsMu.RUnlock()

	if newEntryID == 0 || newEntryID == oldEntryID || !sched.cron.Entry(newEntryID).Valid() {
		t.Fatalf("expected fresh valid cron entry after re-arm; old=%d new=%d valid=%v", oldEntryID, newEntryID, sched.cron.Entry(newEntryID).Valid())
	}
	if newNext == nil || !newNext.After(now) {
		t.Fatalf("expected NextRunAt to advance into future after re-arm, got %v (now=%v)", newNext, now)
	}

	// Verify persisted next_run_at in storage also advanced into the future.
	raw, err := sched.storage.Read(ctx, secCtx, CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("Read(%s): %v", CapHeartbeatJobID, err)
	}
	persistedNextStr, _ := raw[objects.FieldKeyNextRunAt].(string)
	persistedNext, err := time.Parse(time.RFC3339, persistedNextStr)
	if err != nil || !persistedNext.After(now.Add(-time.Second)) {
		t.Fatalf("expected persisted next_run_at in future, got %q (err=%v)", persistedNextStr, err)
	}

	// Case 2: Job has missed >2 consecutive slots (last run 20m ago) even if NextRunAt looks future.
	// Clear any prior test's global activity cache entry for CapHeartbeatJobID so missed-slot detection
	// evaluates solely against this scheduler's stale LastRunAt.
	if cache, ok := GetGlobalActivityCache().(*ActivityCache); ok {
		cache.mu.Lock()
		delete(cache.entries, CapHeartbeatJobID)
		cache.mu.Unlock()
	}

	futureNext := now.Add(3 * time.Minute)
	staleLast := now.Add(-20 * time.Minute)
	sched.jobsMu.Lock()
	beforeMissedRearmID := liveJob.CronEntryID
	liveJob.NextRunAt = &futureNext
	liveJob.LastRunAt = &staleLast
	sched.jobsMu.Unlock()

	if n := sched.reconcileStalledTimerJobs(ctx, now); n < 1 {
		t.Fatalf("expected missed-slots re-arm (>2 missed slots), got %d", n)
	}
	sched.jobsMu.RLock()
	afterMissedRearmID := liveJob.CronEntryID
	sched.jobsMu.RUnlock()
	if afterMissedRearmID == 0 || afterMissedRearmID == beforeMissedRearmID {
		t.Fatalf("expected cron entry to be re-armed after >2 missed slots; before=%d after=%d", beforeMissedRearmID, afterMissedRearmID)
	}

	// Case 3: Job with live in-flight execution must NOT be re-armed.
	sched.jobsMu.Lock()
	liveJob.NextRunAt = &pastNext
	liveJob.Running = true
	inFlightEntryID := liveJob.CronEntryID
	sched.jobsMu.Unlock()
	sched.conflictMgr.RegisterRunning(liveJob)
	t.Cleanup(func() { sched.conflictMgr.UnregisterRunning(liveJob) })

	_ = sched.reconcileStalledTimerJobs(ctx, now)
	sched.jobsMu.RLock()
	afterInFlightID := liveJob.CronEntryID
	sched.jobsMu.RUnlock()
	if afterInFlightID != inFlightEntryID {
		t.Fatalf("expected in-flight job NOT to be re-armed; before=%d after=%d", inFlightEntryID, afterInFlightID)
	}
}

func TestScheduler_AdmitJobFromStorage_SchedulesTimerJob(t *testing.T) {
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 2*time.Second) //nolint:errcheck
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, sched.projectRoot); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 5*time.Second) //nolint:errcheck

	// AdmitJobFromStorage without prior loadAndScheduleJobs must arm the cron timer.
	if !sched.AdmitJobFromStorage(ctx, CapHeartbeatJobID) {
		t.Fatalf("expected AdmitJobFromStorage(%s) to succeed", CapHeartbeatJobID)
	}
	sched.jobsMu.RLock()
	admitted := sched.jobs[CapHeartbeatJobID]
	sched.jobsMu.RUnlock()
	if admitted == nil {
		t.Fatalf("expected %s in s.jobs after AdmitJobFromStorage", CapHeartbeatJobID)
	}
	if admitted.CronEntryID == 0 || !sched.cron.Entry(admitted.CronEntryID).Valid() {
		t.Fatalf("expected admitted timer job to have a valid cron entry; got entryID=%d", admitted.CronEntryID)
	}
	if admitted.NextRunAt == nil || admitted.NextRunAt.IsZero() {
		t.Fatalf("expected admitted timer job to have NextRunAt populated")
	}
	if !priorityDispatchJob(admitted) {
		t.Fatalf("expected %s to use priority dispatch", CapHeartbeatJobID)
	}
}
