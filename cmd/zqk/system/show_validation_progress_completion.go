package system

// : real-time progress feedback across discovery and aggregation phases

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

const (
	validationCompletionDelay           = 10 * time.Millisecond
	validationCompletionLineFmt         = "\nValidation completed: %d/%d objects (%d succeeded, %d failed)\n"
	validationPercentFmt                = "%.1f%%"
	validationFlagVerbose               = "verbose"
	validationFlagAutoFixScheduler      = "auto-fix-scheduler"
	validationAutoFixBatchThreshold     = 10
	validationWarnBatchAutoFixFailed    = "Failed to batch auto-fix issues for scheduler"
	validationInfoAutoFixSubmitted      = "Auto-fix batches submitted to scheduler"
	validationDebugQueueAllAccounted    = "Queue empty and all objects accounted for - proceeding with completion"
	validationDebugQueueTolerance       = "Queue empty with tolerance - proceeding with completion"
	validationToleranceDivisor          = 100
	validationToleranceMax              = 200
	validationQueueEmptyExtendedSeconds = 20
)

// enqueueOrPrintStderr writes a terminal line through the validation output
// queue when one is attached so Progress, metrics, and the completion line
// stay in FIFO order. Metrics used to fmt.Fprintf stderr directly, which let
// a queued Progress line drain after the summary.
func enqueueOrPrintStderr(vpc *ValidationProgressContext, msg string, flush bool) {
	if vpc == nil {
		return
	}
	if vpc.OutputQueue != nil {
		logging.LogSwallowedError(vpc.OutputQueue.EnqueueStderr(msg, flush))
		return
	}
	if vpc.Cmd != nil {
		fmt.Fprint(vpc.Cmd.ErrOrStderr(), msg)
	}
}

// emitValidationFinishTrailer prints the last Progress line, then verbose
// metrics, then "Validation completed". All three go through the same writer
// so a late Progress cannot land after the summary. SuppressProgress is set
// after the final Progress line so the 1s ticker cannot append another.
// The ticker never prints 100% (completed); this trailer owns that snapshot.
// If a prior path already printed this exact 100% line, skip a duplicate.
func emitValidationFinishTrailer(vpc *ValidationProgressContext, actualValidatedCount, failed int) {
	if vpc == nil || vpc.SuppressProgress {
		return
	}

	alreadyPrintedFinal := vpc.LastPrintedCompleted >= actualValidatedCount &&
		vpc.LastPrintedQueueSize == 0 &&
		validationProgressIsFinalSnapshot(true, actualValidatedCount, vpc.TotalTasks)
	if !alreadyPrintedFinal {
		writeValidationProgressLine(vpc, actualValidatedCount, 0, true, actualValidatedCount, true)
	}
	vpc.SuppressProgress = true

	if vpc.Metrics != nil {
		vpc.Metrics.Finalize()
	}

	if vpc.Cmd != nil {
		verbose, err := vpc.Cmd.Flags().GetBool(validationFlagVerbose)
		if err == nil && verbose {
			metricsText := ""
			if vpc.Metrics != nil {
				metricsText = vpc.Metrics.String()
			}
			enqueueOrPrintStderr(vpc, "\n"+metricsText+"\n", true)
			logSpecLoaderMetrics(vpc.Logger)
		}
	}

	msg := fmt.Sprintf(validationCompletionLineFmt,
		actualValidatedCount, vpc.TotalTasks, actualValidatedCount-failed, failed)
	enqueueOrPrintStderr(vpc, msg, true)
	enqueueOrPrintStderr(vpc, "Aggregating validation layers and checking CAS membrane...\n", true)

	if vpc.ProjectRoot != emptyValue && vpc.StorageProvider != nil {
		profile := systemProfileHuman
		if vpc.Ctx != nil && vpc.Ctx.Profile != emptyValue {
			profile = vpc.Ctx.Profile
		}
		emitCheckAggregationEvent(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			vpc.OperationID,
			profile,
		)
	}
}

func wave5DrainAndEmitValidationTrailer(vpc *ValidationProgressContext, actualValidatedCount, failed int) {
	if vpc.OutputQueue != nil {
		for vpc.OutputQueue.Size() > 0 {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
	}
	emitValidationFinishTrailer(vpc, actualValidatedCount, failed)
	if vpc.OutputWriter != nil {
		// Synchronously drain and stop the background writer before outputResults
		// writes directly to cmd.ErrOrStderr() / cmd.OutOrStdout().
		logging.LogSwallowedError(vpc.OutputWriter.Stop())
	}
}

func wave5ResolveValidationProjectRoot(vpc *ValidationProgressContext) string {
	projectRoot := vpc.ProjectRoot
	if projectRoot == emptyValue && vpc.Ctx != nil {
		projectRoot = vpc.Ctx.ProjectRoot
	}
	return ProjectRootOrResolve(projectRoot)
}

func wave5MaybeSubmitAutoFixBatch(vpc *ValidationProgressContext, projectRoot string, results []CheckResult) {
	useSchedulerBatching := true
	if flag, err := vpc.Cmd.Flags().GetBool(validationFlagAutoFixScheduler); err == nil {
		useSchedulerBatching = flag
	}
	if !useSchedulerBatching {
		return
	}

	autoFixableCount := 0
	for _, result := range results {
		for _, issue := range result.Issues {
			if IsIssueFixableForBatch(issue) {
				autoFixableCount++
			}
		}
	}
	if autoFixableCount < validationAutoFixBatchThreshold {
		return
	}
	if err := handleAutoFixBatching(vpc.Ctx, vpc.Cmd, projectRoot, results); err != nil {
		logging.Fluent(vpc.Logger).Warn(validationWarnBatchAutoFixFailed).WithError(err).Log()
		return
	}
	logging.Fluent(vpc.Logger).Info(validationInfoAutoFixSubmitted).
		AutoFixableCount(autoFixableCount).
		Log()
}

func wave5FinalizeAndOutputValidationResults(vpc *ValidationProgressContext, results []CheckResult, runIssues *ValidationRunIssues) error {
	var staleCASPtr *StaleCASCleanupResult
	if shouldAutoFix(vpc.Cmd) {
		projectRoot := wave5ResolveValidationProjectRoot(vpc)
		staleCASResult := RunStaleCASCleanupForResults(projectRoot, results, vpc.Logger)
		staleCASPtr = &staleCASResult

		if _, hygieneErr := resourcehygiene.ExecuteHygiene(projectRoot, resourcehygiene.DefaultHygieneOptions()); hygieneErr != nil {
			logging.Fluent(vpc.Logger).Debug("Resource hygiene during validation completion failed").WithError(hygieneErr).Log()
		}
		wave5MaybeSubmitAutoFixBatch(vpc, projectRoot, filterResultsByTierIfNeeded(vpc.Cmd, results))
	}
	rawResults := results
	results = filterResultsByTierIfNeeded(vpc.Cmd, results)
	return outputResultsWithUnfiltered(vpc.Cmd, vpc.Ctx, results, rawResults, nil, staleCASPtr, runIssues)
}

// handleValidationCompletion handles successful validation completion
func handleValidationCompletion(vpc *ValidationProgressContext) error {
	// Deterministic delay (not completion-wait): allow in-flight cache writers to settle.
	time.Sleep(validationCompletionDelay)

	vpc.Metrics.RecordValidation(time.Since(vpc.ValidationStart))
	collectionStart := time.Now()

	finalFailedObjectIDs := vpc.copyFailedObjectIDs()
	results := collectResultsForCompletion(vpc, finalFailedObjectIDs)

	actualValidatedCount := len(results)
	vpc.Mu.RLock()
	finalFailed := vpc.Failed
	vpc.Mu.RUnlock()

	vpc.Metrics.RecordCollection(time.Since(collectionStart))
	wave5DrainAndEmitValidationTrailer(vpc, actualValidatedCount, finalFailed)

	// Emit completion milestone event via coordinator
	if vpc.ProjectRoot != emptyValue && vpc.StorageProvider != nil {
		profile := systemProfileHuman
		if vpc.Ctx != nil && vpc.Ctx.Profile != emptyValue {
			profile = vpc.Ctx.Profile
		}
		duration := time.Since(vpc.ValidationStart)
		emitCheckCompletionEvent(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			vpc.OperationID,
			vpc.TotalTasks,
			actualValidatedCount-finalFailed,
			finalFailed,
			duration,
			profile,
		)

		opCallback := coordination.NewCoordinatorOperationCallback(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			"system_check",
			profile,
		)
		opCallback.OnComplete(vpc.OperationID, nil, duration)
	}

	return wave5FinalizeAndOutputValidationResults(vpc, results, nil)
}

// collectResultsForCompletion collects results when validation completes
// CRITICAL: Must iterate over ALL enqueued objects, not just cached states
// This ensures we report results for all discovered objects, not just those with cached validation states
func collectResultsForCompletion(vpc *ValidationProgressContext, failedCopy map[string]string) []CheckResult {
	results := make([]CheckResult, 0, len(vpc.EnqueuedObjectIDs))
	missingStateCount := 0

	for objectID := range vpc.EnqueuedObjectIDs {
		result, missing := wave5CollectSingleObjectResult(vpc, objectID, failedCopy)
		if result.ObjectID != objectID && vpc.EnqueuedObjectIDs[result.ObjectID] {
			continue
		}
		if missing {
			missingStateCount++
		}
		results = append(results, result)
		for _, issue := range result.Issues {
			vpc.Metrics.RecordTierIssue(issue.Tier)
		}
	}

	if missingStateCount > 0 && vpc.Logger != nil {
		missingPercent := float64(missingStateCount) / float64(len(vpc.EnqueuedObjectIDs)) * 100
		logging.Fluent(vpc.Logger).Warn("Some enqueued objects missing cached states").
			MissingCount(missingStateCount).
			TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
			MissingPercent(fmt.Sprintf(validationPercentFmt, missingPercent)).
			Log()
	}

	return results
}

func wave5CollectSingleObjectResult(vpc *ValidationProgressContext, objectID string, failedCopy map[string]string) (CheckResult, bool) {
	state, hasState := vpc.Validator.GetCachedState(objectID)
	var result CheckResult
	if hasState && state != nil {
		result = convertValidationStateToCheckResult(state)
	} else if vpc.CachedCheckResults != nil {
		if snap, ok := vpc.CachedCheckResults[objectID]; ok {
			result = snap
		}
	}

	missing := false
	if result.ObjectID == emptyValue {
		result, missing = wave5BuildMissingStateCheckResult(vpc, objectID)
	}
	if errMsg, ok := failedCopy[objectID]; ok {
		result.Issues = append(result.Issues, wave5BuildValidationFailureIssue(errMsg))
	}
	if hasState && state != nil && state.Metadata != nil {
		wave5EmitAutoFixMetadataEvent(vpc, state, result)
	}
	return result, missing
}

func wave5BuildMissingStateCheckResult(vpc *ValidationProgressContext, objectID string) (CheckResult, bool) {
	kind, filePath := "", ""
	if vpc.EnqueuedObjectInfo != nil {
		if info, ok := vpc.EnqueuedObjectInfo[objectID]; ok {
			kind, filePath = info.Kind, info.FilePath
		}
	}
	result := CheckResult{
		ObjectID:   objectID,
		ObjectKind: kind,
		FilePath:   filePath,
		Issues:     []Issue{},
	}
	if kind != emptyValue && !validation.ShouldCacheValidationState(kind) {
		return result, false
	}

	if fileID := wave5FileIDBehindCacheKey(filePath, objectID); fileID != emptyValue {
		if state, ok := vpc.Validator.GetCachedState(fileID); ok && state != nil {
			return convertValidationStateToCheckResult(state), false
		}
		result.ObjectID = fileID
		result.Issues = append(result.Issues, Issue{
			Tier:     3,
			Category: categoryCacheCoherence,
			Message: fmt.Sprintf("object-id cache key %q does not match id %q in %s; re-run with --refresh-cache to rebuild the object-id cache",
				objectID, fileID, filepath.Base(filePath)),
		})
		return result, true
	}

	projectRoot := wave5ResolveValidationProjectRoot(vpc)
	msg := "validation state missing at summary time (cache miss after enqueue; re-run the check, or add --refresh-cache to rebuild the object-id cache if it persists)"
	if storage.IsObjectIDCachePending(projectRoot, objectID) {
		msg = "Excluded from blocking check: validation state missing while object-id-cache pending after CAS mutation; re-run after EnsureObjectIDCacheReady"
	}
	result.Issues = append(result.Issues, Issue{
		Tier:     3,
		Category: categoryCacheCoherence,
		Message:  msg,
	})
	return result, true
}

// wave5FileIDBehindCacheKey returns the id stored in filePath when it differs
// from the object-id cache key the object was enqueued under (a stale or cut
// key such as "ATK-"); the validator keys its state by the file's own id.
func wave5FileIDBehindCacheKey(filePath, cacheKey string) string {
	if filePath == emptyValue {
		return emptyValue
	}
	fileID := objects.ReadIDFromYAMLFile(filePath)
	if fileID == cacheKey {
		return emptyValue
	}
	return fileID
}

func wave5BuildValidationFailureIssue(errMsg string) Issue {
	if errMsg == "" {
		errMsg = "Validation failed - see logs for details"
	}
	category := "validation_error"
	tier := 1
	if strings.Contains(errMsg, "validation timeout after") {
		tier = 3
		category = "validation_timeout"
	} else if strings.Contains(errMsg, "Missing CAS file") ||
		strings.Contains(errMsg, "no such file or directory") ||
		strings.Contains(errMsg, "failed to read file") ||
		strings.Contains(errMsg, "integrity") {
		category = "integrity"
	}
	return Issue{
		Tier:     tier,
		Category: category,
		Message:  errMsg,
	}
}

func wave5EmitAutoFixMetadataEvent(vpc *ValidationProgressContext, state *validation.ValidationState, result CheckResult) {
	autoFixedStr, ok := state.Metadata["auto_fixed"]
	if !ok || autoFixedStr == emptyValue {
		return
	}
	operationID := fmt.Sprintf("auto_fix_%s_%d", result.ObjectID, time.Now().UnixNano())
	if len(result.AutoFixed) == 0 {
		emitAutoFixConversionIssueViaCoordinator(
			pkgctx.NewSystemContext(), vpc.ProjectRoot, vpc.StorageProvider, operationID,
			result.ObjectID, result.ObjectKind, autoFixedStr, vpc.Ctx.Profile,
		)
		return
	}
	emitAutoFixCollectedViaCoordinator(
		pkgctx.NewSystemContext(), vpc.ProjectRoot, vpc.StorageProvider, operationID,
		result.ObjectID, result.ObjectKind, result.AutoFixed, vpc.Ctx.Profile,
	)
}

// checkCompletion checks if validation is complete
func checkCompletion(vpc *ValidationProgressContext, queueSize int) (bool, error) {
	progressReceivedCount, currentCompleted, currentFailed := vpc.snapshotProgressCounts()

	queueEmpty := queueSize == 0
	// CRITICAL: Always check cache when checking completion
	// This ensures we account for cached validation results, not just progress updates
	cachedCount := checkCacheForCompletion(vpc, queueEmpty, progressReceivedCount)

	currentProgressCount := currentCompleted + currentFailed
	totalAccountedFor := currentProgressCount + cachedCount

	if vpc.ForceComplete && queueEmpty {
		return handleFinalCompletion(vpc, cachedCount)
	}

	updateQueueEmptyTracking(vpc, queueEmpty, queueSize)
	if !queueEmpty {
		return false, nil
	}
	return wave5CheckQueueEmptyCompletion(vpc, currentProgressCount, cachedCount, totalAccountedFor, progressReceivedCount)
}

func wave5CheckQueueEmptyCompletion(
	vpc *ValidationProgressContext,
	currentProgressCount, cachedCount, totalAccountedFor, progressReceivedCount int,
) (bool, error) {
	totalEnqueued := len(vpc.EnqueuedObjectIDs)
	if totalAccountedFor >= totalEnqueued {
		logging.Fluent(vpc.Logger).Debug(validationDebugQueueAllAccounted).
			ProgressCount(currentProgressCount).
			CachedCount(cachedCount).
			TotalAccounted(totalAccountedFor).
			TotalEnqueued(totalEnqueued).
			ProgressReceived(progressReceivedCount).
			Log()
		return handleFinalCompletion(vpc, cachedCount)
	}

	missingCount := totalEnqueued - totalAccountedFor
	percentAccountedFor := float64(totalAccountedFor) / float64(totalEnqueued) * 100
	tolerance := min(totalEnqueued/validationToleranceDivisor, validationToleranceMax)
	timeSinceQueueEmpty := time.Since(vpc.LastProgressTime)
	validatorStopped := !vpc.Validator.IsRunning()
	activeWorkers := vpc.Validator.GetWorkerCount()

	if missingCount <= tolerance {
		if activeWorkers > 0 {
			logging.Fluent(vpc.Logger).Debug("Queue empty and missing count within tolerance, but workers still active - waiting").
				ProgressCount(currentProgressCount).
				CachedCount(cachedCount).
				TotalAccounted(totalAccountedFor).
				TotalEnqueued(totalEnqueued).
				MissingCount(missingCount).
				ActiveWorkers(activeWorkers).
				Log()
			return false, nil
		}
		logging.Fluent(vpc.Logger).Debug(validationDebugQueueTolerance).
			ProgressCount(currentProgressCount).
			CachedCount(cachedCount).
			TotalAccounted(totalAccountedFor).
			TotalEnqueued(totalEnqueued).
			MissingCount(missingCount).
			Tolerance(tolerance).
			String("percent_accounted", fmt.Sprintf(validationPercentFmt, percentAccountedFor)).
			ProgressReceived(progressReceivedCount).
			Log()
		return handleFinalCompletion(vpc, cachedCount)
	}

	if validatorStopped && timeSinceQueueEmpty > validationQueueEmptyExtendedSeconds*time.Second && percentAccountedFor > validationQueueEmptyExtendedSeconds {
		logging.Fluent(vpc.Logger).Warn("Queue empty for extended period with validator stopped - proceeding with completion (prevents hang)").
			ProgressCount(currentProgressCount).
			CachedCount(cachedCount).
			TotalAccounted(totalAccountedFor).
			TotalEnqueued(totalEnqueued).
			MissingCount(missingCount).
			String("percent_accounted", fmt.Sprintf(validationPercentFmt, percentAccountedFor)).
			String("time_since_queue_empty", timeSinceQueueEmpty.String()).
			ProgressReceived(progressReceivedCount).
			Log()
		return handleFinalCompletion(vpc, cachedCount)
	}

	logging.Fluent(vpc.Logger).Debug("Queue empty but objects not accounted for - waiting").
		ProgressCount(currentProgressCount).
		CachedCount(cachedCount).
		TotalAccounted(totalAccountedFor).
		TotalEnqueued(totalEnqueued).
		MissingCount(missingCount).
		String("percent_accounted", fmt.Sprintf(validationPercentFmt, percentAccountedFor)).
		String("time_since_progress", timeSinceQueueEmpty.String()).
		Bool("validator_stopped", validatorStopped).
		ProgressReceived(progressReceivedCount).
		Log()
	return false, nil
}

// handleFinalCompletion handles final completion detection and result collection
func handleFinalCompletion(vpc *ValidationProgressContext, cachedCount int) (bool, error) {
	// Wait for validation goroutines to complete (they may still be running even though queue is empty)
	// This ensures all validation work is finished before declaring completion
	validationTimeout := 5 * time.Second
	if !vpc.Validator.WaitForValidationCompletion(validationTimeout) {
		logging.Fluent(vpc.Logger).Debug("Validation goroutines still running after timeout, proceeding anyway").Log()
	}

	_, _, _, finalQueueSize := vpc.Validator.GetValidationStats()
	vpc.Mu.RLock()
	finalProgressReceivedCount := len(vpc.CompletedObjectIDs)
	finalCurrentCompleted := vpc.Completed
	finalCurrentFailed := vpc.Failed
	vpc.Mu.RUnlock()

	finalCompletedCopy := vpc.copyCompletedObjectIDs()
	finalAllStates := vpc.Validator.GetAllCachedStates()
	finalCachedCount := countCachedObjects(vpc, finalAllStates, finalCompletedCopy)

	// Use processed count for consistency with display and completion check
	finalProgressCount := finalCurrentCompleted + finalCurrentFailed
	finalTotalAccountedFor := finalProgressCount + finalCachedCount

	// EDGE CASE: If we have MORE than expected, still proceed with completion
	// This can happen when cached states include objects not in EnqueuedObjectIDs
	finalAllObjectsAccountedFor := finalTotalAccountedFor >= len(vpc.EnqueuedObjectIDs)

	// If queue is empty, proceed with completion even if count doesn't perfectly match
	// This prevents hangs when cached states don't perfectly align with enqueued objects
	// (e.g., due to cache expiration, state filtering, or timing issues)
	if finalQueueSize == 0 {
		if finalAllObjectsAccountedFor {
			// All objects accounted for (or more than expected) - proceed
			logging.Fluent(vpc.Logger).Debug(validationDebugQueueAllAccounted).
				ProgressCount(finalProgressCount).
				CachedCount(finalCachedCount).
				TotalAccounted(finalTotalAccountedFor).
				TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
				ProgressReceived(finalProgressReceivedCount).
				Log()
			return collectAndOutputFinalResults(vpc)
		}
		// Queue is empty but count doesn't match - check tolerance before proceeding
		missingCount := len(vpc.EnqueuedObjectIDs) - finalTotalAccountedFor
		tolerance := len(vpc.EnqueuedObjectIDs) / validationToleranceDivisor // 1% tolerance
		if tolerance > validationToleranceMax {
			tolerance = validationToleranceMax // Cap at 200 objects
		}

		if missingCount <= tolerance {
			// Within tolerance - proceed with completion
			logging.Fluent(vpc.Logger).Debug(validationDebugQueueTolerance).
				ProgressCount(finalProgressCount).
				CachedCount(finalCachedCount).
				TotalAccounted(finalTotalAccountedFor).
				TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
				MissingCount(missingCount).
				Tolerance(tolerance).
				ProgressReceived(finalProgressReceivedCount).
				Log()
			return collectAndOutputFinalResults(vpc)
		}

		// Beyond tolerance but queue is empty - log warning and proceed anyway
		// This prevents infinite hangs when completion detection is imperfect

		logging.Fluent(vpc.Logger).Warn("Queue empty but object count mismatch beyond tolerance - proceeding with completion anyway (prevents hang)").
			ProgressCount(finalProgressCount).
			CachedCount(finalCachedCount).
			TotalAccounted(finalTotalAccountedFor).
			TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
			Int("expected_total", finalTotalAccountedFor).
			MissingCount(missingCount).
			Tolerance(tolerance).
			ProgressReceived(finalProgressReceivedCount).
			Log()
		return collectAndOutputFinalResults(vpc)
	}

	return false, nil
}

// collectAndOutputFinalResults collects and outputs final validation results
func collectAndOutputFinalResults(vpc *ValidationProgressContext) (bool, error) {
	if err := vpc.Validator.Stop(); err != nil {
		logging.Fluent(vpc.Logger).Warn("Failed to stop validator on completion").WithError(err).Log()
	}
	runIssues := &ValidationRunIssues{ForceComplete: vpc.ForceComplete}
	ri := vpc.Validator.GetRunIssues()
	runIssues.WorkerStopTimedOut = ri.WorkerStopTimedOut
	runIssues.CacheSaveTimedOut = ri.CacheSaveTimedOut

	drainTimer := time.NewTimer(5 * time.Second)
	select {
	case <-vpc.DrainDone:
		drainTimer.Stop()
	case <-drainTimer.C:
		logging.Fluent(vpc.Logger).Warn("Timeout waiting for drain goroutine (proceeding anyway)").Log()
	}

	vpc.Metrics.RecordValidation(time.Since(vpc.ValidationStart))
	collectionStart := time.Now()

	failedCopy := vpc.copyFailedObjectIDs()
	vpc.Mu.RLock()
	progressReceivedCount := len(vpc.CompletedObjectIDs)
	vpc.Mu.RUnlock()

	allStates := vpc.Validator.GetAllCachedStates()
	completedCopy := vpc.copyCompletedObjectIDs()
	cachedCount := countCachedObjects(vpc, allStates, completedCopy)

	actualValidatedCount := progressReceivedCount + cachedCount
	vpc.Mu.RLock()
	finalCountFailed := vpc.Failed
	vpc.Mu.RUnlock()

	results := collectResultsForCompletion(vpc, failedCopy)
	vpc.Metrics.RecordCollection(time.Since(collectionStart))
	wave5DrainAndEmitValidationTrailer(vpc, actualValidatedCount, finalCountFailed)

	return true, wave5FinalizeAndOutputValidationResults(vpc, results, runIssues)
}
