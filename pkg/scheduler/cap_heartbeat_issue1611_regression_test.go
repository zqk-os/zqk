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
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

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

func TestPolicyEngine_ReconcilesOrphanedLeaseFromDeadPID(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	deadPID := findDeadPIDForTest(t)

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

	reg := NewJobStateRegistry(tmpDir)
	pe := NewPolicyEngine(reg, tmpDir, nil)

	decision, err := pe.(*PolicyEngine).Evaluate(CapHeartbeatJobID, &ScheduledJob{
		ID:                CapHeartbeatJobID,
		JobType:           JobTypeCapHeartbeat,
		TriggerType:       TriggerTypeTimer,
		MaxRuntimeSeconds: DefaultCapHeartbeatMaxRuntimeSeconds,
	})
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
	liveDecision, err := pe.(*PolicyEngine).Evaluate(CapHeartbeatJobID, &ScheduledJob{
		ID:                CapHeartbeatJobID,
		JobType:           JobTypeCapHeartbeat,
		TriggerType:       TriggerTypeTimer,
		MaxRuntimeSeconds: DefaultCapHeartbeatMaxRuntimeSeconds,
	})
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

	tmpDir := t.TempDir()
	deadPID := findDeadPIDForTest(t)
	reg := NewJobStateRegistry(tmpDir)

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
	reconciled := s.reconcileOrphanedInProgressStatesOnStart()
	if reconciled != 1 {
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
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 2*time.Second) //nolint:errcheck
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("audit_event", 2*time.Second)   //nolint:errcheck
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, sched.projectRoot); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 5*time.Second) //nolint:errcheck

	pastRun := time.Now().UTC().Add(-10 * time.Minute)
	pastNext := time.Now().UTC().Add(-5 * time.Minute)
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

	sched.updateJobInStorage(ctx, job)
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 2*time.Second) //nolint:errcheck

	updated, err := sched.storage.Read(ctx, secCtx, CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("Read(%s): %v", CapHeartbeatJobID, err)
	}
	nextRunStr, ok := updated[objects.FieldKeyNextRunAt].(string)
	if !ok || nextRunStr == emptyValue {
		t.Fatalf("expected next_run_at string in storage, got %#v", updated[objects.FieldKeyNextRunAt])
	}
	nextRunAt, err := time.Parse(time.RFC3339, nextRunStr)
	if err != nil {
		t.Fatalf("parse next_run_at %q: %v", nextRunStr, err)
	}
	if !nextRunAt.After(time.Now().UTC().Add(-time.Second)) {
		t.Fatalf("expected next_run_at to advance into future for 5-field cron fallback, got %v (pastNext was %v)", nextRunAt, pastNext)
	}
}

func TestCapHeartbeat_Issue1611_SkippedBusyAdvancesAndNextTickDispatches(t *testing.T) {
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 2*time.Second) //nolint:errcheck
		_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("audit_event", 2*time.Second)   //nolint:errcheck
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	root := sched.projectRoot

	// 1. Seed SCH-cap-heartbeat and verify max_runtime_seconds is bounded.
	if _, err := EnsureCapHeartbeatJob(ctx, secCtx, sched.storage, root); err != nil {
		t.Fatalf("EnsureCapHeartbeatJob: %v", err)
	}
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 5*time.Second) //nolint:errcheck

	rawJob, err := sched.storage.Read(ctx, secCtx, CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("Read(%s): %v", CapHeartbeatJobID, err)
	}
	if gotMax, ok := rawJob[objects.FieldKeyMaxRuntimeSeconds]; !ok || gotMax == 0 {
		t.Fatalf("expected %s to be seeded on %s, got %#v", objects.FieldKeyMaxRuntimeSeconds, CapHeartbeatJobID, gotMax)
	}

	if err := sched.loadAndScheduleJobs(ctx, false); err != nil {
		t.Fatalf("loadAndScheduleJobs: %v", err)
	}
	job, ok := sched.lookupJobInCache(CapHeartbeatJobID)
	if !ok || job == nil {
		t.Fatalf("expected %s in scheduler cache", CapHeartbeatJobID)
	}

	// 2. Arm CAP gate and write a recent continuation timestamp (1m16s ago < 2m idle threshold).
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:       "claude",
		AgentID:      "tpm",
		DispatchMode: primaryorch.ClaudeDispatchModeHeadless,
	})
	beat1Now := time.Now().UTC()
	writeContinuationBudgetForTest(t, root, beat1Now.Add(-(time.Minute + 16*time.Second)))

	dispatched := 0
	handler := NewCapHeartbeatHandler(sched.storage, root, sched.logger)
	handler.now = func() time.Time { return beat1Now }
	handler.wakeFn = func(_ context.Context, _ string, _ primaryorch.Binding, _ primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		dispatched++
		return primaryorch.WakeResult{DeliveredTo: "test-seat"}, nil
	}

	// 3. Beat 1: executeJob hits skipped_busy.
	sched.executeJob(ctx, job, handler)
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 2*time.Second) //nolint:errcheck

	ev1 := readCapHeartbeatEvidenceForTest(t, root)
	if ev1.Outcome != CAPHeartbeatOutcomeSkippedBusy {
		t.Fatalf("beat 1: expected outcome %q, got %q (reason=%q)", CAPHeartbeatOutcomeSkippedBusy, ev1.Outcome, ev1.Reason)
	}
	if dispatched != 0 {
		t.Fatalf("beat 1: expected 0 dispatches during skipped_busy, got %d", dispatched)
	}

	// Assert last_run_at and next_run_at advanced and stateRegistry is clean.
	afterBeat1, err := sched.storage.Read(ctx, secCtx, CapHeartbeatJobID)
	if err != nil {
		t.Fatalf("Read after beat 1: %v", err)
	}
	if _, ok := afterBeat1[objects.FieldKeyLastRunAt].(string); !ok {
		t.Fatalf("beat 1: expected last_run_at persisted, got %#v", afterBeat1[objects.FieldKeyLastRunAt])
	}
	nextRun1Str, ok := afterBeat1[objects.FieldKeyNextRunAt].(string)
	if !ok {
		t.Fatalf("beat 1: expected next_run_at persisted, got %#v", afterBeat1[objects.FieldKeyNextRunAt])
	}
	nextRun1, err := time.Parse(time.RFC3339, nextRun1Str)
	if err != nil || !nextRun1.After(time.Now().UTC().Add(-time.Second)) {
		t.Fatalf("beat 1: expected future next_run_at, got %q (err=%v)", nextRun1Str, err)
	}
	if st, err := sched.stateRegistry.GetExecutionState(CapHeartbeatJobID); err != nil || st != nil {
		t.Fatalf("beat 1: expected clean execution state after skipped_busy, got st=%+v err=%v", st, err)
	}

	// 4. Simulate an interrupted next beat leaving an orphaned 1-hour lease from a dead daemon PID,
	//    followed by daemon restart reconciliation + advancing past the idle threshold.
	deadPID := findDeadPIDForTest(t)
	if _, err := sched.stateRegistry.RegisterExecutionWithLease(CapHeartbeatJobID, "exec-orphaned-0655", deadPID, 3600); err != nil {
		t.Fatalf("RegisterExecutionWithLease (orphan): %v", err)
	}
	if reconciled := sched.reconcileOrphanedInProgressStatesOnStart(); reconciled != 1 {
		t.Fatalf("expected startup reconciliation to clear orphaned dead-PID lease, reconciled=%d", reconciled)
	}

	beat2Now := beat1Now.Add(5 * time.Minute)
	handler.now = func() time.Time { return beat2Now }

	// 5. Beat 2: executeJob must dispatch cleanly now that the seat is idle.
	sched.executeJob(ctx, job, handler)
	_ = caspkg.GetGlobalListingIndexWriteQueue().FlushKind("scheduler_job", 2*time.Second) //nolint:errcheck

	ev2 := readCapHeartbeatEvidenceForTest(t, root)
	if ev2.Outcome != CAPHeartbeatOutcomeDispatched {
		t.Fatalf("beat 2: expected outcome %q, got %q (reason=%q)", CAPHeartbeatOutcomeDispatched, ev2.Outcome, ev2.Reason)
	}
	if dispatched != 1 {
		t.Fatalf("beat 2: expected 1 dispatch after idle threshold passed, got %d", dispatched)
	}
}
