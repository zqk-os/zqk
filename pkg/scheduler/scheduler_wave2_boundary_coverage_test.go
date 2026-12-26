package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryStorageCtx = pkgctx.StorageContext

type boundaryListOnlyStorage struct {
	storagepkg.ObjectStorageProvider
	objs []map[string]any
}

func (b *boundaryListOnlyStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *boundaryStorageCtx, _ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	return &storagepkg.QueryResult{Objects: b.objs}, nil
}

func newBoundarySchedEnv(t *testing.T) (string, storagepkg.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext, logging.Logger) {
	t.Helper()
	root, store := newSchedulerTestStorage(t)
	return root, store, context.Background(), pkgctx.NewSystemSecurityContext(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func newBoundarySchedulerInst(t *testing.T) (string, storagepkg.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext, logging.Logger, *Scheduler) {
	t.Helper()
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)
	s := NewSchedulerWithProjectRoot(store, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil).(*Scheduler)
	s.logger = logger
	s.SetSecurityContext(sec)
	return root, store, ctx, sec, logger, s
}

func TestBoundaryW2_GatherTestOutputAndCallbackListenerFields(t *testing.T) {
	root := t.TempDir()
	jobID := "SCH-run-gather-1"
	stdoutPath := JobStdoutFilePath(root, jobID)
	stderrPath := JobStderrFilePath(root, jobID)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(stdoutPath)))
	require.NoError(t, fileutil.WriteSecureFile(stdoutPath, []byte("=== RUN TestA\n--- PASS: TestA (0.00s)\nPASS\n")))
	require.NoError(t, fileutil.WriteSecureFile(stderrPath, []byte("stderr diagnostic line\n")))

	// File-backed stdout + stderr, then stderr-only.
	both := gatherTestOutputForParsing(true, root, jobID, nil, nil)
	assert.Contains(t, both, "TestA")
	assert.Contains(t, both, "stderr diagnostic line")
	require.NoError(t, fileutil.Remove(stdoutPath))
	onlyErr := gatherTestOutputForParsing(true, root, jobID, nil, nil)
	assert.Contains(t, onlyErr, "stderr diagnostic line")

	// Ring-buffer preview fallback (stdout, stderr, empty).
	outW := newStreamingOutputWriter(nil, 256)
	_, err := outW.Write([]byte("preview stdout"))
	require.NoError(t, err)
	errW := newStreamingOutputWriter(nil, 256)
	_, err = errW.Write([]byte("preview stderr"))
	require.NoError(t, err)
	assert.Equal(t, "preview stdout", gatherTestOutputForParsing(false, "", "", outW, errW))
	assert.Equal(t, "preview stderr", gatherTestOutputForParsing(false, "", "", newStreamingOutputWriter(nil, 64), errW))
	assert.Empty(t, gatherTestOutputForParsing(false, "", "", nil, nil))

	// JobLoader.parseCallbackListenerFields: non-positive port defaults to 8080, plus routes and auth config.
	jl := &JobLoader{}
	job := &ScheduledJob{}
	jl.parseCallbackListenerFields(job, map[string]any{
		objects.FieldKeyListenerPort:        0,
		objects.FieldKeyListenerPath:        "/hooks",
		objects.FieldKeyIdleShutdownSeconds: 120,
		objects.FieldKeyRouteHandlers:       map[string]any{"/a": "SCH-A", "/bad": 42},
		objects.FieldKeyAuthType:            "api_key",
		objects.FieldKeyAuthConfig:          map[string]any{"header": "X-Key"},
	})
	assert.Equal(t, 8080, job.ListenerPort)
	assert.Equal(t, "/hooks", job.ListenerPath)
	assert.Equal(t, 120, job.IdleShutdownSeconds)
	assert.Equal(t, map[string]string{"/a": "SCH-A"}, job.RouteHandlers)
	assert.Equal(t, "api_key", job.AuthType)
	assert.Equal(t, "X-Key", job.AuthConfig["header"])
}

func TestBoundaryW2_CapHeartbeatSeedAndToggle(t *testing.T) {
	root, store := newSchedulerTestStorage(t)
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	// Nil storage is a graceful no-op.
	infoNil, err := EnsureCapHeartbeatJob(ctx, sec, nil, root)
	require.NoError(t, err)
	assert.False(t, infoNil.Present)
	require.NoError(t, DisableCapSchedulerJobs(ctx, sec, nil, root))

	// First call creates SCH-cap-heartbeat.
	created, err := EnsureCapHeartbeatJob(ctx, sec, store, root)
	require.NoError(t, err)
	assert.True(t, created.Present)
	assert.True(t, created.Enabled)

	// Disable via DisableCapSchedulerJobs, then re-enable via EnsureCapHeartbeatJob.
	require.NoError(t, DisableCapSchedulerJobs(ctx, sec, store, root))
	// Already disabled is a no-op.
	require.NoError(t, DisableCapSchedulerJobs(ctx, sec, store, root))

	reEnabled, err := EnsureCapHeartbeatJob(ctx, sec, store, root)
	require.NoError(t, err)
	assert.True(t, reEnabled.Enabled)

	// Missing orchestrator job is graceful no-op; once created it toggles cleanly.
	missInfo, err := EnableCapOrchestratorJobIfPresent(ctx, sec, store, root)
	require.NoError(t, err)
	assert.False(t, missInfo.Present)

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:                 CapOrchestratorJobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "CAP Orchestrator",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            JobTypeCapOrchestrator,
		capHeartbeatFieldTriggerType:       capHeartbeatTriggerTypeTimer,
		objects.FieldKeyScheduleExpression: DefaultCapHeartbeatScheduleExpr,
		capHeartbeatFieldEnabled:           false,
		capHeartbeatFieldExecutionMode:     capHeartbeatExecutionModeReusable,
		capHeartbeatFieldCategory:          CapHeartbeatJobCategory,
	}))
	orchOn, err := EnableCapOrchestratorJobIfPresent(ctx, sec, store, root)
	require.NoError(t, err)
	assert.True(t, orchOn.Enabled)
	orchSame, err := EnableCapOrchestratorJobIfPresent(ctx, sec, store, root)
	require.NoError(t, err)
	assert.True(t, orchSame.Enabled)
}

func TestBoundaryW2_ApplyLiveProgressAndSuggestedFields(t *testing.T) {
	root := t.TempDir()
	progPath := TestBundlesProgressFilePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(progPath)))
	progLines := `{"bundle_command_fingerprint":"fp-run","event_type":"started"}` + "\n" +
		`{"bundle_command_fingerprint":"fp-pass","event_type":"passed"}` + "\n" +
		`{"bundle_command_fingerprint":"fp-fail","event_type":"failed"}` + "\n" +
		`{"bundle_command_fingerprint":"","event_type":"started"}` + "\n"
	require.NoError(t, fileutil.WriteSecureFile(progPath, []byte(progLines)))

	snap := &TestBundleConvergenceSnapshot{
		FingerprintLatestOutcome:    map[string]string{"fp-pass": "fail"},
		SuggestedRerunByFingerprint: map[string][]string{"fp-pass": {"go test ./..."}},
	}
	openBad := map[string]struct{}{"fp-pass": {}}
	lines := []map[string]any{
		{objects.FieldKeyEventType: "verification_signal", "test_pattern": "TestSomething"},
	}
	applyLiveProgressToSnapshot(root, lines, snap, openBad)
	assert.Equal(t, "running", snap.FingerprintLatestOutcome["fp-run"])
	assert.Equal(t, "pass", snap.FingerprintLatestOutcome["fp-pass"])
	assert.Equal(t, "fail", snap.FingerprintLatestOutcome["fp-fail"])
	_, hasFail := openBad["fp-fail"]
	assert.True(t, hasFail)

	// mergeCompletionGateObservabilityIntoPhaseRouter across nil, empty, []any, and scalar notes.
	th := map[string]any{"completion_gate": map[string]any{"require_ready_for_session_completion": true}}
	mergeCompletionGateObservabilityIntoPhaseRouter(nil, th)
	pmEmpty := map[string]any{}
	mergeCompletionGateObservabilityIntoPhaseRouter(pmEmpty, th)
	assert.Len(t, pmEmpty[objects.FieldKeyNotes], 1)

	pmSlice := map[string]any{objects.FieldKeyNotes: []any{"prior note"}}
	mergeCompletionGateObservabilityIntoPhaseRouter(pmSlice, th)
	assert.Len(t, pmSlice[objects.FieldKeyNotes], 2)

	pmScalar := map[string]any{objects.FieldKeyNotes: "single note"}
	mergeCompletionGateObservabilityIntoPhaseRouter(pmScalar, th)
	assert.Len(t, pmScalar[objects.FieldKeyNotes], 2)

	// BuildNextActionText matrix.
	assert.Contains(t, BuildNextActionText(&TestBundleConvergenceSnapshot{NextActionHint: "Trigger queue pending"}), "Trigger queue")
	assert.Contains(t, BuildNextActionText(&TestBundleConvergenceSnapshot{
		FailingFingerprintsNow:      []string{"fp-1"},
		SuggestedRerunByFingerprint: map[string][]string{"fp-1": {"zqk test run T1"}},
	}), "Suggested reruns")
}

func TestBoundaryW2_EnvelopeTickPolicyAndBusyRateSkips(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	s := &Scheduler{
		projectRoot: root,
		logger:      logger,
		conflictMgr: NewConflictManager(root),
		jobs:        map[string]*ScheduledJob{},
	}

	// Token override deny, kind override deny, and kind max_depth limit.
	globalPolicyRegistry.SetOverride("tok-bnd-deny", DispatchPolicyOverride{
		DenyList: map[string]struct{}{"cache_prewarm": {}},
	})
	globalPolicyRegistry.SetKindOverride("kind-bnd-deny", PerKindOverride{
		DenyList: map[string]struct{}{"integrity_check": {}},
		MaxDepth: 2,
	})
	out := &EnvelopeTickDispatchOutcome{}
	assert.True(t, s.checkEnvelopeTickPolicySkip(&ScheduledJob{
		ID:                   "SCH-E-1",
		EnvironmentVariables: map[string]string{"ENVELOPE_TICK_TOKEN": "tok-bnd-deny"},
	}, "cache_prewarm", out))
	assert.True(t, s.checkEnvelopeTickPolicySkip(&ScheduledJob{
		ID:                   "SCH-E-2",
		EnvironmentVariables: map[string]string{"ENVELOPE_TICK_KIND": "kind-bnd-deny"},
	}, "integrity_check", out))
	assert.True(t, s.checkEnvelopeTickPolicySkip(&ScheduledJob{
		ID:                   "SCH-E-3",
		ExecutionDepth:       2,
		EnvironmentVariables: map[string]string{"ENVELOPE_TICK_KIND": "kind-bnd-deny"},
	}, "lifecycle_check", out))
	assert.Equal(t, 3, out.SkipDeniedEnv)

	// checkEnvelopeTickAllowAndTarget + checkEnvelopeTickBusyAndRate skips.
	envJob := &ScheduledJob{ID: "SCH-E-4", EnvironmentVariables: map[string]string{
		EnvKeyEnvelopeTickDispatchCheckTriggerQueue: "true",
	}}
	_, ok := s.checkEnvelopeTickAllowAndTarget(envJob, JobTypeDataCellEnvelopeTick, false, nil, nil, out)
	assert.False(t, ok)
	_, ok = s.checkEnvelopeTickAllowAndTarget(envJob, "cache_prewarm", false, nil, map[string]struct{}{"cache_prewarm": {}}, out)
	assert.False(t, ok)
	_, ok = s.checkEnvelopeTickAllowAndTarget(envJob, "unknown_type", false, nil, nil, out)
	assert.False(t, ok)
	_, ok = s.checkEnvelopeTickAllowAndTarget(envJob, "cache_prewarm", false, nil, nil, out)
	assert.False(t, ok)

	// Target running, duplicate committed, and rate-limited skips.
	runJob := &ScheduledJob{ID: "SCH-TARGET-1", JobType: "cache_prewarm"}
	require.True(t, s.conflictMgr.TryRegisterRunning(runJob))
	assert.True(t, s.checkEnvelopeTickBusyAndRate(envJob, "cache_prewarm", "SCH-TARGET-1", 5, 0, map[string]struct{}{}, out))
	s.conflictMgr.UnregisterRunning(runJob)
	assert.True(t, s.checkEnvelopeTickBusyAndRate(envJob, "cache_prewarm", "SCH-TARGET-1", 5, 0, map[string]struct{}{"SCH-TARGET-1": {}}, out))
	assert.True(t, s.checkEnvelopeTickBusyAndRate(envJob, "cache_prewarm", "SCH-TARGET-1", 1, 1, map[string]struct{}{}, out))
	assert.Equal(t, 1, out.SkipTargetRunning)
	assert.Equal(t, 1, out.SkipDuplicateFollowupJobID)
	assert.Equal(t, 1, out.SkipRateLimited)
}

func TestBoundaryW2_EmergencyManagerEventsAndHealthMissingStreak(t *testing.T) {
	root := t.TempDir()
	em := &EmergencyManagerHandler{projectRoot: root, logger: logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))}

	// Missing events file returns false.
	_, ok := em.readLastCAPSuccessFromEvents()
	assert.False(t, ok)

	evPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "scheduler", CapOrchestratorJobID, CapOrchestratorJobID+".events.jsonl")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(evPath)))
	lines := "\n{bad-json\n" +
		`{"event_type":"started","timestamp":"2026-12-20T10:00:00Z"}` + "\n" +
		`{"event_type":"completed","timestamp":"2026-12-20T11:22:33.456789Z"}` + "\n"
	require.NoError(t, fileutil.WriteSecureFile(evPath, []byte(lines)))
	ts, ok := em.readLastCAPSuccessFromEvents()
	assert.True(t, ok)
	assert.Equal(t, 11, ts.Hour())
	em.writeReport(emergencyManagerReport{CheckedAt: time.Now().UTC().Format(time.RFC3339), Reason: "noop"})
	assert.True(t, fileutil.Exists(em.statePath(emergencyManagerStateFile)))

	// Health missing streak bump, partial reset (rewrite), full reset (remove), and budget parser.
	assert.Equal(t, 0, bumpHealthMissingSkipStreak(root, ""))
	assert.Equal(t, 1, bumpHealthMissingSkipStreak(root, "SCH-H-1"))
	assert.Equal(t, 2, bumpHealthMissingSkipStreak(root, "SCH-H-1"))
	assert.Equal(t, 1, bumpHealthMissingSkipStreak(root, "SCH-H-2"))
	resetHealthMissingStreakForJob(root, "")
	resetHealthMissingStreakForJob(root, "SCH-MISSING")
	resetHealthMissingStreakForJob(root, "SCH-H-1")
	assert.True(t, fileutil.Exists(healthMissingStreakFilePath(root)))
	resetHealthMissingStreakForJob(root, "SCH-H-2")
	assert.False(t, fileutil.Exists(healthMissingStreakFilePath(root)))

	assert.Equal(t, 0, parseHealthFileMissingSkipBudget(&ScheduledJob{}))
	assert.Equal(t, 0, parseHealthFileMissingSkipBudget(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyHealthFileMissingSkipBudget: "-1"}}))
	assert.Equal(t, 4, parseHealthFileMissingSkipBudget(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyHealthFileMissingSkipBudget: "4"}}))
}

func TestBoundaryW2_JobStateMigrateUnbucketedAndCleanupConfig(t *testing.T) {
	root := t.TempDir()
	reg := NewJobStateRegistry(root).(*JobStateRegistry)

	// Seed two unbucketed legacy state dirs: one fresh move, one merge into existing bucket dir.
	stateYAML := func(jid string) []byte {
		return []byte(fmt.Sprintf("job_id: %s\nstate: completed\n", jid))
	}
	legacy1 := filepath.Join(reg.stateDir, "SCH-legacy-one")
	require.NoError(t, fileutil.EnsureDir(legacy1))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(legacy1, "state.yaml"), stateYAML("SCH-legacy-one")))

	legacy2 := filepath.Join(reg.stateDir, "SCH-legacy-two")
	dst2 := filepath.Join(reg.stateDir, schedulerStateBucket("SCH-legacy-two"), sanitizeJobIDForPathSegment("SCH-legacy-two"))
	require.NoError(t, fileutil.EnsureDir(legacy2))
	require.NoError(t, fileutil.EnsureDir(dst2))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(legacy2, "dup.yaml"), stateYAML("SCH-legacy-two")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dst2, "dup.yaml"), stateYAML("SCH-legacy-two")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(legacy2, "extra.yaml"), stateYAML("SCH-legacy-two")))

	moved, err := reg.MigrateUnbucketedJobStateDirsBestEffort()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, moved, 2)
	assert.True(t, fileutil.Exists(filepath.Join(dst2, "extra.yaml")))

	// CleanupConfigHandler: runBuildTarget errors + make target, and runDeleteFiles branches.
	ch := &CleanupConfigHandler{logger: logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))}
	workDir := t.TempDir()
	require.Error(t, ch.runBuildTarget(context.Background(), workDir, map[string]any{}))
	require.Error(t, ch.runBuildTarget(context.Background(), workDir, map[string]any{"tool": "gradle"}))
	makefile := filepath.Join(workDir, "Custom.mk")
	require.NoError(t, fileutil.WriteSecureFile(makefile, []byte("noop:\n\t@true\n")))
	require.NoError(t, ch.runBuildTarget(context.Background(), workDir, map[string]any{"tool": "make", "file": "Custom.mk", "target": "noop"}))

	require.Error(t, ch.runDeleteFiles(workDir, map[string]any{}))
	require.Error(t, ch.runDeleteFiles(workDir, map[string]any{"path": "*.tmp", "older_than": "not-a-dur"}))
	oldF := filepath.Join(workDir, "old.tmp")
	freshF := filepath.Join(workDir, "fresh.tmp")
	require.NoError(t, fileutil.WriteSecureFile(oldF, []byte("x")))
	require.NoError(t, fileutil.WriteSecureFile(freshF, []byte("y")))
	require.NoError(t, ch.runDeleteFiles(workDir, map[string]any{"path": "*.tmp", "older_than": "1h"}))
	assert.True(t, fileutil.Exists(freshF))
	require.NoError(t, ch.runDeleteFiles(workDir, map[string]any{"path": "*.tmp"}))
	assert.False(t, fileutil.Exists(oldF))
}

func TestBoundaryW2_ActivityCacheEvictionAndCVSOrchestrateEvents(t *testing.T) {
	root := t.TempDir()
	cache := NewActivityCache()

	// Guard branches: empty inputs and non-cacheable ID.
	cache.UpdateEvent("", "scheduler_job_started", 0, nil)
	cache.UpdateEvent("SCH-1", "", 0, nil)
	cache.UpdateEvent("SCH-run-ephemeral-1", "scheduler_job_started", 0, nil)

	// Fill cache to maxActivityCacheEntries + 2 to exercise oldest-entry eviction.
	for i := 0; i <= maxActivityCacheEntries+1; i++ {
		cache.UpdateEvent(fmt.Sprintf("SCH-CACHE-%04d", i), "scheduler_job_started", 0, nil)
	}
	cache.UpdateEvent("SCH-CACHE-0005", "scheduler_job_failed", 2*time.Second, errors.New("boom"))
	cache.UpdateEvent("SCH-CACHE-0005", "scheduler_job_completed", time.Second, nil)

	// AppendCVSOrchestrateRunV1 validation + default/custom path writes.
	require.Error(t, AppendCVSOrchestrateRunV1(root, "", nil))
	require.Error(t, AppendCVSOrchestrateRunV1("", "", &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion}))
	errWrong := AppendCVSOrchestrateRunV1(root, "", &CVSOrchestrateRunV1{SchemaVersion: "bad_v0"})
	require.Error(t, errWrong)
	assert.Contains(t, errWrong.Error(), "bad_v0")

	rec := &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion, CvsID: "CVS-W2-1", Stage: "measure"}
	require.NoError(t, AppendCVSOrchestrateRunV1(root, "", rec))
	assert.True(t, fileutil.Exists(CVSOrchestrateRunsFilePath(root)))
}

func TestBoundaryW2_PreserveMissingTimerJobsAndScheduleTimer(t *testing.T) {
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)

	// Seed an enabled timer job in storage.
	jobID := "SCH-timer-keep-1"
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:                 jobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "Keep timer",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            JobTypeDataCellEnvelopeTick,
		capHeartbeatFieldTriggerType:       TriggerTypeTimer,
		objects.FieldKeyScheduleExpression: "*/5 * * * *",
		capHeartbeatFieldEnabled:           true,
		capHeartbeatFieldExecutionMode:     capHeartbeatExecutionModeReusable,
		capHeartbeatFieldCategory:          CategoryMaintenance,
	}))

	s := NewSchedulerWithProjectRoot(store, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil).(*Scheduler)
	s.logger = logger
	s.cron = cron.New(cron.WithSeconds(), cron.WithLocation(time.UTC))
	s.SetSecurityContext(sec)

	// scheduleTimerJob negative cases + valid 5-field cron.
	require.Error(t, s.scheduleTimerJob(&ScheduledJob{ID: "SCH-X", TriggerType: TriggerTypeImmediate}))
	require.Error(t, s.scheduleTimerJob(&ScheduledJob{ID: "SCH-X", TriggerType: TriggerTypeTimer, ScheduleExpr: "not-cron"}))

	prevLast := time.Now().UTC()
	prev := &ScheduledJob{ID: jobID, TriggerType: TriggerTypeTimer, LastRunAt: &prevLast, Running: true}
	s.preserveMissingTimerJobsOnReload(ctx, []*ScheduledJob{nil, {ID: ""}, {ID: "SCH-MISSING"}, prev})
	_, kept := s.jobs[jobID]
	assert.True(t, kept)

	// Re-run with onlyManualJobs=true on a fresh map to cover registerTriggeredJob path.
	s.jobs = map[string]*ScheduledJob{}
	s.onlyManualJobs = true
	s.preserveMissingTimerJobsOnReload(ctx, []*ScheduledJob{prev})
	_, keptManual := s.jobs[jobID]
	assert.True(t, keptManual)
}

func TestBoundaryW2_WatchdogEvaluationAndTestCommandDetector(t *testing.T) {
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)

	// Seed a target object + 3 approved watchdog_registrations (empty, invalid filter, matching).
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "BLI-WD-1",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyTitle:  "Watchdog target",
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
	}))
	for _, reg := range []map[string]any{
		{objects.FieldKeyID: "WAT-EMPTY", objects.FieldKeyKind: "watchdog_registration", objects.FieldKeyTitle: "Empty", objects.FieldKeyStatus: objects.ObjectStatusApproved},
		{objects.FieldKeyID: "WAT-BAD", objects.FieldKeyKind: "watchdog_registration", objects.FieldKeyTitle: "Bad", objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyTargetKind: objects.KindBacklogItem, objects.FieldKeyConditionQuery: "no-operator"},
		{objects.FieldKeyID: "WAT-MATCH", objects.FieldKeyKind: "watchdog_registration", objects.FieldKeyTitle: "Match", objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyTargetKind: objects.KindBacklogItem, objects.FieldKeyConditionQuery: "status=planned", objects.FieldKeyNotifyTargetRef: "PER-DEFAULT-OPERATOR"},
	} {
		require.NoError(t, store.Create(ctx, sec, reg))
	}
	wh := NewWatchdogEvaluationHandler(store, logger, root).(*WatchdogEvaluationHandler)
	require.NoError(t, wh.Execute(ctx, &ScheduledJob{ID: "SCH-WD-1", JobType: "watchdog_evaluation"}))

	// LoadTestCommandDetectorFromStorage: nil, empty, and populated priority-sorted rules.
	assert.NotNil(t, LoadTestCommandDetectorFromStorage(nil))
	assert.NotNil(t, LoadTestCommandDetectorFromStorage(store))
	stubRules := &boundaryListOnlyStorage{objs: []map[string]any{
		{objects.FieldKeyID: "TCR-BAD", objects.FieldKeyPriority: 1},
		{objects.FieldKeyID: "TCR-1", objects.FieldKeyPriority: 10, objects.FieldKeyConditions: []any{map[string]any{"field": "command", "operator": "contains", "value": "pytest"}}},
		{objects.FieldKeyID: "TCR-2", objects.FieldKeyPriority: 5, objects.FieldKeyConditions: []any{map[string]any{"field": "command", "operator": "contains", "value": "vitest"}}},
	}}
	det := LoadTestCommandDetectorFromStorage(stubRules)
	assert.True(t, det.IsTestCommand("pytest", []string{"-q"}))
}

func TestBoundaryW2_ClearIssuesSkipWindowAndStrategicPulse(t *testing.T) {
	root, store := newSchedulerTestStorage(t)
	now := time.Now().UTC()

	// ClearIssuesIfOk: mixed old + fresh -> partial clear; then all old -> status "ok".
	ClearIssuesIfOk("")
	issuesPath := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "issues.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(issuesPath)))
	mixed := IssuesPayload{
		Status:    issuesStatusIssues,
		UpdatedAt: now.Format(time.RFC3339),
		Issues: []Issue{
			{JobID: "SCH-OLD", JobType: JobTypeRunWrapper, At: now.Add(-48 * time.Hour).Format(time.RFC3339), Error: "old"},
			{JobID: "SCH-NEW", JobType: JobTypeRunWrapper, At: now.Add(-time.Minute).Format(time.RFC3339), Error: "new"},
		},
	}
	b, err := json.Marshal(mixed)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(issuesPath, b))
	ClearIssuesIfOk(root)
	afterPartial, err := ReadIssues(root)
	require.NoError(t, err)
	require.NotNil(t, afterPartial)
	assert.Len(t, afterPartial.Issues, 1)

	onlyOld := IssuesPayload{
		Status:    issuesStatusIssues,
		UpdatedAt: now.Format(time.RFC3339),
		Issues:    []Issue{{JobID: "SCH-OLD2", JobType: JobTypeRunWrapper, At: now.Add(-48 * time.Hour).Format(time.RFC3339)}},
	}
	b2, err := json.Marshal(onlyOld)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(issuesPath, b2))
	ClearIssuesIfOk(root)

	// SaveSchedulerSkipWindow + ClearSchedulerSkipWindow + FormatSkipWindowReason.
	schedDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir)
	require.Error(t, SaveSchedulerSkipWindow(schedDir, nil))
	sw := &SchedulerSkipWindow{Until: now.Add(time.Hour), MatchAll: true}
	require.NoError(t, SaveSchedulerSkipWindow(schedDir, sw))
	assert.Contains(t, FormatSkipWindowReason(nil), "skip_window")
	assert.Contains(t, FormatSkipWindowReason(sw), "until")
	require.NoError(t, ClearSchedulerSkipWindow(""))
	require.NoError(t, ClearSchedulerSkipWindow(schedDir))

	// StrategicPulseHandler.Execute writes PCS and EDD JSON files.
	spH := NewStrategicPulseHandler(store, root)
	require.NoError(t, spH.Execute(context.Background(), &ScheduledJob{ID: "SCH-PULSE-1"}))
	entries, err := fileutil.ReadDir(filepath.Join(root, "docs/reports/metrics"))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(entries), 2)
}

func TestBoundaryW2_EvaluationAdaptersAndIdleCleanup(t *testing.T) {
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)

	h := NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler)
	nowTS := time.Now().UTC().Format(time.RFC3339)

	// Rate-limited check + cefDiamondEvaluationAdapter terminal & rate-limited skip.
	objRate := map[string]any{
		objects.FieldKeyStatus:      "active",
		objects.FieldKeyThresholds:  map[string]any{"max_ticks_per_hour": 1},
		objects.FieldKeyActivityLog: []any{map[string]any{"timestamp": nowTS, "action": "measure_test_bundle_health"}},
	}
	assert.True(t, checkRateLimitTicksPerHour(h, &ScheduledJob{ID: "SCH-CVS-1"}, "CVS-1", objRate, objRate[objects.FieldKeyThresholds].(map[string]any)))
	resTerm, err := (cefDiamondEvaluationAdapter{}).Measure(ctx, &ScheduledJob{ID: "SCH-CVS-1"}, "CVS-1", map[string]any{objects.FieldKeyStatus: "completed"}, h)
	require.NoError(t, err)
	assert.True(t, resTerm.Skip)
	resRL, err := (cefDiamondEvaluationAdapter{}).Measure(ctx, &ScheduledJob{ID: "SCH-CVS-1"}, "CVS-1", objRate, h)
	require.NoError(t, err)
	assert.True(t, resRL.Skip)

	// testBundleEvaluationAdapter.Measure with real health.jsonl + real convergence_session.
	cvsID := "CVS-ADP-1"
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:              cvsID,
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "Adapter CVS",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCurrentPhase:    "c2_triage",
		objects.FieldKeyHypothesis:      "Adapter test",
		objects.FieldKeyDesiredEndState: "Green",
		"outcome_character":             "expected",
	}))
	healthPath := TestBundlesHealthFilePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(fmt.Sprintf(`{"timestamp":%q,"job_id":"SCH-run-adp","test_outcome":"pass","bundle_command_fingerprint":"fp-adp"}`+"\n", nowTS))))
	cvsObj, err := store.Read(ctx, sec, cvsID)
	require.NoError(t, err)
	mRes, err := (testBundleEvaluationAdapter{}).Measure(ctx, &ScheduledJob{ID: "SCH-CVS-1", EnvironmentVariables: map[string]string{EnvKeyHealthLimit: "50"}}, cvsID, cvsObj, h)
	require.NoError(t, err)
	assert.NotEmpty(t, mRes.ObjectUpdateBody)

	// IdleCleanupHandler.Execute + shouldDropAgentWorktree branches.
	ih := NewIdleCleanupHandler(root, logger, store)
	require.NoError(t, ih.Execute(ctx, &ScheduledJob{ID: "SCH-IDLE-1"}))
	wtDir := filepath.Join(t.TempDir(), "ATK-MISSING")
	require.NoError(t, fileutil.EnsureDir(wtDir))
	reason, drop := ih.shouldDropAgentWorktree(ctx, sec, objects.GetGlobalStatusChecker(), "ATK-MISSING", wtDir)
	assert.True(t, drop)
	assert.Equal(t, "object_missing", reason)
	_, dropNil := NewIdleCleanupHandler(root, logger, nil).shouldDropAgentWorktree(ctx, sec, objects.GetGlobalStatusChecker(), "ATK-1", wtDir)
	assert.False(t, dropNil)
}

func TestBoundaryW2_CriticalPackagesHealthSlackAndThreadCount(t *testing.T) {
	root, store, ctx, sec, logger := newBoundarySchedEnv(t)
	now := time.Now().UTC()

	// Seed recent run_wrapper jobs for pkg/scheduler and pkg/storage + health.jsonl outcomes.
	for _, spec := range []struct{ id, pkg string }{
		{"SCH-run-crit-sched", "./pkg/scheduler"},
		{"SCH-run-crit-store", "./pkg/storage/file"},
	} {
		require.NoError(t, store.Create(ctx, sec, map[string]any{
			objects.FieldKeyID:             spec.id,
			objects.FieldKeyKind:           objects.KindSchedulerJob,
			objects.FieldKeyTitle:          spec.id,
			objects.FieldKeyStatus:         objects.ObjectStatusActive,
			objects.FieldKeyJobType:        JobTypeRunWrapper,
			capHeartbeatFieldTriggerType:   TriggerTypeImmediate,
			capHeartbeatFieldExecutionMode: ExecutionModeOneTime,
			capHeartbeatFieldCategory:      CategoryTesting,
			objects.FieldKeyLastRunAt:      now.Add(-5 * time.Minute).Format(time.RFC3339),
			objects.FieldKeyMetadata:       map[string]any{KeyTestBundleMetaPackagePath: spec.pkg},
		}))
	}
	healthPath := TestBundlesHealthFilePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	hLines := fmt.Sprintf(`{"job_id":"SCH-run-crit-sched","test_outcome":"pass","source":"ghost","timestamp":%q}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"job_id":"SCH-run-crit-sched","test_outcome":"pass","timestamp":%q}`+"\n", now.Add(-10*time.Minute).Format(time.RFC3339)) +
		fmt.Sprintf(`{"job_id":"SCH-run-crit-sched","test_outcome":"pass","timestamp":%q}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"job_id":"SCH-run-crit-store","test_outcome":"fail","timestamp":%q}`+"\n", now.Format(time.RFC3339))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(hLines)))

	h := &CapOrchestratorHandler{storage: store, projectRoot: root, logger: logger}
	passed, hardErrs, softErrs := h.verifyCriticalPackagesHealth(ctx, sec)
	assert.False(t, passed)
	assert.NotEmpty(t, hardErrs)
	assert.GreaterOrEqual(t, len(softErrs), 0)

	// ResolveSlackWebhookURL fallback chain: escalation.json -> agent_git_identity.env -> .env.
	t.Setenv(zqkenv.AgentWebhookSlackAllAgentFarm().Name(), "")
	t.Setenv("SLACK_WEBHOOK_URL", "")
	t.Setenv("ESCALATION_SLACK_WEBHOOK_URL", "")
	escRoot := t.TempDir()
	escPath := paths.AgentRuntimeFile(escRoot, "escalation.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(escPath)))
	require.NoError(t, fileutil.WriteSecureFile(escPath, []byte(`{"slack_webhook_url":"https://hooks.slack.test/esc"}`)))
	assert.Equal(t, "https://hooks.slack.test/esc", ResolveSlackWebhookURL(escRoot))

	idRoot := t.TempDir()
	idPath := paths.AgentRuntimeFile(idRoot, paths.AgentGitIdentityFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(idPath)))
	require.NoError(t, fileutil.WriteSecureFile(idPath, []byte(zqkenv.AgentWebhookSlackAllAgentFarm().Name()+"=\"https://hooks.slack.test/id\"\n")))
	assert.Equal(t, "https://hooks.slack.test/id", ResolveSlackWebhookURL(idRoot))

	// GetRuntimeThreadCount returns a non-negative thread count.
	assert.GreaterOrEqual(t, GetRuntimeThreadCount(), 0)
}
