package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/system"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/diagnostics"
	"github.com/zqk-os/zqk/pkg/dispatch"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/graph/rpcpool"
	"github.com/zqk-os/zqk/pkg/hivemind/providers"
	"github.com/zqk-os/zqk/pkg/httpheaders"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/orchestration/service"
	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/transport"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// schedulerDaemonProcessName is argv[0] for the scheduler daemon child process so it shows distinctly in ps/top (e.g. "zqk-scheduler" vs "zqk").
const schedulerDaemonProcessName = "zqk-scheduler"
const schedulerControlTimeout = 20 * time.Second
const (
	schedulerErrProjectRootNotFound    = "project root not found"
	schedulerErrBrandSettingsRequired  = "brand settings required: %w"
	schedulerErrAlreadyRunningFmt      = "scheduler daemon is already running (PID: %d). Use 'zqk scheduler stop' to stop it first"
	schedulerErrHostServiceOwnsRootFmt = "scheduler host service %s owns root %s; use 'zqk scheduler service start --root %s' instead of spawning an unmanaged daemon"
	schedulerErrOpenFmt                = "failed to open %s: %w"
	schedulerErrStopDaemonFmt          = "failed to stop scheduler daemon: %w"
	schedulerProfileSystem             = "system"
	schedulerStatusRunning             = "running"
	schedulerStatusNotRunning          = "not running"
	schedulerFieldProjectRoot          = "project_root"
	schedulerFieldProjectType          = "project_type"
	schedulerFieldJobsPaused           = "jobs_paused"
	schedulerFieldInProcess            = "in_process"
	schedulerFieldLastExit             = "last_exit"
	schedulerFieldPID                  = "pid"
	schedulerFieldDir                  = "dir"
	schedulerGOOSWindows               = "windows"
	schedulerDiagnosticsDirName        = "diagnostics"
	schedulerEventsFileName            = "diagnostics.jsonl"
	schedulerArgScheduler              = "scheduler"
	schedulerArgStart                  = "start"
	schedulerArgForeground             = "--foreground"
	schedulerFlagForce                 = "force"
	schedulerFlagWait                  = "wait"
	schedulerFlagPreCommit             = "pre-commit"
	schedulerStatusHintLine            = "  Status: zqk scheduler status\n"
	schedulerStopForceMsgFmt           = "SIGKILL sent to daemon (PID %d).\n"
	schedulerStopSigtermMsgFmt         = "SIGTERM sent to daemon (PID %d). Daemon shutting down.\n"
	schedulerStopMessageFmt            = "SIGTERM sent to daemon (PID %d). Waiting up to %s for exit...\n"
)

// childIdleShutdownTimeout is how long the scheduler may sit idle (no job completed, no trigger processed) when the parent process is not zqk before we shut down. Prevents hanging when run from a script/IDE that expects the process to exit.
const childIdleShutdownTimeout = 10 * time.Second
const schedulerStorageInitTimeout = 30 * time.Second
const schedulerCoordinatorTimeout = 5 * time.Second

const pipelineKindRunSchedulerControlWithTimeout = "scheduler.run_scheduler_control_with_timeout"

// resolveSchedulerCLIProjectRoot returns the project root for scheduler start/stop and related control.
// When cli.Context has an explicit ProjectRoot (tests, programmatic callers), it takes precedence over
// ResolveProjectRootFromSettings(".") so package tests stay isolated from the process cwd and from a
// real daemon PID file in the developer's repo (fixes flaky cross-process tests when a daemon is running).
func resolveSchedulerCLIProjectRoot(ctx *cli.Context) string {
	if ctx != nil {
		if pr := strings.TrimSpace(ctx.ProjectRoot); pr != emptyValue {
			return pr
		}
	}
	projectRoot, _, err := clicontext.ResolveProjectRootFromSettings(".")
	if err != nil || projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	return projectRoot
}

// validateSchedulerProjectRootAndBrand verifies projectRoot is not empty, loads brand settings, and returns profile.
func validateSchedulerProjectRootAndBrand(ctx *cli.Context, projectRoot string) (string, error) {
	if projectRoot == emptyValue {
		return "", errors.New(schedulerErrProjectRootNotFound)
	}
	if _, err := clicontext.LoadBrandSettings(projectRoot); err != nil {
		return "", errfmt.Errorf(schedulerErrBrandSettingsRequired, err)
	}
	profile := schedulerProfileSystem
	if ctx != nil && ctx.Profile != emptyValue {
		profile = ctx.Profile
	}
	return profile, nil
}

// runSchedulerControlWithTimeout runs fn in a labeled goroutine and waits up to schedulerControlTimeout.
func runSchedulerControlWithTimeout(op string, fn func() error) error {
	return runSchedulerControlWithTimeoutDur(op, schedulerControlTimeout, fn)
}

// runSchedulerControlWithTimeoutDur runs fn in a labeled goroutine and waits up to timeout (minimum schedulerControlTimeout).
// fn does not take context (blocking control paths); wall-clock timeout is on the waiter only — see
// docs/architecture/concurrency-patterns-v1.0.md § "Wall-clock timeout multiplexing (blocking fn)".
func runSchedulerControlWithTimeoutDur(op string, timeout time.Duration, fn func() error) error {
	if timeout <= 0 {
		timeout = schedulerControlTimeout
	}
	type state struct {
		done chan error
		err  error
	}
	st := &state{}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	runCtx := pkgctx.NewSystemContext()

	pl := pipeline.NewBuilder(pipelineKindRunSchedulerControlWithTimeout, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage(pipeline.StageIngest, func(pctx *pipeline.Context, payload any) (any, error) {
			st.done = make(chan error, 1)
			builder := goroutinelabels.NewGoroutine("scheduler_control_operation", fmt.Sprintf("run %s with timeout", op))
			if bud := goroutinelabels.DefaultBudget(); bud != nil {
				builder = builder.WithBudget(bud)
			}
			builder.StartSimple(func() {
				st.done <- fn()
			})
			return st, nil
		}).
		AddStage(pipeline.StageCommit, func(pctx *pipeline.Context, payload any) (any, error) {
			opTimer := time.NewTimer(timeout)
			defer opTimer.Stop()
			select {
			case err := <-st.done:
				opTimer.Stop()
				st.err = err
			case <-opTimer.C:
				st.err = errfmt.Errorf("%s timed out after %s", op, timeout)
			}
			return st, nil
		}).
		AddStage(pipeline.StageFinalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return st, nil
		}).
		Build()

	_, runErr := pl.RunWithContext(runCtx, st)
	if runErr != nil {
		return runErr
	}

	return st.err
}

// buildConfigAtShutdownFields loads current scheduler config and returns a map with config_at_shutdown for stop-event metrics. Returns non-nil map (may be empty if load fails).
func buildConfigAtShutdownFields(projectRoot string) map[string]any {
	cfg, err := schedulerpkg.LoadSchedulerConfig(projectRoot)
	if err != nil || cfg == nil {
		return map[string]any{}
	}
	return map[string]any{
		"config_at_shutdown": map[string]any{
			objects.FieldKeyEnabled:   cfg.Enabled,
			schedulerFieldProjectType: cfg.ProjectType,
			schedulerFieldJobsPaused:  cfg.JobsPaused,
		},
	}
}

var defaultOrchestrationManagerProvider = orchestration.NewManager

// isSchedulerTestProcess reports whether the current binary is running under go test.
func isSchedulerTestProcess() bool {
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "-test.") {
			return true
		}
	}
	return strings.HasSuffix(os.Args[0], ".test")
}

// startScheduler starts the scheduler daemon.
func startScheduler(ctx *cli.Context, cmd *cobra.Command) error {
	projectRoot, minimal, releaseLock, alreadyRunning, err := prepareSchedulerStartGuard(ctx, cmd)
	if err != nil || alreadyRunning {
		return err
	}
	defer releaseLock()

	if err := prepareSchedulerDaemonPIDAndFiles(ctx, projectRoot); err != nil {
		return err
	}

	profile := strutil.OrDefault(ctx.Profile, schedulerProfileSystem)
	logger := logging.GetLoggerFromProfile(profile)

	stdioCleanup, coordinatorWriter := initSchedulerDaemonStdio(projectRoot, profile, logger)
	if stdioCleanup != nil {
		defer stdioCleanup()
	}

	// Build path alias cache before storage starts so the write-behind worker can resolve stream paths.
	storagepkg.BuildPathAliasCacheForProject(projectRoot)

	storageProvider, config, err := initSchedulerStorageAndConfig(ctx, projectRoot, profile, logger)
	if err != nil {
		return err
	}

	if clearInstanceCtx := setupSchedulerInstanceContext(storageProvider, projectRoot, profile, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader()); clearInstanceCtx != nil {
		defer clearInstanceCtx()
	}

	sched := configureSchedulerEngine(projectRoot, storageProvider, config, coordinatorWriter)
	emitDaemonStartEvent(projectRoot, profile, storageProvider, config)

	startCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	defer cancel()

	if stopListeners := startSchedulerLifecycleAndSentinel(startCtx, projectRoot, profile, storageProvider, minimal, logger); stopListeners != nil {
		defer stopListeners()
	}
	if !minimal {
		stopConvergence := sched.StartConvergenceEngine(startCtx)
		defer stopConvergence(startCtx)
	} else {
		schedulerpkg.SLog(logger).Info("Minimal mode: running without convergence engine").ProjectRoot(projectRoot).Log()
	}

	startSchedulerHighVolumeCacheWarmup(startCtx, projectRoot, profile, storageProvider)

	recordExit, getCaughtSignal, interruptCtx := prepareSchedulerSignalExitTracking(cmd, projectRoot)
	startSchedulerBackgroundWatchersWithExitRecorder(cmd, startCtx, cancel, interruptCtx, projectRoot, storageProvider, profile, sched, recordExit, getCaughtSignal)

	diagnostics.StartPprofServerIfEnabled()
	ensureSchedulerRetentionJobs(projectRoot, storageProvider, logger)
	startAutonomyInboxUIServer(projectRoot, profile)

	if err := sched.Start(startCtx); err != nil {
		recordExit("start_error", getCaughtSignal())
		return errfmt.Newf("failed to start scheduler").Wrap(err)
	}
	recordExit("shutdown", getCaughtSignal())
	return nil
}

func prepareSchedulerStartGuard(ctx *cli.Context, cmd *cobra.Command) (projectRoot string, minimal bool, releaseLock func(), alreadyRunning bool, err error) {
	scrubSchedulerDaemonProcessEnv()

	if !isSchedulerTestProcess() && zqkenv.RawGraphEnabled().Get() == "" {
		if setErr := zqkenv.RawGraphEnabled().Set("true"); setErr != nil {
			logging.LogSwallowedError(setErr)
		}
	}

	var flags clipkg.FlagBag
	minimal = flags.Bool(cmd, "minimal")
	if err := flags.Err(); err != nil {
		return "", false, nil, false, err
	}

	projectRoot = resolveSchedulerCLIProjectRoot(ctx)
	if abs, absErr := filepath.Abs(projectRoot); absErr == nil && projectRoot != emptyValue {
		projectRoot = abs
	}
	if _, valErr := validateSchedulerProjectRootAndBrand(ctx, projectRoot); valErr != nil {
		return "", false, nil, false, valErr
	}

	releaseLock, lockErr := singleton.Guard(projectRoot, "scheduler")
	if lockErr != nil {
		var runningErr *singleton.ErrDaemonAlreadyRunning
		if errors.As(lockErr, &runningErr) {
			if writeErr := cli.WriteOutput(cmd, []byte(fmt.Sprintf("Scheduler daemon is already running for %s (PID: %d). Existing instance retained.\n", projectRoot, runningErr.PID))); writeErr != nil {
				logging.LogSwallowedError(writeErr)
			}
			return "", false, nil, true, nil
		}
		return "", false, nil, false, lockErr
	}
	return projectRoot, minimal, releaseLock, false, nil
}

func initSchedulerStorageAndConfig(ctx *cli.Context, projectRoot, profile string, logger logging.Logger) (storagepkg.ObjectStorageProvider, *schedulerConfig, error) {
	storageProvider, err := runSchedulerStorageInitPipeline(projectRoot, profile, logger)
	if err != nil {
		return nil, nil, err
	}
	config, err := loadAndValidateStartSchedulerConfig(projectRoot, profile, storageProvider)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyDaemonNotAlreadyRunning(ctx); err != nil {
		return nil, nil, err
	}
	storageProvider, err = ensureSchedulerStorageAndRPCPool(projectRoot, storageProvider, logger)
	if err != nil {
		return nil, nil, err
	}
	return storageProvider, config, nil
}

func prepareSchedulerDaemonPIDAndFiles(ctx *cli.Context, projectRoot string) error {
	if err := schedulerpkg.RemoveNoAutoRestartFile(projectRoot); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		schedulerpkg.SLog(logger).Warn("Failed to remove no-auto-restart file").WithError(err).Log()
	}
	running, existingPID, err := schedulerpkg.IsSchedulerRunning(projectRoot)
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		schedulerpkg.SLog(logger).Warn("Failed to check if scheduler is running").WithError(err).Log()
	}
	if running && existingPID != os.Getpid() {
		return errfmt.Errorf(schedulerErrAlreadyRunningFmt, existingPID)
	}
	if err := schedulerpkg.WritePIDFile(projectRoot); err != nil {
		pidLogger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
		schedulerpkg.SLog(pidLogger).Warn("Failed to write scheduler PID file; status/dump may not see this daemon").
			ProjectRoot(projectRoot).
			WithError(err).
			Log()
	}
	return nil
}

func initSchedulerDaemonStdio(projectRoot, profile string, logger logging.Logger) (func(), io.Writer) {
	stdioResult := SetupDaemonStdioRedirect(projectRoot)
	if stdioResult.Cleanup == nil {
		return nil, stdioResult.CoordinatorWriter
	}
	out := os.Stdout
	startedAt := zqktime.NowRFC3339UTC()
	if _, err := fmt.Fprintf(out, "[scheduler] daemon started at %s\n", startedAt); err != nil {
		schedulerpkg.SLog(logger).Warn("Failed to write start message to stdout").WithError(err).Log()
	}
	schedulerpkg.SLog(logger).Info("[scheduler] daemon started").String("at", startedAt).Log()

	cleanup := func() {
		shutdownAt := zqktime.NowRFC3339UTC()
		if _, err := fmt.Fprintf(out, "[scheduler] daemon shutting down at %s\n", shutdownAt); err != nil {
			schedulerpkg.SLog(logger).Warn("Failed to write shutdown message to stdout").WithError(err).Log()
		}
		schedulerpkg.SLog(logger).Info("[scheduler] daemon shutting down").String("at", shutdownAt).Log()
		stdioResult.Cleanup()
	}
	if stdioResult.CoordinatorWriter != nil {
		if router := logging.GetGlobalRouter(); router != nil {
			levelStr := strutil.OrDefault(config.GetLogLevel(projectRoot), "info")
			daemonLogLevel := logging.InfoLevel
			if lv, ok := logging.ParseLevel(levelStr); ok {
				daemonLogLevel = lv
			}
			router.AddDestination("scheduler_daemon", stdioResult.CoordinatorWriter, daemonLogLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
		}
	}
	return cleanup, stdioResult.CoordinatorWriter
}

func runSchedulerStorageInitPipeline(projectRoot, profile string, logger logging.Logger) (storagepkg.ObjectStorageProvider, error) {
	type initPayload struct {
		projectRoot     string
		storageProvider storagepkg.ObjectStorageProvider
	}
	pl := pipeline.NewBuilder("scheduler_init", logger).
		WithProfile(profile).
		AddStage(schedulerpkg.StageValidateDependencies, func(pctx *pipeline.Context, payload any) (any, error) {
			logger.Info("startScheduler: validating dependencies")
			return &initPayload{projectRoot: projectRoot}, nil
		}).
		AddStage(schedulerpkg.StageInitializeStorage, func(pctx *pipeline.Context, payload any) (any, error) {
			in := payload.(*initPayload)
			logger.Info("startScheduler: initializing storage...")
			storageCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), schedulerStorageInitTimeout)
			defer cancel()
			sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(storageCtx, in.projectRoot)
			if err != nil {
				return nil, errfmt.Newf("failed to get storage provider").Wrap(err)
			}
			in.storageProvider = sp
			return in, nil
		}).
		AddStage(schedulerpkg.StageConfigureScheduler, func(pctx *pipeline.Context, payload any) (any, error) {
			in := payload.(*initPayload)
			logger.Info("startScheduler: storage provider loaded")
			tsdbProvider := storagepkg.NewEmbeddedTSDBProvider(filepath.Join(in.projectRoot, paths.ProjectDataDir, paths.SchedulerDir, "tsdb"))
			if err := tsdbProvider.Initialize(pctx.Ctx); err != nil {
				schedulerpkg.SLog(logger).Warn("startScheduler: failed to initialize TSDBProvider").WithError(err).Log()
			} else {
				schedulerpkg.SetGlobalTSDBProvider(tsdbProvider)
				schedulerpkg.SLog(logger).Info("startScheduler: TSDB initialized").Log()
			}
			return in, nil
		}).
		Build()

	out, err := pl.Run(&pipeline.Context{Ctx: context.Background(), Outcome: make(map[string]any)}, &initPayload{projectRoot: projectRoot}) // Background: request-or-shutdown derived
	if err != nil {
		return nil, err
	}
	in := out.(*initPayload)
	if warning := schedulerpkg.SchedulerCLIBinaryConfigWarning(projectRoot); warning != emptyValue {
		schedulerpkg.SLog(logger).Warn("Scheduler CLI binary configuration warning").
			ProjectRoot(projectRoot).
			String("warning", warning).
			Log()
	}
	return in.storageProvider, nil
}

func loadAndValidateStartSchedulerConfig(projectRoot, profile string, storageProvider storagepkg.ObjectStorageProvider) (*schedulerConfig, error) {
	cfg, configErr := loadSchedulerConfig(projectRoot)
	defaultConfig := &schedulerConfig{Enabled: true, ProjectType: "production", JobsPaused: false}
	if configErr != nil {
		emitSchedulerWarningEventViaCoordinator(
			pkgctx.NewSystemContext(),
			projectRoot,
			storageProvider,
			"Failed to load scheduler config, proceeding with defaults",
			configErr,
			profile,
		)
		cfg = defaultConfig
	} else if cfg == nil {
		cfg = defaultConfig
	}
	if cfg.JobsPaused {
		logging.Fluent(logging.GetLoggerFromProfile(profile)).Error(paths.RewriteCanonicalCLIInvocations("JOBS PAUSED (jobs_paused=true): Timer and immediate jobs will NOT run. Maintenance (aggregation, retention), object-count-report, and other scheduled jobs are paused. Only manually triggered jobs will run. To resume: zqk scheduler config --no-jobs-paused"), errfmt.Errorf("jobs_paused=true in .zqk/scheduler/config.yaml")).
			Log()
	}
	if !cfg.Enabled {
		return nil, errfmt.Errorf("scheduler is disabled for this project (see %s/%s/%s). "+
			"This is typically done to prevent overwhelming the system with events during testing. "+
			"To enable, set 'enabled: true' in the config file, or use a test-scenarios folder for isolated testing",
			paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerConfigFile)
	}
	return cfg, nil
}

func verifyDaemonNotAlreadyRunning(ctx *cli.Context) error {
	status, errStatus := getSchedulerStatus(ctx)
	if errStatus != nil {
		logger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
		schedulerpkg.SLog(logger).Warn("Failed to get scheduler status during start check").WithError(errStatus).Log()
	}
	if status != nil {
		if status.InProcess {
			return errfmt.Errorf("scheduler is already running in this process")
		}
		if status.Running && status.ProcessID != os.Getpid() {
			return errfmt.Errorf(schedulerErrAlreadyRunningFmt, status.ProcessID)
		}
	}
	return nil
}

func ensureSchedulerStorageAndRPCPool(projectRoot string, storageProvider storagepkg.ObjectStorageProvider, logger logging.Logger) (storagepkg.ObjectStorageProvider, error) {
	if storageProvider == nil {
		storageCtx2, cancel2 := context.WithTimeout(pkgctx.NewSystemContext(), schedulerStorageInitTimeout)
		defer cancel2()
		var factoryErr error
		storageProvider, factoryErr = storagepkg.GetGlobalStorageProviderCache().GetOrCreate(storageCtx2, projectRoot)
		if factoryErr != nil {
			return nil, errfmt.Newf("failed to get storage from cache").Wrap(factoryErr)
		}
	}
	if p, ok := storageProvider.(interface {
		GetPool() provider.ConnectionPool
	}); ok {
		if pool := p.GetPool(); pool != nil {
			sockPath := paths.RPCPoolSocketPath(projectRoot)
			if err := rpcpool.StartServer(sockPath, pool); err != nil {
				schedulerpkg.SLog(logger).Warn("Failed to start RPC pool proxy server").WithError(err).Log()
			} else {
				schedulerpkg.SLog(logger).Info("RPC pool proxy server started").Log()
			}
		}
	}
	return storageProvider, nil
}

func setupSchedulerInstanceContext(storageProvider storagepkg.ObjectStorageProvider, projectRoot, profile string, specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader) func() {
	if storageProvider == nil {
		return nil
	}
	if cli.OnStorageCreated != nil {
		cli.OnStorageCreated(storageProvider)
	}
	cli.RegisterStorageForProjectRoot(projectRoot, storageProvider)
	ic := &dispatch.InstanceContext{
		Storage:     storageProvider,
		ProjectRoot: projectRoot,
		Profile:     profile,
	}
	ic.SetRegistry(dispatch.KeySpecLoader, specLoader)
	ic.SetRegistry(dispatch.KeyLifecycleLoader, lifecycleLoader)
	ic.SetRegistry(dispatch.KeySynonymResolver, objects.GetGlobalSynonymResolver())
	ic.SetRegistry(dispatch.KeyKindMapper, objects.GetGlobalKindMapper())
	ic.SetRegistry(dispatch.KeyValidatorRegistry, validation.GetGlobalRegistry())
	ic.SetRegistry(dispatch.KeyFieldRegistry, objects.GetGlobalFieldRegistry())
	dispatch.SetInstanceContext(ic)
	return dispatch.ClearInstanceContext
}

func configureSchedulerEngine(projectRoot string, storageProvider storagepkg.ObjectStorageProvider, cfg *schedulerConfig, coordinatorWriter io.Writer) schedulerpkg.SchedulerInterface {
	specLoader := objects.GetGlobalSpecLoader()
	lifecycleLoader := objects.GetGlobalLifecycleLoader()
	sched := schedulerpkg.NewSchedulerWithProjectRoot(storageProvider, specLoader, lifecycleLoader, projectRoot, system.NewObjectIDCacheBuilderForScheduler())
	sched.SetValidationScanner(system.NewValidationScannerForScheduler())
	sched.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	sched.SetOnlyManualJobs(cfg.JobsPaused)
	if coordinatorWriter != nil {
		sched.SetTriggerQueueEventWriter(coordinatorWriter)
	}
	return sched
}

func emitDaemonStartEvent(projectRoot, profile string, storageProvider storagepkg.ObjectStorageProvider, cfg *schedulerConfig) {
	startPayload := map[string]any{
		schedulerFieldProjectRoot: projectRoot,
		schedulerFieldJobsPaused:  cfg.JobsPaused,
		"config_at_start": map[string]any{
			objects.FieldKeyEnabled:   cfg.Enabled,
			schedulerFieldProjectType: cfg.ProjectType,
			schedulerFieldJobsPaused:  cfg.JobsPaused,
		},
	}
	if cfg.JobsPaused {
		startPayload["jobs_paused_action"] = paths.CLIUsage("scheduler", "config", "--no-jobs-paused") + " to resume"
	}
	startMsg := "Starting scheduler daemon"
	if cfg.JobsPaused {
		startMsg = "Starting scheduler daemon (JOBS PAUSED: timer/immediate disabled; " + paths.CLIUsage("scheduler", "config", "--no-jobs-paused") + " to resume)"
	}
	emitSchedulerStartEventViaCoordinator(
		pkgctx.NewSystemContext(),
		projectRoot,
		storageProvider,
		startMsg,
		profile,
		startPayload,
	)
}

func startSchedulerLifecycleAndSentinel(startCtx context.Context, factoryProjectRoot, profile string, storageProvider storagepkg.ObjectStorageProvider, minimal bool, logger logging.Logger) func() {
	if factoryProjectRoot == emptyValue {
		return nil
	}
	var cleanups []func()
	if storageProvider != nil {
		if wal, err := lifecycle.GetOrCreateLifecycleWAL(factoryProjectRoot); err == nil {
			stopListener := lifecycle.RunListenerAndUpdater(startCtx, factoryProjectRoot, wal, cli.GetObjectStorageForProjectRoot)
			cleanups = append(cleanups, stopListener)
		}
	}
	supervisedAccumulators := StartSupervisedAccumulators(startCtx, factoryProjectRoot)
	cleanups = append(cleanups, func() {
		WaitSupervisedAccumulators(supervisedAccumulators)
	})
	if !minimal {
		startSchedulerQAAuditorService(startCtx, factoryProjectRoot, profile, storageProvider, logger)
	}
	return func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
}

func startSchedulerQAAuditorService(startCtx context.Context, factoryProjectRoot, profile string, storageProvider storagepkg.ObjectStorageProvider, logger logging.Logger) {
	wal, err := lifecycle.GetOrCreateLifecycleWAL(factoryProjectRoot)
	if err != nil {
		schedulerpkg.SLog(logger).Warn("Failed to get lifecycle WAL; truth sentinel not started").WithError(err).Log()
		return
	}
	auditorPrivKey := qa.ResolveAuditorPrivKeyPath(factoryProjectRoot)
	signer, errSigner := qa.NewAuditorSigner(auditorPrivKey)
	if errSigner != nil {
		schedulerpkg.SLog(logger).Warn("Failed to create QA Auditor signer; truth sentinel not started").WithError(errSigner).Log()
		return
	}
	emitter := qa.NewInterruptEmitter(factoryProjectRoot)
	engine := qa.NewGuidanceEngine()
	gate := qa.NewAuditorGateForProject(storageProvider, factoryProjectRoot)
	svc := qa.NewAuditorService(wal, storageProvider, signer, emitter, engine, gate)

	auditorBud := goroutinelabels.DefaultBudget()
	auditorBuilder := goroutinelabels.NewGoroutine("scheduler_qa_auditor", "running background QA auditor service")
	if auditorBud != nil {
		auditorBuilder = auditorBuilder.WithBudget(auditorBud)
	}
	auditorBuilder.StartWithContext(startCtx, func(ctx context.Context) error {
		schedulerpkg.SLog(logger).Info("QA Auditor Service (Truth Sentinel) started").
			ProjectRoot(factoryProjectRoot).
			Log()
		if err := svc.Run(ctx); err != nil {
			schedulerpkg.SLog(logger).Error("AuditorService exited with error", err).Log()
			return err
		}
		return nil
	})
}

func startSchedulerHighVolumeCacheWarmup(startCtx context.Context, factoryProjectRoot, profile string, storageProvider storagepkg.ObjectStorageProvider) {
	if storageProvider == nil || factoryProjectRoot == emptyValue {
		return
	}
	const daemonCacheBuildTimeout = 20 * time.Minute
	bud := goroutinelabels.DefaultBudget()
	builder := goroutinelabels.NewGoroutine("scheduler_daemon_high_volume_cache_build", "build high-volume event cache at daemon start")
	if bud != nil {
		builder = builder.WithBudget(bud)
	}
	builder.StartWithContext(startCtx, func(bgCtx context.Context) error {
		buildCtx, buildCancel := context.WithTimeout(bgCtx, daemonCacheBuildTimeout)
		defer buildCancel()
		logger := logging.GetLoggerFromProfile(profile)
		if err := storagepkg.EnsureHighVolumeEventCacheReady(buildCtx, factoryProjectRoot, storageProvider, false); err != nil {
			schedulerpkg.SLog(logger).Warn("Daemon-start high-volume cache build failed or timed out; retention/aggregation may use slower path").
				ProjectRoot(factoryProjectRoot).
				WithError(err).
				Log()
			return err
		}
		schedulerpkg.SLog(logger).Info("High-volume event cache ready at daemon start (retention/aggregation fast path available)").
			ProjectRoot(factoryProjectRoot).
			Log()
		return nil
	})
}

func prepareSchedulerSignalExitTracking(cmd *cobra.Command, projectRoot string) (recordExit func(reason, sigName string), getCaughtSignal func() string, interruptCtx context.Context) {
	daemonStartTime := time.Now()
	var recordExitOnce sync.Once
	recordExit = func(reason, sigName string) {
		recordExitOnce.Do(func() {
			if projectRoot == emptyValue {
				return
			}
			if diagErr := schedulerpkg.AppendExitDiagnostic(projectRoot, schedulerpkg.NewExitDiagnosticRecord(reason, sigName, daemonStartTime)); diagErr != nil {
				logging.LogSwallowedError(diagErr)
			}
		})
	}

	interruptCtx = cmd.Context()
	if interruptCtx == nil {
		interruptCtx = pkgctx.NewSystemContext()
	}
	var caughtSignal string
	var caughtSignalMu sync.Mutex
	if runtime.GOOS != schedulerGOOSWindows {
		sigCtx, sigCancel := context.WithCancel(interruptCtx)
		termSigCh := make(chan os.Signal, 1)
		signal.Notify(termSigCh, os.Interrupt, syscall.SIGTERM)
		goroutinelabels.NewGoroutine("scheduler_signal_capture", "capturing SIGINT/SIGTERM for exit diagnostics").StartSimple(func() {
			defer signal.Stop(termSigCh)
			select {
			case <-sigCtx.Done():
				return
			case sig := <-termSigCh:
				caughtSignalMu.Lock()
				caughtSignal = sig.String()
				caughtSignalMu.Unlock()
				recordExit("signal", sig.String())
				sigCancel()
			}
		})
		interruptCtx = sigCtx
	}

	getCaughtSignal = func() string {
		caughtSignalMu.Lock()
		defer caughtSignalMu.Unlock()
		return caughtSignal
	}
	return recordExit, getCaughtSignal, interruptCtx
}

func ensureSchedulerRetentionJobs(projectRoot string, storageProvider storagepkg.ObjectStorageProvider, logger logging.Logger) {
	if result, err := system.EnsureRetentionJobsInProject(projectRoot, logger, storageProvider); err != nil {
		schedulerpkg.SLog(logger).Warn(paths.RewriteCanonicalCLIInvocations("Ensure maintenance jobs failed; run 'zqk system ensure-retention-jobs' so critical maintenance runs")).
			WithError(err).
			Log()
	} else if !result.AlreadySatisfied {
		schedulerpkg.SLog(logger).Info("Ensure maintenance jobs: created or updated jobs from scheduler_maintenance_config.yaml").
			String("message", result.Message).
			Log()
	}
	if projectRoot != emptyValue {
		storagepkg.InvalidateListCacheForKind(objects.KindSchedulerJob)
		storagepkg.InvalidateStreamRegistryCacheForKind(projectRoot, objects.KindSchedulerJob)
	}
}

func startAutonomyInboxUIServer(projectRoot, profile string) {
	if projectRoot == emptyValue {
		return
	}
	goroutinelabels.NewGoroutine("refactored_worker", "Refactored raw goroutine").
		StartSimple(func() {
			webDir := filepath.Join(projectRoot, "web")
			if !fileutil.Exists(webDir) {
				return
			}
			mux := buildAutonomyInboxMux(webDir, projectRoot, profile)
			corsMux := buildAutonomyCorsHandler(mux)

			const autonomyUIAddr = "127.0.0.1:5173"
			schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Info("Autonomy Inbox UI running on http://" + autonomyUIAddr).Log()
			uiServer := &http.Server{
				Addr:              autonomyUIAddr,
				Handler:           corsMux,
				ReadHeaderTimeout: 5 * time.Second,
				IdleTimeout:       60 * time.Second,
			}
			if err := uiServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Warn("Failed to start UI server").WithError(err).Log()
			}
		})
}

func buildAutonomyInboxMux(webDir, projectRoot, profile string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	mux.HandleFunc("/api/stream", func(w http.ResponseWriter, r *http.Request) {
		httpheaders.SetEventStreamHeaders(w.Header())
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				if _, err := fmt.Fprintf(w, "data: %s\n\n", autonomyTelemetryJSON(projectRoot)); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	})
	mux.HandleFunc(routeTelemetryWS, func(w http.ResponseWriter, r *http.Request) {
		serveAutonomyTelemetryWS(w, r, projectRoot, profile)
	})
	opts := transport.Options{
		Logger:      logging.GetLoggerFromProfile(profile),
		HandlerName: "SchedulerIntentHandler",
	}
	mux.HandleFunc("/api/intent", transport.NewHTTPHandler(opts, func(req transport.Request[any]) (transport.Response[map[string]any], error) {
		if req.Raw.Method != "POST" {
			return transport.Response[map[string]any]{
				StatusCode: http.StatusMethodNotAllowed,
			}, fmt.Errorf("%s", "Method not allowed")
		}
		schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Info("Received intent from UI (stub — not dispatched)").Log()
		return transport.Response[map[string]any]{
			StatusCode: http.StatusNotImplemented,
			Body: map[string]any{
				"status":  "not_implemented",
				"message": "Autonomy intent→CAP dispatch is not implemented; refusing false success",
				"stub":    true,
			},
		}, nil
	}))
	return mux
}

func serveAutonomyTelemetryWS(w http.ResponseWriter, r *http.Request, projectRoot, profile string) {
	conn, err := upgradeToWebSocket(w, r)
	if err != nil {
		schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Warn("Failed to upgrade connection to WebSocket").WithError(err).Log()
		return
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	ticker := time.NewTicker(telemetryTickerDuration)
	defer ticker.Stop()

	disconnectChan := make(chan struct{})
	goroutinelabels.NewGoroutine("websocket_read_loop", "Reads from client websocket to detect connection drop").
		StartSimple(func() {
			buf := make([]byte, webSocketReadBufferSize)
			for {
				if _, err := conn.Read(buf); err != nil {
					close(disconnectChan)
					return
				}
			}
		})

	for {
		select {
		case <-r.Context().Done():
			return
		case <-disconnectChan:
			return
		case <-ticker.C:
			if err := writeWebSocketTextFrame(conn, []byte(autonomyTelemetryJSON(projectRoot))); err != nil {
				return
			}
		}
	}
}

func startSchedulerBackgroundWatchers(cmd *cobra.Command, startCtx context.Context, cancel context.CancelFunc, interruptCtx context.Context, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, profile string, sched schedulerpkg.SchedulerInterface) {
	startSchedulerBackgroundWatchersWithExitRecorder(cmd, startCtx, cancel, interruptCtx, projectRoot, storageProvider, profile, sched, nil, nil)
}

func startSchedulerBackgroundWatchersWithExitRecorder(_ *cobra.Command, startCtx context.Context, cancel context.CancelFunc, interruptCtx context.Context, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, profile string, sched schedulerpkg.SchedulerInterface, recordExit func(reason, sigName string), getCaughtSignal func() string) {
	startUSR1DumpWatcher(startCtx, projectRoot, storageProvider, profile)
	startInterruptSignalWatcher(cancel, interruptCtx, projectRoot, storageProvider, profile, recordExit, getCaughtSignal)
	startMaxWallDurationWatcher(startCtx, cancel, profile, recordExit)
	startSynthesisServiceWatcher(startCtx, projectRoot, storageProvider, profile)
	startChildIdleWatchdog(startCtx, cancel, profile, sched, recordExit)
}

func startUSR1DumpWatcher(startCtx context.Context, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, profile string) {
	if runtime.GOOS == schedulerGOOSWindows {
		return
	}
	sigChan := make(chan os.Signal, 1)
	notifyUSR1(sigChan)
	dumpBud := goroutinelabels.DefaultBudget()
	dumpHandlerBuilder := goroutinelabels.NewGoroutine("scheduler_dump_handler", "handling SIGUSR1 for process dump")
	if dumpBud != nil {
		dumpHandlerBuilder = dumpHandlerBuilder.WithBudget(dumpBud)
	}
	dumpHandlerBuilder.StartSimple(func() {
		for {
			select {
			case <-startCtx.Done():
				return
			case sig, ok := <-sigChan:
				if !ok {
					return
				}
				if isUSR1(sig) {
					diagnosticsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir, schedulerDiagnosticsDirName)
					emitSchedulerDumpEventViaCoordinator(startCtx, projectRoot, storageProvider, "started", nil, profile, map[string]any{schedulerFieldDir: diagnosticsDir})
					captureBuilder := goroutinelabels.NewGoroutine("scheduler_dump_capture", "capturing diagnostics after SIGUSR1")
					if dumpBud != nil {
						captureBuilder = captureBuilder.WithBudget(dumpBud)
					}
					captureBuilder.StartSimple(func() {
						defer func() {
							if r := recover(); r != nil {
								emitSchedulerDumpEventViaCoordinator(pkgctx.NewSystemContext(), projectRoot, storageProvider, "error", errfmt.Errorf("panic: %v", r), profile, map[string]any{schedulerFieldDir: diagnosticsDir})
							}
						}()
						captureErr := captureDiagnostics(diagnosticsDir, "scheduler_daemon")
						if captureErr != nil {
							emitSchedulerDumpEventViaCoordinator(pkgctx.NewSystemContext(), projectRoot, storageProvider, "error", captureErr, profile, map[string]any{schedulerFieldDir: diagnosticsDir})
						} else {
							emitSchedulerDumpEventViaCoordinator(pkgctx.NewSystemContext(), projectRoot, storageProvider, "complete", nil, profile, map[string]any{schedulerFieldDir: diagnosticsDir})
						}
					})
				}
			}
		}
	})
}

func startInterruptSignalWatcher(cancel context.CancelFunc, interruptCtx context.Context, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, profile string, recordExit func(reason, sigName string), getCaughtSignal func() string) {
	goroutinelabels.NewGoroutine("scheduler_interrupt_handler", "handling scheduler interrupt signal").StartSimple(func() {
		<-interruptCtx.Done()
		if recordExit != nil {
			sigName := ""
			if getCaughtSignal != nil {
				sigName = getCaughtSignal()
			}
			reason := "context_cancelled"
			if sigName != emptyValue {
				reason = "signal"
			}
			recordExit(reason, sigName)
		}
		cancel() // First: unblock sched.Start() so shutdown runs; do not block on I/O below
		emitSchedulerStartEventViaCoordinator(
			pkgctx.NewSystemContext(),
			projectRoot,
			storageProvider,
			"Received interrupt signal, stopping scheduler daemon",
			profile,
			nil,
		)
		if projectRoot != emptyValue {
			if errKeepAlive := schedulerpkg.RemoveKeepAlive(projectRoot); errKeepAlive != nil {
				schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Debug("Failed to remove keep-alive file").WithError(errKeepAlive).Log()
			}
		}
	})
	if interruptCtx.Err() != nil {
		cancel()
	}
}

func startMaxWallDurationWatcher(startCtx context.Context, cancel context.CancelFunc, profile string, recordExit func(reason, sigName string)) {
	wallRaw := config.SchedulerMaxWallDuration().OrDefault("")
	if wallRaw == emptyValue {
		return
	}
	wallDur, err := time.ParseDuration(wallRaw)
	if err != nil {
		schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Warn("Invalid scheduler max wall duration; ignoring").
			String(zqkenv.SchedulerMaxWallDuration().Name(), wallRaw).
			WithError(err).
			Log()
		return
	}
	if wallDur <= 0 {
		return
	}
	wallBud := goroutinelabels.DefaultBudget()
	wallBuilder := goroutinelabels.NewGoroutine("scheduler_max_wall_duration", "cancel scheduler context after wall duration from env")
	if wallBud != nil {
		wallBuilder = wallBuilder.WithBudget(wallBud)
	}
	wallBuilder.StartWithContext(startCtx, func(ctx context.Context) error {
		timer := time.NewTimer(wallDur)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Info("Scheduler max wall duration reached; shutting down").
				String(zqkenv.SchedulerMaxWallDuration().Name(), wallRaw).
				String("duration", wallDur.String()).
				Log()
			if recordExit != nil {
				recordExit("max_wall_duration", "")
			}
			cancel()
			return nil
		}
	})
}

func startSynthesisServiceWatcher(startCtx context.Context, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, profile string) {
	if storageProvider == nil || projectRoot == emptyValue {
		return
	}
	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return
	}
	orchestrator := orchestration.GetRegistry().GetManager()
	if orchestrator == nil {
		memStore := providers.NewMemGraphMemoryStore(nil)
		orchestrator = defaultOrchestrationManagerProvider(nil, memStore, storageProvider)
		orchestration.GetRegistry().RegisterManager(orchestrator)
	}

	activityTicker := ticker.NewActivityTicker()
	synthesisSvc := service.NewSynthesisService(wal, orchestrator, activityTicker)

	synthesisBud := goroutinelabels.DefaultBudget()
	synthesisBuilder := goroutinelabels.NewGoroutine("scheduler_synthesis_service", "running autonomous capability synthesis service")
	if synthesisBud != nil {
		synthesisBuilder = synthesisBuilder.WithBudget(synthesisBud)
	}
	synthesisBuilder.StartWithContext(startCtx, func(ctx context.Context) error {
		if err := synthesisSvc.Run(ctx); err != nil {
			schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Error("SynthesisService exited with error", err).Log()
			return err
		}
		return nil
	})
}

func startChildIdleWatchdog(startCtx context.Context, cancel context.CancelFunc, profile string, sched schedulerpkg.SchedulerInterface, recordExit func(reason, sigName string)) {
	if cli.IsParentZqk() || os.Args[0] == schedulerDaemonProcessName || strings.Contains(os.Args[0], schedulerDaemonProcessName) || config.SchedulerDaemonMode().OrDefault(false) {
		return
	}
	sched.TouchActivity() // set before watchdog so first tick doesn't see zero and cancel immediately
	idleWatchdogBuilder := goroutinelabels.NewGoroutine("scheduler_child_idle_watchdog", "shutting down after idle when parent is not zqk")
	if bud := goroutinelabels.DefaultBudget(); bud != nil {
		idleWatchdogBuilder = idleWatchdogBuilder.WithBudget(bud)
	}
	idleWatchdogBuilder.StartWithContext(startCtx, func(ctx context.Context) error {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				if time.Since(sched.GetLastActivity()) > childIdleShutdownTimeout {
					schedulerpkg.SLog(logging.GetLoggerFromProfile(profile)).Info("Scheduler idle with no meaningful work; parent is not main zqk — shutting down").
						String("idle_timeout", childIdleShutdownTimeout.String()).
						Log()
					if recordExit != nil {
						recordExit("idle_shutdown", "")
					}
					cancel()
					return nil
				}
			}
		}
	})
}

// buildAutonomyCorsHandler wraps an http.Handler with restricted CORS headers for the Autonomy UI.
func buildAutonomyCorsHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "http://127.0.0.1:5173" || origin == "http://localhost:5173" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	})
}
