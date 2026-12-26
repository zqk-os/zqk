package system

import (
	stdcontext "context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const pipelineKindSystemCheck = "system_check_async"

// noopMetricsSink avoids per-stage Info logs for a high-frequency CLI path.
type noopMetricsSinkSystemCheck struct{}

func (noopMetricsSinkSystemCheck) RecordStage(ctx stdcontext.Context, kind, stage string, duration time.Duration, err error) {
	// Intentionally no-op. Stage outcomes still live in pipeline.Context.Outcome.
}

func (noopMetricsSinkSystemCheck) RecordStageWithBuckets(ctx stdcontext.Context, kind, stage string, duration time.Duration, err error, _ map[string]string) {
}

type systemCheckPipelinePayload struct {
	cmd         *cobra.Command
	ctx         *cli.Context
	args        []string
	operationID string
	cancelCtx   stdcontext.Context

	checkCtx     *AsyncCheckContext
	outputQueue  *validation.OutputQueue
	outputWriter *validation.OutputWriter
	cleanups     []func()
}

func (p *systemCheckPipelinePayload) addCleanup(f func()) {
	p.cleanups = append(p.cleanups, f)
}

func (p *systemCheckPipelinePayload) cleanup() {
	// Run cleanups in LIFO order
	for i := len(p.cleanups) - 1; i >= 0; i-- {
		p.cleanups[i]()
	}
}

func emitCheckLoadingProgress(checkCtx *AsyncCheckContext, msg string) {
	if checkCtx != nil && checkCtx.OperationID != emptyValue && checkCtx.ProjectRoot != emptyValue {
		emitObjectIDCacheProgressViaCoordinator(checkCtx.Cmd.Context(), checkCtx.OperationID, progressStageLoading, msg)
	}
}

func runSystemCheckPipelineWithOutcome(
	cmd *cobra.Command,
	ctx *cli.Context,
	args []string,
	operationID string,
	cancelCtx stdcontext.Context,
) (map[string]any, error) {
	// Do not persist sampled metric objects during check. grprof_traces.txt:
	// hundreds of coordinator_metrics_router Gs blocked on FileObjectStorage.Create.
	metricsrecording.EnterHotPathNoPersist()
	defer metricsrecording.LeaveHotPathNoPersist()

	outcome := make(map[string]any)

	// Resolve logger early
	loggerProfile := string(pkgctx.ProfileSystem)
	if ctx != nil && ctx.Profile != emptyValue {
		loggerProfile = ctx.Profile
	}
	logger := logging.GetLoggerFromProfile(loggerProfile)

	pctx := &pipeline.Context{
		Ctx:     pkgctx.NewSystemContext(),
		Outcome: outcome,
	}

	payload := &systemCheckPipelinePayload{
		cmd:         cmd,
		ctx:         ctx,
		args:        args,
		operationID: operationID,
		cancelCtx:   cancelCtx,
	}
	// Defer cleanup of pipeline resources (profiles, metrics, queues, etc.)
	defer payload.cleanup()

	pl := pipeline.NewBuilder(pipelineKindSystemCheck, logger).
		WithProfile(string(pkgctx.ProfileSystem)).
		WithMetricsConfig(&pipeline.MetricsConfig{Sink: noopMetricsSinkSystemCheck{}, Strategy: pipeline.NoopBucketing{}}).
		AddStage("INGEST", payload.stageIngest).
		AddStage("CACHE_LOAD_BUILD", stageSystemCheckCacheLoadBuild).
		AddStage("WARM_CAS", stageSystemCheckWarmCAS).
		AddStage("DISCOVERY_ENQUEUE", stageSystemCheckDiscoveryEnqueue).
		AddStage("VALIDATION", stageSystemCheckValidation).
		AddStage("CAP_PROBE", stageSystemCheckCAPProbe).
		AddStage("FINALIZE", stageSystemCheckFinalize).
		Build()

	_, err := pl.Run(pctx, struct{}{}) // Initial payload is struct{}{} since INGEST creates the real payload
	return outcome, err
}

func (p *systemCheckPipelinePayload) stageIngest(stageCtx *pipeline.Context, _ any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyIngestStageStarted] = true

	if p.cmd == nil {
		stageCtx.Outcome[pipeline.OutcomeKeyIngestError] = "nil cmd"
		return nil, errfmt.Errorf("system check: cmd required")
	}
	if p.ctx == nil {
		stageCtx.Outcome[pipeline.OutcomeKeyIngestError] = "nil ctx"
		return nil, errfmt.Errorf("system check: ctx required")
	}

	cli.TouchMeaningfulActivity() // idle watchdog: async check entered

	checkCtx, err := initializeAsyncCheckContext(p.cmd, p.ctx)
	if err != nil {
		return nil, err
	}

	when.When(func() bool { return p.operationID != emptyValue }).Then(func() {
		checkCtx.OperationID = p.operationID
	}).OrElse(func() {
		checkCtx.OperationID = fmt.Sprintf("check_%d", time.Now().UnixNano())
	}).Run()

	cli.TouchMeaningfulActivity()
	emitCheckLoadingProgress(checkCtx, "Preparing loaders and cache...")

	if err := handleClearCache(checkCtx); err != nil {
		return nil, err
	}

	p.checkCtx = checkCtx
	stageCtx.Outcome[objects.FieldKeyOperationID] = checkCtx.OperationID
	stageCtx.Outcome[pipeline.OutcomeKeyArgsCount] = len(p.args)
	return p, nil
}

func stageSystemCheckCacheLoadBuild(stageCtx *pipeline.Context, p any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyCacheLoadBuildStageStarted] = true
	plLoad, ok := nildecode.DecodeNonNilPayload[*systemCheckPipelinePayload](p)
	if !ok {
		return nil, errfmt.Errorf("CACHE_LOAD_BUILD expected *systemCheckPipelinePayload")
	}

	if err := runProactiveCASCleanupIfNeeded(plLoad); err != nil {
		return nil, err
	}

	checkCtx := plLoad.checkCtx
	stopCPUProfile, err := setupCPUProfiling(checkCtx)
	if err != nil {
		return nil, err
	}
	plLoad.addCleanup(stopCPUProfile)

	stopGoroutineProfile, err := setupGoroutineProfiling(checkCtx)
	if err != nil {
		return nil, err
	}
	plLoad.addCleanup(stopGoroutineProfile)
	plLoad.addCleanup(func() { setupMetricsAndCleanup(checkCtx) })

	if err := initializeAsyncValidator(checkCtx); err != nil {
		return nil, err
	}

	initializeLoggingAndValidators(checkCtx)
	emitCheckLoadingProgress(checkCtx, "Loaders starting...")

	storageProvider, err := warmCheckLoaders(plLoad)
	if err != nil {
		return nil, err
	}
	checkCtx.StorageProvider = storageProvider
	if storageProvider != nil {
		plLoad.addCleanup(func() {
			shutdownStorageProvider(storageProvider)
		})
	}
	return plLoad, nil
}

func needsProactiveCASCleanup(projectRoot string, force, clearCache bool) (bool, string) {
	stampPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "proactive_cas_cleanup.stamp")
	if force || clearCache {
		return true, stampPath
	}
	stampInfo, err := fileutil.Stat(stampPath)
	if err != nil {
		return true, stampPath
	}
	if time.Since(stampInfo.ModTime()) > 30*time.Minute {
		return true, stampPath
	}
	walPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	if walInfo, walErr := fileutil.Stat(walPath); walErr == nil && walInfo.ModTime().After(stampInfo.ModTime().Add(1*time.Second)) {
		return true, stampPath
	}
	return false, stampPath
}

func runProactiveCASCleanupIfNeeded(plLoad *systemCheckPipelinePayload) error {
	checkCtx := plLoad.checkCtx
	if !flagutil.Bool(plLoad.cmd, "auto-fix") || checkCtx.ProjectRoot == emptyValue {
		return nil
	}

	cli.TouchMeaningfulActivity()
	force := flagutil.Bool(plLoad.cmd, "force")
	clearCache := flagutil.Bool(plLoad.cmd, "clear-cache")

	needsCleanup, stampPath := needsProactiveCASCleanup(checkCtx.ProjectRoot, force, clearCache)
	if !needsCleanup {
		logging.Fluent(checkCtx.Logger).Debug("Proactive Stale CAS cleanup skipped: workspace clean since last scan").Log()
		return nil
	}

	emitCheckLoadingProgress(checkCtx, "Proactive Stale CAS cleanup starting...")
	allKinds, err := resolveProactiveCleanupKinds(plLoad)
	if err != nil {
		return err
	}
	if len(allKinds) == 0 {
		return nil
	}

	waitForProactiveCASCleanup(plLoad, allKinds, stampPath)
	return nil
}

func resolveProactiveCleanupKinds(plLoad *systemCheckPipelinePayload) ([]string, error) {
	checkCtx := plLoad.checkCtx
	objectIDCache := GetGlobalObjectIDCache()
	if objectIDCache.IsPopulatedForProject(checkCtx.ProjectRoot) {
		if cachedKinds := objectIDCache.GetKinds(); len(cachedKinds) > 0 {
			logging.Fluent(checkCtx.Logger).Debug("Proactive Stale CAS cleanup: using object ID cache for kinds").KindsCount(len(cachedKinds)).Log()
			return cachedKinds, nil
		}
	}

	processDir, err := resolveProcessDirForAsyncCheck(checkCtx)
	if err != nil {
		return nil, err
	}
	logging.Fluent(checkCtx.Logger).Debug("Proactive Stale CAS cleanup: discovering object kinds...").Log()
	return discoverObjectKindsWithTimeout(plLoad.cancelCtx, processDir, 30*time.Second, checkCtx.Logger), nil
}

func waitForProactiveCASCleanup(plLoad *systemCheckPipelinePayload, allKinds []string, stampPath string) {
	const proactiveCleanupTimeout = 2 * time.Minute
	checkCtx := plLoad.checkCtx

	cli.TouchMeaningfulActivity()
	if checkCtx.OperationID != emptyValue {
		emitObjectIDCacheProgressViaCoordinator(checkCtx.Cmd.Context(), checkCtx.OperationID, progressStageLoading,
			fmt.Sprintf("Proactive Stale CAS cleanup: cleaning %d kinds (timeout %s)...", len(allKinds), proactiveCleanupTimeout))
	}

	done := make(chan struct{})
	var total int
	var errs []error
	onKindProgress := func(kind string, completedIndex, totalKinds int) {
		cli.TouchMeaningfulActivity()
		if checkCtx.OperationID != emptyValue {
			emitObjectIDCacheProgressViaCoordinator(checkCtx.Cmd.Context(), checkCtx.OperationID, progressStageLoading,
				fmt.Sprintf("Proactive Stale CAS cleanup: %s (%d/%d)...", kind, completedIndex, totalKinds))
		}
	}

	goroutinelabels.NewGoroutine("async_check_proactive_cleanup", "RunHashDuplicatesCleanupForKinds with timeout").
		AsCleanup().
		StartSimple(func() {
			defer close(done)
			deleteForKinds := storage.GetGlobalBlockingCheckConfig().GetBypassKinds()
			total, errs = RunHashDuplicatesCleanupForKinds(checkCtx.ProjectRoot, allKinds, false, false, checkCtx.Logger, onKindProgress, deleteForKinds)
		})

	timeoutCtx, stopTimeout := stdcontext.WithTimeout(stdcontext.Background(), proactiveCleanupTimeout) // Background: request-or-shutdown derived
	defer stopTimeout()
	idleTicker := time.NewTicker(5 * time.Second)
	defer idleTicker.Stop()

	for cleanupDone := false; !cleanupDone; {
		select {
		case <-done:
			cleanupDone = true
			if total > 0 {
				logging.Fluent(checkCtx.Logger).Info("Proactive Stale CAS cleanup completed").
					KindsCount(len(allKinds)).Int("files_quarantined", total).Log()
			}
			for _, e := range errs {
				if e != nil {
					logging.Fluent(checkCtx.Logger).Warn("Stale CAS cleanup reported error").WithError(e).Log()
				}
			}
		case <-timeoutCtx.Done():
			cleanupDone = true
			logging.Fluent(checkCtx.Logger).Warn("Proactive Stale CAS cleanup timed out - continuing with check").Log()
		case <-plLoad.cancelCtx.Done():
			cleanupDone = true
			logging.Fluent(checkCtx.Logger).Warn("Proactive Stale CAS cleanup cancelled - continuing with check").Log()
		case <-idleTicker.C:
			cli.TouchMeaningfulActivity()
		}
	}

	if err := fileutil.EnsureDir(filepath.Dir(stampPath)); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if err := fileutil.WriteFile(stampPath, []byte(time.Now().UTC().Format(time.RFC3339Nano)), paths.FilePerm644); err != nil {
		logging.LogSwallowedError(err)
	}
}

func startSetupLoaderGoroutine(
	budget *goroutinelabels.Budget,
	name, desc, phase string,
	logger logging.Logger,
	loaderDone chan<- struct{},
	fn func(),
) {
	builder := goroutinelabels.NewGoroutine(name, desc).
		WithPanicHandler(func(r any) {
			logging.Fluent(logger).Warn(msgSetupLoaderPanic).LoaderPhase(phase).PanicSummary(fmt.Sprint(r)).Log()
			loaderDone <- struct{}{}
		})
	if budget != nil {
		builder = builder.WithBudget(budget)
	}
	builder.StartSimple(func() {
		fn()
		loaderDone <- struct{}{}
	})
}

func warmCheckLoaders(plLoad *systemCheckPipelinePayload) (storage.ObjectStorageProvider, error) {
	checkCtx := plLoad.checkCtx
	var storageProvider storage.ObjectStorageProvider
	var specReadyErr, lifecycleReadyErr, idPatternsErr error
	setupCtx := checkCtx.Cmd.Context()
	if setupCtx == nil {
		setupCtx = stdcontext.Background() // Background: request-or-shutdown derived
	}
	setupTimeout := 15 * time.Second
	loaderDone := make(chan struct{}, 4)
	setupDone := make(chan struct{})
	var setupDoneOnce sync.Once
	closeSetupDone := func() { setupDoneOnce.Do(func() { close(setupDone) }) }

	setupBud := goroutinelabels.DefaultBudget()
	startSetupLoaderGoroutine(setupBud, "async_check_spec_loader_ready", "spec_loader EnsureReady", "spec_loader", checkCtx.Logger, loaderDone, func() {
		specReadyErr = objects.GetGlobalSpecLoader().EnsureReady(setupCtx)
	})
	startSetupLoaderGoroutine(setupBud, "async_check_lifecycle_loader_ready", "lifecycle EnsureReady", "lifecycle_loader", checkCtx.Logger, loaderDone, func() {
		lifecycleReadyErr = objects.GetGlobalLifecycleLoader().EnsureReady(setupCtx)
	})
	startSetupLoaderGoroutine(setupBud, "async_check_id_patterns_ready", "id_patterns LoadPatterns", "id_patterns", checkCtx.Logger, loaderDone, func() {
		idPatternsErr = validation.GetIDValidator().LoadPatterns()
	})
	startSetupLoaderGoroutine(setupBud, "async_check_storage_provider", "creating storage provider", "storage_provider", checkCtx.Logger, loaderDone, func() {
		storageProvider = getStorageProviderForCache(checkCtx.ProjectRoot)
	})

	watchdogBuilder := goroutinelabels.NewGoroutine("async_check_setup_watchdog", "collecting loader signals or deadline then closing setupDone").
		WithPanicHandler(func(r any) {
			logging.Fluent(checkCtx.Logger).Warn("Setup watchdog panic (closing setupDone)").PanicSummary(fmt.Sprint(r)).Log()
		}).
		WithCleanup(closeSetupDone)
	if setupBud != nil {
		watchdogBuilder = watchdogBuilder.WithBudget(setupBud)
	}
	watchdogBuilder.StartSimple(func() {
		deadline := time.Now().Add(setupTimeout)
		watchdogTimer := time.NewTimer(setupTimeout)
		defer watchdogTimer.Stop()
	watchdog:
		for i := 0; i < 4; i++ {
			if time.Until(deadline) <= 0 {
				break
			}
			select {
			case <-loaderDone:
			case <-watchdogTimer.C:
				break watchdog
			}
		}
	})

	setupTimer := time.NewTimer(setupTimeout)
	defer setupTimer.Stop()
	var cancelCh <-chan struct{}
	if plLoad.cancelCtx != nil {
		cancelCh = plLoad.cancelCtx.Done()
	}
	select {
	case <-setupDone:
		setupTimer.Stop()
		emitCheckLoadingProgress(checkCtx, msgLoadersReady)
	case <-setupTimer.C:
		logging.Fluent(checkCtx.Logger).Warn("Setup phase timed out - continuing with partial loaders").Timeout(setupTimeout.String()).Log()
		emitCheckLoadingProgress(checkCtx, "Loaders timed out, continuing...")
	case <-cancelCh:
		setupTimer.Stop()
		return nil, plLoad.cancelCtx.Err()
	}

	if specReadyErr != nil {
		logging.Fluent(checkCtx.Logger).Debug("Spec loader EnsureReady failed").WithError(specReadyErr).Log()
	}
	if lifecycleReadyErr != nil {
		logging.Fluent(checkCtx.Logger).Warn("Lifecycle loader EnsureReady failed (startup YAML parse or warmup)").WithError(lifecycleReadyErr).Log()
	}
	if idPatternsErr != nil {
		logging.Fluent(checkCtx.Logger).Debug("ID patterns load failed").WithError(idPatternsErr).Log()
	}
	return storageProvider, nil
}

func stageSystemCheckWarmCAS(stageCtx *pipeline.Context, p any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyWarmCasStageStarted] = true
	plLoad := p.(*systemCheckPipelinePayload)

	emitCheckLoadingProgress(plLoad.checkCtx, "Loading object ID cache...")
	setupAsyncValidationFunction(plLoad.checkCtx.AsyncValidator, plLoad.cmd, plLoad.ctx, plLoad.checkCtx.ProjectRoot, plLoad.checkCtx.Metrics, plLoad.checkCtx.OperationID, plLoad.checkCtx, plLoad.cancelCtx)
	return plLoad, nil
}

func stageSystemCheckDiscoveryEnqueue(stageCtx *pipeline.Context, p any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyDiscoveryEnqueueStageStarted] = true
	plLoad := p.(*systemCheckPipelinePayload)

	emitCheckLoadingProgress(plLoad.checkCtx, "Cache ready, starting validator...")
	if err := startAsyncValidator(plLoad.checkCtx); err != nil {
		return nil, err
	}

	plLoad.addCleanup(func() {
		if plLoad.checkCtx.ValidatorStarted {
			if stopErr := plLoad.checkCtx.AsyncValidator.Stop(); stopErr != nil {
				logging.Fluent(plLoad.checkCtx.Logger).Warn("Failed to stop async validator during cleanup").WithError(stopErr).Log()
			}
		}
		shutdownStorageProvider(plLoad.checkCtx.StorageProvider)
	})

	if err := determineCheckTarget(plLoad.checkCtx, plLoad.args); err != nil {
		return nil, err
	}

	outputQueue, outputWriter, outputCancel := createOutputQueueAndWriter(plLoad.checkCtx)
	plLoad.outputQueue = outputQueue
	plLoad.outputWriter = outputWriter
	plLoad.addCleanup(outputCancel)

	if err := registerOutputHandlers(plLoad.checkCtx, outputWriter); err != nil {
		return nil, err
	}

	outputPath := cli.GetOutputPath(plLoad.cmd)
	if outputPath == emptyValue {
		stdoutHandler := validation.NewWriterOutputHandler(cli.CommandOutputWriter(plLoad.cmd, nil), false)
		outputWriter.RegisterHandler(outputChannelStdout, stdoutHandler)
	}

	outputWriter.Start()
	plLoad.addCleanup(func() {
		logging.LogSwallowedError(outputWriter.Stop())
	})

	setupResultCallback(plLoad.checkCtx.AsyncValidator, plLoad.cmd, plLoad.ctx, outputQueue)
	emitCheckLoadingProgress(plLoad.checkCtx, "Discovery starting...")

	if err := discoverAndEnqueueObjects(plLoad.checkCtx); err != nil {
		return nil, err
	}

	return plLoad, nil
}

func stageSystemCheckValidation(stageCtx *pipeline.Context, p any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyValidationStageStarted] = true
	plLoad := p.(*systemCheckPipelinePayload)

	err := showValidationProgressWithMetrics(
		plLoad.cmd, plLoad.ctx, plLoad.checkCtx.AsyncValidator, plLoad.checkCtx.TotalTasks,
		plLoad.checkCtx.Metrics, plLoad.checkCtx.EnqueuedObjectIDs, plLoad.checkCtx.EnqueuedObjectInfo,
		plLoad.checkCtx.CachedCheckResults, plLoad.outputQueue, plLoad.outputWriter, plLoad.checkCtx.OperationID,
	)

	if err != nil {
		stageCtx.Outcome[pipeline.OutcomeKeyValidationError] = err.Error()
	} else {
		stageCtx.Outcome[pipeline.OutcomeKeyValidationSuccess] = true
	}
	return plLoad, err
}

func stageSystemCheckCAPProbe(_ *pipeline.Context, payload any) (any, error) {
	plLoad := payload.(*systemCheckPipelinePayload)
	if plLoad.cmd != nil {
		allowDegraded := flagutil.Bool(plLoad.cmd, "allow-degraded")
		ignoreSchedulerDown := flagutil.Bool(plLoad.cmd, "ignore-scheduler-down")
		if allowDegraded || ignoreSchedulerDown || zqkenv.AllowDegraded().Get() == "true" {
			return payload, nil
		}
		if flagutil.Int(plLoad.cmd, "tier") > 0 {
			return payload, nil
		}
	}
	if plLoad.checkCtx != nil && plLoad.checkCtx.ProjectRoot != emptyValue {
		journalPath := filepath.Join(plLoad.checkCtx.ProjectRoot, paths.ProjectDataDir, paths.LogsDir, "scheduler", objects.JobIDCapOrchestrator, objects.JobIDCapOrchestrator+".events.jsonl")
		stat, err := fileutil.Stat(journalPath)
		if err == nil {
			if time.Since(stat.ModTime()) > 4*time.Hour {
				return nil, errfmt.Errorf("CAP journal is stale: no updates in over 4 hours (last modified %s)", zqktime.FormatRFC3339UTC(stat.ModTime()))
			}
		} else if !fileutil.IsNotExist(err) {
			return nil, errfmt.Errorf("failed to check CAP journal freshness: %w", err)
		}
	}
	return payload, nil
}

func stageSystemCheckFinalize(stageCtx *pipeline.Context, payload any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyFinalizeDone] = true
	plLoad := payload.(*systemCheckPipelinePayload)
	if plLoad.cmd != nil {
		fmt.Fprintln(plLoad.cmd.ErrOrStderr(), "Finalizing caches and storage queues...")
	}
	return payload, nil
}

// RunSystemCheckViaPipeline wraps the system check async orchestration in the standardized pipeline lifecycle.
func RunSystemCheckViaPipeline(
	cmd *cobra.Command,
	ctx *cli.Context,
	args []string,
	operationID string,
	cancelCtx stdcontext.Context,
) error {
	_, err := runSystemCheckPipelineWithOutcome(cmd, ctx, args, operationID, cancelCtx)
	return err
}
