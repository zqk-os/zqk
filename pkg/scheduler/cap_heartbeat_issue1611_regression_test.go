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
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const capHeartbeatCronMaxWindow = 6 * time.Minute

type capHeartbeatTestFixture struct {
	sched  *Scheduler
	ctx    context.Context
	secCtx *pkgctx.SecurityContext
}

// validateAdvancedCronNextRun verifies nextRunAt strictly advances past any
// previous next_run_at and past the pre-update timestamp, while remaining within
// maxInterval of the post-update timestamp. Anchoring to pre/post-update bounds
// prevents false failures when post-update index flushes cross a cron boundary.
func validateAdvancedCronNextRun(nextRunAt, pastNext, beforeUpdate, afterUpdate time.Time, maxInterval time.Duration) error {
	if nextRunAt.IsZero() {
		return fmt.Errorf("next_run_at must not be zero")
	}
	if beforeUpdate.IsZero() || afterUpdate.IsZero() {
		return fmt.Errorf("beforeUpdate (%v) and afterUpdate (%v) must be non-zero", beforeUpdate, afterUpdate)
	}
	if afterUpdate.Before(beforeUpdate) {
		return fmt.Errorf("afterUpdate (%v) precedes beforeUpdate (%v)", afterUpdate, beforeUpdate)
	}
	if maxInterval <= 0 {
		return fmt.Errorf("maxInterval must be positive, got %v", maxInterval)
	}
	if !pastNext.IsZero() && !nextRunAt.After(pastNext) {
		return fmt.Errorf("next_run_at %v did not advance strictly past previous next_run_at %v", nextRunAt, pastNext)
	}
	if !nextRunAt.After(beforeUpdate) {
		return fmt.Errorf("next_run_at %v did not advance strictly past pre-update baseline %v", nextRunAt, beforeUpdate)
	}
	upperBound := afterUpdate.Add(maxInterval)
	if nextRunAt.After(upperBound) {
		return fmt.Errorf("next_run_at %v exceeds upper bound %v (afterUpdate=%v + maxInterval=%v)", nextRunAt, upperBound, afterUpdate, maxInterval)
	}
	return nil
}

func flushListingIndexKindForTest(t *testing.T, kind string, timeout time.Duration, fatalOnErr bool) {
	t.Helper()
	if err := caspkg.GetGlobalListingIndexWriteQueue().FlushKind(kind, timeout); err != nil {
		if fatalOnErr {
			t.Fatalf("FlushKind(%s): %v", kind, err)
		}
		t.Logf("cleanup FlushKind(%s): %v", kind, err)
	}
}

func setupCapHeartbeatTestFixture(t *testing.T, includeAuditCleanup bool, loadJobs bool) capHeartbeatTestFixture {
	t.Helper()
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, false)
		if includeAuditCleanup {
			flushListingIndexKindForTest(t, "audit_event", 2*time.Second, false)
		}
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, sched.projectRoot); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	flushListingIndexKindForTest(t, "scheduler_job", 5*time.Second, true)

	if loadJobs {
		if err := sched.loadAndScheduleJobs(ctx, false); err != nil {
			t.Fatalf("loadAndScheduleJobs: %v", err)
		}
	}
	return capHeartbeatTestFixture{
		sched:  sched,
		ctx:    ctx,
		secCtx: secCtx,
	}
}

func mustLiveCapHeartbeatJobForTest(t *testing.T, sched *Scheduler) *ScheduledJob {
	t.Helper()
	sched.jobsMu.RLock()
	job := sched.jobs[CapHeartbeatJobID]
	sched.jobsMu.RUnlock()
	if job == nil {
		t.Fatalf("expected %s in live scheduler jobs map", CapHeartbeatJobID)
	}
	return job
}

func mustReadPersistedNextRunAtForTest(t *testing.T, f capHeartbeatTestFixture, jobID string) (map[string]any, time.Time) {
	t.Helper()
	updated, err := f.sched.storage.Read(f.ctx, f.secCtx, jobID)
	if err != nil {
		t.Fatalf("Read(%s): %v", jobID, err)
	}
	nextRunStr, ok := updated[objects.FieldKeyNextRunAt].(string)
	if !ok || nextRunStr == emptyValue {
		t.Fatalf("expected next_run_at string in storage for %s, got %#v", jobID, updated[objects.FieldKeyNextRunAt])
	}
	nextRunAt, err := time.Parse(time.RFC3339, nextRunStr)
	if err != nil {
		t.Fatalf("parse next_run_at %q: %v", nextRunStr, err)
	}
	return updated, nextRunAt
}

func assertArmedCronEntryForTest(t *testing.T, sched *Scheduler, job *ScheduledJob, contextLabel string) {
	t.Helper()
	if job.CronEntryID == 0 || !sched.cron.Entry(job.CronEntryID).Valid() {
		t.Fatalf("%s: expected %s to have a valid armed cron entry, got CronEntryID=%d", contextLabel, job.ID, job.CronEntryID)
	}
}

func updateAndFlushJobInStorageForTest(t *testing.T, f capHeartbeatTestFixture, job *ScheduledJob) time.Time {
	t.Helper()
	f.sched.updateJobInStorage(f.ctx, job)
	afterUpdate := time.Now().UTC()
	flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, true)
	return afterUpdate
}

func assertLiveJobArmedWithValidNextRunForTest(t *testing.T, sched *Scheduler, beforeUpdate, afterUpdate time.Time, label string) *ScheduledJob {
	t.Helper()
	liveJob, ok := sched.lookupJobInCache(CapHeartbeatJobID)
	if !ok || liveJob == nil {
		t.Fatalf("%s: expected %s in scheduler cache", label, CapHeartbeatJobID)
	}
	assertArmedCronEntryForTest(t, sched, liveJob, label)
	if liveJob.NextRunAt == nil {
		t.Fatalf("%s: expected non-nil NextRunAt for %s", label, CapHeartbeatJobID)
	}
	if err := validateAdvancedCronNextRun(*liveJob.NextRunAt, time.Time{}, beforeUpdate, afterUpdate, capHeartbeatCronMaxWindow); err != nil {
		t.Fatalf("%s: invalid NextRunAt: %v", label, err)
	}
	return liveJob
}

func setupDeadPIDTestEnv(t *testing.T) (string, int, JobStateRegistryInterface) {
	t.Helper()
	tmpDir := t.TempDir()
	deadPID := findDeadPIDForTest(t)
	return tmpDir, deadPID, NewJobStateRegistry(tmpDir)
}

// findDeadPIDForTest returns a positive PID that is not currently alive on this host.
func findDeadPIDForTest(t *testing.T) int {
	t.Helper()
	for _, candidate := range []int{999999, 999998, 888888, 777777, 654321} {
		if candidate != os.Getpid() && !IsProcessAlive(candidate) {
			return candidate
		}
	}
	t.Fatal("could not find an unused dead PID for test")
	return 0
}

type advancedCronNextRunCase struct {
	name         string
	nextRunAt    time.Time
	pastNext     time.Time
	beforeUpdate time.Time
	afterUpdate  time.Time
	maxInterval  time.Duration
	wantErr      bool
}

func runValidateAdvancedCronNextRunCases(t *testing.T, cases []advancedCronNextRunCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateAdvancedCronNextRun(tc.nextRunAt, tc.pastNext, tc.beforeUpdate, tc.afterUpdate, tc.maxInterval)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected nil error for %s, got %v", tc.name, err)
			}
		})
	}
}

type cronBoundaryFixture struct {
	before time.Time
	past   time.Time
	next   time.Time
	after  time.Time
}

func defaultCronBoundaryFixture() cronBoundaryFixture {
	return cronBoundaryFixture{
		before: time.Date(2026, 12, 24, 2, 29, 59, 539661903, time.UTC),
		past:   time.Date(2026, 12, 24, 2, 24, 59, 539661903, time.UTC),
		next:   time.Date(2026, 12, 24, 2, 30, 0, 0, time.UTC),
		after:  time.Date(2026, 12, 24, 2, 30, 2, 100000000, time.UTC),
	}
}

func TestValidateAdvancedCronNextRun_PositiveBoundaryCases(t *testing.T) {
	t.Parallel()

	bf := defaultCronBoundaryFixture()
	midBefore := time.Date(2026, 12, 24, 2, 26, 10, 0, time.UTC)
	exactBoundaryStart := time.Date(2026, 12, 24, 2, 30, 0, 0, time.UTC)

	runValidateAdvancedCronNextRunCases(t, []advancedCronNextRunCase{
		{
			name:         "boundary_rollover_passes_even_when_flush_crosses_boundary",
			nextRunAt:    bf.next,
			pastNext:     bf.past,
			beforeUpdate: bf.before,
			afterUpdate:  bf.after,
			maxInterval:  capHeartbeatCronMaxWindow,
		},
		{
			name:         "mid_window_advancement_passes",
			nextRunAt:    bf.next,
			pastNext:     midBefore.Add(-5 * time.Minute),
			beforeUpdate: midBefore,
			afterUpdate:  midBefore.Add(50 * time.Millisecond),
			maxInterval:  capHeartbeatCronMaxWindow,
		},
		{
			name:         "exact_boundary_start_advances_to_next_slot",
			nextRunAt:    time.Date(2026, 12, 24, 2, 35, 0, 0, time.UTC),
			pastNext:     exactBoundaryStart.Add(-5 * time.Minute),
			beforeUpdate: exactBoundaryStart,
			afterUpdate:  exactBoundaryStart.Add(500 * time.Millisecond),
			maxInterval:  capHeartbeatCronMaxWindow,
		},
	})
}

func TestValidateAdvancedCronNextRun_NegativeAdversarialCases(t *testing.T) {
	t.Parallel()

	bf := defaultCronBoundaryFixture()
	runValidateAdvancedCronNextRunCases(t, []advancedCronNextRunCase{
		{name: "zero_next_run_at", nextRunAt: time.Time{}, pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "equal_to_past_next", nextRunAt: bf.past, pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "earlier_than_past_next", nextRunAt: bf.past.Add(-time.Minute), pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "stale_next_before_pre_update_baseline", nextRunAt: bf.before.Add(-time.Second), pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "equal_to_pre_update_baseline", nextRunAt: bf.before, pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "exceeds_max_interval_upper_bound", nextRunAt: bf.after.Add(capHeartbeatCronMaxWindow + time.Second), pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "non_positive_max_interval", nextRunAt: bf.next, pastNext: bf.past, beforeUpdate: bf.before, afterUpdate: bf.after, maxInterval: 0, wantErr: true},
		{name: "inverted_update_window", nextRunAt: bf.next, pastNext: bf.past, beforeUpdate: bf.after, afterUpdate: bf.before, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
		{name: "zero_baseline", nextRunAt: bf.next, pastNext: bf.past, beforeUpdate: time.Time{}, afterUpdate: bf.after, maxInterval: capHeartbeatCronMaxWindow, wantErr: true},
	})
}

func TestPolicyEngine_ReconcilesOrphanedLeaseFromDeadPID(t *testing.T) {
	t.Parallel()

	tmpDir, deadPID, reg := setupDeadPIDTestEnv(t)

	now := time.Now().UTC()
	startedAt := now.Add(-5 * time.Minute)
	stateDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.SchedulerDir, paths.StateDir)
	if err := fileutil.EnsureDir(stateDir); err != nil {
		t.Fatal(err)
	}

	// Simulate SCH-cap-heartbeat orphaned in_progress with an unexpired 1-hour lease from a dead daemon PID.
	st := JobExecutionState{
		JobID:       CapHeartbeatJobID,
		ExecutionID: "exec-dead-daemon-lease",
		State:       jobExecutionStateInProgress,
		ProcessID:   deadPID,
		StartedAt:   startedAt,
		Lease: &JobExecutionLease{
			JobID:             CapHeartbeatJobID,
			ExecutionID:       "exec-dead-daemon-lease",
			ProcessID:         deadPID,
			AcquiredAt:        startedAt,
			ExpiresAt:         startedAt.Add(1 * time.Hour),
			MaxRuntimeSeconds: 3600,
		},
	}
	raw, err := yaml.Marshal(&st)
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(stateDir, CapHeartbeatJobID+"-exec-dead-daemon-lease.yaml")
	if err := fileutil.WriteSecureFile(statePath, raw); err != nil {
		t.Fatal(err)
	}

	pe := NewPolicyEngine(reg, tmpDir, nil)
	evalJob := &ScheduledJob{
		ID:                CapHeartbeatJobID,
		JobType:           JobTypeCapHeartbeat,
		TriggerType:       TriggerTypeTimer,
		MaxRuntimeSeconds: DefaultCapHeartbeatMaxRuntimeSeconds,
	}

	decision, err := pe.(*PolicyEngine).Evaluate(CapHeartbeatJobID, evalJob)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if decision.Action != decisionExecute {
		t.Fatalf("expected orphaned dead-PID lease to reconcile to %q; got action=%q reason=%q",
			decisionExecute, decision.Action, decision.Reason)
	}

	// Live current PID with an active lease must still skip to prevent concurrent double-execution.
	if _, err := reg.RegisterExecutionWithLease(CapHeartbeatJobID, "exec-live-pid", os.Getpid(), 120); err != nil {
		t.Fatalf("RegisterExecutionWithLease failed: %v", err)
	}
	liveDecision, err := pe.(*PolicyEngine).Evaluate(CapHeartbeatJobID, evalJob)
	if err != nil {
		t.Fatalf("Evaluate (live PID) failed: %v", err)
	}
	if liveDecision.Action != decisionSkip {
		t.Fatalf("expected live-PID active lease to return %q; got action=%q reason=%q",
			decisionSkip, liveDecision.Action, liveDecision.Reason)
	}
}

func TestScheduler_ReconcileOrphanedInProgressStatesOnStart(t *testing.T) {
	t.Parallel()

	tmpDir, deadPID, reg := setupDeadPIDTestEnv(t)

	// Orphaned lease from dead daemon PID (even just started < 5s ago, e.g. immediate daemon recycle).
	if _, err := reg.RegisterExecutionWithLease(CapHeartbeatJobID, "exec-dead-recycle", deadPID, 3600); err != nil {
		t.Fatalf("RegisterExecutionWithLease (dead PID) failed: %v", err)
	}
	// Live lease owned by current process must NOT be touched.
	if _, err := reg.RegisterExecutionWithLease("SCH-live-job", "exec-live-current", os.Getpid(), 3600); err != nil {
		t.Fatalf("RegisterExecutionWithLease (live PID) failed: %v", err)
	}

	s := &Scheduler{
		projectRoot:   tmpDir,
		stateRegistry: reg,
	}
	if reconciled := s.reconcileOrphanedInProgressStatesOnStart(); reconciled != 1 {
		t.Fatalf("expected 1 orphaned in_progress state reconciled, got %d", reconciled)
	}

	deadSt, err := reg.GetExecutionState(CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("GetExecutionState(%s): %v", CapHeartbeatJobID, err)
	}
	if deadSt != nil {
		t.Fatalf("expected %s to be cleared from active state after startup reconciliation, got %+v", CapHeartbeatJobID, deadSt)
	}

	liveSt, err := reg.GetExecutionState("SCH-live-job")
	if err != nil {
		t.Fatalf("GetExecutionState(SCH-live-job): %v", err)
	}
	if liveSt == nil || liveSt.State != jobExecutionStateInProgress {
		t.Fatalf("expected live-PID job to remain in_progress, got %+v", liveSt)
	}
}

func TestScheduler_UpdateJobInStorage_FiveFieldCronFallbackAdvancesNextRunAt(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, true, false)

	beforeUpdate := time.Now().UTC()
	pastRun := beforeUpdate.Add(-10 * time.Minute)
	pastNext := beforeUpdate.Add(-5 * time.Minute)
	job := &ScheduledJob{
		ID:           CapHeartbeatJobID,
		JobType:      JobTypeCapHeartbeat,
		TriggerType:  TriggerTypeTimer,
		ScheduleExpr: DefaultCapHeartbeatScheduleExpr, // 5-field: "*/5 * * * *"
		Enabled:      true,
		CronEntryID:  0, // Simulates stale/invalid CronEntryID (e.g. after ReloadJobs)
		LastRunAt:    &pastRun,
		NextRunAt:    &pastNext,
	}

	afterUpdate := updateAndFlushJobInStorageForTest(t, f, job)

	_, nextRunAt := mustReadPersistedNextRunAtForTest(t, f, CapHeartbeatJobID)
	if err := validateAdvancedCronNextRun(nextRunAt, pastNext, beforeUpdate, afterUpdate, capHeartbeatCronMaxWindow); err != nil {
		t.Fatalf("5-field cron fallback next_run_at invalid: %v", err)
	}
}

func TestCapHeartbeat_Issue1611_SkippedBusyAdvancesAndNextTickDispatches(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, true, true)
	root := f.sched.projectRoot

	rawJob, err := f.sched.storage.Read(f.ctx, f.secCtx, CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("Read(%s): %v", CapHeartbeatJobID, err)
	}
	if gotMax, ok := rawJob[objects.FieldKeyMaxRuntimeSeconds]; !ok || gotMax == 0 {
		t.Fatalf("expected %s to be seeded on %s, got %#v", objects.FieldKeyMaxRuntimeSeconds, CapHeartbeatJobID, gotMax)
	}

	job, ok := f.sched.lookupJobInCache(CapHeartbeatJobID)
	if !ok || job == nil {
		t.Fatalf("expected %s in scheduler cache", CapHeartbeatJobID)
	}

	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:       "claude",
		AgentID:      "tpm",
		DispatchMode: primaryorch.ClaudeDispatchModeHeadless,
	})
	beat1Now := time.Now().UTC()
	writeContinuationBudgetForTest(t, root, beat1Now.Add(-(time.Minute + 16*time.Second)))

	dispatched := 0
	handler := NewCapHeartbeatHandler(f.sched.storage, root, f.sched.logger)
	handler.now = func() time.Time { return beat1Now }
	handler.wakeFn = func(_ context.Context, _ string, _ primaryorch.Binding, _ primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		dispatched++
		return primaryorch.WakeResult{DeliveredTo: "test-seat"}, nil
	}

	// Beat 1: executeJob hits skipped_busy and advances next_run_at cleanly.
	beforeBeat1 := time.Now().UTC()
	f.sched.executeJob(f.ctx, job, handler)
	afterBeat1 := time.Now().UTC()
	flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, true)

	ev1 := readCapHeartbeatEvidenceForTest(t, root)
	if ev1.Outcome != CAPHeartbeatOutcomeSkippedBusy || dispatched != 0 {
		t.Fatalf("beat 1: expected outcome=%q dispatched=0, got outcome=%q reason=%q dispatched=%d",
			CAPHeartbeatOutcomeSkippedBusy, ev1.Outcome, ev1.Reason, dispatched)
	}
	afterBeat1Obj, nextRun1 := mustReadPersistedNextRunAtForTest(t, f, CapHeartbeatJobID)
	if _, ok := afterBeat1Obj[objects.FieldKeyLastRunAt].(string); !ok {
		t.Fatalf("beat 1: expected last_run_at persisted, got %#v", afterBeat1Obj[objects.FieldKeyLastRunAt])
	}
	if err := validateAdvancedCronNextRun(nextRun1, time.Time{}, beforeBeat1, afterBeat1, capHeartbeatCronMaxWindow); err != nil {
		t.Fatalf("beat 1: invalid next_run_at: %v", err)
	}
	if st, err := f.sched.stateRegistry.GetExecutionState(CapHeartbeatJobID); err != nil || st != nil {
		t.Fatalf("beat 1: expected clean execution state after skipped_busy, got st=%+v err=%v", st, err)
	}

	// Simulate an interrupted next beat leaving an orphaned dead-PID lease, then reconcile and dispatch Beat 2.
	deadPID := findDeadPIDForTest(t)
	if _, err := f.sched.stateRegistry.RegisterExecutionWithLease(CapHeartbeatJobID, "exec-orphaned-0655", deadPID, 3600); err != nil {
		t.Fatalf("RegisterExecutionWithLease (orphan): %v", err)
	}
	if reconciled := f.sched.reconcileOrphanedInProgressStatesOnStart(); reconciled != 1 {
		t.Fatalf("expected startup reconciliation to clear orphaned dead-PID lease, reconciled=%d", reconciled)
	}

	beat2Now := beat1Now.Add(5 * time.Minute)
	handler.now = func() time.Time { return beat2Now }
	f.sched.executeJob(f.ctx, job, handler)
	flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, true)

	ev2 := readCapHeartbeatEvidenceForTest(t, root)
	if ev2.Outcome != CAPHeartbeatOutcomeDispatched || dispatched != 1 {
		t.Fatalf("beat 2: expected outcome=%q dispatched=1, got outcome=%q reason=%q dispatched=%d",
			CAPHeartbeatOutcomeDispatched, ev2.Outcome, ev2.Reason, dispatched)
	}
}

type blockingFuncJobHandler struct {
	fn func(ctx context.Context, job *ScheduledJob) error
}

func (h *blockingFuncJobHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return h.fn(ctx, job)
}

func TestCapHeartbeat_Issue1611_CronRearmedAndRunningClearedAfterMidRunReload(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, true, true)
	jobBeforeReload := mustLiveCapHeartbeatJobForTest(t, f.sched)

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	handler := &blockingFuncJobHandler{
		fn: func(_ context.Context, _ *ScheduledJob) error {
			close(entered)
			<-release
			return nil
		},
	}

	goroutinelabels.NewGoroutine("test_cap_heartbeat_1611_midrun", "run cap heartbeat job across reload").StartSimple(func() {
		defer close(done)
		f.sched.executeJob(f.ctx, jobBeforeReload, handler)
	})

	<-entered

	// Trigger ReloadJobs while SCH-cap-heartbeat is mid-run (simulating watchJobChanges during a multi-second run).
	if err := f.sched.ReloadJobs(f.ctx); err != nil {
		close(release)
		<-done
		t.Fatalf("ReloadJobs mid-run: %v", err)
	}

	// Release the in-flight run and wait for executeJob to finish completely.
	beforeUpdate := time.Now().UTC()
	close(release)
	<-done
	afterUpdate := time.Now().UTC()
	flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, true)

	liveJob := assertLiveJobArmedWithValidNextRunForTest(t, f.sched, beforeUpdate, afterUpdate, "mid-run reload")
	if liveJob.IsRunning() {
		t.Fatalf("expected live %s Running=false after in-flight run completed (must not stay zombie true)", CapHeartbeatJobID)
	}
	if f.sched.conflictMgr.HasRunningJob(CapHeartbeatJobID) {
		t.Fatalf("expected conflictMgr to have unregistered %s after completion", CapHeartbeatJobID)
	}
}

func TestCapHeartbeat_Issue1611_UpdateJobInStorageRearmsDroppedCronEntry(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, false, true)

	f.sched.jobsMu.Lock()
	job := f.sched.jobs[CapHeartbeatJobID]
	if job == nil {
		f.sched.jobsMu.Unlock()
		t.Fatalf("expected %s in cache", CapHeartbeatJobID)
	}
	// Simulate a dropped cron entry before updateJobInStorage runs.
	if job.CronEntryID != 0 {
		f.sched.cron.Remove(job.CronEntryID)
		job.CronEntryID = 0
	}
	f.sched.jobsMu.Unlock()

	beforeUpdate := time.Now().UTC()
	job.LastRunAt = &beforeUpdate
	afterUpdate := updateAndFlushJobInStorageForTest(t, f, job)
	assertLiveJobArmedWithValidNextRunForTest(t, f.sched, beforeUpdate, afterUpdate, "updateJobInStorage re-arm")
}

func TestCapHeartbeat_Issue1611_AdmitJobFromStorageSchedulesTimerJob(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, false, false)

	if admitted := f.sched.AdmitJobFromStorage(f.ctx, CapHeartbeatJobID); !admitted {
		t.Fatalf("expected AdmitJobFromStorage(%s) to succeed", CapHeartbeatJobID)
	}
	job, ok := f.sched.lookupJobInCache(CapHeartbeatJobID)
	if !ok || job == nil {
		t.Fatalf("expected %s in cache after AdmitJobFromStorage", CapHeartbeatJobID)
	}
	assertArmedCronEntryForTest(t, f.sched, job, "AdmitJobFromStorage")
}

func TestScheduler_Issue1611_ReconcileStaleTimerJobsAutoRearmsStuckJob(t *testing.T) {
	f := setupCapHeartbeatTestFixture(t, false, true)
	job := mustLiveCapHeartbeatJobForTest(t, f.sched)

	// Case 1: Live in-flight runner must NOT be disturbed even if NextRunAt is in the past.
	beforeReconcile := time.Now().UTC()
	stalePast := beforeReconcile.Add(-20 * time.Minute)
	job.NextRunAt = &stalePast
	job.Running = true
	f.sched.conflictMgr.RegisterRunning(job)
	if rearmed := f.sched.reconcileStaleTimerJobs(f.ctx, beforeReconcile); rearmed != 0 {
		t.Fatalf("expected live in-flight runner to be skipped by reconciler, got rearmed=%d", rearmed)
	}
	f.sched.conflictMgr.UnregisterRunning(job)

	// Case 2: No live runner + stale next_run_at in the past + dropped cron entry + zombie Running flag.
	if job.CronEntryID != 0 {
		f.sched.cron.Remove(job.CronEntryID)
		job.CronEntryID = 0
	}
	job.NextRunAt = &stalePast
	job.Running = true

	rearmed := f.sched.reconcileStaleTimerJobs(f.ctx, beforeReconcile)
	afterReconcile := time.Now().UTC()
	if rearmed != 1 {
		t.Fatalf("expected reconcileStaleTimerJobs to re-arm 1 stuck job, got %d", rearmed)
	}
	if job.IsRunning() {
		t.Fatalf("expected zombie Running flag to be cleared on re-arm")
	}
	assertArmedCronEntryForTest(t, f.sched, job, "reconcileStaleTimerJobs")
	if job.NextRunAt == nil {
		t.Fatalf("expected non-nil NextRunAt after re-arm")
	}
	if err := validateAdvancedCronNextRun(*job.NextRunAt, stalePast, beforeReconcile, afterReconcile, capHeartbeatCronMaxWindow); err != nil {
		t.Fatalf("expected fresh future NextRunAt after re-arm: %v", err)
	}

	flushListingIndexKindForTest(t, "scheduler_job", 2*time.Second, true)
	_, persistedNext := mustReadPersistedNextRunAtForTest(t, f, CapHeartbeatJobID)
	if err := validateAdvancedCronNextRun(persistedNext, stalePast, beforeReconcile, afterReconcile, capHeartbeatCronMaxWindow); err != nil {
		t.Fatalf("expected persisted next_run_at to be valid future slot: %v", err)
	}
}

func TestLastJobStartedAtFromDiagnostics_AndEstimateCronInterval(t *testing.T) {
	t.Parallel()

	interval, ok := EstimateCronScheduleInterval("*/5 * * * *")
	if !ok || interval != 5*time.Minute {
		t.Fatalf("expected 5m interval for '*/5 * * * *', got %v (ok=%v)", interval, ok)
	}
	interval15, ok := EstimateCronScheduleInterval("*/15 * * * *")
	if !ok || interval15 != 15*time.Minute {
		t.Fatalf("expected 15m interval for '*/15 * * * *', got %v (ok=%v)", interval15, ok)
	}
	if _, ok := EstimateCronScheduleInterval("not-a-cron"); ok {
		t.Fatalf("expected invalid cron to return ok=false")
	}

	root := t.TempDir()
	diagDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir)
	if err := fileutil.MkdirAll(diagDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir diagnostics dir: %v", err)
	}
	t1 := "2026-12-05T10:35:00Z"
	t2 := "2026-12-05T10:40:00Z"
	lines := strings.Join([]string{
		`{"event_type":"scheduler_job_started","job_id":"SCH-cap-heartbeat","timestamp":"` + t1 + `"}`,
		`{"event_type":"scheduler_job_started","job_id":"SCH-other-job","timestamp":"2026-12-05T10:55:00Z"}`,
		`{"event_type":"scheduler_job_started","job_id":"SCH-cap-heartbeat","timestamp":"` + t2 + `"}`,
		`{"event_type":"scheduler_job_completed","job_id":"SCH-cap-heartbeat","timestamp":"2026-12-05T10:40:17Z"}`,
	}, "\n") + "\n"
	if err := fileutil.WriteFile(filepath.Join(diagDir, SchedulerEventsFileName), []byte(lines), paths.FilePerm644); err != nil {
		t.Fatalf("write diagnostics.jsonl: %v", err)
	}

	got, found := LastJobStartedAtFromDiagnostics(root, CapHeartbeatJobID)
	if !found {
		t.Fatalf("expected LastJobStartedAtFromDiagnostics to find %s", CapHeartbeatJobID)
	}
	want, err := time.Parse(time.RFC3339, t2)
	if err != nil {
		t.Fatalf("parse t2 %q: %v", t2, err)
	}
	if !got.Equal(want) {
		t.Fatalf("expected latest start %v, got %v", want, got)
	}
}
