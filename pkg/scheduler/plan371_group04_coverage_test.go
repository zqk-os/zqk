package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type group04ErrStorage struct {
	storagepkg.ObjectStorageProvider
	createErr error
	updateErr error
	countVal  int
	countErr  error
}

func (s *group04ErrStorage) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	return s.ObjectStorageProvider.Create(ctx, sec, obj)
}

func (s *group04ErrStorage) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.ObjectStorageProvider.Update(ctx, sec, id, updates)
}

func (s *group04ErrStorage) Count(ctx context.Context, sec *pkgctx.SecurityContext, filter storagepkg.ListFilter) (int, error) {
	if s.countErr != nil || s.countVal > 0 {
		return s.countVal, s.countErr
	}
	return s.ObjectStorageProvider.Count(ctx, sec, filter)
}

func newGroup04TestStore(t *testing.T) (string, *storagepkg.FileObjectStorage, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	testRoot, fileStorage := prepareHandlersIsolatedTempProject(t)
	return testRoot, fileStorage, context.Background(), pkgctx.NewSystemSecurityContext()
}

func TestPlan371Group04_RecordAdmissionDeferral(t *testing.T) {
	testRoot, fileStorage := prepareHandlersIsolatedTempProject(t)
	s := &Scheduler{
		projectRoot: testRoot,
		storage:     fileStorage,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		jobs: map[string]*ScheduledJob{
			"SCH-EMPTY-META": {ID: "SCH-EMPTY-META"},
		},
	}

	causes := []error{
		context.DeadlineExceeded,
		context.Canceled,
		errors.New("custom deferral"),
		nil,
	}
	for _, cause := range causes {
		s.RecordAdmissionDeferral(context.Background(), []string{"", "SCH-EMPTY-META", "SCH-UNKNOWN"}, cause)
	}

	// Storage nil exercises createJobAuditEvent error logging branch.
	sNoStore := &Scheduler{
		projectRoot: testRoot,
		logger:      s.logger,
		jobs:        map[string]*ScheduledJob{},
	}
	sNoStore.RecordAdmissionDeferral(context.Background(), []string{"SCH-ERR"}, context.Canceled)

	events, err := fileStorage.List(context.Background(), pkgctx.NewSystemSecurityContext(), nil, storagepkg.ListFilter{Kind: "audit_event"})
	require.NoError(t, err)
	require.NotEmpty(t, events.Objects)
}

func TestPlan371Group04_CapHeartbeatSeedLifecycle(t *testing.T) {
	testRoot, fileStorage, ctx, sec := newGroup04TestStore(t)

	info, err := EnsureCapHeartbeatJob(ctx, nil, nil, testRoot)
	require.NoError(t, err)
	require.False(t, info.Present)

	// Create path
	info, err = EnsureCapHeartbeatJob(ctx, sec, fileStorage, testRoot)
	require.NoError(t, err)
	require.True(t, info.Present)
	require.True(t, info.Enabled)

	// Already enabled + max_runtime_seconds -> no-op
	info2, err := EnsureCapHeartbeatJob(ctx, sec, fileStorage, testRoot)
	require.NoError(t, err)
	require.True(t, info2.Enabled)

	// Disable via DisableCapSchedulerJobs, then re-enable via EnsureCapHeartbeatJob
	require.NoError(t, DisableCapSchedulerJobs(ctx, sec, fileStorage, testRoot))
	require.False(t, InspectCapHeartbeatJob(ctx, sec, fileStorage).Enabled)
	info3, err := EnsureCapHeartbeatJob(ctx, sec, fileStorage, testRoot)
	require.NoError(t, err)
	require.True(t, info3.Enabled)
}

func TestPlan371Group04_CapHeartbeatSeedOrchestratorAndErrors(t *testing.T) {
	testRoot, fileStorage, ctx, sec := newGroup04TestStore(t)

	require.NoError(t, DisableCapSchedulerJobs(ctx, sec, nil, testRoot))
	require.False(t, InspectCapHeartbeatJob(ctx, sec, nil).Present)

	// Missing orchestrator is graceful no-op
	orchInfo, err := EnableCapOrchestratorJobIfPresent(ctx, sec, fileStorage, testRoot)
	require.NoError(t, err)
	require.False(t, orchInfo.Present)

	// Seed orchestrator disabled, then enable & disable
	require.NoError(t, fileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:   CapOrchestratorJobID,
		objects.FieldKeyKind: objects.KindSchedulerJob,
		"enabled":            false,
	}))
	orchInfo, err = EnableCapOrchestratorJobIfPresent(ctx, sec, fileStorage, testRoot)
	require.NoError(t, err)
	require.True(t, orchInfo.Enabled)
	require.True(t, InspectCapOrchestratorJob(ctx, sec, fileStorage).Enabled)
	require.Equal(t, CAPStageDriverOrchestrator, ResolveCAPStageDriver(CAPHeartbeatJobInfo{Present: true, Enabled: true}, orchInfo))
	require.Equal(t, CAPStageDriverHeartbeat, ResolveCAPStageDriver(CAPHeartbeatJobInfo{Present: true, Enabled: true}, CAPHeartbeatJobInfo{}))
	require.Equal(t, CAPStageDriverNone, ResolveCAPStageDriver(CAPHeartbeatJobInfo{}, CAPHeartbeatJobInfo{}))
	require.Equal(t, "fallback", extractCAPSchedulerJobInfo(map[string]any{}, "fallback").ID)

	// Error branches for Create and Update
	errStore := &group04ErrStorage{ObjectStorageProvider: fileStorage, createErr: errors.New("create fail"), updateErr: errors.New("update fail")}
	_, err = EnsureCapHeartbeatJob(ctx, sec, errStore, testRoot)
	require.Error(t, err)
	err = DisableCapSchedulerJobs(ctx, sec, errStore, testRoot)
	require.Error(t, err)
}

func TestPlan371Group04_ChangeJournalAggConfigAndStages(t *testing.T) {
	b, w, d := parseChangeJournalAggConfig(nil)
	require.Equal(t, storagepkg.DefaultBatchSize, b)
	require.Equal(t, 7*24*time.Hour, w)
	require.Equal(t, 30*24*time.Hour, d)

	job := &ScheduledJob{
		ID: "SCH-CJ-CFG",
		EnvironmentVariables: map[string]string{
			EnvKeyBatchSize:         "42",
			EnvKeyAggregationWindow: "2h",
			EnvKeyDeleteAfterDays:   "48h",
		},
	}
	b, w, d = parseChangeJournalAggConfig(job)
	require.Equal(t, 42, b)
	require.Equal(t, 2*time.Hour, w)
	require.Equal(t, 48*time.Hour, d)

	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: map[string]any{}}
	_, err := ingestChangeJournalAggStage(pctx, "bad", &ChangeJournalAggregationHandler{})
	require.Error(t, err)
	_, err = normalizeChangeJournalAggStage(context.Background(), pctx, "bad", &ChangeJournalAggregationHandler{}, nil)
	require.Error(t, err)
	_, err = commitChangeJournalAggStage(context.Background(), pctx, "bad", nil)
	require.Error(t, err)
	out, err := finalizeChangeJournalAggStage(pctx, "bad")
	require.NoError(t, err)
	require.Equal(t, "bad", out)
}

func TestPlan371Group04_ChangeJournalAggPipelineRun(t *testing.T) {
	testRoot, fileStorage := prepareHandlersIsolatedTempProject(t)
	_ = testRoot
	ctx := context.Background()
	h := &ChangeJournalAggregationHandler{storage: fileStorage, logger: nil}
	job := &ScheduledJob{
		ID:      "SCH-CJ-RUN",
		JobType: JobTypeChangeJournalAggregation,
		EnvironmentVariables: map[string]string{
			EnvKeyDeleteEnabled:     "true",
			EnvKeyRetentionDuration: "24h",
		},
	}

	res, err := RunChangeJournalAggregationViaPipeline(ctx, h, job)
	require.NoError(t, err)
	require.NotNil(t, res)

	// Aggressive cleanup branch when Count >= MaxAggregationObjectCountPerKind
	errStore := &group04ErrStorage{
		ObjectStorageProvider: fileStorage,
		countVal:              MaxAggregationObjectCountPerKind,
	}
	hAgg := &ChangeJournalAggregationHandler{
		storage: errStore,
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
	res2, err := RunChangeJournalAggregationViaPipeline(ctx, hAgg, job)
	require.NoError(t, err)
	require.NotNil(t, res2)

	// Commit + finalize with non-empty EntriesProcessed
	pctx := &pipeline.Context{Ctx: ctx, Outcome: map[string]any{}}
	payload := &changeJournalAggPayload{
		Job:                 job,
		DeleteAfterDuration: time.Hour,
		Service:             storagepkg.NewChangeJournalAggregationServiceWithBatchSize(fileStorage, 10),
		SecCtx:              pkgctx.NewSystemSecurityContext(),
		StorageCtx:          pkgctx.GetStorageContext(),
		Result:              &storagepkg.ChangeJournalAggregationResult{EntryCount: 1, MetricID: "M-1", EntriesProcessed: []string{"CJ-NONEXISTENT"}},
	}
	_, err = commitChangeJournalAggStage(ctx, pctx, payload, hAgg.logger)
	require.NoError(t, err)
	_, err = finalizeChangeJournalAggStage(pctx, payload)
	require.NoError(t, err)
	require.Equal(t, 1, pctx.Outcome[pipeline.OutcomeKeyFinalizeEntryCount])
	cleanupChangeJournalEntryIDs(ctx, payload, nil, hAgg.logger)
}

func TestPlan371Group04_CLIBinaryResolution(t *testing.T) {
	root := t.TempDir()
	binPath := filepath.Join(root, binDirName, zqkBinaryName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(binPath)))
	require.NoError(t, fileutil.WriteFile(binPath, []byte{0}, paths.DirPerm755))

	t.Setenv(zqkenv.SchedulerDaemonBin().Name(), "")
	t.Setenv(zqkenv.Bin().Name(), filepath.Join(root, "does-not-exist"))

	got := resolveSchedulerCLIBinaryWith(root, func() bool { return false }, func() (string, error) {
		return "/usr/local/bin/zqk", nil
	})
	require.Equal(t, "/usr/local/bin/zqk", got)

	got2 := resolveSchedulerCLIBinaryWith(root, func() bool { return false }, func() (string, error) {
		return "/tmp/go-build123/exe.test", nil
	})
	require.Equal(t, binPath, got2)

	got3 := resolveSchedulerCLIBinaryWith("", func() bool { return true }, func() (string, error) {
		return "", errors.New("no exe")
	})
	require.NotEmpty(t, got3)

	// ZQK_BIN pointing to existing file overrides everything
	t.Setenv(zqkenv.Bin().Name(), binPath)
	require.Equal(t, binPath, resolveSchedulerCLIBinary(root))
	gotDaemonBin, err := ResolveSchedulerDaemonBinary(root)
	require.NoError(t, err)
	require.Equal(t, binPath, gotDaemonBin)

	// ZQK_SCHEDULER_DAEMON_BIN takes highest precedence for daemon
	t.Setenv(zqkenv.SchedulerDaemonBin().Name(), "/custom/daemon/bin")
	gotDaemonOverride, err := ResolveSchedulerDaemonBinary(root)
	require.NoError(t, err)
	require.Equal(t, "/custom/daemon/bin", gotDaemonOverride)

	require.True(t, isTestBinary("/tmp/pkg.test"))
	require.True(t, isTestBinary("/tmp/go-build/a.out"))
	require.False(t, isTestBinary("/usr/local/bin/zqk"))
}

func TestPlan371Group04_CLIBinarySettingsAndDaemonFallback(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	require.NoError(t, fileutil.EnsureDir(cfgDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("cli:\n  binary_path: bin/custom-zqk\n"), paths.FilePerm644))

	t.Setenv(zqkenv.SchedulerDaemonBin().Name(), "")
	t.Setenv(zqkenv.Bin().Name(), "")

	warn := SchedulerCLIBinaryConfigWarning(root)
	require.Contains(t, warn, "bin/custom-zqk")

	custom := filepath.Join(root, "bin", "custom-zqk")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(custom)))
	require.NoError(t, fileutil.WriteFile(custom, []byte{0}, paths.DirPerm755))
	require.Empty(t, SchedulerCLIBinaryConfigWarning(root))

	gotDaemon, err := ResolveSchedulerDaemonBinary(root)
	require.NoError(t, err)
	require.Equal(t, custom, gotDaemon)

	// Absolute path in config
	absTarget := filepath.Join(root, "abs-zqk")
	require.NoError(t, fileutil.WriteFile(absTarget, []byte{0}, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("cli:\n  binary_path: "+absTarget+"\n"), paths.FilePerm644))
	_, resolved, valid := binaryFromSettings(root)
	require.True(t, valid)
	require.Equal(t, absTarget, resolved)

	_, ok := firstExistingDaemonBinary("")
	require.False(t, ok)
	_, ok = firstExistingDaemonBinary(t.TempDir())
	require.False(t, ok)

	// Non-existent absolute path in config
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("cli:\n  binary_path: "+filepath.Join(root, "missing-abs")+"\n"), paths.FilePerm644))
	_, _, validAbsMissing := binaryFromSettings(root)
	require.False(t, validAbsMissing)
}

func TestPlan371Group04_CLIBinaryModuleRootAndMissing(t *testing.T) {
	t.Setenv(zqkenv.SchedulerDaemonBin().Name(), "")
	t.Setenv(zqkenv.Bin().Name(), "")

	// Inside repo: climbs to module root when projectRoot is empty and !inTest
	gotModule := resolveSchedulerCLIBinaryWith("", func() bool { return false }, func() (string, error) {
		return "", errors.New("no exe")
	})
	require.NotEmpty(t, gotModule)

	// Outside repo: falls back to bare binary name and daemon returns error
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	gotBare := resolveSchedulerCLIBinaryWith("", func() bool { return false }, func() (string, error) {
		return "", errors.New("no exe")
	})
	require.NotEmpty(t, gotBare)

	_, err := ResolveSchedulerDaemonBinary(emptyDir)
	require.Error(t, err)
}

func TestPlan371Group04_SchedulerConfigAndReload(t *testing.T) {
	root := t.TempDir()
	require.False(t, ReloadConfigRequestExists(root))
	require.False(t, ConsumeReloadConfigRequest(root))

	require.NoError(t, WriteReloadConfigRequest(root))
	require.True(t, ReloadConfigRequestExists(root))
	require.True(t, ConsumeReloadConfigRequest(root))
	require.False(t, ReloadConfigRequestExists(root))

	// Missing config returns default, Save + Load round-trips
	defCfg, err := LoadSchedulerConfig(root)
	require.NoError(t, err)
	require.True(t, defCfg.Enabled)
	defCfg.JobsPaused = true
	require.NoError(t, SaveSchedulerConfig(root, defCfg))
	savedCfg, err := LoadSchedulerConfig(root)
	require.NoError(t, err)
	require.True(t, savedCfg.JobsPaused)

	// Empty project_type defaults to production
	cfgPath := schedulerConfigFilePath(root)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte("enabled: true\n"), paths.FilePerm644))
	cfg, err := LoadSchedulerConfig(root)
	require.NoError(t, err)
	require.Equal(t, "production", cfg.ProjectType)

	// Invalid YAML returns parse error
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(":::bad_yaml"), paths.FilePerm644))
	_, err = LoadSchedulerConfig(root)
	require.Error(t, err)

	// Blocked dir returns error on Save / WriteReloadConfigRequest
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("x"), paths.FilePerm644))
	require.Error(t, SaveSchedulerConfig(blockedRoot, &SchedulerConfig{Enabled: true}))
	require.Error(t, WriteReloadConfigRequest(blockedRoot))
}

func TestPlan371Group04_ConflictManagerVariants(t *testing.T) {
	root := t.TempDir()
	cm := NewConflictManager(root)

	var nilCM *ConflictManager
	require.False(t, nilCM.HasRunningJob("SCH-1"))
	require.False(t, nilCM.TryRegisterRunning(&ScheduledJob{ID: "SCH-1"}))
	require.False(t, cm.HasRunningJob(""))
	require.False(t, cm.TryRegisterRunning(nil))

	jConcurrent := &ScheduledJob{ID: "SCH-C1", JobType: JobTypeCachePrewarm, ConcurrentAllowed: true}
	jNonConc := &ScheduledJob{ID: "SCH-C2", JobType: JobTypeCachePrewarm, ConcurrentAllowed: false}
	jWrap1 := &ScheduledJob{ID: "SCH-W1", JobType: JobTypeRunWrapper, ConcurrentAllowed: false}
	jWrap2 := &ScheduledJob{ID: "SCH-W2", JobType: JobTypeRunWrapper, ConcurrentAllowed: false}

	require.True(t, cm.TryRegisterRunning(jConcurrent))
	// Same ID blocked
	require.False(t, cm.TryRegisterRunning(jConcurrent))
	// Non-concurrent candidate allowed when running job of same type has ConcurrentAllowed=true
	require.True(t, cm.CanRun(jNonConc))
	require.True(t, cm.TryRegisterRunning(jNonConc))
	// Second non-concurrent same type blocked
	jNonConc2 := &ScheduledJob{ID: "SCH-C3", JobType: JobTypeCachePrewarm, ConcurrentAllowed: false}
	require.False(t, cm.TryRegisterRunning(jNonConc2))

	// run_wrapper allows distinct IDs; different JobType allowed
	require.True(t, cm.TryRegisterRunning(jWrap1))
	require.True(t, cm.CanRun(jWrap2))
	require.True(t, cm.CanRun(&ScheduledJob{ID: "SCH-OTHER", JobType: JobTypeLifecycleCheck}))

	ids := cm.GetRunningJobIDs()
	require.Len(t, ids, 3)

	cm.UnregisterRunning(jConcurrent)
	cm.UnregisterRunning(jNonConc)
	cm.UnregisterRunning(jWrap1)
	require.Empty(t, cm.GetRunningJobIDs())

	// RegisterRunning + HasRunningJob + persistRunningSnapshot error path (file as projectRoot)
	fileRoot := filepath.Join(root, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644))
	cmBad := NewConflictManager(fileRoot)
	cmBad.RegisterRunning(jWrap2)
	require.True(t, cmBad.HasRunningJob(jWrap2.ID))
	cmBad.UnregisterRunning(jWrap2)
}

func TestPlan371Group04_ConvergenceEngineEdgePaths(t *testing.T) {
	testRoot, fileStorage := prepareHandlersIsolatedTempProject(t)
	ctx := context.Background()
	s := &Scheduler{projectRoot: testRoot, storage: fileStorage, logger: logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))}

	// Empty projectRoot StartConvergenceEngine is a no-op
	stopNoop := (&Scheduler{}).StartConvergenceEngine(ctx)
	stopNoop(ctx)

	// Nil storage is a no-op
	sNoStore := &Scheduler{projectRoot: testRoot, logger: s.logger}
	sNoStore.EvaluateActiveConvergenceSessions(ctx)
	sNoStore.EvaluateStaleConvergenceSessions(ctx)

	// extractConvergenceRollupStatus fallback to drift/cvs_rollup_latest.json
	driftDir := filepath.Join(testRoot, paths.ProjectDataDir, paths.LogsDir, "drift")
	require.NoError(t, fileutil.EnsureDir(driftDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(driftDir, "cvs_rollup_latest.json"), []byte(`{"rollup_status":"failed"}`), paths.FilePerm644))
	require.Equal(t, "failed", s.extractConvergenceRollupStatus([]byte("not-json")))

	// handleConvergenceSynthesisRequired with erroring UpdateSessionStatus
	errStore := NewConvergenceStorageAdapter(&group04ErrStorage{ObjectStorageProvider: fileStorage, updateErr: errors.New("upd err")})
	s.handleConvergenceSynthesisRequired(ctx, errStore, "CVS-MISSING", "failed")

	// evaluateStaleConvergenceSessions skips invalid timestamps & canceled ctx
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	s.EvaluateActiveConvergenceSessions(cancelCtx)
	s.EvaluateStaleConvergenceSessions(cancelCtx)
}

func TestPlan371Group04_ConvergenceEngineStaleAndRollupErrors(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s := &Scheduler{projectRoot: root, logger: logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))}

	// Missing and invalid rollup JSON return ""
	require.Empty(t, s.extractConvergenceRollupStatus([]byte("bad")))
	driftDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "drift")
	require.NoError(t, fileutil.EnsureDir(driftDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(driftDir, "cvs_rollup_latest.json"), []byte("{bad"), paths.FilePerm644))
	require.Empty(t, s.extractConvergenceRollupStatus([]byte("bad")))

	// Active & stale session edge cases via mock storage
	_, fileStorage := prepareHandlersIsolatedTempProject(t)
	sExec := &Scheduler{
		projectRoot: root,
		storage:     fileStorage,
		logger:      s.logger,
		executor: &MockExecutor{CommandContextFn: func(ctx context.Context, name string, args ...string) Cmd {
			return &MockCmd{Err: errors.New("cmd fail"), OutputBytes: []byte("err")}
		}},
	}
	sExec.evaluateSingleActiveConvergenceSession(ctx, NewConvergenceStorageAdapter(fileStorage), "CVS-EXEC-ERR")

	// Non-eligible status skipped in both active and stale evaluation
	sec := pkgctx.NewSystemSecurityContext()
	require.NoError(t, fileStorage.Create(pkgctx.WithLifecycleBreakGlass(ctx, "test"), sec, map[string]any{
		objects.FieldKeyID:     "CVS-DONE-04",
		objects.FieldKeyKind:   objects.KindConvergenceSession,
		objects.FieldKeyStatus: "completed",
	}))
	sExec.EvaluateActiveConvergenceSessions(ctx)
	sExec.EvaluateStaleConvergenceSessions(ctx)
}

type group04FailingCoordinator struct{}

func (group04FailingCoordinator) Emit(context.Context, *coordination.EventContext) error {
	return errors.New("emit failed")
}
func (group04FailingCoordinator) Subscribe(coordination.OperationalEventSubscriber) string {
	return ""
}
func (group04FailingCoordinator) Unsubscribe(string) {}

func TestPlan371Group04_EmitConvergenceEvaluationEvent(t *testing.T) {
	ctx := context.Background()
	res := &PhaseRouterResult{
		RoutingProfileID:        "prof-1",
		MeasurementImpliedPhase: "c2_plan",
		SuggestedCurrentPhase:   "c2_plan",
		PhaseAlignment:          "aligned",
	}
	disparity := map[string]any{"active_tombstone": false}

	// Empty projectRoot returns early
	EmitConvergenceEvaluationEvent(ctx, "", "CVS-1", "standard", res, disparity)

	// Non-empty projectRoot emits via coordinator
	EmitConvergenceEvaluationEvent(ctx, t.TempDir(), "CVS-1", "standard", res, disparity)

	// Coordinator Emit error branch
	t.Cleanup(coordination.ResetGlobalCoordinator)
	coordination.SetGlobalCoordinator(group04FailingCoordinator{})
	EmitConvergenceEvaluationEvent(ctx, t.TempDir(), "CVS-1", "standard", res, disparity)
}
