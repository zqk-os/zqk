package system

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck/asynccheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

const pipelineKindDiscoverAndEnqueueObjects = "system.async_check_discover_and_enqueue_objects"

// resolveProcessDirForProject builds the path alias cache for projectRoot and returns the
// absolute directory for the process tree (prefix:process). Use instead of repeating filepath.Join(projectRoot, paths.ProcessDir); see pkg/datacell.ProcessPrimaryDir for the literal layout.
func resolveProcessDirForProject(projectRoot string) (string, error) {
	return resolveProcessDirWithResolver(paths.NewPathResolver(projectRoot))
}

// resolveProcessDirWithResolver builds the path alias cache and resolves prefix:process via [paths.PathResolver].
// When you already have *cli.Context, pass ctx.PathResolver() so resolution stays tied to CLI orientation.
func resolveProcessDirWithResolver(r paths.PathResolver) (string, error) {
	if r == nil || r.ProjectRoot() == emptyValue {
		return "", errfmt.Errorf("project root is required")
	}
	storagepkg.BuildPathAliasCacheForProject(r.ProjectRoot())
	abs, err := r.ResolveStrict(paths.PathSchemePrefix + "process")
	if err != nil {
		return "", errfmt.Newf("resolve process directory").Wrap(err)
	}
	return abs, nil
}

// resolveProcessDirForAsyncCheck uses the CLI PathResolver when [AsyncCheckContext.Ctx] is set
// so injected overrides ([context.Context.WithPathResolver]) apply; otherwise falls back to project root.
func resolveProcessDirForAsyncCheck(checkCtx *AsyncCheckContext) (string, error) {
	if checkCtx != nil && checkCtx.Ctx != nil {
		return resolveProcessDirWithResolver(checkCtx.Ctx.PathResolver())
	}
	if checkCtx != nil && checkCtx.ProjectRoot != emptyValue {
		return resolveProcessDirForProject(checkCtx.ProjectRoot)
	}
	return "", errfmt.Errorf("project root is required")
}

// AsyncCheckContext groups state for async check execution
type AsyncCheckContext struct {
	Cmd               *cobra.Command
	Ctx               *cli.Context
	ProjectRoot       string
	AsyncValidator    *validation.AsyncValidator
	Metrics           *validation.ValidationMetrics
	Logger            logging.Logger
	ValidatorStarted  bool
	TargetKind        string
	TargetIDs         []string
	TotalTasks        int
	EnqueuedObjectIDs map[string]bool
	// EnqueuedObjectInfo stores kind and file path for each enqueued ID so we can report them in final results
	// when the object has no cached validation state (e.g. scheduler_health_metric is not persisted in the cache).
	EnqueuedObjectInfo map[string]struct{ Kind, FilePath string }
	// CachedCheckResults snapshots CheckResult at cache-hit time so the final summary still
	// includes Tier/Layer issues even if GetCachedState later misses (maxAge, invalidation).
	CachedCheckResults map[string]CheckResult
	OpCallback         concurrency.OperationCallback
	OperationID        string // Operation ID for coordination events (shared across discovery + validation)
	// StorageProvider is set once per run and reused for discovery and ref validation (avoids extra storage creation).
	StorageProvider storagepkg.ObjectStorageProvider
}

// initializeAsyncCheckContext sets up the async check context
func initializeAsyncCheckContext(cmd *cobra.Command, ctx *cli.Context) (*AsyncCheckContext, error) {
	projectRoot := ctx.ProjectRoot
	projectRoot = ProjectRootOrResolve(projectRoot)

	metrics := validation.NewValidationMetrics()
	logger := getLoggerForSystemCheck(cmd, ctx.Profile)

	// Invariant: project roots must not be nested
	autoFix := false
	if flag, err := cmd.Flags().GetBool("auto-fix"); err == nil {
		autoFix = flag
	}
	if projectRoot != emptyValue {
		if err := paths.ValidateProjectRootNesting(projectRoot); err != nil {
			if autoFix {
				if purged, purgeErr := paths.PurgeNestedProjectRoots(projectRoot); purgeErr == nil && len(purged) > 0 {
					logging.Fluent(logger).Info("Purged rogue nested project roots").
						Int("purged_count", len(purged)).
						Log()
				}
			} else {
				return nil, errfmt.Errorf("project root nesting violation: %w (remediate with --auto-fix or '%s')", err, paths.CLIUsage("system", "check-policy", "project-nesting"))
			}
		}
	}

	// Register cache event subscriber for debugging and monitoring
	// This subscribes to cache-related operational events via the global coordinator
	cacheSubscriber := NewCacheEventSubscriber(ctx.Profile)
	coordinator := coordination.GetCoordinator()
	coordinator.Subscribe(cacheSubscriber)

	// Start scheduler in background only when needed (auto-fix batching).
	// Starting the scheduler can block if the scheduler is misconfigured or its
	// internal channels are not initialized; avoid doing this for pure read-only
	// checks to keep `system check` responsive.
	useSchedulerBatching := true
	if flag, err := cmd.Flags().GetBool("auto-fix-scheduler"); err == nil {
		useSchedulerBatching = flag
	}
	if autoFix && useSchedulerBatching {
		// Enqueue cache_prewarm so it runs once when the scheduler starts (instead of waiting for next timer tick).
		if projectRoot != emptyValue {
			triggerQueue := schedulerpkg.NewJobTriggerQueue(projectRoot)
			if err := triggerQueue.EnqueueTriggerRequest(schedulerpkg.DefaultCachePrewarmJobID); err != nil {
				logging.Fluent(logger).Debug("Failed to enqueue cache_prewarm trigger (non-critical)").
					WithError(err).
					String("job_id", schedulerpkg.DefaultCachePrewarmJobID).
					Log()
			}
		}
		startSchedulerInBackground(projectRoot, logger, ctx.Profile)
	}

	return &AsyncCheckContext{
		Cmd:                cmd,
		Ctx:                ctx,
		ProjectRoot:        projectRoot,
		Metrics:            metrics,
		Logger:             logger,
		EnqueuedObjectIDs:  make(map[string]bool),
		EnqueuedObjectInfo: make(map[string]struct{ Kind, FilePath string }),
		CachedCheckResults: make(map[string]CheckResult),
		OpCallback:         &concurrency.NoOpOperationCallback{},
	}, nil
}

// startSchedulerInBackground starts the scheduler daemon in the background if not already running
// This ensures cache pre-warming jobs can run during system check
func startSchedulerInBackground(projectRoot string, logger logging.Logger, profile string) {
	sched := schedulerpkg.GetGlobalScheduler()
	if sched != nil && sched.IsRunning() {
		logging.Fluent(logger).Debug("Scheduler already running, skipping background start").Log()
		return
	}

	if projectRoot != emptyValue && isExternalSchedulerRunning(projectRoot, logger) {
		return
	}

	bgBud := goroutinelabels.DefaultBudget()
	bgBuilder := goroutinelabels.NewGoroutine("system_check_scheduler_background", "starting scheduler daemon in background")
	if bgBud != nil {
		bgBuilder = bgBuilder.WithBudget(bgBud)
	}
	bgBuilder.StartSimple(func() {
		runBackgroundSchedulerDaemon(projectRoot, logger)
	})
}

func isExternalSchedulerRunning(projectRoot string, logger logging.Logger) bool {
	type statusResult struct {
		running bool
		pid     int
		err     error
	}
	checkDone := make(chan statusResult, 1)

	statusBud := goroutinelabels.DefaultBudget()
	statusBuilder := goroutinelabels.NewGoroutine("scheduler_status_check", "checking if scheduler is running")
	if statusBud != nil {
		statusBuilder = statusBuilder.WithBudget(statusBud)
	}
	statusBuilder.StartSimple(func() {
		running, pid, err := schedulerpkg.IsSchedulerRunning(projectRoot)
		checkDone <- statusResult{running: running, pid: pid, err: err}
	})

	checkTimer := time.NewTimer(2 * time.Second)
	defer checkTimer.Stop()
	select {
	case result := <-checkDone:
		if result.err != nil {
			logging.Fluent(logger).Debug("Failed to check scheduler status, will attempt to start").
				WithError(result.err).
				Log()
		} else if result.running {
			logging.Fluent(logger).Debug("Scheduler daemon already running in another process, skipping background start").
				Int("pid", result.pid).
				Log()
			return true
		}
	case <-checkTimer.C:
		logging.Fluent(logger).Debug("Scheduler status check timed out, assuming not running and continuing").Log()
	}
	return false
}

func runBackgroundSchedulerDaemon(projectRoot string, logger logging.Logger) {
	systemCtx := pkgctx.NewSystemContext()
	storageCtx, cancel := context.WithTimeout(systemCtx, 30*time.Second)
	defer cancel()

	storageFactory, err := wave3StorageFactoryProvider(storageCtx, projectRoot)
	if err != nil {
		logging.Fluent(logger).Debug("Failed to create storage factory for background scheduler (non-critical)").
			WithError(err).
			Log()
		return
	}

	var storageProvider storagepkg.ObjectStorageProvider
	if storageFactory != nil {
		storageProvider = storageFactory.GetStorage()
	}

	specLoader := objects.GetGlobalSpecLoader()
	lifecycleLoader := objects.GetGlobalLifecycleLoader()
	sched := schedulerpkg.NewSchedulerWithProjectRoot(storageProvider, specLoader, lifecycleLoader, projectRoot, NewObjectIDCacheBuilderForScheduler())

	backgroundCtx := pkgctx.NewSystemContext()
	logging.Fluent(logger).Info("Starting scheduler daemon in background for cache pre-warming").
		ProjectRoot(projectRoot).
		Log()
	startErr := sched.Start(backgroundCtx)
	when.When(func() bool { return startErr == nil }).Then(func() {
		logging.Fluent(logger).Info("Scheduler daemon started successfully in background").Log()
	}).OrElse(func() {
		logging.Fluent(logger).Warn("Failed to start scheduler in background (non-critical, cache pre-warming may be slower)").
			WithError(startErr).
			ProjectRoot(projectRoot).
			Log()
		if projectRoot != emptyValue {
			if rmErr := schedulerpkg.RemovePIDFile(projectRoot); rmErr != nil {
				logging.Fluent(logger).Debug("Failed to remove scheduler PID file after failed start (non-critical)").
					WithError(rmErr).
					Log()
			}
		}
	}).Run()
}

func (acc *AsyncCheckContext) getOperationCallback() concurrency.OperationCallback {
	if acc.OpCallback != nil {
		return acc.OpCallback
	}
	return &concurrency.NoOpOperationCallback{}
}

// handleClearCache handles the --clear-cache flag and auto-clear when a
// significant CAS/cache change marker is present. Pending burst/drain refresh
// object-id-cache and invalidate pending validation IDs only — they do not
// wipe the validation cache.
func handleClearCache(checkCtx *AsyncCheckContext) error {
	clearCache, err := checkCtx.Cmd.Flags().GetBool("clear-cache")
	if err != nil {
		return errfmt.Newf("failed to get clear-cache flag").Wrap(err)
	}

	autoReason := ""
	if !clearCache {
		if reason, ok := detectAndConsumeSignificantCacheChange(checkCtx.ProjectRoot); ok {
			autoReason = reason
			if setErr := checkCtx.Cmd.Flags().Set("refresh-cache", "true"); setErr != nil {
				logging.Fluent(checkCtx.Logger).Warn("Failed to auto-enable --refresh-cache after significant change").
					WithError(setErr).
					String("reason", autoReason).
					Log()
			}
			if storagepkg.SignificantChangePreservesValidationCache(autoReason) {
				pendingIDs := objectIDsFromPendingJournal(checkCtx.ProjectRoot)
				if len(pendingIDs) > 0 {
					validation.InvalidateObjectsInGlobalValidationCache(checkCtx.ProjectRoot, pendingIDs)
				}
				logging.Fluent(checkCtx.Logger).Info("Significant process/cache change detected; refreshing object-id-cache without wiping validation cache").
					String("reason", autoReason).
					Int("pending_invalidated", len(pendingIDs)).
					Log()
				return nil
			}
			clearCache = true
			if setErr := checkCtx.Cmd.Flags().Set("clear-cache", "true"); setErr != nil {
				logging.Fluent(checkCtx.Logger).Warn("Failed to auto-enable --clear-cache after significant change").
					WithError(setErr).
					String("reason", autoReason).
					Log()
			}
			logging.Fluent(checkCtx.Logger).Info("Significant process/cache change detected; applying --clear-cache and --refresh-cache").
				String("reason", autoReason).
				Log()
		}
	}

	if !clearCache {
		if flagutil.Bool(checkCtx.Cmd, "refresh-cache") {
			asyncValidator := GetAsyncValidator(checkCtx.Cmd.Context(), checkCtx.ProjectRoot, 0)
			asyncValidator.InvalidateBlockingReferenceIssues()
		}
		return nil
	}

	asyncValidator := GetAsyncValidator(checkCtx.Cmd.Context(), checkCtx.ProjectRoot, 0)
	invalidated := asyncValidator.InvalidateIntegrityIssues()
	if err := asyncValidator.ClearCache(); err != nil {
		return errfmt.Newf("failed to clear validation cache").Wrap(err)
	}

	when.When(func() bool { return invalidated > 0 }).Then(func() {
		logging.Fluent(checkCtx.Logger).Info("Validation cache cleared, invalidated cached states with integrity issues").Invalidated(invalidated).Log()
	}).OrElse(func() {
		if autoReason != emptyValue {
			logging.Fluent(checkCtx.Logger).Info("Validation cache cleared (significant change)").
				String("reason", autoReason).
				Log()
		} else {
			logging.Fluent(checkCtx.Logger).Info("Validation cache cleared").Log()
		}
	}).Run()

	return nil
}

// detectAndConsumeSignificantCacheChange returns a reason when the next check
// must rebuild object-id-cache (and, for non-pending reasons, clear validation).
// Consumes the durable marker so a follow-up check stays incremental.
func detectAndConsumeSignificantCacheChange(projectRoot string) (string, bool) {
	if projectRoot == emptyValue {
		return emptyValue, false
	}
	if marker, ok := storagepkg.ConsumeSignificantCacheChange(projectRoot); ok {
		return marker.Reason, true
	}
	pending := storagepkg.ListObjectIDCachePending(projectRoot)
	if len(pending) >= storagepkg.SignificantCacheChangePendingThreshold {
		storagepkg.NoteSignificantCacheChangeDetail(projectRoot, storagepkg.SignificantChangeReasonPendingBurst, len(pending), 0)
		if marker, ok := storagepkg.ConsumeSignificantCacheChange(projectRoot); ok {
			return marker.Reason, true
		}
		return storagepkg.SignificantChangeReasonPendingBurst, true
	}
	return emptyValue, false
}

func objectIDsFromPendingJournal(projectRoot string) []string {
	pending := storagepkg.ListObjectIDCachePending(projectRoot)
	if len(pending) == 0 {
		return nil
	}
	ids := make([]string, 0, len(pending))
	seen := make(map[string]bool, len(pending))
	for _, e := range pending {
		if e.ID == emptyValue || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		ids = append(ids, e.ID)
	}
	// Map-backed pending journal iteration is unordered; stabilize for callers/tests.
	slices.Sort(ids)
	return ids
}

// setupCPUProfiling sets up CPU profiling if requested
func setupCPUProfiling(checkCtx *AsyncCheckContext) (func(), error) {
	// CPU profiling is handled globally in root.go via --cpu-profile flag.
	// Returning a no-op closer here prevents double-profiling errors.
	return func() {}, nil
}

// setupGoroutineProfiling sets up goroutine profiling if requested
func setupGoroutineProfiling(checkCtx *AsyncCheckContext) (func(), error) {
	goroutineProfile, err := checkCtx.Cmd.Flags().GetString("goroutine-profile")
	if err != nil {
		return nil, errfmt.Newf("failed to get goroutine-profile flag").Wrap(err)
	}

	if goroutineProfile == emptyValue {
		return func() {}, nil
	}

	// Write initial goroutine profile
	if err := writeGoroutineProfile(goroutineProfile); err != nil {
		logging.Fluent(checkCtx.Logger).Warn("Failed to write initial goroutine profile").WithError(err).Log()
	}

	// Return function to write final profile on cleanup
	return func() {
		if err := writeGoroutineProfile(goroutineProfile); err != nil {
			logging.Fluent(checkCtx.Logger).Warn("Failed to write final goroutine profile").WithError(err).Log()
		}
	}, nil
}

// setupMetricsAndCleanup sets up metrics and cleanup handlers
func setupMetricsAndCleanup(checkCtx *AsyncCheckContext) {
	checkCtx.Metrics.Finalize()
	metrics.PersistAsyncValidationMetricsToStorageAsync(
		checkCtx.StorageProvider,
		checkCtx.Metrics,
		checkCtx.OperationID,
		checkCtx.Logger,
	)
	metrics.FlushCacheValidationMetricsToStorage(checkCtx.StorageProvider, checkCtx.Logger)
	metricsFile, err := checkCtx.Cmd.Flags().GetString("metrics-file")
	if err == nil && metricsFile != emptyValue {
		opCallback := checkCtx.getOperationCallback()
		operationID := fmt.Sprintf("async_check_metrics_save_%d", time.Now().UnixNano())
		startTime := time.Now()
		opCallback.OnStart(operationID, map[string]any{
			"metrics_file": metricsFile,
		})

		saveDone := make(chan error, 1)
		metricsBud := goroutinelabels.DefaultBudget()
		metricsBuilder := goroutinelabels.NewGoroutine("async_check_metrics_saver", fmt.Sprintf("saving metrics to %s", metricsFile))
		if metricsBud != nil {
			metricsBuilder = metricsBuilder.WithBudget(metricsBud)
		}
		metricsBuilder.StartSimple(func() {
			saveDone <- checkCtx.Metrics.Save(metricsFile)
		})
		saveTimer := time.NewTimer(5 * time.Second)
		select {
		case err := <-saveDone:
			saveTimer.Stop()
			when.When(func() bool { return err == nil }).Then(func() {
				opCallback.OnComplete(operationID, map[string]any{
					"metrics_file": metricsFile,
				}, time.Since(startTime))
			}).OrElse(func() {
				opCallback.OnError(operationID, err)
				logging.Fluent(checkCtx.Logger).Warn("Failed to save metrics").WithError(err).Log()
			}).Run()
		case <-saveTimer.C:
			opCallback.OnError(operationID, errfmt.Errorf("timeout saving metrics file"))
			logging.Fluent(checkCtx.Logger).Warn("Timeout saving metrics file - metrics may not be saved").Log()
		}
	}
}

// initializeAsyncValidator initializes the async validator
func initializeAsyncValidator(checkCtx *AsyncCheckContext) error {
	workerCount, err := checkCtx.Cmd.Flags().GetInt("workers")
	if err != nil {
		workerCount = 0
	}

	checkCtx.AsyncValidator = GetAsyncValidator(checkCtx.Cmd.Context(), checkCtx.ProjectRoot, workerCount)
	actualWorkerCount := checkCtx.AsyncValidator.GetMaxWorkers() // Use max workers for metrics
	checkCtx.Metrics.SetWorkerCount(actualWorkerCount)

	// Register async validator with shutdown coordinator for graceful shutdown
	shutdownCoordinator := storagepkg.GetGlobalShutdownCoordinator()
	shutdownCoordinator.RegisterQueue(checkCtx.AsyncValidator) // AsyncValidator implements QueueShutdownHandler

	// CRITICAL: For auto-fix, invalidate only entries with integrity issues instead of clearing entire cache
	// This allows unchanged files (mtime check) to use cache, dramatically speeding up validation
	// shouldUseCachedState() already checks mtime and integrity issues, so we only need to invalidate
	// entries that have integrity issues (which may need fixing)
	if shouldAutoFix(checkCtx.Cmd) {
		clearCache := flagutil.Bool(checkCtx.Cmd, "clear-cache")
		if !clearCache {
			// Only invalidate entries with integrity issues - unchanged files will use cache via shouldUseCachedState()
			invalidated := checkCtx.AsyncValidator.InvalidateIntegrityIssues()
			if invalidated > 0 {
				logging.Fluent(checkCtx.Logger).Debug("Invalidated validation cache entries with integrity issues for auto-fix").
					Int("invalidated", invalidated).
					Log()
			} else {
				logging.Fluent(checkCtx.Logger).Debug("No integrity issues in cache to invalidate - will use cache for unchanged files").Log()
			}
		} else {
			// User explicitly requested --clear-cache, so clear everything
			clearErr := checkCtx.AsyncValidator.ClearCache()
			when.When(func() bool { return clearErr == nil }).Then(func() {
				logging.Fluent(checkCtx.Logger).Debug("Cleared validation cache (--clear-cache flag)").Log()
			}).OrElse(func() {
				logging.Fluent(checkCtx.Logger).Debug("Failed to clear validation cache (non-critical)").
					WithError(clearErr).
					Log()
			}).Run()
		}
	}

	return nil
}

// initializeLoggingAndValidators initializes logging and ID validators
func initializeLoggingAndValidators(checkCtx *AsyncCheckContext) {
	logging.Fluent(checkCtx.Logger).Debug("Initializing check command").Profile(checkCtx.Ctx.Profile).Log()

	idValidator := validation.GetIDValidator()
	if err := idValidator.LoadPatterns(); err != nil {
		logging.Fluent(checkCtx.Logger).Warn("Failed to load ID patterns").WithError(err).Log()
	}
}

// startAsyncValidator starts the async validator
func startAsyncValidator(checkCtx *AsyncCheckContext) error {
	if err := checkCtx.AsyncValidator.Start(); err != nil {
		if !errors.Is(err, validation.ErrAlreadyRunning) {
			return errfmt.Newf("failed to start async validator").Wrap(err)
		}
		checkCtx.ValidatorStarted = false
	} else {
		checkCtx.ValidatorStarted = true
	}
	return nil
}

// discoverObjectKindsWithTimeout runs discoverObjectKinds with a timeout to avoid indefinite hang
// (e.g. field registry LoadFields can block on I/O). Uses shared DiscoverObjectKindsWithContext.
// Returns nil on timeout or context cancel.
func discoverObjectKindsWithTimeout(ctx context.Context, processDir string, timeout time.Duration, logger logging.Logger) []string {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var discoverCtx context.Context
	var cancel context.CancelFunc
	if ctx != nil {
		discoverCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	} else {
		discoverCtx = context.Background() // Background: request-or-shutdown derived
	}
	kinds := DiscoverObjectKindsWithContext(discoverCtx, processDir)
	if kinds == nil && logger != nil && (ctx == nil || ctx.Err() == nil) {
		logging.Fluent(logger).Warn("Discovering object kinds timed out - using fallback").
			String("timeout", timeout.String()).
			String("process_dir", processDir).
			Log()
	}
	return kinds
}

// determineCheckTarget determines what to check based on args and --ids-from-file.
// Per docs/architecture/system-check-pipeline.md and system-check-performance-targets.md:
// when object ID cache is populated, kinds MUST come from ObjectIDCache.GetKinds() only;
// do not call discoverObjectKinds (field registry) to avoid redundant work and meet cold ≤20s target.
func determineCheckTarget(checkCtx *AsyncCheckContext, args []string) error {
	// Fast iteration: validate only IDs listed in file (skips full discovery of other objects)
	if path := flagutil.String(checkCtx.Cmd, "ids-from-file"); path != emptyValue {
		ids, err := readIDsFromFile(path)
		if err != nil {
			return err
		}
		checkCtx.TargetKind = ""
		checkCtx.TargetIDs = ids
		return nil
	}

	objectIDCache := GetGlobalObjectIDCache()
	processDir, err := resolveProcessDirForAsyncCheck(checkCtx)
	if err != nil {
		return err
	}
	var allKinds []string
	if idx := objects.TryLoadSpecIndexForProjectRoot(checkCtx.ProjectRoot); idx != nil {
		allKinds = objects.GetAllKindsFromIndex(idx)
	} else if objectIDCache.IsPopulatedForProject(checkCtx.ProjectRoot) {
		allKinds = objectIDCache.GetKinds()
	}
	if len(allKinds) == 0 {
		allKinds = discoverObjectKindsWithTimeout(checkCtx.Cmd.Context(), processDir, 30*time.Second, checkCtx.Logger)
		if allKinds == nil {
			allKinds = []string{}
		}
	}

	if len(args) == 0 || args[0] == "all" {
		checkCtx.TargetKind = ""
		checkCtx.TargetIDs = nil
		return nil
	}

	isKind := false
	for _, k := range allKinds {
		if args[0] == k {
			isKind = true
			break
		}
	}
	if !isKind && objects.GetDirectoryFromKind(args[0]) != "" {
		isKind = true
	}

	if isKind {
		checkCtx.TargetKind = args[0]
		if len(args) > 1 {
			checkCtx.TargetIDs = args[1:]
		}
	} else {
		if !strings.Contains(args[0], "-") && len(allKinds) > 0 {
			if err := ValidateTargetKindOrSuggest(args[0], allKinds); err != nil {
				return err
			}
		}
		checkCtx.TargetKind = ""
		checkCtx.TargetIDs = args
	}

	return nil
}

// discoverAndEnqueueObjects discovers objects and enqueues validation tasks.
// Implements CVS desired_end_state (2): discovery runs under pkg/pipeline with kind pipelineKindDiscoverAndEnqueueObjects
// (see docs/architecture/system-check-pipeline.md). Per-file inventory may still list pipeline_opportunity heuristically;
// the normative path here is the pipeline builder below, not ad-hoc stage wiring.
func discoverAndEnqueueObjects(checkCtx *AsyncCheckContext) error {
	type state struct {
		err error
	}

	st := &state{}

	logger := checkCtx.Logger
	if logger == nil {
		logger = getLoggerForSystemCheck(checkCtx.Cmd, checkCtx.Ctx.Profile)
	}

	runCtx := checkCtx.Cmd.Context()
	if runCtx == nil {
		runCtx = pkgctx.NewSystemContext()
	}

	pl := pipeline.NewBuilder(pipelineKindDiscoverAndEnqueueObjects, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(checkCtx.Ctx.Profile).
		AddStage(pipeline.StageIngest, func(pctx *pipeline.Context, payload any) (any, error) {
			st.err = discoverAndEnqueueObjectsImpl(checkCtx)
			return st, nil
		}).
		AddStage(pipeline.StageFinalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return st, nil
		}).
		Build()

	if _, runErr := pl.RunWithContext(runCtx, st); runErr != nil {
		return runErr
	}
	return st.err
}

func openAsyncCheckStorageProvider(checkCtx *AsyncCheckContext) (storagepkg.ObjectStorageProvider, func()) {
	if checkCtx.StorageProvider != nil {
		return checkCtx.StorageProvider, func() {}
	}
	if checkCtx.ProjectRoot == emptyValue {
		return nil, func() {}
	}
	factory, storageErr := wave3StorageFactoryProvider(pkgctx.NewSystemContext(), checkCtx.ProjectRoot)
	if storageErr != nil || factory == nil {
		return nil, func() {}
	}
	sp := factory.GetStorage()
	return sp, func() {
		if shutErr := sp.Shutdown(context.Background()); shutErr != nil && checkCtx.Logger != nil {
			logging.Fluent(checkCtx.Logger).Debug("Failed to shut down temporary async-check storage provider").
				WithError(shutErr).
				Log()
		}
	}
}

func validateObjectIDCacheFreshness(checkCtx *AsyncCheckContext, objectIDCache *ObjectIDCache, storageProvider storagepkg.ObjectStorageProvider) bool {
	if storageProvider == nil {
		return true
	}
	validateCtx := checkCtx.Cmd.Context()
	if validateCtx == nil {
		validateCtx = pkgctx.NewSystemContext()
	}
	validateCtx, cancel := context.WithTimeout(validateCtx, 5*time.Second)
	fresh := objectIDCache.ValidateCacheFreshnessAgainstStorage(validateCtx, checkCtx.ProjectRoot, storageProvider, 5)
	cancel()
	if !fresh {
		if checkCtx.Logger != nil {
			logging.Fluent(checkCtx.Logger).Info("Object ID cache count mismatch with storage; using storage discovery and triggering cache rebuild").
				Log()
		}
		objectIDCache.ClearInMemoryCache(checkCtx.ProjectRoot)
		TriggerBackgroundObjectIDCacheForceRebuild(checkCtx.ProjectRoot)
	}
	return fresh
}

func resolveDiscoveryKinds(checkCtx *AsyncCheckContext, processDir string, objectIDCache *ObjectIDCache, useCacheDiscovery bool) []string {
	var kinds []string
	switch {
	case checkCtx.TargetKind != emptyValue:
		return []string{checkCtx.TargetKind}
	case len(checkCtx.TargetIDs) > 0:
		kindSet := make(map[string]bool)
		allInferred := true
		for _, id := range checkCtx.TargetIDs {
			if k := inferKindFromID(id); k != emptyValue {
				kindSet[k] = true
			} else {
				allInferred = false
			}
		}
		if allInferred && len(kindSet) > 0 {
			kinds = make([]string, 0, len(kindSet))
			for k := range kindSet {
				kinds = append(kinds, k)
			}
			return kinds
		}
		if useCacheDiscovery {
			kinds = objectIDCache.GetKinds()
		}
	default:
		if useCacheDiscovery {
			kinds = objectIDCache.GetKinds()
		}
	}
	if len(kinds) == 0 {
		kinds = discoverObjectKindsWithTimeout(checkCtx.Cmd.Context(), processDir, 30*time.Second, checkCtx.Logger)
		if kinds == nil {
			kinds = []string{}
		}
	}
	return kinds
}

func cachedTargetEntryExistsOnDisk(checkCtx *AsyncCheckContext, entry *ObjectIDCacheEntry, procBase string, procResolveErr error) bool {
	entryPath := entry.FilePath
	var candidates []string
	if filepath.IsAbs(entryPath) {
		candidates = append(candidates, entryPath)
	} else {
		if procResolveErr != nil {
			candidates = append(candidates,
				filepath.Join(checkCtx.ProjectRoot, entryPath),
				filepath.Join(datacell.ProcessPrimaryDir(checkCtx.ProjectRoot), entryPath),
			)
		} else {
			candidates = append(candidates,
				filepath.Join(checkCtx.ProjectRoot, entryPath),
				filepath.Join(procBase, entryPath),
			)
		}
		if entry.Kind != emptyValue {
			if kindDir := objects.GetDirectoryFromKind(entry.Kind); kindDir != emptyValue {
				if procResolveErr != nil {
					candidates = append(candidates, filepath.Join(datacell.CellCASPrimaryDir(checkCtx.ProjectRoot, kindDir), entryPath))
				} else {
					candidates = append(candidates, filepath.Join(procBase, kindDir, entryPath))
				}
			}
		}
	}
	for _, p := range candidates {
		if _, err := fileutil.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func allTargetIDsPresentInCache(checkCtx *AsyncCheckContext, objectIDCache *ObjectIDCache) bool {
	checkExistence := len(checkCtx.TargetIDs) <= 25
	var procBase string
	var procResolveErr error
	if checkExistence {
		procBase, procResolveErr = resolveProcessDirForAsyncCheck(checkCtx)
	}
	for _, id := range checkCtx.TargetIDs {
		entry, ok := objectIDCache.Get(id)
		if !ok {
			return false
		}
		entry, ok = nildecode.DecodeNonNilPayload[*ObjectIDCacheEntry](entry)
		if !ok || entry.FilePath == emptyValue {
			return false
		}
		if checkExistence && !cachedTargetEntryExistsOnDisk(checkCtx, entry, procBase, procResolveErr) {
			return false
		}
	}
	return true
}

func streamAndAwaitDiscoveryEnqueue(checkCtx *AsyncCheckContext, filesStream <-chan []scannedFile) error {
	enqueueDone := make(chan struct{})
	var enqueueErr error
	enqueueBuilder := goroutinelabels.NewGoroutine("discovery_enqueue_stream", "enqueuing files as they're discovered").
		AsControlPlane().
		WithContext(checkCtx.Cmd.Context()).
		WithCleanup(func() {
			close(enqueueDone)
		})
	enqueueBuilder.StartSimple(func() {
		enqueueErr = enqueueFilesAsDiscovered(checkCtx, filesStream)
	})

	select {
	case <-enqueueDone:
	case <-checkCtx.Cmd.Context().Done():
		logging.Fluent(checkCtx.Logger).Debug("Discovery enqueue cancelled").WithError(checkCtx.Cmd.Context().Err()).Log()
	}
	return enqueueErr
}

func shouldUseCacheForAsyncDiscovery(checkCtx *AsyncCheckContext, objectIDCache *ObjectIDCache, useCacheDiscovery bool) (useCacheForDiscovery, useStorageDiscoveryForTargetIDs bool) {
	useStorageDiscoveryForTargetIDs = len(checkCtx.TargetIDs) > 0
	if useCacheDiscovery && useStorageDiscoveryForTargetIDs && objectIDCache != nil && allTargetIDsPresentInCache(checkCtx, objectIDCache) {
		useStorageDiscoveryForTargetIDs = false
		if checkCtx.Logger != nil {
			logging.Fluent(checkCtx.Logger).Info("Using object ID cache discovery for requested IDs").
				Int("target_id_count", len(checkCtx.TargetIDs)).
				Log()
		}
	}
	useCacheForDiscovery = useCacheDiscovery && !useStorageDiscoveryForTargetIDs
	if useCacheForDiscovery && checkCtx.TargetKind != emptyValue {
		if storagepkg.IsHighVolumeKindForCache(checkCtx.TargetKind) || len(objectIDCache.GetEntriesByKind(checkCtx.TargetKind)) == 0 {
			useCacheForDiscovery = false
		}
	}
	return useCacheForDiscovery, useStorageDiscoveryForTargetIDs
}

func startAsyncCheckDiscoveryStream(
	checkCtx *AsyncCheckContext,
	storageProvider storagepkg.ObjectStorageProvider,
	objectIDCache *ObjectIDCache,
	useCacheDiscovery bool,
	operationID string,
	kinds []string,
	supplementalKinds []string,
	profile string,
) (<-chan []scannedFile, func() []scannedFile) {
	useCacheForDiscovery, useStorageDiscoveryForTargetIDs := shouldUseCacheForAsyncDiscovery(checkCtx, objectIDCache, useCacheDiscovery)

	var filesStream <-chan []scannedFile
	var collectFinalResults func() []scannedFile
	if useCacheForDiscovery {
		if checkCtx.Logger != nil {
			logging.Fluent(checkCtx.Logger).Info("Using object ID cache for discovery (skipping storage list)").
				Int("kind_count", len(kinds)).
				Log()
		}
		filesStream, collectFinalResults = discoverFromCache(checkCtx.Cmd.Context(), checkCtx.ProjectRoot, operationID, kinds, checkCtx.TargetIDs, objectIDCache, checkCtx.Logger, storageProvider, profile)
	} else {
		if useStorageDiscoveryForTargetIDs && checkCtx.Logger != nil {
			logging.Fluent(checkCtx.Logger).Debug("Discovering specific IDs via storage (cache may not contain requested IDs)").
				Int("kind_count", len(kinds)).
				Int("target_id_count", len(checkCtx.TargetIDs)).
				Log()
		}
		filesStream, collectFinalResults = discoverObjectsParallel(checkCtx.Cmd.Context(), checkCtx.ProjectRoot, operationID, kinds, checkCtx.TargetIDs, checkCtx.Logger, storageProvider, profile)
	}

	supplementalFiles := discoverSupplementalSystemCheckObjects(checkCtx.Cmd.Context(), checkCtx, storageProvider, supplementalKinds)
	return appendSupplementalDiscovery(checkCtx.Cmd.Context(), filesStream, supplementalFiles), collectFinalResults
}

func discoverAndEnqueueObjectsImpl(checkCtx *AsyncCheckContext) error {
	processDir, err := resolveProcessDirForAsyncCheck(checkCtx)
	if err != nil {
		return err
	}
	objectIDCache := GetGlobalObjectIDCache()
	useCacheDiscovery := objectIDCache.IsPopulatedForProject(checkCtx.ProjectRoot)

	storageProvider, cleanupStorage := openAsyncCheckStorageProvider(checkCtx)
	defer cleanupStorage()

	if useCacheDiscovery {
		useCacheDiscovery = validateObjectIDCacheFreshness(checkCtx, objectIDCache, storageProvider)
	}

	kinds := resolveDiscoveryKinds(checkCtx, processDir, objectIDCache, useCacheDiscovery)
	supplementalKinds := supplementalSystemCheckKinds(checkCtx)
	kinds = includeSupplementalDiscoveryKinds(kinds, supplementalKinds)

	if checkCtx.Logger != nil {
		logging.Fluent(checkCtx.Logger).Info("Starting object discovery").
			Int("kind_count", len(kinds)).
			String("target_kind", checkCtx.TargetKind).
			Log()
	}

	profile := systemProfileHuman
	if checkCtx.Ctx != nil && checkCtx.Ctx.Profile != emptyValue {
		profile = checkCtx.Ctx.Profile
	}

	operationID := checkCtx.OperationID
	if operationID == emptyValue {
		operationID = fmt.Sprintf("check_%d", time.Now().UnixNano())
	}

	emitDiscoveryStartEventViaCoordinator(
		checkCtx.Cmd.Context(),
		checkCtx.ProjectRoot,
		storageProvider,
		operationID,
		kinds,
		checkCtx.TargetKind,
		processDir,
		profile,
	)

	enqueueStart := time.Now()
	filesStream, collectFinalResults := startAsyncCheckDiscoveryStream(
		checkCtx,
		storageProvider,
		objectIDCache,
		useCacheDiscovery,
		operationID,
		kinds,
		supplementalKinds,
		profile,
	)

	if enqueueErr := streamAndAwaitDiscoveryEnqueue(checkCtx, filesStream); enqueueErr != nil {
		return enqueueErr
	}

	checkCtx.Metrics.RecordEnqueue(time.Since(enqueueStart))
	checkCtx.Metrics.SetTotalObjects(checkCtx.TotalTasks)

	allFiles := collectFinalResults()
	if len(allFiles) > 0 {
		logging.Fluent(checkCtx.Logger).Debug("Discovery completed").
			Int("total_files_discovered", len(allFiles)).
			Int("total_enqueued", checkCtx.TotalTasks).
			Log()
	}

	if err := validateRequestedTargetIDsFound(checkCtx); err != nil {
		return err
	}

	return nil
}

// validateRequestedTargetIDsFound fails closed when explicit target ID(s) were
// requested via positional arguments or --ids-from-file and any ID was not found
// in CAS discovery (preventing silent "Validating 0 objects" exit 0).
func validateRequestedTargetIDsFound(checkCtx *AsyncCheckContext) error {
	if checkCtx == nil || len(checkCtx.TargetIDs) == 0 {
		return nil
	}
	if checkCtx.Cmd != nil && checkCtx.Cmd.Context() != nil && checkCtx.Cmd.Context().Err() != nil {
		return checkCtx.Cmd.Context().Err()
	}

	missing := make([]string, 0)
	seen := make(map[string]bool, len(checkCtx.TargetIDs))
	for _, rawID := range checkCtx.TargetIDs {
		id := strings.TrimSpace(rawID)
		if id == emptyValue || seen[id] {
			continue
		}
		seen[id] = true
		if !checkCtx.EnqueuedObjectIDs[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	if len(missing) == 1 {
		id := missing[0]
		if targetIDExistsInDraftPlane(checkCtx.ProjectRoot, checkCtx.TargetKind, id) {
			return errfmt.Errorf("object %q not found in CAS (present in draft plane; promote to materialize into CAS)", id)
		}
		return errfmt.Errorf("object %q not found", id)
	}

	parts := make([]string, 0, len(missing))
	for _, id := range missing {
		if targetIDExistsInDraftPlane(checkCtx.ProjectRoot, checkCtx.TargetKind, id) {
			parts = append(parts, id+" (in draft plane)")
		} else {
			parts = append(parts, id)
		}
	}
	return errfmt.Errorf("objects not found: %s", strings.Join(parts, ", "))
}

func targetIDExistsInDraftPlane(projectRoot, targetKind, id string) bool {
	if projectRoot == emptyValue || id == emptyValue {
		return false
	}
	kind := targetKind
	if kind == emptyValue {
		kind = inferKindFromID(id)
	}
	if kind != emptyValue {
		return storagepkg.ObjectDraftPlaneExists(projectRoot, kind, id)
	}
	entries, err := fileutil.ReadDir(storagepkg.ObjectDraftPlaneRoot(projectRoot))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() && storagepkg.ObjectDraftPlaneExists(projectRoot, entry.Name(), id) {
			return true
		}
	}
	return false
}

// shouldUseCachedState returns true if the cached state is valid to use as a cache hit:
// state is present, cached kind matches ID-derived kind, file unchanged since LastValidated,
// and there are no integrity issues in the cached result.
// isTransientCacheCoherenceIssue reports whether an issue describes cache state at validation
// time (object-id-cache not yet trued after a CAS mutation) rather than anything about the object.
// These must never be persisted in or trusted from the validation cache: once stored they replay
// on every later run for objects that are otherwise cache hits, so the noise survives
// --refresh-cache (which rebuilds the object-id cache, not validation state) and only
// --clear-cache clears it.
func isTransientCacheCoherenceIssue(category string) bool {
	return asynccheck.IsTransientCacheCoherenceIssue(category)
}

func shouldUseCachedState(objectID, filePath string, state *validation.ValidationState, bypassCacheWithIssues bool) bool {
	return asynccheck.ShouldUseCachedState(objectID, filePath, state, bypassCacheWithIssues)
}

// enqueueOrUseCache either records a cache hit or enqueues the file for validation.
// Updates checkCtx (TotalTasks, EnqueuedObjectIDs, Metrics), handledObjectIDs, cacheHits,
// and appends to tasksToEnqueue (flushing when batch is full). pendingByID is optional;
// when non-nil, the objectID is removed from it on enqueue.
// Returns true if a task was enqueued (caller may use for e.g. progress logging).
func enqueueOrUseCache(
	checkCtx *AsyncCheckContext,
	file scannedFile,
	pendingByID map[string]scannedFile,
	tasksToEnqueue *[]validation.ValidationTask,
	batchSize int,
	tasksActuallyEnqueued *int,
	handledObjectIDs map[string]bool,
	cacheHits *int,
) (didEnqueue bool) {
	state, inCache := checkCtx.AsyncValidator.GetCachedState(file.ObjectID)
	bypassCacheWithIssues := false
	forceMiss := false
	if checkCtx.Cmd != nil {
		autoFix := flagutil.Bool(checkCtx.Cmd, "auto-fix")
		force := flagutil.Bool(checkCtx.Cmd, "force")
		clearCache := flagutil.Bool(checkCtx.Cmd, "clear-cache")
		refreshCache := flagutil.Bool(checkCtx.Cmd, "refresh-cache")
		bypassCacheWithIssues = autoFix || force || refreshCache
		// Explicit clear must revalidate even if Clear() raced with another writer
		// that restored a poison on-disk snapshot.
		forceMiss = clearCache
	}
	if !forceMiss && inCache && shouldUseCachedState(file.ObjectID, file.Path, state, bypassCacheWithIssues) {
		checkCtx.Metrics.IncrementCacheHit()
		*cacheHits++
		handledObjectIDs[file.ObjectID] = true
		checkCtx.EnqueuedObjectIDs[file.ObjectID] = true
		checkCtx.EnqueuedObjectInfo[file.ObjectID] = struct{ Kind, FilePath string }{Kind: file.Kind, FilePath: file.Path}
		// Snapshot now: summary must not depend on GetCachedState still succeeding at completion.
		if checkCtx.CachedCheckResults != nil {
			checkCtx.CachedCheckResults[file.ObjectID] = convertValidationStateToCheckResult(state)
		}
		checkCtx.TotalTasks++
		return false
	}
	checkCtx.Metrics.IncrementCacheMiss()
	checkCtx.EnqueuedObjectIDs[file.ObjectID] = true
	checkCtx.EnqueuedObjectInfo[file.ObjectID] = struct{ Kind, FilePath string }{Kind: file.Kind, FilePath: file.Path}
	handledObjectIDs[file.ObjectID] = true
	checkCtx.TotalTasks++
	if pendingByID != nil {
		delete(pendingByID, file.ObjectID)
	}
	priority := determineValidationPriority(file.Kind, file.ObjectID, checkCtx.AsyncValidator)
	*tasksToEnqueue = append(*tasksToEnqueue, validation.ValidationTask{
		ObjectID:   file.ObjectID,
		ObjectKind: file.Kind,
		FilePath:   file.Path,
		Priority:   priority,
		Checksum:   "",
		EnqueuedAt: time.Now(),
		MaxRetries: 3,
	})
	if len(*tasksToEnqueue) >= batchSize {
		*tasksActuallyEnqueued += len(*tasksToEnqueue)
		checkCtx.AsyncValidator.EnqueueBatch(*tasksToEnqueue)
		*tasksToEnqueue = (*tasksToEnqueue)[:0]
	}
	return true
}

// enqueueFilesAsDiscovered enqueues files for validation as they're discovered.
// When the same ObjectID appears in multiple kind directories (e.g. from a stale or
// wrong CAS index), we prefer the kind that matches the ID prefix (e.g. REQ-026 → requirement)
// so validation runs against the correct spec/lifecycle and wrong-kind violations are avoided.
func enqueueFilesAsDiscovered(checkCtx *AsyncCheckContext, filesStream <-chan []scannedFile) error {
	const batchSize = 100
	tasksToEnqueue := make([]validation.ValidationTask, 0, batchSize)
	cacheHits := 0
	handledObjectIDs := make(map[string]bool)
	pendingByID := make(map[string]scannedFile)
	var tasksActuallyEnqueued int

	enqueueStart := time.Now()
	lastEnqueueProgress := time.Now()
	lastReportedTasks := 0
	profile := systemProfileHuman
	if checkCtx.Ctx != nil && checkCtx.Ctx.Profile != emptyValue {
		profile = checkCtx.Ctx.Profile
	}

	for files := range filesStream {
		for _, file := range files {
			if handledObjectIDs[file.ObjectID] {
				continue
			}
			expectedKind := inferKindFromID(file.ObjectID)
			if expectedKind != emptyValue && file.Kind != expectedKind {
				pendingByID[file.ObjectID] = file
				continue
			}
			if enqueueOrUseCache(checkCtx, file, pendingByID, &tasksToEnqueue, batchSize, &tasksActuallyEnqueued, handledObjectIDs, &cacheHits) {
				now := time.Now()
				if checkCtx.TotalTasks-lastReportedTasks >= 500 || now.Sub(lastEnqueueProgress) >= 1*time.Second {
					lastReportedTasks = checkCtx.TotalTasks
					lastEnqueueProgress = now
					emitDiscoveryProgressEventViaCoordinator(
						checkCtx.Cmd.Context(),
						checkCtx.ProjectRoot,
						checkCtx.StorageProvider,
						checkCtx.OperationID,
						"",
						checkCtx.TotalTasks,
						now.Sub(enqueueStart),
						profile,
					)
				}
				if checkCtx.TotalTasks%100 == 0 {
					logging.Fluent(checkCtx.Logger).Debug("Enqueuing objects...").
						Int("enqueued", checkCtx.TotalTasks).
						Log()
				}
			}
		}
	}

	// Enqueue deferred (wrong-directory) items only when this path matches the ID's kind.
	// Skip wrong-kind entries (e.g. an account object discovered under requirements/, BAS-* as file_lock_metric);
	// the correct path was already enqueued in the first pass, so skipping avoids duplicate
	// tasks and validation against the wrong spec (which can hang or fail).
	for objectID, file := range pendingByID {
		if handledObjectIDs[objectID] {
			continue
		}
		expectedKind := inferKindFromID(objectID)
		if expectedKind != emptyValue && file.Kind != expectedKind {
			logging.Fluent(checkCtx.Logger).Debug("Skipping wrong-kind discovery entry (correct path already enqueued)").
				String("object_id", objectID).
				String("discovered_kind", file.Kind).
				String("inferred_kind", expectedKind).
				Log()
			continue
		}
		enqueueOrUseCache(checkCtx, file, pendingByID, &tasksToEnqueue, batchSize, &tasksActuallyEnqueued, handledObjectIDs, &cacheHits)
	}
	if len(tasksToEnqueue) > 0 {
		tasksActuallyEnqueued += len(tasksToEnqueue)
		checkCtx.AsyncValidator.EnqueueBatch(tasksToEnqueue)
	}

	// Lost-ID check only. Cache hits increment TotalTasks and EnqueuedObjectIDs
	// but leave tasksActuallyEnqueued at 0 — that is expected, not a mismatch.
	enqueuedIDCount := len(checkCtx.EnqueuedObjectIDs)
	if enqueueDiscoveryLostIDs(checkCtx.TotalTasks, enqueuedIDCount) {
		logging.Fluent(checkCtx.Logger).Warn("Enqueue count mismatch - possible missing or duplicate tasks").
			TotalTasks(checkCtx.TotalTasks).
			EnqueuedObjectIDs(enqueuedIDCount).
			TasksActuallyEnqueued(tasksActuallyEnqueued).
			Log()
	}
	logging.Fluent(checkCtx.Logger).Info("Enqueued objects total").
		Total(checkCtx.TotalTasks).
		EnqueuedIDs(enqueuedIDCount).
		TasksPassedToValidator(tasksActuallyEnqueued).
		CacheHits(cacheHits).
		CacheMisses(checkCtx.TotalTasks).
		Log()

	// Metrics recorded by caller
	checkCtx.Metrics.SetTotalObjects(checkCtx.TotalTasks)

	return nil
}

// enqueueDiscoveryLostIDs is true when discovery recorded a different ID set
// than TotalTasks. Cache-only runs (tasksActuallyEnqueued=0) are not lost work.
func enqueueDiscoveryLostIDs(totalTasks, enqueuedIDCount int) bool {
	return totalTasks != enqueuedIDCount
}

// createOutputQueueAndWriter creates the output queue and writer
func createOutputQueueAndWriter(checkCtx *AsyncCheckContext) (*validation.OutputQueue, *validation.OutputWriter, context.CancelFunc) {
	outputQueue := validation.NewOutputQueue(100000)
	systemCtx := pkgctx.NewSystemContext()
	outputCtx, outputCancel := context.WithCancel(systemCtx)
	outputWriter := validation.NewOutputWriter(outputCtx, outputQueue, checkCtx.Logger)

	return outputQueue, outputWriter, outputCancel
}

// registerOutputHandlers registers output handlers
func registerOutputHandlers(checkCtx *AsyncCheckContext, outputWriter *validation.OutputWriter) error {
	outputPath := cli.GetOutputPath(checkCtx.Cmd)

	stderrHandler := validation.NewWriterOutputHandler(checkCtx.Cmd.ErrOrStderr(), false)
	outputWriter.RegisterHandler("stderr", stderrHandler)

	if outputPath != emptyValue {
		file, err := fileutil.OpenFile(outputPath, fileutil.O_WRONLY|fileutil.O_CREATE|fileutil.O_TRUNC, paths.FilePerm644)
		if err != nil {
			return errfmt.Newf("failed to open output file").Wrap(err)
		}
		defer file.Close()

		fileHandler := validation.NewWriterOutputHandler(file, false)
		outputWriter.RegisterHandler("file", fileHandler)
	}

	return nil
}
