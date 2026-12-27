package system

import (
	stdcontext "context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/paths"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/systemcheck/asynccheck"
)

const (
	progressStageLoading = "loading"
	outputChannelStdout  = "stdout"
	outputChannelFile    = "file"
	metadataKeyAutoFixed = "auto_fixed"
	msgSetupLoaderPanic  = "Setup loader panic (continuing)"
	msgLoadersReady      = "Loaders ready."
)

// getGoroutineID returns a unique ID for the current goroutine (re-exported from validation package)
func getGoroutineID() int64 {
	return validation.GetGoroutineID()
}

// incrementActiveGoroutines increments the active goroutine counter (re-exported from validation package)
func incrementActiveGoroutines() int64 {
	return validation.IncrementActiveGoroutines()
}

// decrementActiveGoroutines decrements the active goroutine counter (re-exported from validation package)
func decrementActiveGoroutines() int64 {
	return validation.DecrementActiveGoroutines()
}

// getActiveGoroutines returns the current count of active goroutines (re-exported from validation package)
func getActiveGoroutines() int64 {
	return validation.GetActiveGoroutines()
}

// getLoggerForSystemCheck creates a logger for system check operations
// CRITICAL: When --verbose is set, we want more detailed output but NOT debug-level logging
// Debug-level logging creates excessive audit events. This function ensures verbose means
// "more detailed output" (InfoLevel) not "debug-level logging" (DebugLevel).
// When cmd is nil (e.g. background single-object validation), returns profile-based logger.
func getLoggerForSystemCheck(cmd *cobra.Command, profile string) logging.Logger {
	if cmd == nil {
		return logging.GetLoggerFromProfile(profile)
	}
	verbose, err := cmd.Flags().GetBool("verbose")
	if err == nil && verbose {
		// When verbose is set, use InfoLevel instead of DebugLevel to prevent excessive audit events
		// Create a logging context with InfoLevel override
		loggingCtx := pkgctx.NewLoggingContext(pkgctx.ProfileSystem)
		loggingCtx = loggingCtx.WithLevel(int(logging.InfoLevel))
		// Use command context for formatter context propagation
		return logging.GetLoggerFromLoggingContext(cmd.Context(), loggingCtx)
	}
	// Normal operation: use profile-based logger (may be DebugLevel, but that's OK for non-verbose)
	return logging.GetLoggerFromProfile(profile)
}

// runCheckAsyncWithContext runs async validation with context
func runCheckAsyncWithContext(cmd *cobra.Command, ctx *cli.Context, args []string) error {
	return runCheckAsyncWithContextAndOperationID(cmd, ctx, args, "", nil)
}

// runCheckAsyncWithContextAndOperationID runs async validation with context and operation ID.
// cancelCtx is optional: when non-nil (e.g. from runCheckAsyncWithFollow with signal.NotifyContext),
// it is passed to cache build/warm so SIGINT cancels the check gracefully and defers (e.g. CPU profile flush) run.
//
//nolint:gocyclo // Orchestrates async check pipeline; complexity from phases and branching

// idle watchdog: async check entered (avoids cancel during init when parent is not zqk)

// Set operation ID for unified coordination across discovery + validation

// Fallback: generate one if not provided

// Emit early progress so user sees activity immediately after "System check starting..." (avoids perceived hang).
// idle watchdog: check logic started (avoids cancel during init when parent is not zqk)

// Proactive Stale CAS cleanup when --auto-fix: resolve Tier 3 "Stale CAS version" before validation.
// Run with a deadline so we never hang indefinitely (cleanup can block on I/O or locks for large repos).

// idle watchdog: about to load kinds / run cleanup (avoids cancel during discovery)

// idle watchdog: proactive cleanup starting (avoids cancel when parent is not zqk)

// idle watchdog: progress so runner doesn't cancel during cleanup

// idle watchdog: progress so runner doesn't cancel during cleanup

// idle watchdog: still waiting for cleanup so runner doesn't cancel

// Use the component loader pattern (pkg/loader.Runner) for all load-once components so we get
// deterministic behavior, configurable timeouts, and consistent telemetry. Run all four in parallel.
// One storage for the whole run: discovery and ref validation reuse it (warm still creates its own inside cache build).

// Channel-based "all loaders done" so no goroutine ever blocks indefinitely (no Wait() with no timeout).

// buffer 4 so each loader can send without blocking

// Panic handlers ensure we still signal loaderDone so the watchdog doesn't wait forever for a missing signal.

// Single goroutine (established pattern): collect 4 loader signals or hit deadline, then close setupDone. No raw go func().

// one more loader finished

// deadline reached; exit loop; WithCleanup will close setupDone

// Emit progress before cache build (per pipeline: phase 1 = cache load/build).

// Emit progress so CLI shows we're past cache warm (avoids perceived hang before discovery)

// Setup output queue and writer BEFORE discovery starts (needed for concurrent validation)

// Emit progress so user sees we're past warmup and starting discovery.

// Start discovery and enqueue concurrently (validation starts immediately as files are discovered)

// runCheckAsyncWithContextAndOperationID runs async validation with context and operation ID.
// It is now pipeline-wrapped for standardized stage boundaries/observability.
func runCheckAsyncWithContextAndOperationID(cmd *cobra.Command, ctx *cli.Context, args []string, operationID string, cancelCtx stdcontext.Context) error {
	return RunSystemCheckViaPipeline(cmd, ctx, args, operationID, cancelCtx)
}

// setupAsyncValidationFunction sets up the validation function for async validator
// This function creates a closure that has access to all the dependencies needed
// for real validation (specLoader, lifecycleLoader, validator, caches, etc.)
// If checkCtx is non-nil and has StorageProvider set, it is reused for ref validation (same instance as discovery).
func setupAsyncValidationFunction(asyncValidator *validation.AsyncValidator, cmd *cobra.Command, ctx *cli.Context, projectRoot string, metrics *validation.ValidationMetrics, operationID string, checkCtx *AsyncCheckContext, cancelCtx stdcontext.Context) {
	asyncCtx := initializeAsyncValidationContext(cmd, ctx, projectRoot, metrics)
	fastMode, checkRefs := getAsyncValidationFlags(cmd, ctx)
	var storageForWarm storage.ObjectStorageProvider
	if checkCtx != nil {
		storageForWarm = checkCtx.StorageProvider
	}
	asyncCtx.ObjectIDCache = buildObjectIDCacheIfNeeded(cmd, ctx, projectRoot, checkRefs, fastMode, operationID, storageForWarm, cancelCtx)
	when.When(func() bool { return checkCtx != nil && checkCtx.StorageProvider != nil }).Then(func() {
		asyncCtx.StorageProvider = checkCtx.StorageProvider
	}).OrElse(func() {
		asyncCtx.StorageProvider = getStorageProviderForCache(projectRoot)
	}).Run()
	validationFunc := createAsyncValidationFunc(asyncCtx)
	asyncValidator.SetValidationFunc(validationFunc)
}

// setupResultCallback sets up the callback to write results directly from validation goroutines
func setupResultCallback(asyncValidator *validation.AsyncValidator, cmd *cobra.Command, ctx *cli.Context, outputQueue *validation.OutputQueue) {
	// Get format handler
	format := cli.GetFormat(cmd)
	handler := cli.GetFormatHandler(format)
	outputPath := cli.GetOutputPath(cmd)

	// Determine output channel (stdout or file)
	outputChannel := outputChannelStdout
	if outputPath != emptyValue {
		outputChannel = outputChannelFile
	}

	// Create callback that writes result directly
	// CRITICAL: Run in goroutine to prevent blocking validation goroutines
	// handler.Stream() may do expensive work (JSON marshaling, etc.) that could block
	callback := func(state *validation.ValidationState, err error) {
		if err != nil {
			// Create a fallback state representing the error
			state = &validation.ValidationState{
				LastValidated: time.Now(),
				Issues: []validation.ValidationIssue{
					{
						Tier:     1,
						Category: "integrity",
						Message:  fmt.Sprintf("Validation processing failed: %v", err),
					},
				},
			}
		}

		// Run output writing in separate goroutine to prevent blocking validation
		outputBud := goroutinelabels.DefaultBudget()
		outputBuilder := goroutinelabels.NewGoroutine("async_check_output", fmt.Sprintf("writing check result for %s", state.ObjectID))
		if outputBud != nil {
			outputBuilder = outputBuilder.WithBudget(outputBud)
		}
		outputBuilder.StartSimple(func() {
			// Convert ValidationState to CheckResult
			result := convertValidationStateToCheckResult(state)

			// If streaming format, write directly using handler
			if handler != nil && handler.IsStreaming() {
				// Create a writer that enqueues to output queue
				logger := getLoggerForSystemCheck(cmd, ctx.Profile)
				queueWriter := &queueWriter{
					queue:     outputQueue,
					channelID: outputChannel,
					flushHint: false,
					logger:    logger,
				}

				// Stream result using handler (non-blocking write to queue)
				// Use command context for proper cancellation propagation
				if streamErr := handler.Stream(cmd.Context(), result, queueWriter); streamErr != nil {
					// Log error but don't block
					logger := getLoggerForSystemCheck(cmd, ctx.Profile)
					logging.Fluent(logger).Debug("Failed to stream result").WithError(streamErr).Log()
				}
			}
			// Non-streaming format - collect results (handled by showValidationProgressWithMetrics)
			// For now, just skip writing here
		})
	}

	asyncValidator.SetResultCallback(callback)
}

// queueWriter is an io.Writer that enqueues data to an OutputQueue
// It's non-blocking - if queue is full, it drops the data and returns success
// This prevents validation goroutines from hanging on output
type queueWriter struct {
	queue     *validation.OutputQueue
	channelID string
	flushHint bool
	logger    logging.Logger
}

func (qw *queueWriter) Write(p []byte) (n int, err error) {
	// Make a copy of the data to avoid issues with slice reuse
	data := make([]byte, len(p))
	copy(data, p)

	packet := validation.OutputPacket{
		ChannelID: qw.channelID,
		Data:      data,
		FlushHint: qw.flushHint,
	}

	// Enqueue (non-blocking, returns error if queue full)
	// If queue is full, we drop the data to prevent blocking validation goroutines
	if enqueueErr := qw.queue.Enqueue(packet); enqueueErr != nil {
		if qw.logger != nil {
			logging.Fluent(qw.logger).Warn("Output queue full, dropping data").
				String("channel", qw.channelID).
				Int("data_size", len(p)).
				WithError(enqueueErr).
				Log()
		}
		// Return success anyway to prevent blocking - data is dropped
		return len(p), nil
	}

	return len(p), nil
}

// convertCheckResultToValidationState converts a CheckResult to ValidationState
func convertCheckResultToValidationState(result *CheckResult) *validation.ValidationState {
	issues := make([]validation.ValidationIssue, 0, len(result.Issues))
	for _, issue := range result.Issues {
		if isTransientCacheCoherenceIssue(issue.Category) {
			continue
		}
		issues = append(issues, validation.ValidationIssue{
			Tier:        issue.Tier,
			Category:    issue.Category,
			Message:     issue.Message,
			AutoFixable: issue.AutoFixable,
			DetectedAt:  time.Now(),
		})
	}

	// Store AutoFixed results and Status in Metadata so they're preserved
	metadata := make(map[string]string)
	if len(result.AutoFixed) > 0 {
		// Store as comma-separated list in metadata
		metadata[metadataKeyAutoFixed] = strings.Join(result.AutoFixed, ",")
	}
	if result.Status != "" {
		metadata[objects.FieldKeyStatus] = result.Status
	}

	return &validation.ValidationState{
		ObjectID:      result.ObjectID,
		ObjectKind:    result.ObjectKind,
		FilePath:      result.FilePath,
		LastValidated: time.Now(),
		Issues:        issues,
		Metadata:      metadata,
	}
}

// convertValidationStateToCheckResult converts a ValidationState to CheckResult
func convertValidationStateToCheckResult(state *validation.ValidationState) CheckResult {
	issues := make([]Issue, 0, len(state.Issues))
	for _, issue := range state.Issues {
		issues = append(issues, Issue{
			Tier:        issue.Tier,
			Category:    issue.Category,
			Message:     issue.Message,
			AutoFixable: issue.AutoFixable,
		})
	}

	// Restore AutoFixed and Status from Metadata if present
	var autoFixed []string
	status := ""
	if state.Metadata != nil {
		if autoFixedStr, ok := state.Metadata[metadataKeyAutoFixed]; ok && autoFixedStr != emptyValue {
			autoFixed = strings.Split(autoFixedStr, ",")
		}
		if s, ok := state.Metadata[objects.FieldKeyStatus]; ok {
			status = s
		}
	}

	return CheckResult{
		ObjectID:   state.ObjectID,
		ObjectKind: state.ObjectKind,
		FilePath:   state.FilePath,
		Status:     status,
		Issues:     issues,
		AutoFixed:  autoFixed,
	}
}

// runCheckFromCache runs check using only cached validation state
func runCheckFromCache(cmd *cobra.Command, ctx *cli.Context, validator *validation.AsyncValidator) error {
	// Get all cached validation states
	total, stale, withIssues, queueSize := validator.GetValidationStats()

	logger := getLoggerForSystemCheck(cmd, ctx.Profile)
	logging.Fluent(logger).Info("Validation Cache Statistics").
		Int("total_cached", total).
		Int("stale_entries", stale).
		Int("objects_with_issues", withIssues).
		Int("queued_tasks", queueSize).
		Log()

	// Convert cached states to CheckResult format and output
	allStates := validator.GetAllCachedStates()

	cachedStateMap := make(map[string]bool, len(allStates))
	results := make([]CheckResult, 0, len(allStates))
	for _, state := range allStates {
		cachedStateMap[state.ObjectID] = true
		results = append(results, convertValidationStateToCheckResult(state))
	}

	// Calculate and report outstanding validations by comparing with ObjectIDCache
	projectRoot := ProjectRootOrResolve(ctx.ProjectRoot)
	objectIDCache := GetGlobalObjectIDCache()
	if _, err := objectIDCache.LoadCache(projectRoot); err == nil {
		allKnownObjects := objectIDCache.GetAll()
		outstandingCount := 0

		for _, entry := range allKnownObjects {
			if !cachedStateMap[entry.ID] {
				outstandingCount++
				results = append(results, CheckResult{
					ObjectID:   entry.ID,
					ObjectKind: entry.Kind,
					FilePath:   entry.FilePath,
					Status:     objects.ObjectStatusPending,
					Issues: []Issue{
						{
							Tier:        3, // Informational
							Category:    "outstanding_validation",
							Message:     "Validation pending (outstanding). Trigger async validation or wait for completion.",
							AutoFixable: false,
						},
					},
				})
			}
		}

		if outstandingCount > 0 {
			logging.Fluent(logger).Info(fmt.Sprintf("Found %d outstanding validations", outstandingCount)).
				Int("outstanding_count", outstandingCount).
				Log()
		}
	}

	// Output results using the same format as sync check
	// Note: We don't have an audit buffer in cache-only mode, so pass nil
	rawResults := results
	results = filterResultsByTierIfNeeded(cmd, results)
	return outputResultsWithUnfiltered(cmd, ctx, results, rawResults, nil, nil, nil)
}

// showValidationProgress displays validation progress and collects results
//
//nolint:unused // Replaced by showValidationProgressWithMetrics - reserved for legacy compatibility
func showValidationProgress(cmd *cobra.Command, ctx *cli.Context, validator *validation.AsyncValidator, totalTasks int) error {
	metrics := validation.NewValidationMetrics()
	metrics.SetTotalObjects(totalTasks)
	// Create empty map for backward compatibility (this function is deprecated)
	enqueuedObjectIDs := make(map[string]bool)
	// Create a minimal output queue for backward compatibility
	outputQueue := validation.NewOutputQueue(10000)
	return showValidationProgressWithMetrics(cmd, ctx, validator, totalTasks, metrics, enqueuedObjectIDs, nil, nil, outputQueue, nil, "")
}

// forceExitIfValidationStuck os.Exits only for a stuck queue. A finished
// SystemCheckError must return so Cobra can map Layer 0 / Tier 1 / warnings
// to exit 2 / 1 / 3 instead of logging "Validation stuck" and flattening to 1.
func forceExitIfValidationStuck(vpc *ValidationProgressContext, validator *validation.AsyncValidator, err error) error {
	if err == nil {
		return nil
	}
	if isCompletedSystemCheckError(err) {
		return err
	}
	logging.Fluent(vpc.Logger).Error("Validation stuck - forcing immediate process exit", err).
		Log()
	goroutinelabels.NewGoroutine("system", "force validator stop on stuck").StartSimple(func() {
		logging.LogSwallowedError(validator.Stop())
	})
	//nolint:gocritic // Intentional: stuck detector must not wait on deferred cleanup
	os.Exit(1)
	return err
}

// showValidationProgressWithMetrics displays validation progress with metrics tracking
func showValidationProgressWithMetrics(cmd *cobra.Command, ctx *cli.Context, validator *validation.AsyncValidator, totalTasks int, metrics *validation.ValidationMetrics, enqueuedObjectIDs map[string]bool, enqueuedObjectInfo map[string]struct{ Kind, FilePath string }, cachedCheckResults map[string]CheckResult, outputQueue *validation.OutputQueue, outputWriter *validation.OutputWriter, operationID string) error {
	vpc, err := initializeValidationProgressContext(cmd, ctx, validator, totalTasks, metrics, enqueuedObjectIDs, enqueuedObjectInfo, cachedCheckResults, outputQueue, outputWriter, operationID)
	if err != nil {
		return err
	}

	if !vpc.SuppressProgress {
		// Clarify that we're validating objects from .zqk/process/ (object ID cache), not all system objects
		// Object ID cache excludes .zqk/ objects (audit_event, metrics, etc.) for performance
		logging.LogSwallowedError(outputQueue.EnqueueStderr(fmt.Sprintf("Validating %d objects (from %s/ via object ID cache)...\n", totalTasks, paths.ProcessDir), true))
	}

	// Use command context for timeout to enable proper cancellation
	ctxTimeout, cancel := stdcontext.WithTimeout(cmd.Context(), vpc.Timeout)
	defer cancel()

	startProgressDrainGoroutine(vpc, ctxTimeout)

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctxTimeout.Done():
			return handleValidationTimeout(vpc, ctxTimeout)
		case <-vpc.DrainDone:
			return handleValidationCompletion(vpc)
		case <-vpc.QueueEmpty:
			// Queue just became empty - run completion check immediately instead of waiting for next ticker
			completed, err := handleTickerUpdate(vpc, ticker, ctxTimeout)
			if err != nil {
				return forceExitIfValidationStuck(vpc, validator, err)
			}
			if completed {
				// collectAndOutputFinalResults already ran inside handleTickerUpdate; do not call handleValidationCompletion again
				return err
			}
		case <-ticker.C:
			completed, err := handleTickerUpdate(vpc, ticker, ctxTimeout)
			if err != nil {
				return forceExitIfValidationStuck(vpc, validator, err)
			}
			if completed {
				// collectAndOutputFinalResults already ran inside handleTickerUpdate; do not call handleValidationCompletion again
				return err
			}
		}
	}
}

// discoverObjectsParallel discovers objects in parallel across all kinds
// Returns a channel that streams discovered files as they're found (for concurrent validation)
// and a function to collect final results after discovery completes
func discoverObjectsParallel(ctx stdcontext.Context, projectRoot string, operationID string, kinds []string, targetIDs []string, logger logging.Logger, storageProvider storage.ObjectStorageProvider, profile string) (<-chan []scannedFile, func() []scannedFile) {
	startTime := time.Now()
	filesChan := make(chan []scannedFile, len(kinds))
	sem := make(chan struct{}, calculateMaxConcurrentWorkers(len(kinds)))

	var wg sync.WaitGroup
	var totalFound int64

	streamChan, wrappedFilesChan := wave7StartDiscoveryCounterStream(ctx, filesChan, len(kinds), &totalFound)

	discoveryComplete := make(chan struct{})
	var discoveryCompleteOnce sync.Once
	progressDone := wave7StartDiscoveryProgressTicker(ctx, projectRoot, operationID, profile, startTime, storageProvider, logger, &totalFound, discoveryComplete, &discoveryCompleteOnce)

	wave7LaunchDiscoveryKindWorkers(ctx, projectRoot, operationID, profile, kinds, targetIDs, logger, storageProvider, sem, filesChan, &wg)
	wave7AwaitDiscoveryCompletion(ctx, &wg, discoveryComplete, &totalFound, logger)

	close(filesChan)
	allFiles := wave7CollectDiscoveryFiles(ctx, wrappedFilesChan, &totalFound, logger)

	discoveryCompleteOnce.Do(func() {
		close(discoveryComplete)
	})
	select {
	case <-progressDone:
	default:
	}

	emitDiscoveryCompletionEventViaCoordinator(
		ctx, projectRoot, storageProvider,
		kinds, "",
		len(allFiles), time.Since(startTime), profile)

	return streamChan, func() []scannedFile { return allFiles }
}

func wave7StartDiscoveryCounterStream(ctx stdcontext.Context, filesChan <-chan []scannedFile, kindCount int, totalFound *int64) (chan []scannedFile, chan []scannedFile) {
	streamChan := make(chan []scannedFile, 100)
	wrappedFilesChan := make(chan []scannedFile, kindCount)
	counterBuilder := goroutinelabels.NewGoroutine("discovery_counter_updater", "updating discovery file counter").
		WithContext(ctx).
		AsControlPlane()
	counterBuilder.StartSimple(func() {
		defer close(wrappedFilesChan)
		defer close(streamChan)
		for files := range filesChan {
			atomic.AddInt64(totalFound, int64(len(files)))
			select {
			case streamChan <- files:
			case <-ctx.Done():
				return
			}
			select {
			case wrappedFilesChan <- files:
			case <-ctx.Done():
				return
			}
		}
	})
	return streamChan, wrappedFilesChan
}

func wave7StartDiscoveryProgressTicker(
	ctx stdcontext.Context,
	projectRoot, operationID, profile string,
	startTime time.Time,
	storageProvider storage.ObjectStorageProvider,
	logger logging.Logger,
	totalFound *int64,
	discoveryComplete chan struct{},
	discoveryCompleteOnce *sync.Once,
) <-chan struct{} {
	progressDone := make(chan struct{})
	tickerBuilder := goroutinelabels.NewGoroutine("discovery_progress_ticker", "emitting periodic discovery progress").
		WithContext(ctx).
		WithCleanup(func() { close(progressDone) })
	if tickerBud := goroutinelabels.DefaultBudget(); tickerBud != nil {
		tickerBuilder = tickerBuilder.WithBudget(tickerBud)
	}
	tickerBuilder.StartSimple(func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		var lastCount int64
		lastCountChangeTime := startTime
		lastProgressEmitTime := startTime
		for {
			select {
			case <-ctx.Done():
				return
			case <-discoveryComplete:
				return
			case <-t.C:
				currentCount := atomic.LoadInt64(totalFound)
				now := time.Now()
				if currentCount != lastCount {
					lastCount = currentCount
					lastCountChangeTime = now
				}
				if lastCount > 0 && now.Sub(lastCountChangeTime) >= 3*time.Second {
					logging.Fluent(logger).Debug("Discovery count stable - signaling early completion").
						Int("stable_count", int(lastCount)).
						String("stable_duration", now.Sub(lastCountChangeTime).String()).
						Log()
					discoveryCompleteOnce.Do(func() { close(discoveryComplete) })
					return
				}
				if now.Sub(lastProgressEmitTime) >= 2*time.Second {
					lastProgressEmitTime = now
					emitDiscoveryProgressEventViaCoordinator(
						ctx, projectRoot, storageProvider, operationID, "", int(currentCount), time.Since(startTime), profile,
					)
				}
			}
		}
	})
	return progressDone
}

func wave7LaunchDiscoveryKindWorkers(
	ctx stdcontext.Context,
	projectRoot, operationID, profile string,
	kinds, targetIDs []string,
	logger logging.Logger,
	storageProvider storage.ObjectStorageProvider,
	sem chan struct{},
	filesChan chan<- []scannedFile,
	wg *sync.WaitGroup,
) {
	for _, kind := range kinds {
		k := kind
		var semAcquired int32
		discoverBuilder := goroutinelabels.NewGoroutine(fmt.Sprintf("discover_kind_%s", k), fmt.Sprintf("discovering objects of kind %s", k)).
			WithWaitGroup(wg).
			WithContext(ctx).
			WithPreCleanup(func() { releaseDiscoverySemaphoreIfAcquired(&semAcquired, sem) }).
			WithErrorHandler(func(err error) {
				if err != nil && err != stdcontext.Canceled {
					logging.Fluent(logger).Debug("Error during discovery for kind").Kind(k).WithError(err).Log()
				}
			})
		if discoverBud := goroutinelabels.DefaultBudget(); discoverBud != nil {
			discoverBuilder = discoverBuilder.WithBudget(discoverBud)
		}
		discoverBuilder.StartSimple(func() {
			wave7RunDiscoveryKindWorker(ctx, projectRoot, operationID, profile, k, targetIDs, logger, storageProvider, sem, &semAcquired, filesChan)
		})
	}
}

func wave7RunDiscoveryKindWorker(
	ctx stdcontext.Context,
	projectRoot, operationID, profile, kind string,
	targetIDs []string,
	logger logging.Logger,
	storageProvider storage.ObjectStorageProvider,
	sem chan struct{},
	semAcquired *int32,
	filesChan chan<- []scannedFile,
) {
	kindStart := time.Now()
	kindCtx, kindCancel := stdcontext.WithTimeout(ctx, 30*time.Second)
	defer kindCancel()

	semTimer := time.NewTimer(1 * time.Second)
	select {
	case sem <- struct{}{}:
		wave7StopTimer(semTimer)
		atomic.StoreInt32(semAcquired, 1)
	case <-kindCtx.Done():
		wave7StopTimer(semTimer)
		logging.Fluent(logger).Debug("Kind discovery cancelled before semaphore acquisition").
			Kind(kind).WithError(kindCtx.Err()).Log()
		return
	case <-semTimer.C:
		logging.Fluent(logger).Warn("Kind discovery skipped - semaphore unavailable (other kinds may be stuck)").
			Kind(kind).Log()
		return
	}

	err := processKindForDiscovery(projectRoot, kind, targetIDs, logger, filesChan, sem, kindCtx, storageProvider, profile)
	kindDuration := time.Since(kindStart)
	if err != nil && err != stdcontext.Canceled && err != stdcontext.DeadlineExceeded {
		logging.Fluent(logger).Debug("Error during kind discovery").
			Kind(kind).WithError(err).ElapsedString(kindDuration.String()).Log()
	}
	if kindDuration > 20*time.Second {
		when.When(func() bool { return err == stdcontext.DeadlineExceeded }).Then(func() {
			logging.Fluent(logger).Warn("Kind discovery timed out").Kind(kind).ElapsedString(kindDuration.String()).Log()
		}).OrElse(func() {
			logging.Fluent(logger).Info("Kind discovery took longer than expected").Kind(kind).ElapsedString(kindDuration.String()).Log()
		}).Run()
	}
	emitDiscoveryProgressEventViaCoordinator(ctx, projectRoot, storageProvider, operationID, kind, -1, kindDuration, profile)
}

func wave7StopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func wave7AwaitDiscoveryCompletion(ctx stdcontext.Context, wg *sync.WaitGroup, discoveryComplete <-chan struct{}, totalFound *int64, logger logging.Logger) {
	timeout := 45 * time.Second
	waitDone := make(chan struct{})
	waitBuilder := goroutinelabels.NewGoroutine("discover_wait_group", "waiting for discovery wait group").
		WithContext(ctx).
		AsControlPlane().
		WithCleanup(func() { close(waitDone) })
	waitBuilder.StartSimple(func() { wg.Wait() })

	discTimer := time.NewTimer(timeout)
	select {
	case <-waitDone:
		discTimer.Stop()
		logging.Fluent(logger).Debug("Discovery completed - all goroutines finished").
			Int("total_found", int(atomic.LoadInt64(totalFound))).Log()
	case <-discoveryComplete:
		discTimer.Stop()
		logging.Fluent(logger).Debug("Discovery count stabilized - proceeding with results found so far").
			Int("total_found", int(atomic.LoadInt64(totalFound))).
			DiagNote("Some kinds may still be running in background - proceeding with files found so far").Log()
	case <-discTimer.C:
		logging.Fluent(logger).Warn("Discovery timeout - proceeding with partial results immediately").
			Timeout(timeout.String()).
			Int("total_found_so_far", int(atomic.LoadInt64(totalFound))).
			DiagNote("Some kinds may still be running in background - proceeding with files found so far").Log()
	case <-ctx.Done():
		discTimer.Stop()
		logging.Fluent(logger).Debug("Discovery cancelled while waiting").WithError(ctx.Err()).Log()
	}
}

func wave7CollectDiscoveryFiles(ctx stdcontext.Context, wrappedFilesChan <-chan []scannedFile, totalFound *int64, logger logging.Logger) []scannedFile {
	collectionTimeout := 10 * time.Second
	collectionDone := make(chan []scannedFile, 1)
	collectBuilder := goroutinelabels.NewGoroutine("discovery_collect_results", "collecting discovery results").
		WithContext(ctx).
		AsControlPlane()
	collectBuilder.StartSimple(func() {
		collectionDone <- collectDiscoveryResults(wrappedFilesChan)
	})

	collectTimer := time.NewTimer(collectionTimeout)
	select {
	case allFiles := <-collectionDone:
		collectTimer.Stop()
		logging.Fluent(logger).Debug("Discovery result collection completed").
			Int("files_collected", len(allFiles)).
			Int("total_found_counter", int(atomic.LoadInt64(totalFound))).Log()
		return allFiles
	case <-collectTimer.C:
		logging.Fluent(logger).Warn("Discovery result collection timeout - wrapper goroutine may be stuck").
			Timeout(collectionTimeout.String()).
			Int("total_found_counter", int(atomic.LoadInt64(totalFound))).
			DiagNote("Proceeding with empty file list - files were already counted during discovery").Log()
		select {
		case <-wrappedFilesChan:
		default:
		}
		return []scannedFile{}
	}
}

func releaseDiscoverySemaphoreIfAcquired(semAcquired *int32, sem chan struct{}) {
	// Release only when this goroutine successfully acquired a semaphore slot.
	// Avoid blocking cleanup on timeout/cancel paths that never acquired.
	if atomic.LoadInt32(semAcquired) == 1 {
		<-sem
	}
}

// discoverFromCache streams the evaluation set from the object ID cache (no storage list or directory scan).
// Use when cache is populated for this project so discovery is O(cache) in-memory instead of O(kinds × list/scan).
// Kinds are processed in parallel so the enqueue consumer gets batches sooner and validation can start earlier.
// Returns same shape as discoverObjectsParallel: stream of []scannedFile and collectFinalResults.
func discoverFromCache(ctx stdcontext.Context, projectRoot, operationID string, kinds, targetIDs []string, cache *ObjectIDCache, _ logging.Logger, storageProvider storage.ObjectStorageProvider, profile string) (<-chan []scannedFile, func() []scannedFile) {
	streamChan := make(chan []scannedFile, len(kinds)+1)
	collectChan := make(chan []scannedFile, len(kinds))
	allFilesChan := make(chan []scannedFile, 1)
	startTime := time.Now()
	targetSet := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		targetSet[id] = true
	}

	kindsCh := make(chan string, len(kinds))
	for _, k := range kinds {
		kindsCh <- k
	}
	close(kindsCh)

	var totalDiscovered int64
	progressDone := make(chan struct{})
	wave7StartCacheProgressHeartbeat(ctx, projectRoot, operationID, profile, startTime, storageProvider, &totalDiscovered, progressDone)

	maxConcurrent := calculateMaxConcurrentWorkers(len(kinds))
	var workerWg sync.WaitGroup
	wave7StartCacheDiscoveryWorkers(ctx, projectRoot, maxConcurrent, kindsCh, cache, targetSet, &totalDiscovered, streamChan, collectChan, &workerWg)

	coordBuilder := goroutinelabels.NewGoroutine("discover_from_cache_coordinator", "closing discovery stream and collecting results").
		WithContext(ctx).
		AsControlPlane()
	coordBuilder.StartSimple(func() {
		workerWg.Wait()
		close(progressDone)
		close(streamChan)
		close(collectChan)
	})

	aggBuilder := goroutinelabels.NewGoroutine("discover_from_cache_collector", "aggregating discovery results").
		WithContext(ctx).
		AsControlPlane()
	aggBuilder.StartSimple(func() {
		var all []scannedFile
		for batch := range collectChan {
			all = append(all, batch...)
		}
		allFilesChan <- all
		emitDiscoveryCompletionEventViaCoordinator(ctx, projectRoot, storageProvider, kinds, "", len(all), time.Since(startTime), profile)
	})

	return streamChan, func() []scannedFile { return <-allFilesChan }
}

func wave7StartCacheProgressHeartbeat(
	ctx stdcontext.Context,
	projectRoot, operationID, profile string,
	startTime time.Time,
	storageProvider storage.ObjectStorageProvider,
	totalDiscovered *int64,
	progressDone <-chan struct{},
) {
	progressBuilder := goroutinelabels.NewGoroutine("discover_cache_progress_heartbeat", "emitting discovery progress from cache").
		AsControlPlane().
		WithContext(ctx)
	progressBuilder.StartSimple(func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		lastCount := int64(0)
		lastEmitTime := time.Now()
		for {
			select {
			case <-progressDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				currentCount := atomic.LoadInt64(totalDiscovered)
				now := time.Now()
				if currentCount != lastCount || now.Sub(lastEmitTime) >= 2*time.Second {
					lastCount = currentCount
					lastEmitTime = now
					emitDiscoveryProgressEventViaCoordinator(
						ctx, projectRoot, storageProvider, operationID, "", int(currentCount), time.Since(startTime), profile,
					)
				}
			}
		}
	})
}

func wave7StartCacheDiscoveryWorkers(
	ctx stdcontext.Context,
	projectRoot string,
	maxConcurrent int,
	kindsCh <-chan string,
	cache *ObjectIDCache,
	targetSet map[string]bool,
	totalDiscovered *int64,
	streamChan chan<- []scannedFile,
	collectChan chan<- []scannedFile,
	workerWg *sync.WaitGroup,
) {
	for i := 0; i < maxConcurrent; i++ {
		cacheBuilder := goroutinelabels.NewGoroutine(fmt.Sprintf("discover_cache_worker_%d", i), "discovery from cache worker").
			WithContext(ctx).
			WithWaitGroup(workerWg)
		if cacheBud := goroutinelabels.DefaultBudget(); cacheBud != nil {
			cacheBuilder = cacheBuilder.WithBudget(cacheBud)
		}
		cacheBuilder.StartSimple(func() {
			for kind := range kindsCh {
				if ctx != nil && ctx.Err() != nil {
					return
				}
				files := wave7CollectCachedFilesForKind(projectRoot, kind, cache.GetEntriesByKind(kind), targetSet)
				if len(files) == 0 {
					continue
				}
				atomic.AddInt64(totalDiscovered, int64(len(files)))
				select {
				case streamChan <- files:
					collectChan <- files
				case <-ctx.Done():
					return
				}
			}
		})
	}
}

func wave7CollectCachedFilesForKind(projectRoot, kind string, entries []*ObjectIDCacheEntry, targetSet map[string]bool) []scannedFile {
	if len(entries) == 0 {
		return nil
	}
	files := make([]scannedFile, 0, len(entries))
	for _, e := range entries {
		if e == nil || e.ID == emptyValue || e.Kind == emptyValue || e.FilePath == emptyValue {
			continue
		}
		if len(targetSet) > 0 && !targetSet[e.ID] {
			continue
		}
		path := e.FilePath
		if storage.IsObjectDraftPlanePath(projectRoot, path) {
			continue
		}
		if caspkg.CachePathNeedsCASResolve(path) {
			if live, ok := caspkg.ResolveLiveCASFilePath(projectRoot, kind, e.ID); ok {
				path = live
				logging.LogSwallowedError(UpdateObjectIDCache(e.ID, kind, live))
			} else {
				InvalidateObjectIDCache(e.ID)
				continue
			}
		}
		files = append(files, scannedFile{ObjectID: e.ID, Kind: kind, Path: path})
	}
	return files
}

// scanObjectFilesWithContext scans a directory for object files with context cancellation and timeout.
// When storageProvider is non-nil and *storage.FileObjectStorage, uses cached CAS to avoid loading the full index (OOM risk).
func scanObjectFilesWithContext(ctx stdcontext.Context, dir, kind string, logger logging.Logger, storageProvider storage.ObjectStorageProvider) ([]scannedFile, error) {
	return asynccheck.ScanObjectFilesWithContext(ctx, dir, kind, logger, storageProvider)
}

// scannedFile represents a scanned object file (aliased to asynccheck.ScannedFile)
type scannedFile = asynccheck.ScannedFile

// extractObjectIDFromFile extracts object ID from file path or content (delegates to asynccheck)
func extractObjectIDFromFile(filePath, kind string) string {
	return asynccheck.ExtractObjectIDFromFile(filePath, kind)
}

// extractObjectIDFromFileWithContext extracts object ID from file path or content with timeout (delegates to asynccheck)
func extractObjectIDFromFileWithContext(ctx stdcontext.Context, filePath, kind string, logger logging.Logger) string {
	return asynccheck.ExtractObjectIDFromFileWithContext(ctx, filePath, kind, logger)
}
