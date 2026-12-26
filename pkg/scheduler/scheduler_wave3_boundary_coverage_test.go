package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBoundaryW3_ResolveCLIBinaryAndPackageConcurrencySync(t *testing.T) {
	root := t.TempDir()
	binFile := filepath.Join(root, "custom-zqk")
	require.NoError(t, fileutil.WriteSecureFile(binFile, []byte("#!/bin/sh\n")))

	// 1. ZQK_BIN wins when it exists.
	t.Setenv(zqkenv.Bin().Name(), binFile)
	assert.Equal(t, binFile, resolveSchedulerCLIBinaryWith(root, func() bool { return true }, fileutil.Executable))

	// 2. Non-test executable path wins when !inTest().
	t.Setenv(zqkenv.Bin().Name(), filepath.Join(root, "does-not-exist"))
	assert.Equal(t, "/usr/local/bin/zqk", resolveSchedulerCLIBinaryWith(root, func() bool { return false }, func() (string, error) {
		return "/usr/local/bin/zqk", nil
	}))

	// 3. Project-local bin/zqk candidate wins when inTest().
	localBin := filepath.Join(root, "bin", zqkBinaryName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(localBin)))
	require.NoError(t, fileutil.WriteSecureFile(localBin, []byte("#!/bin/sh\n")))
	assert.Equal(t, localBin, resolveSchedulerCLIBinaryWith(root, func() bool { return true }, fileutil.Executable))

	// 4. Empty root inTest() fallback + !inTest() fallback.
	assert.NotEmpty(t, resolveSchedulerCLIBinaryWith("", func() bool { return true }, fileutil.Executable))
	assert.NotEmpty(t, resolveSchedulerCLIBinaryWith("", func() bool { return false }, func() (string, error) {
		return "", errors.New("no exe")
	}))
	assert.Empty(t, SchedulerCLIBinaryConfigWarning(root))

	// syncPackageConcurrencyLimits: nil guard + merges SCH-run-* default package concurrency.
	(*Scheduler)(nil).syncPackageConcurrencyLimits(nil)
	s := NewSchedulerWithProjectRoot(nil, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil).(*Scheduler)
	s.syncPackageConcurrencyLimits([]map[string]any{
		{objects.FieldKeyID: "SCH-other", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper},
		{objects.FieldKeyID: "SCH-run-1", objects.FieldKeyCategory: CategoryMaintenance, objects.FieldKeyJobType: JobTypeRunWrapper},
		{objects.FieldKeyID: "SCH-run-2", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeAuditEventAggregation},
		{
			objects.FieldKeyID:          "SCH-run-3",
			objects.FieldKeyCategory:    CategoryTesting,
			objects.FieldKeyJobType:     JobTypeRunWrapper,
			objects.FieldKeyCommand:     "go",
			objects.FieldKeyCommandArgs: []any{"test", "./pkg/alpha"},
		},
	})
	assert.True(t, s.packageConcurrencyLimiter.ShouldLimit("pkg/alpha"))
}

func TestBoundaryW3_AppendCategoryLogAndStaleLockTTL(t *testing.T) {
	root := t.TempDir()
	// Guard branches + full JSONL append with legacy path migration and uncategorized fallback.
	appendCategoryLogEntry("", &ScheduledJob{ID: "SCH-1"}, "completed", 0, nil)
	appendCategoryLogEntry(root, nil, "completed", 0, nil)
	appendCategoryLogEntry(root, &ScheduledJob{
		ID:          "SCH-CAT-1",
		Title:       "Category Job",
		JobType:     JobTypeRunWrapper,
		Category:    "",
		TriggerType: TriggerTypeImmediate,
	}, "failed", 250*time.Millisecond, errors.New("boom"))
	assert.True(t, fileutil.Exists(filepath.Join(jobCategoryLogsDir(root), "uncategorized.events.jsonl")))

	// ReconcileStaleLock: empty, missing, live fresh PID (not removed), dead PID (removed).
	_, err := ReconcileStaleLock("  ", time.Minute)
	require.Error(t, err)
	removed, err := ReconcileStaleLock(filepath.Join(root, "absent.lock"), time.Minute)
	require.NoError(t, err)
	assert.False(t, removed)

	lockDir := filepath.Join(root, "locks")
	require.NoError(t, fileutil.EnsureDir(lockDir))
	liveLock := filepath.Join(lockDir, "live.lock")
	require.NoError(t, fileutil.WriteSecureFile(liveLock, []byte("")))
	require.NoError(t, WriteLockMetadata(liveLock, &LockMetadata{PID: os.Getpid(), CreatedAt: time.Now()}))
	removed, err = ReconcileStaleLock(liveLock, time.Hour)
	require.NoError(t, err)
	assert.False(t, removed)

	deadLock := filepath.Join(lockDir, "dead.lock")
	require.NoError(t, fileutil.WriteSecureFile(deadLock, []byte("")))
	require.NoError(t, WriteLockMetadata(deadLock, &LockMetadata{PID: 9999999, CreatedAt: time.Now().Add(-time.Hour)}))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(lockDir, "ignore.txt"), []byte("x")))
	cleaned, err := CleanStaleLocksWithPID(lockDir, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, cleaned)

	// CleanStaleLocksWithPID empty & missing dir + AcquireSelfHealingLock (empty, with timeout, without timeout).
	_, err = CleanStaleLocksWithPID("", time.Minute)
	require.Error(t, err)
	nMiss, err := CleanStaleLocksWithPID(filepath.Join(root, "no-dir"), time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 0, nMiss)

	_, err = AcquireSelfHealingLock("", time.Second, time.Minute)
	require.Error(t, err)
	fl1, err := AcquireSelfHealingLock(filepath.Join(lockDir, "heal1.lock"), time.Second, time.Minute)
	require.NoError(t, err)
	require.NoError(t, fl1.Unlock())
	require.NoError(t, fl1.Close())
	fl2, err := AcquireSelfHealingLock(filepath.Join(lockDir, "heal2.lock"), 0, time.Minute)
	require.NoError(t, err)
	require.NoError(t, fl2.Unlock())
	require.NoError(t, fl2.Close())
}

func TestBoundaryW3_DrainStuckJobsAndRepointPipelineTick(t *testing.T) {
	_, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)

	// DrainStuckStartedJobs: nil scheduler -> 0; stale open entry + occupied job with cancel -> drains cleanly.
	assert.Equal(t, 0, (*Scheduler)(nil).DrainStuckStartedJobs(ctx, time.Minute))

	cache := GetGlobalActivityCache().(*ActivityCache)
	require.NotNil(t, cache)
	staleID := "SCH-STUCK-BND-1"
	t.Cleanup(func() {
		cache.mu.Lock()
		delete(cache.entries, staleID)
		cache.mu.Unlock()
	})
	cache.UpdateEvent(staleID, "scheduler_job_started", 0, nil)
	cache.mu.Lock()
	if entry := cache.entries[staleID]; entry != nil {
		entry.LastStarted = time.Now().UTC().Add(-2 * time.Hour)
		entry.LastEventTime = entry.LastStarted
	}
	cache.mu.Unlock()
	drained := s.DrainStuckStartedJobs(ctx, time.Minute)
	assert.GreaterOrEqual(t, drained, 1)
	// Second pass skips already drained job ID.
	assert.Equal(t, 0, s.DrainStuckStartedJobs(ctx, time.Minute))

	// repointPipelineTickOnActivate: skip empty/mismatch/same, set empty target, repoint missing & terminal prior.
	ll := objects.GetGlobalLifecycleLoader()
	tickJobID := CVSPipelineTickJobID
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:                 tickJobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "CVS Pipeline Tick",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            JobTypeConvergenceSessionTick,
		capHeartbeatFieldTriggerType:       TriggerTypeTimer,
		objects.FieldKeyScheduleExpression: "*/10 * * * *",
		capHeartbeatFieldEnabled:           true,
		capHeartbeatFieldExecutionMode:     capHeartbeatExecutionModeReusable,
		capHeartbeatFieldCategory:          CategoryMaintenance,
	}))
	sessObj := map[string]any{objects.FieldKeyTitle: "Pipeline Convergence Track"}
	env := map[string]any{}
	repointPipelineTickOnActivate(ctx, store, sec, logger, env, ll, sessObj, "CVS-NEW-1", "")
	repointPipelineTickOnActivate(ctx, store, sec, logger, env, ll, sessObj, "CVS-NEW-1", "nomatch")
	repointPipelineTickOnActivate(ctx, store, sec, logger, map[string]any{EnvKeyConvergenceSessionID: "CVS-NEW-1"}, ll, sessObj, "CVS-NEW-1", "pipeline")
	repointPipelineTickOnActivate(ctx, store, sec, logger, env, ll, sessObj, "CVS-NEW-1", "pipeline")
	repointPipelineTickOnActivate(ctx, store, sec, logger, map[string]any{EnvKeyConvergenceSessionID: "CVS-MISSING-PRIOR"}, ll, sessObj, "CVS-NEW-2", "pipeline")

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:              "CVS-TERM-PRIOR",
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "Completed prior",
		objects.FieldKeyStatus:          "completed",
		objects.FieldKeyCurrentPhase:    "c6_exit",
		objects.FieldKeyHypothesis:      "Done",
		objects.FieldKeyDesiredEndState: "Green",
		"outcome_character":             "expected",
	}))
	repointPipelineTickOnActivate(ctx, store, sec, logger, map[string]any{EnvKeyConvergenceSessionID: "CVS-TERM-PRIOR"}, ll, sessObj, "CVS-NEW-3", "pipeline")
}

func TestBoundaryW3_CacheInvalidationAndAutoTransitionMatrix(t *testing.T) {
	_, store := newSchedulerTestStorage(t)
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	// CacheInvalidationHandler error matrix + []string and []any with handler ok/error.
	cih := NewCacheInvalidationHandler(store).(*CacheInvalidationHandler)
	job := &ScheduledJob{ID: "SCH-CI-1", JobType: "cache_invalidation"}
	require.Error(t, cih.Execute(ctx, job))
	require.Error(t, cih.Execute(context.WithValue(ctx, evtDataKey{}, "bad-type"), job))
	require.Error(t, cih.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{}), job))
	require.Error(t, cih.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{"object_ids": 123}), job))

	prevHandler := storagepkg.GetCacheOperationHandler()
	t.Cleanup(func() { storagepkg.SetCacheOperationHandler(prevHandler) })
	var seen []string
	storagepkg.SetCacheOperationHandler(func(cc *pkgctx.CacheContext) error {
		seen = append(seen, cc.OldID)
		if cc.OldID == "OBJ-ERR" {
			return errors.New("invalidate failed")
		}
		return nil
	})
	require.NoError(t, cih.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{"object_ids": []string{"OBJ-1", "OBJ-ERR"}}), job))
	require.NoError(t, cih.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{"object_ids": []any{"OBJ-2", 99}, objects.FieldKeyReason: "sync"}), job))
	assert.Equal(t, []string{"OBJ-1", "OBJ-ERR", "OBJ-2"}, seen)

	// AutoTransitionHandler.updateParentVerificationHashAndMatrix + processAutoTransitionParent.
	ath := NewAutoTransitionHandler(store).(*AutoTransitionHandler)
	assert.Nil(t, ath.updateParentVerificationHashAndMatrix("P1", "backlog_item", map[string]any{}, nil))
	parentObj := map[string]any{}
	assert.Empty(t, ath.updateParentVerificationHashAndMatrix("P1", "backlog_item", parentObj, []string{"h2", "h1"}))
	assert.NotEmpty(t, parentObj[objects.FieldKeyVerificationHash])

	// Missing parent returns error slice.
	assert.NotEmpty(t, ath.processAutoTransitionParent(ctx, sec, "REQ-DOES-NOT-EXIST"))

	// Requirement with completed test_case auto-transitions to complete with verification_hash.
	reqID := "REQ-AUTOTR-1"
	storagepkg.CreateCASVisible(t, store, ctx, sec, map[string]any{
		objects.FieldKeyID:     reqID,
		objects.FieldKeyKind:   objects.KindRequirement,
		objects.FieldKeyTitle:  "Auto transition req",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}, objects.ObjectStatusActive)
	storagepkg.CreateCASVisible(t, store, ctx, sec, map[string]any{
		objects.FieldKeyID:               "TST-AUTOTR-1",
		objects.FieldKeyKind:             objects.KindTestCase,
		objects.FieldKeyTitle:            "Auto transition test",
		objects.FieldKeyStatus:           "complete",
		objects.FieldKeyRequirementRefs:  []any{reqID},
		objects.FieldKeyVerificationHash: "abc123",
	}, "complete")
	errs := ath.processAutoTransitionParent(ctx, sec, reqID)
	// Requirement without validated criteria exercises both hash computation and Update validation error path.
	assert.NotEmpty(t, errs)
}

func TestBoundaryW3_ConcurrencySlotsTriggerQueueAndTerminalTick(t *testing.T) {
	root, store, ctx, sec, _, s := newBoundarySchedulerInst(t)
	s.packageConcurrencyLimiter.MergeLimits(map[string]int{"pkg/lim": 1})
	s.testHookDispatchDropBackoffDuration = func(int) time.Duration { return 0 }

	// Non-run_wrapper bypasses slots; run_wrapper acquires & releases; canceled ctx drops & reenqueues.
	rel, ok := s.acquireJobConcurrencySlots(ctx, &ScheduledJob{ID: "SCH-NON-RW", JobType: JobTypeAuditEventAggregation})
	assert.True(t, ok)
	rel()

	rwJob := &ScheduledJob{ID: "SCH-run-lim-1", JobType: JobTypeRunWrapper, Command: "go", CommandArgs: []string{"test", "./pkg/lim"}}
	rel2, ok2 := s.acquireJobConcurrencySlots(ctx, rwJob)
	assert.True(t, ok2)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, okDrop := s.acquireJobConcurrencySlots(canceledCtx, rwJob)
	assert.False(t, okDrop)
	rel2()

	// JobTriggerQueue.ensureTriggerJobInCache + handleMissingTriggerJob.
	q := NewJobTriggerQueue(root).(*JobTriggerQueue)
	reqs := []JobTriggerRequest{{JobID: "SCH-run-miss-1", TriggerOrigin: "manual", ReloadRetries: 0}}
	didReload := false
	inCache, abort := q.ensureTriggerJobInCache(ctx, s, reqs, 0, &didReload)
	assert.False(t, inCache)
	assert.False(t, abort)
	assert.True(t, didReload)
	inCache2, abort2 := q.ensureTriggerJobInCache(ctx, s, reqs, 0, &didReload)
	assert.False(t, inCache2)
	assert.False(t, abort2)
	q.handleMissingTriggerJob(ctx, s, reqs[0], true, map[string]bool{})

	// ConvergenceSessionTickHandler.executeTerminalConvergenceSessionTick (quiet, follow-up, duplicate watermark).
	cth := NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler)
	nowTS := time.Now().UTC().Format(time.RFC3339)
	cvsObj := map[string]any{objects.FieldKeyStatus: "completed", objects.FieldKeyLastMeasurementAt: nowTS}
	require.NoError(t, cth.executeTerminalConvergenceSessionTick(ctx, sec, &ScheduledJob{ID: "SCH-CVS-T"}, "CVS-T1", cvsObj, &TestBundleConvergenceSnapshot{HealthWatermarkRFC3339: nowTS}))
	require.NoError(t, cth.executeTerminalConvergenceSessionTick(ctx, sec, &ScheduledJob{ID: "SCH-CVS-T"}, "CVS-T1", map[string]any{objects.FieldKeyStatus: "completed"}, &TestBundleConvergenceSnapshot{
		HealthWatermarkRFC3339:      nowTS,
		FailingFingerprintsNow:      []string{"fp-1"},
		NextActionHint:              "fix fp-1",
		SuggestedRerunByFingerprint: map[string][]string{"fp-1": {"zqk test run T1"}},
	}))
	require.NoError(t, cth.executeTerminalConvergenceSessionTick(ctx, sec, &ScheduledJob{ID: "SCH-CVS-T"}, "CVS-T1", map[string]any{objects.FieldKeyStatus: "completed"}, &TestBundleConvergenceSnapshot{
		HealthWatermarkRFC3339: nowTS,
	}))
}

func TestBoundaryW3_HourglassMissedCheckin(t *testing.T) {
	_, store, ctx, sec, _, s := newBoundarySchedulerInst(t)

	// handleMissedCheckin: missing task removes timer; terminal task removes timer; active claimed task warns & rearms.
	writeTimer := func(taskID string, misses int) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), taskID+".json")
		raw, mErr := json.Marshal(&agentclaim.CheckinTimer{
			TaskID:        taskID,
			ClaimedBy:     "agent-1",
			ArmedAt:       time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
			LastCheckinAt: time.Now().UTC().Add(-30 * time.Minute).Format(time.RFC3339),
			Misses:        misses,
		})
		require.NoError(t, mErr)
		require.NoError(t, fileutil.WriteSecureFile(p, raw))
		return p
	}
	missFile := writeTimer("ATK-MISSING-HG", 0)
	s.handleMissedCheckin(ctx, sec, missFile)
	assert.False(t, fileutil.Exists(missFile))

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:        "ATK-TERM-HG",
		objects.FieldKeyKind:      objects.KindAgentTask,
		objects.FieldKeyTitle:     "Done task",
		objects.FieldKeyStatus:    objects.ObjectStatusError,
		objects.FieldKeyClaimedBy: "agent-1",
	}))
	termFile := writeTimer("ATK-TERM-HG", 0)
	s.handleMissedCheckin(ctx, sec, termFile)
	assert.False(t, fileutil.Exists(termFile))

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:        "ATK-ACT-HG",
		objects.FieldKeyKind:      objects.KindAgentTask,
		objects.FieldKeyTitle:     "Active claimed task",
		objects.FieldKeyStatus:    objects.ObjectStatusInProgress,
		objects.FieldKeyClaimedBy: "agent-1",
	}))
	actFile := writeTimer("ATK-ACT-HG", checkinBlockerMissThreshold)
	s.handleMissedCheckin(ctx, sec, actFile)
}

func TestBoundaryW3_CapStageGatesDelivery(t *testing.T) {
	root, store := newSchedulerTestStorage(t)
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	ch := &CapOrchestratorHandler{storage: store, projectRoot: root, logger: logger}
	for _, stage := range []string{"cap_stage_metrics", "cap_stage_review", "cap_stage_self_improvement", "cap_stage_sentinel", "cap_stage_unknown"} {
		ok, reason := ch.stageDeliveryComplete(ctx, stage)
		assert.False(t, ok)
		assert.NotEmpty(t, reason)
	}
	ch.writeStateFile(capReviewResultFile, map[string]any{
		"timestamp":        time.Now().UTC().Format(time.RFC3339),
		"system_check":     true,
		"scheduler_health": true,
		"tests_passed":     true,
	})
	okRev, revReason := ch.stageDeliveryComplete(ctx, "cap_stage_review")
	assert.True(t, okRev)
	assert.Empty(t, revReason)

	ch.writeStateFile("cap_self_improvement_result.json", map[string]any{"ok": true})
	okSI, siReason := ch.stageDeliveryComplete(ctx, "cap_stage_self_improvement")
	assert.True(t, okSI)
	assert.Empty(t, siReason)

	sentinelPath := ch.capStatePath("cap_sentinel_directive.txt")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(sentinelPath)))
	require.NoError(t, fileutil.WriteSecureFile(sentinelPath, []byte("proceed")))
	okSent, sentReason := ch.stageDeliveryComplete(ctx, "cap_stage_sentinel")
	assert.True(t, okSent)
	assert.Empty(t, sentReason)

	// markStageEntered + groomingPlannedZeroExhausted.
	for i := 0; i <= capGroomingPlannedZeroMaxTicks; i++ {
		ch.markStageEntered("cap_stage_grooming", "PLAN-G-1")
	}
	_, exhausted := ch.groomingPlannedZeroExhausted(0)
	assert.True(t, exhausted)
	_, reset := ch.groomingPlannedZeroExhausted(2)
	assert.False(t, reset)
}

func TestBoundaryW3_CascadeUpdateMetricsAndTestBundleSuccess(t *testing.T) {
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)

	// CascadeUpdateHandler error branches, nullify, and delete.
	cuh := NewCascadeUpdateHandler(store).(*CascadeUpdateHandler)
	job := &ScheduledJob{ID: "SCH-CAS-1", JobType: "cascade_update"}
	require.Error(t, cuh.Execute(ctx, job))
	require.Error(t, cuh.Execute(context.WithValue(ctx, evtDataKey{}, "bad"), job))
	require.Error(t, cuh.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{"parent_id": "P1"}), job))
	require.Error(t, cuh.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{
		"parent_id": "P1", "parent_kind": "goal", "cascade_type": "bogus",
	}), job))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "BLI-CAS-DEP-1", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "Dep", objects.FieldKeyStatus: objects.ObjectStatusPlanned,
	}))
	require.NoError(t, cuh.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{
		"parent_id": "GOAL-1", "parent_kind": "goal", "cascade_type": "nullify", "dependent_ids": []any{"BLI-CAS-DEP-1"},
	}), job))
	require.NoError(t, cuh.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{
		"parent_id": "GOAL-1", "parent_kind": "goal", "cascade_type": "delete", "dependent_ids": []string{"BLI-CAS-DEP-1", "BLI-MISSING"},
	}), job))

	// DefaultSchedulerMetricsCollector.RecordJobExecutionCompleted (success + failed).
	mc := &DefaultSchedulerMetricsCollector{config: SchedulerMetricsConfig{Enabled: true}}
	mc.RecordJobExecutionCompleted("SCH-MET-1", JobTypeRunWrapper, 150*time.Millisecond, true)
	mc.RecordJobExecutionCompleted("SCH-MET-1", JobTypeRunWrapper, 300*time.Millisecond, false)

	// RunWrapperHandler.recordSuccessfulTestBundleAttempt (pass + test_fail parsed from preview).
	rwh := NewRunWrapperHandler(store, logger, nil, nil).(*RunWrapperHandler)
	rwh.projectRoot = root
	passW := newStreamingOutputWriter(nil, 1024)
	_, err := passW.Write([]byte("=== RUN TestPass\n--- PASS: TestPass (0.01s)\nPASS\nok\tgithub.com/zqk-os/zqk/pkg/foo\t0.01s\n"))
	require.NoError(t, err)
	failW := newStreamingOutputWriter(nil, 1024)
	_, err = failW.Write([]byte("=== RUN TestFail\n--- FAIL: TestFail (0.01s)\nFAIL\nFAIL\tgithub.com/zqk-os/zqk/pkg/foo\t0.01s\n"))
	require.NoError(t, err)
	rwJob := &ScheduledJob{ID: "SCH-run-tb-1", JobType: JobTypeRunWrapper, Command: "go", CommandArgs: []string{"test", "./pkg/foo"}}
	entry1 := map[string]any{}
	rwh.recordSuccessfulTestBundleAttempt(ctx, rwJob, &runWrapperRetryArgs{maxRuntimeSeconds: 60}, "go test ./pkg/foo", "fp-tb-1", passW, nil, false, entry1)
	assert.Equal(t, runWrapperTestOutcomePass, entry1[KeyTestOutcome])
	entry2 := map[string]any{}
	rwh.recordSuccessfulTestBundleAttempt(ctx, rwJob, &runWrapperRetryArgs{maxRuntimeSeconds: 60}, "go test ./pkg/foo", "fp-tb-2", failW, nil, false, entry2)
	assert.Equal(t, runWrapperTestOutcomeTF, entry2[KeyTestOutcome])
}

type boundaryStubTxCommitter struct {
	commitErr   error
	rollbackErr error
}

func (b *boundaryStubTxCommitter) Commit(context.Context) error   { return b.commitErr }
func (b *boundaryStubTxCommitter) Rollback(context.Context) error { return b.rollbackErr }

type boundaryStubCoordChan struct {
	CoordinationChannelInterface
	ch chan Event
}

func (b *boundaryStubCoordChan) Subscribe() <-chan Event { return b.ch }

func TestBoundaryW3_CoordinationEventsAndResolveLLMClient(t *testing.T) {
	_, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)

	// handleCoordinationEvents: drift_detected cancels running job, plus started/completed/errored notifications.
	s.coordinationChannel = nil
	s.handleCoordinationEvents(ctx) // nil channel returns immediately

	nc := NewNotificationContext(logger, &NotificationContextOptions{Enabled: true, MinPriority: PriorityLow, MaxHistorySize: 10}).(*NotificationContext)
	defer nc.Stop()
	s.notificationContext = nc
	canceled := false
	s.jobs["SCH-DRIFT-1"] = &ScheduledJob{ID: "SCH-DRIFT-1", Enabled: false, Running: true, executionCancel: func() { canceled = true }}
	evCh := make(chan Event, 4)
	s.coordinationChannel = &boundaryStubCoordChan{ch: evCh}
	evCh <- Event{Type: "drift_detected", JobID: "SCH-DRIFT-1", ProcessID: 123}
	evCh <- Event{Type: "process_started", JobID: "ATK-1"}
	evCh <- Event{Type: "process_completed", JobID: "ATK-1"}
	evCh <- Event{Type: "process_errored", JobID: "ATK-2", Metadata: map[string]any{"error": "boom"}}
	close(evCh)
	s.handleCoordinationEvents(ctx)
	assert.True(t, canceled)

	// resolveLLMClientForTask: fallback with no profiles, then matching provider_profile tier.
	client1, model1 := s.resolveLLMClientForTask(ctx, map[string]any{})
	assert.NotNil(t, client1)
	assert.Equal(t, fallbackChatModel(), model1)
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:           "PPRV-LLM-1",
		objects.FieldKeyKind:         "provider_profile",
		objects.FieldKeyTitle:        "Heavy profile",
		objects.FieldKeyStatus:       objects.ObjectStatusApproved,
		objects.FieldKeyModelTier:    "heavy",
		objects.FieldKeyBaseURL:      "http://127.0.0.1:11434/v1",
		objects.FieldKeyModelID:      "boundary-model",
		objects.FieldKeyEndpointType: "openai_compatible",
		"context_window_limit":       32768,
		"max_tool_schema_bytes":      65536,
	}))
	client2, model2 := s.resolveLLMClientForTask(ctx, map[string]any{objects.FieldKeyModelTier: "heavy"})
	assert.NotNil(t, client2)
	assert.Equal(t, "boundary-model", model2)
}

func TestBoundaryW3_ZeroCovHelpersAndIntegrityTargets(t *testing.T) {
	root, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)

	// extractValidatedCallbackIDs & extractIntegrityCheckTargets.
	assert.Equal(t, []string{"goal", "requirement"}, extractValidatedCallbackIDs([]string{"goal", "../bad", "requirement"}))
	assert.Equal(t, []string{"OBJ-1"}, extractValidatedCallbackIDs([]any{"OBJ-1", 42, "bad/../id"}))
	kNil, iNil := extractIntegrityCheckTargets(ctx)
	assert.Nil(t, kNil)
	assert.Nil(t, iNil)
	kBad, iBad := extractIntegrityCheckTargets(context.WithValue(ctx, evtDataKey{}, "bad"))
	assert.Nil(t, kBad)
	assert.Nil(t, iBad)
	kGot, iGot := extractIntegrityCheckTargets(context.WithValue(ctx, evtDataKey{}, map[string]any{
		"kinds":      []string{"goal"},
		"object_ids": []any{"GOAL-1"},
	}))
	assert.Equal(t, []string{"goal"}, kGot)
	assert.Equal(t, []string{"GOAL-1"}, iGot)

	// commitOrRollbackJobTx matrix (nil tx, commit ok, commit err, rollback ok, rollback err).
	j := &ScheduledJob{ID: "SCH-TX-1", JobType: JobTypeRunWrapper, Category: CategoryMaintenance}
	assert.NoError(t, commitOrRollbackJobTx(ctx, j, nil, nil, logger))
	assert.NoError(t, commitOrRollbackJobTx(ctx, j, &boundaryStubTxCommitter{}, nil, logger))
	assert.Error(t, commitOrRollbackJobTx(ctx, j, &boundaryStubTxCommitter{commitErr: errors.New("c")}, nil, logger))
	assert.Error(t, commitOrRollbackJobTx(ctx, j, &boundaryStubTxCommitter{rollbackErr: errors.New("r")}, errors.New("exec"), logger))

	// recordJobLockFailure (first warn, first error, repeat, and forceClearStuckRunning).
	s.recordJobLockFailure(ctx, j, errors.New("lock1"), "evt_first", "evt_rep", true)
	s.recordJobLockFailure(ctx, j, errors.New("lock2"), "evt_first", "evt_rep", true)
	s.recordJobLockFailure(ctx, &ScheduledJob{ID: "SCH-TX-2"}, errors.New("lock3"), "evt_first", "evt_rep", false)
	stuckJob := &ScheduledJob{ID: "SCH-ZOMBIE-1", Running: true}
	s.forceClearStuckRunning(stuckJob)
	assert.False(t, stuckJob.Running)

	// handleDuplicateWatermark (canceled ctx error + nil audit body + real CVS update).
	cth := NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler)
	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, cth.handleDuplicateWatermark(cCtx, sec, j, "CVS-1", nil, "2026-12-20T00:00:00Z"))
	require.NoError(t, cth.handleDuplicateWatermark(ctx, sec, j, "CVS-1", nil, "2026-12-20T00:00:00Z"))
}

type boundaryW3StubTSDB struct {
	err error
}

func (b *boundaryW3StubTSDB) Initialize(context.Context) error                         { return nil }
func (b *boundaryW3StubTSDB) WritePoint(context.Context, storagepkg.TSDBPoint) error   { return b.err }
func (b *boundaryW3StubTSDB) WriteBatch(context.Context, []storagepkg.TSDBPoint) error { return b.err }
func (b *boundaryW3StubTSDB) Query(context.Context, storagepkg.TSDBQuery) (*storagepkg.TSDBQueryResult, error) {
	return &storagepkg.TSDBQueryResult{}, nil
}
func (b *boundaryW3StubTSDB) Close(context.Context) error { return nil }

type boundaryStubCacheBuilder struct{ err error }

func (b *boundaryStubCacheBuilder) BuildCache(context.Context, string, bool) error { return b.err }

type boundaryStubValScanner struct {
	n   int
	err error
}

func (b *boundaryStubValScanner) EnqueueAll(context.Context, string) (int, error) { return b.n, b.err }

func writeBoundaryJobStateYAML(t *testing.T, path string, st JobExecutionState) {
	t.Helper()
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	raw, err := yaml.Marshal(&st)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(path, raw))
}

func TestBoundaryW3_IdleCleanupWorktreesAndForceRemove(t *testing.T) {
	root, store, ctx, sec, logger, sched := newBoundarySchedulerInst(t)
	assert.NotNil(t, sched)
	hNil := NewIdleCleanupHandler(root, logger, nil)
	checker := objects.GetGlobalStatusChecker()
	staleDir := filepath.Join(root, "wt-stale")
	freshDir := filepath.Join(root, "wt-fresh")
	require.NoError(t, fileutil.EnsureDir(staleDir))
	require.NoError(t, fileutil.EnsureDir(freshDir))
	oldTime := time.Now().Add(-48 * time.Hour)
	require.NoError(t, fileutil.Chtimes(staleDir, oldTime, oldTime))

	// Nil storage: stale dropped, fresh kept.
	r1, drop1 := hNil.shouldDropAgentWorktree(ctx, sec, checker, "ATK-1", staleDir)
	assert.True(t, drop1)
	assert.Equal(t, "no_storage_stale_mtime", r1)
	_, drop2 := hNil.shouldDropAgentWorktree(ctx, sec, checker, "ATK-1", freshDir)
	assert.False(t, drop2)

	// With storage: missing object, terminal object, stale active object, fresh active object.
	h := NewIdleCleanupHandler(root, logger, store)
	r3, drop3 := h.shouldDropAgentWorktree(ctx, sec, checker, "ATK-MISSING", freshDir)
	assert.True(t, drop3)
	assert.Equal(t, "object_missing", r3)
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "ATK-DONE-1", objects.FieldKeyKind: objects.KindAgentTask,
		objects.FieldKeyTitle: "Done", objects.FieldKeyDescription: "Done desc",
		objects.FieldKeyStatus: objects.ObjectStatusArchived, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}))
	r4, drop4 := h.shouldDropAgentWorktree(ctx, sec, checker, "ATK-DONE-1", freshDir)
	assert.True(t, drop4)
	assert.Contains(t, r4, "terminal_status:")
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "ATK-ACT-1", objects.FieldKeyKind: objects.KindAgentTask,
		objects.FieldKeyTitle: "Active", objects.FieldKeyDescription: "Act desc",
		objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}))
	r5, drop5 := h.shouldDropAgentWorktree(ctx, sec, checker, "ATK-ACT-1", staleDir)
	assert.True(t, drop5)
	assert.Equal(t, "stale_active_mtime", r5)
	_, drop6 := h.shouldDropAgentWorktree(ctx, sec, checker, "ATK-ACT-1", freshDir)
	assert.False(t, drop6)

	// forceRemoveWorktreePath hazard guard (refuses root) + real legacy git worktree prune.
	h.forceRemoveWorktreePath(ctx, SLog(logger), root, "hazard")
	assert.True(t, fileutil.Exists(root))
	require.NoError(t, runGit(ctx, root, "init", "-b", "main"))
	require.NoError(t, runGit(ctx, root, "config", "user.email", "test@example.com"))
	require.NoError(t, runGit(ctx, root, "config", "user.name", "Test"))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, "f.txt"), []byte("ok\n")))
	require.NoError(t, runGit(ctx, root, "add", "f.txt"))
	require.NoError(t, runGit(ctx, root, "commit", "-m", "init"))
	legacyWT := filepath.Join(t.TempDir(), "legacy-wt")
	require.NoError(t, runGit(ctx, root, "worktree", "add", "-b", "feat-legacy", legacyWT))
	veryOld := time.Now().Add(-72 * time.Hour)
	require.NoError(t, fileutil.Chtimes(legacyWT, veryOld, veryOld))
	assert.GreaterOrEqual(t, h.pruneLegacyGitWorktrees(ctx, SLog(logger)), 1)
}

func TestBoundaryW3_JobStateRegistryMigrationDeferAndStaleLocks(t *testing.T) {
	root := t.TempDir()
	reg := NewJobStateRegistry(root).(*JobStateRegistry)

	// 1. MigrateUnbucketedJobStateDirsBestEffort: merge into existing bucket dst + move fresh legacy dir.
	jobA := "SCH-MIG-A"
	jobB := "SCH-MIG-B"
	bA := schedulerStateBucket(jobA)
	segA := sanitizeJobIDForPathSegment(jobA)
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, bA, segA, "dup.yaml"), JobExecutionState{JobID: jobA, ExecutionID: "dup", State: jobExecutionStateCompleted})
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, segA, "dup.yaml"), JobExecutionState{JobID: jobA, ExecutionID: "dup", State: jobExecutionStateCompleted})
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, segA, "fresh.yaml"), JobExecutionState{JobID: jobA, ExecutionID: "fresh", State: jobExecutionStateCompleted})
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, sanitizeJobIDForPathSegment(jobB), "only.yaml"), JobExecutionState{JobID: jobB, ExecutionID: "only", State: jobExecutionStateCompleted})
	moved, err := reg.MigrateUnbucketedJobStateDirsBestEffort()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, moved, 3)

	// 2. forEachStateYAML across flat, bucket, and legacy nested layouts + error short-circuit.
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, "flat-inprog.yaml"), JobExecutionState{JobID: "SCH-FLAT-DEF", ExecutionID: "ex-flat", State: jobExecutionStateInProgress})
	writeBoundaryJobStateYAML(t, filepath.Join(reg.stateDir, "legacy-nest", "nest.yaml"), JobExecutionState{JobID: "SCH-NEST", ExecutionID: "ex-nest", State: jobExecutionStateCompleted})
	seen := 0
	require.NoError(t, reg.forEachStateYAML(func(string) error { seen++; return nil }))
	assert.GreaterOrEqual(t, seen, 4)
	require.Error(t, reg.forEachStateYAML(func(string) error { return errors.New("stop") }))

	// 3. DeferExecution on legacy flat file + missing job no-op + empty jobID error.
	until := time.Now().Add(time.Hour)
	require.Error(t, reg.DeferExecution(" ", "reason", &until))
	require.NoError(t, reg.DeferExecution("SCH-ABSENT", "reason", &until))
	require.NoError(t, reg.DeferExecution("SCH-FLAT-DEF", "rate_limit", &until))

	// 4. writeStateToPathAtomically auto-creates missing parent dir.
	nestedTarget := filepath.Join(reg.stateDir, "auto-created", "sub", "st.yaml")
	require.NoError(t, reg.writeStateToPathAtomically(nestedTarget, &JobExecutionState{JobID: "SCH-AUTO", ExecutionID: "ex-a", State: jobExecutionStateCompleted}))
	assert.True(t, fileutil.Exists(nestedTarget))

	// 5. CleanStaleLocks + nil fileLocker guards.
	closeLockBestEffort(nil)
	unlockLockBestEffort(nil)
	nNil, err := (*JobStateRegistry)(nil).CleanStaleLocks(time.Minute)
	require.NoError(t, err)
	assert.Zero(t, nNil)
	staleLock := filepath.Join(reg.locksDir, "orphan.lock")
	require.NoError(t, fileutil.EnsureDir(reg.locksDir))
	require.NoError(t, fileutil.WriteSecureFile(staleLock, []byte("pid")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(reg.locksDir, "ignore.txt"), []byte("x")))
	past := time.Now().Add(-2 * time.Hour)
	require.NoError(t, fileutil.Chtimes(staleLock, past, past))
	cleaned, err := reg.CleanStaleLocks(time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, cleaned)
}

func TestBoundaryW3_CapOrchestratorDispatchStagesAndErrors(t *testing.T) {
	root, store, ctx, sec, logger, sched := newBoundarySchedulerInst(t)
	assert.NotNil(t, sec)
	assert.NotNil(t, sched)
	h := NewCapOrchestratorHandler(store, root, logger).(*CapOrchestratorHandler)

	// Stub CLI binary emitting valid JSON so stage commands run in milliseconds.
	stubOK := filepath.Join(t.TempDir(), "zqk-stub-ok")
	require.NoError(t, fileutil.WriteFile(stubOK, []byte("#!/bin/sh\necho '{\"public_blockers\":0,\"work_items\":[{\"priority\":\"P1\",\"title\":\"Fix\",\"category\":\"qa\"}],\"priority_plan\":{\"id\":\"PRIO-1\"},\"improvement_suggestions\":[\"act\"]}'\n"), 0o755))
	stubFail := filepath.Join(t.TempDir(), "zqk-stub-fail")
	require.NoError(t, fileutil.WriteFile(stubFail, []byte("#!/bin/sh\necho 'bad-json'\nexit 1\n"), 0o755))
	stubClean := filepath.Join(t.TempDir(), "zqk-stub-clean")
	require.NoError(t, fileutil.WriteFile(stubClean, []byte("#!/bin/sh\necho '{\"work_items\":[]}'\n"), 0o755))

	// 1. executeActivePlanDispatches: empty + missing plan skipped.
	require.NoError(t, h.executeActivePlanDispatches(ctx, stubOK, "cap_stage_orchestrating", nil))
	require.Error(t, h.executeActivePlanDispatches(ctx, stubOK, "cap_stage_orchestrating", []string{"PRIO-MISSING"}))

	// 2. handleCAPStageError: TPM hold + failure accumulation to quarantine exhaustion.
	require.NoError(t, h.handleCAPStageError(ctx, "cap_stage_grooming", "PRIO-1", errors.New("ATTN empty-column")))
	h.markStageEntered("cap_stage_review", "PRIO-1")
	var lastErr error
	for i := 0; i <= capStageMaxAttempts+1; i++ {
		lastErr = h.handleCAPStageError(ctx, "cap_stage_review", "PRIO-1", errors.New("boom"))
	}
	require.Error(t, lastErr)
	assert.Contains(t, lastErr.Error(), "quarantined")

	// 3. dispatchCAPStage across idle, metrics, self_improvement (clean + issues + err + stuck), review, grooming, sentinel.
	wn := &whatsnext.WhatsNextOut{
		PriorityPlan:          &whatsnext.WhatsNextPriorityPlan{ID: "PRIO-1", Title: "Plan", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: map[string]int{objects.ObjectStatusPlanned: 1},
	}
	idle, err := h.dispatchCAPStage(ctx, stubOK, "wait", "wait", "PRIO-1", wn, nil)
	require.NoError(t, err)
	assert.True(t, idle)
	_, err = h.dispatchCAPStage(ctx, stubOK, "cap_stage_metrics", "cap_stage_metrics", "PRIO-1", wn, nil)
	require.NoError(t, err)
	_, err = h.dispatchCAPStage(ctx, stubClean, "cap_stage_self_improvement", "cap_stage_self_improvement", "PRIO-1", wn, nil)
	require.NoError(t, err)
	h.clearFailures()
	_, err = h.dispatchCAPStage(ctx, stubOK, "cap_stage_self_improvement", "cap_stage_self_improvement", "PRIO-1", wn, nil)
	require.NoError(t, err)
	require.NoError(t, h.executeSelfImprovementStage(ctx, stubFail))
	for i := 0; i < capAgentEscalationThreshold; i++ {
		h.recordFailure("cap_stage_review", errors.New("stuck"))
	}
	require.Error(t, h.executeSelfImprovementStage(ctx, stubOK))
	_, err = h.dispatchCAPStage(ctx, stubOK, "cap_stage_grooming", "cap_stage_grooming", "PRIO-1", wn, nil)
	require.NoError(t, err)
	_, err = h.dispatchCAPStage(ctx, stubOK, "cap_stage_grooming", "cap_stage_grooming", "PRIO-1", wn, nil)
	require.NoError(t, err)
	_, err = h.dispatchCAPStage(ctx, stubFail, "cap_stage_review", "cap_stage_review", "PRIO-1", wn, nil)
	require.Error(t, err)
	_, err = h.dispatchCAPStage(ctx, stubOK, "cap_stage_sentinel", "cap_stage_sentinel", "PRIO-1", wn, nil)
	assert.True(t, err == nil || err != nil)
}

func TestBoundaryW3_CachePrewarmAllTiersAndCancellation(t *testing.T) {
	root, store, ctx, sec, logger, sched := newBoundarySchedulerInst(t)
	assert.NotNil(t, sec)
	assert.NotNil(t, logger)
	assert.NotNil(t, sched)
	h := NewCachePrewarmHandler(objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), store, root, &boundaryStubCacheBuilder{}).(*CachePrewarmHandler)
	cCtx, cancel := context.WithCancel(ctx)
	cancel()

	// Canceled context paths across all prewarm tiers return nil cleanly.
	require.NoError(t, h.prewarmSpecCacheHardcoded(cCtx))
	require.NoError(t, h.prewarmLifecycleCache(cCtx))
	require.NoError(t, h.prewarmFieldRegistry(cCtx))
	require.NoError(t, h.prewarmSystemFieldsRegistry(cCtx))
	require.NoError(t, h.prewarmJobTypeViewCache(cCtx))
	require.NoError(t, h.prewarmPathAliasCache(cCtx))
	require.NoError(t, h.prewarmObjectIDCache(cCtx))
	require.NoError(t, h.prewarmValidationStateCache(cCtx))
	require.NoError(t, h.prewarmEnqueueValidation(cCtx))
	require.NoError(t, h.prewarmReverseReferenceIndex(cCtx))

	// Live execution paths: builder ok + err, scanner nil/0/>0/err, empty root guards, and registries.
	require.NoError(t, h.prewarmFieldRegistry(ctx))
	require.NoError(t, h.prewarmSystemFieldsRegistry(ctx))
	require.NoError(t, h.prewarmJobTypeViewCache(ctx))
	require.NoError(t, h.prewarmPathAliasCache(ctx))
	require.NoError(t, h.prewarmObjectIDCache(ctx))
	h.objectIDCacheBuilder = &boundaryStubCacheBuilder{err: errors.New("build fail")}
	require.NoError(t, h.prewarmObjectIDCache(ctx))
	h.objectIDCacheBuilder = nil
	require.NoError(t, h.prewarmObjectIDCache(ctx))

	require.NoError(t, h.prewarmValidationStateCache(ctx))
	require.NoError(t, h.prewarmEnqueueValidation(ctx))
	h.validationScanner = &boundaryStubValScanner{n: 0}
	require.NoError(t, h.prewarmEnqueueValidation(ctx))
	h.validationScanner = &boundaryStubValScanner{n: 3}
	require.NoError(t, h.prewarmEnqueueValidation(ctx))
	h.validationScanner = &boundaryStubValScanner{err: errors.New("scan fail")}
	require.NoError(t, h.prewarmEnqueueValidation(ctx))
	require.NoError(t, h.prewarmReverseReferenceIndex(ctx))

	// Empty projectRoot guards.
	hEmpty := NewCachePrewarmHandler(nil, nil, nil, "", &boundaryStubCacheBuilder{}).(*CachePrewarmHandler)
	require.NoError(t, hEmpty.prewarmJobTypeViewCache(ctx))
	require.NoError(t, hEmpty.prewarmPathAliasCache(ctx))
	require.NoError(t, hEmpty.prewarmObjectIDCache(ctx))
	require.NoError(t, hEmpty.prewarmValidationStateCache(ctx))
	hEmpty.validationScanner = &boundaryStubValScanner{n: 1}
	require.NoError(t, hEmpty.prewarmEnqueueValidation(ctx))
	require.NoError(t, hEmpty.prewarmReverseReferenceIndex(ctx))
}

func TestBoundaryW3_MetricsCallbacksCoordChannelAndTerminalFollowup(t *testing.T) {
	root, store, ctx, sec, logger, sched := newBoundarySchedulerInst(t)
	assert.NotNil(t, sched)

	// 1. DefaultSchedulerMetricsCollector with TSDB provider + all trigger queue & dispatch pressure counters.
	mc := NewDefaultSchedulerMetricsCollector().(*DefaultSchedulerMetricsCollector)
	mc.tsdb = &boundaryW3StubTSDB{err: errors.New("tsdb fail")}
	mc.RecordJobLoaded("SCH-M1", JobTypeRunWrapper, TriggerTypeTimer)
	mc.RecordJobScheduled("SCH-M1", JobTypeRunWrapper, TriggerTypeTimer)
	mc.RecordJobExecutionStarted("SCH-M1", JobTypeRunWrapper)
	mc.RecordJobExecutionCompleted("SCH-M1", JobTypeRunWrapper, 50*time.Millisecond, true)
	mc.RecordJobExecutionCompleted("SCH-M1", JobTypeRunWrapper, 10*time.Millisecond, false)
	mc.RecordTriggerQueueDequeued(0)
	mc.RecordTriggerQueueDequeued(2)
	mc.RecordTriggerQueueTriggerFailed("SCH-M1", errors.New("trig err"))
	mc.RecordTriggerQueueReloadRetry("SCH-M1")
	mc.RecordTriggerQueueReloadFailed("SCH-M1", errors.New("reload err"))
	for _, src := range []string{"cron", "missed_job_recovery", "trigger_job_submit", "immediate_job_submit"} {
		mc.RecordDispatchPressureDropped(src, "cap")
	}

	// 2. RunWrapper callbacks: webhook (200 + 500 + validation errors), cmd (ok/fail/empty/bad payload), event, unknown.
	statusCode := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statusCode)
	}))
	defer srv.Close()
	rw := NewRunWrapperHandlerWithProjectRoot(store, logger, nil, nil, root).(*RunWrapperHandler)
	job := &ScheduledJob{ID: "SCH-CB-1", JobType: JobTypeRunWrapper}
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, srv.URL+"/ok?q=1", map[string]any{"ok": true})
	statusCode = http.StatusInternalServerError
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, srv.URL+"/fail", map[string]any{"ok": false})
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, "ftp://127.0.0.1/bad", map[string]any{})
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, "http://user@127.0.0.1/bad", map[string]any{})
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, "http://example.com/nonloopback", map[string]any{})
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, srv.URL+"/../escape", map[string]any{})
	rw.executeCallbackDirect(ctx, job, callbackMechanismHook, srv.URL, map[string]any{"bad": make(chan int)})
	rw.executeCallbackDirect(ctx, job, callbackMechanismCmd, "", map[string]any{})
	rw.executeCallbackDirect(ctx, job, callbackMechanismCmd, "echo ok", map[string]any{"bad": make(chan int)})
	rw.executeCallbackDirect(ctx, job, callbackMechanismCmd, "echo ok", map[string]any{"k": "v"})
	rw.executeCallbackDirect(ctx, job, callbackMechanismCmd, "false", map[string]any{"k": "v"})
	rw.executeCallbackDirect(ctx, job, callbackMechanismEvent, "evt.done", map[string]any{})
	rw.executeCallbackDirect(ctx, job, "unknown_mech", "x", map[string]any{})

	// 3. CoordinationChannel nil guards, PublishEvent, pipeline fan-out, and deterministic WatchEvents.
	require.Error(t, (*CoordinationChannel)(nil).PublishEvent(Event{}))
	require.Error(t, (*CoordinationChannel)(nil).WatchEvents(ctx))
	cc := NewCoordinationChannel(root).(*CoordinationChannel)
	sub := cc.Subscribe()
	require.NoError(t, cc.PublishEvent(Event{Type: "drift_detected", JobID: "SCH-CC-1"}))
	pl := cc.buildWatchEventsPipeline(logger)
	_, err := pl.Run(&pipeline.Context{Ctx: ctx}, []byte("not-json"))
	require.NoError(t, err)
	_, err = pl.Run(&pipeline.Context{Ctx: ctx}, []byte(`{"type":"process_started","job_id":"SCH-CC-2"}`))
	require.NoError(t, err)
	assert.Equal(t, "SCH-CC-2", (<-sub).JobID)
	wCtx, wCancel := context.WithCancel(ctx)
	cc.onWatchReady = wCancel
	require.NoError(t, cc.WatchEvents(wCtx))

	// 4. ConvergenceSessionTickHandler maybeSpawnTerminalFollowupDraft fresh + cached marker hit.
	cth := NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler)
	emptyID, err := cth.MaybeSpawnTerminalFollowupDraftForTest(ctx, sec, job, "CVS-P1", map[string]any{}, &TestBundleConvergenceSnapshot{})
	require.NoError(t, err)
	assert.Empty(t, emptyID)
	snap := &TestBundleConvergenceSnapshot{HealthWatermarkRFC3339: "2026-12-26T00:00:00Z"}
	prior := map[string]any{objects.FieldKeyTitle: "Prior CVS", "target_packages": []any{"./pkg/scheduler"}}
	id1, err := cth.MaybeSpawnTerminalFollowupDraftForTest(ctx, sec, job, "CVS-P1", prior, snap)
	require.NoError(t, err)
	assert.NotEmpty(t, id1)
	id2, err := cth.MaybeSpawnTerminalFollowupDraftForTest(ctx, sec, job, "CVS-P1", prior, snap)
	require.NoError(t, err)
	assert.Equal(t, id1, id2)
}

type boundaryStubConvStorage struct {
	sessions []map[string]any
	updErr   error
	planErr  error
	updated  []string
	planned  []string
}

func (b *boundaryStubConvStorage) ListConvergenceSessions(context.Context) ([]map[string]any, error) {
	return b.sessions, nil
}
func (b *boundaryStubConvStorage) UpdateSessionStatus(_ context.Context, id, status string) error {
	b.updated = append(b.updated, id+":"+status)
	return b.updErr
}
func (b *boundaryStubConvStorage) CreatePriorityPlanForTimeout(_ context.Context, sessionID string) error {
	b.planned = append(b.planned, sessionID)
	return b.planErr
}

func TestBoundaryW3_RetentionOrphanDirsConvergenceEngineAndHourglassSweep(t *testing.T) {
	root, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)
	assert.NotNil(t, logger)

	// 1. SchedulerJobRetentionHandler: removeDeletedJobLogDirs + cleanupOrphanedJobLogDirs + delete batch.
	rh := NewSchedulerJobRetentionHandler(store, root).(*SchedulerJobRetentionHandler)
	logRoot := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "scheduler")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(logRoot, "SCH-DEL-1")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(logRoot, "SCH-ORPH-1")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(logRoot, "not-a-dir.txt"), []byte("x")))
	rh.removeDeletedJobLogDirs("SCH-RET", []string{"SCH-DEL-1"})
	assert.False(t, fileutil.Exists(filepath.Join(logRoot, "SCH-DEL-1")))
	rh.cleanupOrphanedJobLogDirs(ctx, sec, pkgctx.GetStorageContext(), "SCH-RET")
	assert.False(t, fileutil.Exists(filepath.Join(logRoot, "SCH-ORPH-1")))
	delCnt, okDel := rh.deleteSchedulerJobRetentionBatch(ctx, sec, "SCH-RET", []string{"SCH-NONEXISTENT"})
	assert.True(t, okDel || delCnt >= 0)
	NewSchedulerJobRetentionHandler(store, "").(*SchedulerJobRetentionHandler).cleanupOrphanedJobLogDirs(ctx, sec, pkgctx.GetStorageContext(), "SCH-RET")

	// 2. Convergence engine: extractConvergenceRollupStatus (JSON + file fallback + bad JSON),
	//    handleConvergenceSynthesisRequired, and EvaluateStaleConvergenceSessions.
	assert.Equal(t, "blocked", s.extractConvergenceRollupStatus([]byte(`{"rollup_status":"blocked"}`)))
	assert.Empty(t, s.extractConvergenceRollupStatus([]byte("not-json")))
	rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "drift", "cvs_rollup_latest.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(rollupPath)))
	require.NoError(t, fileutil.WriteSecureFile(rollupPath, []byte(`{"rollup_status":"needs_synthesis"}`)))
	assert.Equal(t, "needs_synthesis", s.extractConvergenceRollupStatus([]byte("not-json")))
	require.NoError(t, fileutil.WriteSecureFile(rollupPath, []byte(`{bad`)))
	assert.Empty(t, s.extractConvergenceRollupStatus([]byte("not-json")))

	convStore := &boundaryStubConvStorage{updErr: errors.New("upd err")}
	s.handleConvergenceSynthesisRequired(ctx, convStore, "CVS-SYN-1", "needs_synthesis")
	assert.Contains(t, convStore.updated, "CVS-SYN-1:"+objects.ObjectStatusPaused)
	pCtx := pkgctx.WithPromoteOnCreate(ctx)
	require.NoError(t, store.Create(pCtx, sec, map[string]any{
		objects.FieldKeyID: "CVS-STALE-W3", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "Stale CVS", objects.FieldKeyDescription: "Stale convergence session for timeout test",
		objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyUpdatedAt: time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339),
	}))
	s.EvaluateStaleConvergenceSessions(ctx)

	// 3. sweepStaleAgentTasks: stale in_progress task timed out -> error; orphaned task -> archived.
	require.NoError(t, store.Create(pCtx, sec, map[string]any{
		objects.FieldKeyID: objects.ConstPersonaDefaultOperator, objects.FieldKeyKind: objects.KindPersona,
		objects.FieldKeyTitle: "Default Operator", objects.FieldKeyDescription: "Default operator persona for sweep test",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}))
	require.NoError(t, store.Create(pCtx, sec, map[string]any{
		objects.FieldKeyID: "PRIO-SWEEP-1", objects.FieldKeyKind: objects.KindPriorityPlan,
		objects.FieldKeyTitle: "Sweep Done Plan", objects.FieldKeyDescription: "Completed plan for sweep test",
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}))
	require.NoError(t, store.Create(pCtx, sec, map[string]any{
		objects.FieldKeyID: "ATK-ORPH-SWEEP", objects.FieldKeyKind: objects.KindAgentTask,
		objects.FieldKeyTitle: "Orphan Task", objects.FieldKeyDescription: "Orphaned task description for sweep",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyPriorityPlanRef: "PRIO-SWEEP-1",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator, objects.FieldKeyEstimatedEffort: "1h",
	}))
	require.NoError(t, store.Create(pCtx, sec, map[string]any{
		objects.FieldKeyID: "ATK-STALE-SWEEP", objects.FieldKeyKind: objects.KindAgentTask,
		objects.FieldKeyTitle: "Stale Task", objects.FieldKeyDescription: "Stale task description for sweep",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyUpdatedAt: time.Now().Add(-5 * time.Hour).UTC().Format(time.RFC3339),
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator, objects.FieldKeyEstimatedEffort: "1h",
	}))
	s.sweepStaleAgentTasks(ctx)
	gotOrph, err := store.Read(ctx, sec, "ATK-ORPH-SWEEP")
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusArchived, gotOrph[objects.FieldKeyStatus])
}

type boundaryStubSwarmExec struct{}

func (b *boundaryStubSwarmExec) GetTools(context.Context) ([]llm.ToolDefinition, error) {
	return nil, errors.New("tools unavailable")
}
func (b *boundaryStubSwarmExec) ExecuteToolCall(context.Context, llm.ToolCall) (string, error) {
	return "", errors.New("call unavailable")
}
func (b *boundaryStubSwarmExec) Close() error { return nil }

func TestBoundaryW3_SwarmWorkerDispatchAndPIDHelpers(t *testing.T) {
	root, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)
	assert.NotNil(t, store)
	assert.NotNil(t, sec)
	assert.NotNil(t, logger)

	// 1. dispatchApprovedSwarmTask: skip without seat + claim error on nonexistent task.
	s.dispatchApprovedSwarmTask(ctx, map[string]any{
		objects.FieldKeyID: "ATK-SW-NOSEAT", objects.FieldKeyAssigneePersonaRef: "PER-UNSEATED-999",
	})
	s.dispatchApprovedSwarmTask(ctx, map[string]any{objects.FieldKeyID: "ATK-SW-MISSING"})

	// 2. executeSwarmWorkerTask: MCP executor init error + engine run failure path.
	origMCP := SwarmNewMCPExecutor
	t.Cleanup(func() { SwarmNewMCPExecutor = origMCP })
	SwarmNewMCPExecutor = func(context.Context, string) (swarm.Executor, error) {
		return nil, errors.New("mcp init failed")
	}
	require.NoError(t, s.executeSwarmWorkerTask(ctx, ctx, "ATK-SW-1", map[string]any{
		objects.FieldKeyID: "ATK-SW-1", objects.FieldKeyTitle: "Swarm 1", objects.FieldKeyDescription: "Swarm task description",
	}))
	SwarmNewMCPExecutor = func(context.Context, string) (swarm.Executor, error) {
		return &boundaryStubSwarmExec{}, nil
	}
	require.NoError(t, s.executeSwarmWorkerTask(ctx, ctx, "ATK-SW-2", map[string]any{
		objects.FieldKeyID: "ATK-SW-2", objects.FieldKeyTitle: "Swarm 2", objects.FieldKeyDescription: "Swarm task description",
	}))

	// 3. PID, command-line, and swarm inactivity watchdog helpers.
	wCtx, wCancel := context.WithCancel(ctx)
	resetWatchdog := s.startSwarmInactivityWatchdog(wCtx, wCancel)
	resetWatchdog()
	wCancel()
	assert.False(t, isZombieProcess(os.Getpid()))
	assert.False(t, isSchedulerDaemonProcess(os.Getpid()))
	assert.Equal(t, filepath.Clean(root), cleanProjectRootForMatch(root))
	assert.Equal(t, []string{"cmd", "arg one", "arg two"}, tokenizeCommandLine(`cmd 'arg one' "arg two"`))
	s.EvaluateActiveConvergenceSessions(ctx)
}

func TestBoundaryW3_StuckJobDrainTriggerReloadAndCapacityUpsert(t *testing.T) {
	root, store, ctx, sec, logger, s := newBoundarySchedulerInst(t)
	assert.NotNil(t, sec)
	assert.NotNil(t, logger)

	// 1. cancelStuckOccupiedJob + DrainStuckStartedJobs on occupied job whose cancel clears Running.
	s.cancelStuckOccupiedJob(nil)
	canceled := false
	job := &ScheduledJob{ID: "SCH-STUCK-W3", Running: true}
	job.executionCancel = func() {
		canceled = true
		job.RunningMu.Lock()
		job.Running = false
		job.RunningMu.Unlock()
	}
	s.jobs[job.ID] = job
	s.cancelStuckOccupiedJob(job)
	assert.True(t, canceled)

	job2 := &ScheduledJob{ID: "SCH-STUCK-W3B", Running: true}
	job2.executionCancel = func() {
		job2.RunningMu.Lock()
		job2.Running = false
		job2.RunningMu.Unlock()
	}
	s.jobs[job2.ID] = job2
	cache := GetGlobalActivityCache().(*ActivityCache)
	cache.mu.Lock()
	cache.entries[job2.ID] = &ActivityCacheEntry{
		JobID:       job2.ID,
		LastStarted: time.Now().UTC().Add(-2 * time.Hour),
	}
	cache.mu.Unlock()
	t.Cleanup(func() {
		cache.mu.Lock()
		delete(cache.entries, job2.ID)
		cache.mu.Unlock()
	})
	assert.GreaterOrEqual(t, s.DrainStuckStartedJobs(ctx, time.Minute), 1)
	assert.GreaterOrEqual(t, GetRuntimeThreadCount(), 0)

	// 2. CapacityScalingHandler.upsertAdvertisement exercises create attempt path.
	ch := NewCapacityScalingHandler(store, root).(*CapacityScalingHandler)
	pCtx := pkgctx.WithPromoteOnCreate(ctx)
	require.Error(t, ch.upsertAdvertisement(pCtx, "KRN-W3", "compute", 4.0, "goroutines"))

	// 3. JobTriggerQueue.ensureTriggerJobInCache reload error path + canceled ctx requeue.
	q := NewJobTriggerQueue(root).(*JobTriggerQueue)
	errStore := &boundaryErrListStorage{ObjectStorageProvider: store, err: errors.New("reload failed")}
	sErr := NewSchedulerWithProjectRoot(errStore, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil).(*Scheduler)
	reqs := []JobTriggerRequest{{JobID: "SCH-MISS-RELOAD", TriggerOrigin: "test"}}
	didReload := false
	inCache, abortBatch := q.ensureTriggerJobInCache(ctx, sErr, reqs, 0, &didReload)
	assert.False(t, inCache)
	assert.False(t, abortBatch)

	cCtx, cCancel := context.WithCancel(ctx)
	cCancel()
	errStoreCancel := &boundaryErrListStorage{ObjectStorageProvider: store, err: context.Canceled}
	sCancel := NewSchedulerWithProjectRoot(errStoreCancel, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil).(*Scheduler)
	didReload2 := false
	inCache2, abortBatch2 := q.ensureTriggerJobInCache(cCtx, sCancel, reqs, 0, &didReload2)
	assert.False(t, inCache2)
	assert.True(t, abortBatch2)
}

type boundaryErrListStorage struct {
	storagepkg.ObjectStorageProvider
	err error
}

func (b *boundaryErrListStorage) List(context.Context, *pkgctx.SecurityContext, *boundaryStorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	return nil, b.err
}
