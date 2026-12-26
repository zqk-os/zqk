package system

import (
	"github.com/zqk-os/zqk/pkg/datacell"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	stdcontext "context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

var cacheInvalidationHandler cli.CacheInvalidationHandler

func init() {
	// Register the cache invalidation handler with the processor
	// This allows the processor to perform cache invalidation operations
	// without creating circular dependencies
	cacheInvalidationHandler = BulkInvalidateObjectIDCache
	cli.RegisterCacheInvalidationHandler(cacheInvalidationHandler)

	// Register the cache freshness handler
	RegisterCacheFreshnessHandler(PerformCacheFreshnessCheck)
	cli.RegisterCacheFreshnessHandler(PerformCacheFreshnessCheck)

	// Register default cache item strategies (loads from environment if configured)
	RegisterDefaultDiagnosticStrategies()

	registerCacheInvalidationListener()
	registerStorageQueueCallbacksAndShutdown()
	registerCacheFreshnessListener()
	registerBlockingCheckListener()
}

func registerCacheInvalidationListener() {
	pkgctx.RegisterListener(
		pkgctx.StatePending,
		func(_ stdcontext.Context, contextObj any) (any, error) {
			cacheCtx, ok := contextObj.(*pkgctx.CacheInvalidationContext)
			if !ok {
				return nil, nil
			}
			if len(cacheCtx.IDs) == 0 {
				return 0, nil
			}
			if cacheInvalidationHandler == nil {
				return nil, errfmt.Errorf("cache invalidation handler not registered")
			}
			count := cacheInvalidationHandler(cacheCtx.IDs, cacheCtx.ProjectRoot)
			InvalidateValidationStateCacheForObjects(cacheCtx.ProjectRoot, cacheCtx.IDs)
			return count, nil
		},
		pkgctx.ListenerConfig{
			Name:     "cache_invalidation",
			Async:    true,
			Priority: 0,
			Required: true,
		},
	)
}

func registerStorageQueueCallbacksAndShutdown() {
	caspkg.GetGlobalListingIndexWriteQueue().RegisterBatchEventListener(caspkg.ListingIndexBatchEventFunc(emitListingIndexBatchEventViaCoordinator))
	caspkg.SetListingIndexStateChangeEventCallback(emitListingIndexStateChangeEventViaCoordinator)
	storage.SetIOQueueStateChangeEventCallback(emitIOQueueStateChangeEventViaCoordinator)
	caspkg.SetOrphanCleanupEventCallback(emitOrphanCleanupEventViaCoordinator)
	storage.SetHashRegistryEventCallback(emitHashRegistryEventViaCoordinator)
	storage.SetAuditBufferFlushEventCallback(emitAuditBufferFlushEventViaCoordinator)
	storage.SetChangeJournalEventCallback(emitChangeJournalEventViaCoordinator)

	shutdownCoordinator := storage.GetGlobalShutdownCoordinator()
	shutdownCoordinator.RegisterQueue(caspkg.GetGlobalOrphanCleanupQueue())
	shutdownCoordinator.RegisterQueue(caspkg.GetGlobalListingIndexWriteQueue())
	shutdownCoordinator.RegisterQueue(storage.GetGlobalIOQueueManager(pkgctx.NewSystemContext()))
	shutdownCoordinator.RegisterQueue(storage.GetGlobalHashRegistryManager())
}

func registerCacheFreshnessListener() {
	pkgctx.RegisterListener(
		pkgctx.StatePending,
		func(_ stdcontext.Context, contextObj any) (any, error) {
			freshnessCtx, ok := contextObj.(*pkgctx.CacheFreshnessContext)
			if !ok {
				return nil, nil
			}
			if freshnessCtx.ProjectRoot == emptyValue {
				return 0, nil
			}
			if cacheFreshnessHandler == nil {
				return nil, errfmt.Errorf("cache freshness handler not registered")
			}
			count := cacheFreshnessHandler(
				freshnessCtx.ProjectRoot,
				freshnessCtx.Reason,
				freshnessCtx.TriggerOperation,
				freshnessCtx.AffectedKinds,
			)
			return map[string]any{"cleaned_count": count}, nil
		},
		pkgctx.ListenerConfig{
			Name:     "cache_freshness",
			Async:    true,
			Priority: 50,
			Required: false,
		},
	)
}

func registerBlockingCheckListener() {
	pkgctx.RegisterListener(
		pkgctx.StatePending,
		func(_ stdcontext.Context, contextObj any) (any, error) {
			blockingCtx, ok := contextObj.(*pkgctx.BlockingCheckContext)
			if !ok {
				return nil, nil
			}
			if blockingCtx.Bypass {
				return &pkgctx.BlockingCheckResult{
					HasBlockingIssues: false,
					Issues:            []pkgctx.BlockingIssue{},
				}, nil
			}
			return performBlockingCheck(blockingCtx), nil
		},
		pkgctx.ListenerConfig{
			Name:     "blocking_check",
			Async:    false,
			Priority: 0,
			Required: true,
		},
	)
}

// performBlockingCheck performs a quick check for Tier 1 (blocking) issues
// This is a lightweight check that only looks for critical problems that should block write operations
func performBlockingCheck(blockingCtx *pkgctx.BlockingCheckContext) *pkgctx.BlockingCheckResult {
	result := &pkgctx.BlockingCheckResult{
		HasBlockingIssues: false,
		Issues:            []pkgctx.BlockingIssue{},
	}

	// Quick check: use system check infrastructure to find Tier 1 issues
	// We'll use a simplified check that only looks for critical problems
	projectRoot := blockingCtx.ProjectRoot
	if projectRoot == emptyValue {
		// Can't check without project root - allow operation (best effort)
		return result
	}

	// Create a minimal context for checking
	checkCtx := cli.ContextForProjectAndProfile(projectRoot, "system")

	// Use a dummy command for check operations
	dummyCmd := &cobra.Command{}

	// Get all objects and check for Tier 1 issues
	// This is a simplified version that only checks critical problems
	processDir, resolveErr := resolveProcessDirWithResolver(checkCtx.PathResolver())
	if resolveErr != nil {
		processDir = datacell.ProcessPrimaryDir(projectRoot)
	}
	kinds := discoverObjectKinds(processDir)
	res := initCheckSharedResources()
	if !TryLoadObjectIDCacheOnly(projectRoot) {
		TriggerBackgroundObjectIDCacheBuild(projectRoot)
	}

	// Build list of kinds to check (exclude automated kinds)
	var toCheck []string
	for _, kind := range kinds {
		if kind == objects.KindAuditEvent || kind == objects.KindChangeJournalEntry {
			continue
		}
		toCheck = append(toCheck, kind)
	}
	if len(toCheck) == 0 {
		return result
	}

	// Check kinds in parallel using budgeted pool when available, else bounded semaphore + goroutinelabels
	type kindBlockingResult struct {
		hasBlocking bool
		issues      []pkgctx.BlockingIssue
	}
	kindResults := make(chan kindBlockingResult, len(toCheck))
	maxConcurrency := min(8, len(toCheck))
	queueSize := min(len(toCheck), 256)
	var wg sync.WaitGroup
	poolCtx := stdcontext.Background() // Background: request-or-shutdown derived
	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "blocking_check_kind", "blocking check per kind", maxConcurrency, queueSize)
	pool.Start(poolCtx)
	defer pool.Stop()
	for _, kind := range toCheck {
		k := kind
		wg.Add(1)
		if submitErr := pool.Submit(poolCtx, func(_ stdcontext.Context) error {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					kindResults <- kindBlockingResult{hasBlocking: false, issues: nil}
				}
			}()
			checkResults, _, err := CheckKindObjectsWithCache(checkCtx, pkgctx.NewSystemContext(), dummyCmd, k, nil, res.SpecLoader, res.LifecycleLoader, res.Validator, res.HashRegistryCache, res.ObjectIDCache)
			hasBlocking, issues := collectBlockingTierIssues(checkResults, err)
			kindResults <- kindBlockingResult{hasBlocking: hasBlocking, issues: issues}
			return nil
		}); submitErr != nil {
			logging.LogSwallowedError(submitErr)
			wg.Done()
			kindResults <- kindBlockingResult{hasBlocking: false, issues: nil}
		}
	}
	waitGroupWithTimeout(&wg, 60*time.Second, "blocking_check_kind_wait")

	for i := 0; i < len(toCheck); i++ {
		r := <-kindResults
		if r.hasBlocking {
			result.HasBlockingIssues = true
		}
		result.Issues = append(result.Issues, r.issues...)
	}
	return result
}

func collectBlockingTierIssues(checkResults []CheckResult, checkErr error) (bool, []pkgctx.BlockingIssue) {
	if checkErr != nil {
		return false, nil
	}
	var issues []pkgctx.BlockingIssue
	hasBlocking := false
	for _, cr := range checkResults {
		for _, issue := range cr.Issues {
			if issue.Tier == 1 {
				hasBlocking = true
				issues = append(issues, pkgctx.BlockingIssue{
					ObjectID:   cr.ObjectID,
					ObjectKind: cr.ObjectKind,
					Message:    issue.Message,
					Category:   issue.Category,
				})
			}
		}
	}
	return hasBlocking, issues
}

// runCheck implements the check command.
// Default: run validation in a background goroutine and wait for completion; the CLI stays
// responsive and receives progress notifications (discovery + validation heartbeat every 5s).
// Use --background to return immediately with an operation ID; completion is reported via coordinator.
func runCheck(cmd *cobra.Command, args []string) error {
	cli.TouchMeaningfulActivity() // idle watchdog: check command entered (avoids cancel during PreRun/setup when parent is not zqk)
	incremental := flagutil.Bool(cmd, "incremental")
	staged := flagutil.Bool(cmd, "staged")
	if incremental || staged {
		return runCheckIncremental(cmd, args)
	}
	if err := refuseFastWithMutatingFlags(cmd); err != nil {
		return err
	}
	unlockAutoFix, err := acquireExclusiveAutoFixCheckLock(cmd)
	if err != nil {
		skipIfLocked := flagutil.Bool(cmd, "skip-if-locked")
		isSchedulerJob := zqkenv.JobID().Get() != emptyValue
		if errors.Is(err, ErrAutoFixLockBusy) && (skipIfLocked || isSchedulerJob) {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			logging.Fluent(logger).Info("Another auto-fix process is actively running; skipping this execution cycle").
				String("job_id", zqkenv.JobID().Get()).
				Log()
			cmd.Println("Auto-fix lock held by another process; skipping execution cycle.")
			return nil
		}
		return err
	}
	if unlockAutoFix != nil {
		defer unlockAutoFix()
	}
	if canSkipAutofixRun(cmd, args) {
		cmd.Println("Zero auto-fixable issues detected in clean kernel; skipping redundant validation scan.")
		return nil
	}
	runInBackground := flagutil.Bool(cmd, "background")

	// Eradicate "jerky" backpressure when run interactively by the user.
	// Users want the check to finish fast, not throttle to 1 worker and poll.
	// We only set this if the user hasn't explicitly configured it, and only for foreground non-scheduler runs.
	if !runInBackground && !shouldUseAsyncFollowForBackground() {
		if zqkenv.HostloadDisable().Get() == "" {
			logging.LogSwallowedError(zqkenv.HostloadDisable().Set("1"))
		}
	}
	if runInBackground {
		// When invoked from the scheduler's `run_wrapper` job executor, the caller process
		// exits as soon as `--background` returns. The non-blocking implementation starts
		// work in-process and relies on goroutines surviving, which they won't. That leads
		// to "work returns immediately" behavior and can trigger repeated validations.
		//
		// Detect scheduler wrapper execution via ZQK_JOB_ID (set by run_wrapper) and switch
		// to the async "follow" path so the check actually runs to completion inside the
		// scheduler job budget (instead of returning immediately and doing nothing).
		if shouldUseAsyncFollowForBackground() {
			timeout := CalculateCheckProgressiveTimeout(cmd, args)
			return runCheckAsyncWithFollow(cmd, args, timeout)
		}
		return runCheckAsyncNonBlocking(cmd, args)
	}

	if flagutil.Bool(cmd, "cache-only") {
		// Prefer pre-set context (e.g. from tests or callers) so deprecated --sync is not required
		var ctx *cli.Context
		if cliCtx := cli.GetContext(cmd); cliCtx != nil && cliCtx.Context != nil {
			ctx = cliCtx
		}
		if ctx == nil {
			initCtx := &pkgctx.CliInitializationContext{
				ProjectRoot: ProjectRootOrResolve(""),
			}
			var err error
			ctx, err = cli.GetContextFromCommand(cmd, initCtx)
			if err != nil {
				return err
			}
		}

		projectRoot := ProjectRootOrResolve(ctx.ProjectRoot)

		// Create validator (loads cache on Start)
		validator := GetAsyncValidator(cmd.Context(), projectRoot, 0)
		if err := validator.Start(); err != nil {
			return err
		}
		defer stopAsyncValidatorBestEffort(validator)

		// Trigger background scan if needed (best effort)
		// For now, we just show cached results. In the future, we could trigger a background job here.
		// logger := getLoggerForSystemCheck(cmd, ctx.Profile)
		// logger.Info("Showing cached results only. Run without --cache-only to re-validate.")

		return runCheckFromCache(cmd, ctx, validator)
	}

	// Default: wait for async check; progress is shown via TerminalProgressSubscriber (heartbeat every 5s)
	timeout := CalculateCheckProgressiveTimeout(cmd, args)
	return runCheckAsyncWithFollow(cmd, args, timeout)
}

func shouldUseAsyncFollowForBackground() bool {
	// `run_wrapper` sets ZQK_JOB_ID for child processes so we can tag logs and identify
	// scheduler execution context. In this context, `--background` must *not* return
	// immediately without doing work, otherwise the spawned goroutines get killed with
	// the parent process and the system check never actually runs.
	return zqkenv.JobID().Get() != emptyValue
}

// CheckKindObjectsWithCache checks objects with cached loaders/validators for performance
// Returns deferred checks that should be performed after all fixes are complete
// CheckKindObjectsWithCache checks objects with cached loaders/validators for performance
// Returns deferred checks that should be performed after all fixes are complete
func CheckKindObjectsWithCache(ctx *cli.Context, stdCtx stdcontext.Context, cmd *cobra.Command, kind string, ids []string, specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader, validator validation.Validator, hashRegistryCache *HashRegistryCacheType, objectIDCache *ObjectIDCache) ([]CheckResult, []deferredHashCheck, error) {
	checkCtx, err := initializeCheckKindContext(ctx, stdCtx, cmd, kind, ids, specLoader, lifecycleLoader, validator, hashRegistryCache, objectIDCache)
	if err != nil {
		return nil, nil, err
	}

	files, err := scanKindFiles(checkCtx)
	if err != nil {
		return nil, nil, err
	}

	var results []CheckResult
	var allDeferredChecks []deferredHashCheck
	var mu sync.Mutex

	maxConcurrency := 16
	if len(files) < maxConcurrency {
		maxConcurrency = len(files)
	}
	if maxConcurrency == 0 {
		return results, allDeferredChecks, nil
	}

	queueSize := len(files)
	if queueSize > 1024 {
		queueSize = 1024
	}

	var wg sync.WaitGroup
	poolCtx := stdcontext.Background() // Background: request-or-shutdown derived
	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "check_files", "check files parallel", maxConcurrency, queueSize)
	pool.Start(poolCtx)
	defer pool.Stop()
	for _, file := range files {
		if !shouldProcessFileForCheck(file, checkCtx.IDs, checkCtx.Logger) {
			continue
		}

		f := file
		wg.Add(1)
		if submitErr := pool.Submit(poolCtx, func(_ stdcontext.Context) error {
			defer wg.Done()

			result, deferredChecksPtr, err := processFileForCheck(checkCtx, f)

			mu.Lock()
			defer mu.Unlock()

			if err != nil {
				results = append(results, result)
				return nil
			}

			if deferredChecksPtr != nil {
				allDeferredChecks = append(allDeferredChecks, *deferredChecksPtr...)
			}
			results = append(results, result)
			return nil
		}); submitErr != nil {
			logging.LogSwallowedError(submitErr)
			wg.Done()
		}
	}
	waitGroupWithTimeout(&wg, 60*time.Second, "check_kind_files_wait")

	return results, allDeferredChecks, nil
}

// checkKindObjects checks objects of a specific kind (used by tests and check_baseline flow).
// It builds loaders/cache and delegates to CheckKindObjectsWithCache.
func checkKindObjects(ctx *cli.Context, cmd *cobra.Command, kind string, ids []string) ([]CheckResult, error) {
	// Spec/lifecycle loaders resolve under .zqk/specs — never pass project
	res := initCheckSharedResources()

	projectRoot := ProjectRootOrResolve(ctx.ProjectRoot)
	refreshCache := flagutil.Bool(cmd, "refresh-cache")
	if refreshCache {
		loadCtx := pkgctx.NewSystemContext()
		if cmd != nil && cmd.Context() != nil {
			loadCtx = cmd.Context()
		}
		if err := EnsureObjectIDCacheReady(loadCtx, projectRoot, true, nil, nil); err != nil {
			logger := logging.GetLoggerFromProfile(ctx.Profile)
			logging.Fluent(logger).Warn("Failed to build object ID cache for kind check; reference validation may be incomplete").
				WithError(err).
				Log()
		}
	} else {
		if !TryLoadObjectIDCacheOnly(projectRoot) {
			TriggerBackgroundObjectIDCacheBuild(projectRoot)
		}
	}

	results, _, err := CheckKindObjectsWithCache(ctx, pkgctx.NewSystemContext(), cmd, kind, ids, res.SpecLoader, res.LifecycleLoader, res.Validator, res.HashRegistryCache, res.ObjectIDCache)
	return results, err
}

// checkObjectWithCache performs all checks on a single object using cached loaders/validators
//
//nolint:unused // Replaced by checkObjectWithCacheAndContent - reserved for legacy compatibility
func checkObjectWithCache(ctx *cli.Context, cmd *cobra.Command, obj *parser.ParsedObject, filePath, kind string, specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader, validator validation.Validator, registry storage.HashRegistryProvider, objectIDCache *ObjectIDCache, hashRegistryCache *HashRegistryCacheType) CheckResult {
	// Read file content for hash calculation
	content, err := fileutil.ReadFile(filePath)
	if err != nil {
		return CheckResult{
			ObjectID:   obj.ID,
			ObjectKind: kind,
			FilePath:   filePath,
			Issues: []Issue{
				{
					Tier:     1,
					Category: "integrity",
					Message:  fmt.Sprintf("Failed to read file: %v", err),
				},
			},
		}
	}
	// Use unified function to get the correct registry for this file
	// This ensures consistency with validation path and handles bucketed objects correctly
	projectRoot := ProjectRootOrResolve(ctx.ProjectRoot)
	fileRegistry := getHashRegistryForFile(cmd.Context(), filePath, kind, projectRoot, hashRegistryCache)
	// Prefer the passed registry if it's the same instance (for non-bucketed objects)
	if registry != nil && registry == fileRegistry {
		// Same instance - use passed one
	} else if registry != nil {
		// Different instance - for non-bucketed, prefer passed registry
		fileDir := filepath.Dir(filePath)
		kindDir := getKindDirectory(projectRoot, kind)
		if fileDir == kindDir {
			// Non-bucketed - prefer passed registry
			fileRegistry = registry
		}
		// For bucketed objects, always use unified function result
	}
	return checkObjectWithCacheAndContent(ctx, pkgctx.NewSystemContext(), cmd, obj, filePath, kind, content, specLoader, lifecycleLoader, validator, fileRegistry, objectIDCache, hashRegistryCache, nil, nil)
}

// checkObjectWithCacheAndContent performs all checks on a single object using cached loaders/validators and pre-read file content.
// deferredChecks is a slice that will accumulate hash integrity checks to be performed after all fixes are complete.
// storageProvider is optional; when set (e.g. async system check) ref validation reuses it instead of creating one per object.
func checkObjectWithCacheAndContent(ctx *cli.Context, stdCtx stdcontext.Context, cmd *cobra.Command, obj *parser.ParsedObject, filePath, kind string, content []byte, specLoader *objects.SpecLoader, lifecycleLoader *objects.LifecycleLoader, validator validation.Validator, registry storage.HashRegistryProvider, objectIDCache *ObjectIDCache, hashRegistryCache *HashRegistryCacheType, deferredChecks *[]deferredHashCheck, storageProvider storage.ObjectStorageProvider) CheckResult {
	checkCtx := initializeCheckObjectContext(ctx, stdCtx, cmd, obj, filePath, kind, content, specLoader, lifecycleLoader, validator, registry, objectIDCache, hashRegistryCache, deferredChecks, storageProvider)

	checkCtx.Kind = normalizeKindForCheck(checkCtx)

	if checkCtx.IsDebugObject {
		logInitialDebugState(checkCtx)
	}

	latestContent, err := readLatestContent(checkCtx)
	if err == nil && len(latestContent) > 0 {
		if checkCtx.IsDebugObject {
			logging.Fluent(checkCtx.Logger).Info("Re-read file from disk").
				Int("latest_content_len", len(latestContent)).
				String("file_path", checkCtx.FilePath).
				Log()
		}
	}

	objMap := parseObjectContent(checkCtx, latestContent)

	if checkCtx.IsDebugObject {
		logFinalDebugState(checkCtx, objMap)
	}

	return performAllChecks(checkCtx, objMap)
}

// waitGroupWithTimeout waits for wg with a hard deadline so bare wg.Wait cannot hang forever
// (goroutine architecture policy — ).
func waitGroupWithTimeout(wg *sync.WaitGroup, timeout time.Duration, label string) {
	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine(label, "waiting for wait group").
		WithCleanup(func() { close(waitDone) }).
		StartSimple(func() { wg.Wait() })
	waitTimer := time.NewTimer(timeout)
	defer waitTimer.Stop()
	select {
	case <-waitDone:
	case <-waitTimer.C:
	}
}

// Note: Extracted functions are now in separate files:
// - Helper functions: check_impl_helpers.go
// - Output functions: check_impl_output.go
// - Audit buffer: check_impl_audit_buffer.go
// - Validation checks: check_impl_validators.go
// - Integrity checks: check_impl_integrity.go
// - Hash operations: check_impl_hash.go
// - Auto-fix operations: check_impl_autofix.go
