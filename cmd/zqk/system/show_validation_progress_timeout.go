package system

import (
	"context"
	"fmt"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// handleValidationTimeout handles timeout during validation
func handleValidationTimeout(vpc *ValidationProgressContext, ctxTimeout context.Context) error {
	vpc.Mu.RLock()
	timeoutCompleted := vpc.Completed
	timeoutFailed := vpc.Failed
	vpc.Mu.RUnlock()

	if !vpc.SuppressProgress && vpc.Cmd != nil {
		logging.Fluent(vpc.Logger).Error("Validation timeout", nil).
			Timeout(vpc.Timeout.String()).
			Completed(timeoutCompleted).
			FailedOps(timeoutFailed).
			TotalTasks(vpc.TotalTasks).
			Log()
	}
	vpc.Metrics.RecordValidation(time.Since(vpc.ValidationStart))

	if err := vpc.Validator.Stop(); err != nil {
		logging.Fluent(vpc.Logger).Warn("Failed to stop validator on timeout").WithError(err).Log()
	}

	completedCopy := vpc.copyCompletedObjectIDs()
	failedCopy := vpc.copyFailedObjectIDs()

	results := collectResultsForTimeout(vpc, completedCopy, failedCopy)
	if len(results) > 0 {
		rawResults := results
		results = filterResultsByTierIfNeeded(vpc.Cmd, results)
		if err := outputResultsWithUnfiltered(vpc.Cmd, vpc.Ctx, results, rawResults, nil, nil, nil); err != nil {
			logging.Fluent(vpc.Logger).Warn("Failed to output results on timeout").WithError(err).Log()
		}
	}

	vpc.Mu.RLock()
	queueSize := 0
	_, _, _, queueSize = vpc.Validator.GetValidationStats()
	vpc.Mu.RUnlock()

	// Emit timeout event via coordinator
	if vpc.ProjectRoot != emptyValue && vpc.StorageProvider != nil {
		profile := systemProfileHuman // Default
		if vpc.Ctx != nil && vpc.Ctx.Profile != emptyValue {
			profile = vpc.Ctx.Profile
		}
		emitCheckTimeoutEvent(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			vpc.OperationID,
			timeoutCompleted,
			vpc.TotalTasks,
			timeoutCompleted,
			timeoutFailed,
			queueSize,
			vpc.Timeout,
			profile,
		)
		// Also emit high-level operation error via OperationCallback
		// (mirrors the detailed timeout event above).
		opProfile := profile
		opCallback := coordination.NewCoordinatorOperationCallback(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			"system_check",
			opProfile,
		)
		opErr := errfmt.Errorf("validation timeout: %d/%d completed, %d failed", timeoutCompleted, vpc.TotalTasks, timeoutFailed)
		opCallback.OnError(vpc.OperationID, opErr)
		return opErr
	}

	return errfmt.Errorf("validation timeout: %d/%d completed, %d failed", timeoutCompleted, vpc.TotalTasks, timeoutFailed)
}

// collectResultsForTimeout collects results when timeout occurs.
// Uses the same enqueued-ID + cache-hit snapshot path as normal completion so
// timeouts cannot report a false-clean summary for cache-hit objects.
func collectResultsForTimeout(vpc *ValidationProgressContext, completedCopy map[string]bool, failedCopy map[string]string) []CheckResult {
	_ = completedCopy // progress set is informational; summary must cover all enqueued IDs
	return collectResultsForCompletion(vpc, failedCopy)
}

// handleFallbackTimeout handles fallback timeout when queue is empty
func handleFallbackTimeout(vpc *ValidationProgressContext) (bool, error) {
	if vpc.QueueEmptySince == nil {
		return false, nil
	}

	emptyDuration := time.Since(*vpc.QueueEmptySince)
	allStates := vpc.Validator.GetAllCachedStates()
	progressReceivedCopy := vpc.copyCompletedObjectIDs()
	cachedEnqueuedCount := countCachedObjects(vpc, allStates, progressReceivedCopy)

	progressReceivedCount, currentCompleted, currentFailed := vpc.snapshotProgressCounts()
	allObjectsAccountedFor := (progressReceivedCount + cachedEnqueuedCount) >= len(vpc.EnqueuedObjectIDs)
	missingCount := len(vpc.EnqueuedObjectIDs) - (progressReceivedCount + cachedEnqueuedCount)
	accountedPercent := float64(progressReceivedCount+cachedEnqueuedCount) / float64(len(vpc.EnqueuedObjectIDs)) * 100
	timeout := calculateFallbackTimeout(vpc, cachedEnqueuedCount)

	if emptyDuration <= timeout || (currentCompleted+currentFailed) <= 0 {
		return false, nil
	}

	if accountedPercent < 95.0 {
		logUnaccountedFallbackProgress(vpc, progressReceivedCount, cachedEnqueuedCount, currentCompleted, currentFailed, missingCount, accountedPercent, emptyDuration)
		return false, nil
	}

	return true, finalizeFallbackTimeoutCompletion(vpc, allObjectsAccountedFor, emptyDuration, progressReceivedCount, cachedEnqueuedCount, currentCompleted, currentFailed)
}

func logUnaccountedFallbackProgress(
	vpc *ValidationProgressContext,
	progressReceivedCount, cachedEnqueuedCount, currentCompleted, currentFailed, missingCount int,
	accountedPercent float64,
	emptyDuration time.Duration,
) {
	validatorCompleted := currentCompleted + currentFailed
	progressGap := validatorCompleted - progressReceivedCount
	maxAllowedGap := len(vpc.EnqueuedObjectIDs) / 10
	if progressGap > maxAllowedGap && emptyDuration > 30*time.Second {
		logging.Fluent(vpc.Logger).Warn("Queue empty but workers appear stuck - large gap between validator completed and progress received").
			ValidatorCompleted(validatorCompleted).
			ProgressReceived(progressReceivedCount).
			ProgressGap(progressGap).
			MaxAllowedGap(maxAllowedGap).
			EmptyDuration(emptyDuration.String()).
			AccountedPercent(fmt.Sprintf("%.1f%%", accountedPercent)).
			Log()
		return
	}
	logging.Fluent(vpc.Logger).Debug("Queue empty but most objects not yet validated - waiting for workers").
		ProgressReceived(progressReceivedCount).
		CachedCount(cachedEnqueuedCount).
		ValidatorCompleted(validatorCompleted).
		TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
		MissingCount(missingCount).
		AccountedPercent(fmt.Sprintf("%.1f%%", accountedPercent)).
		EmptyDuration(emptyDuration.String()).
		Log()
}

func finalizeFallbackTimeoutCompletion(
	vpc *ValidationProgressContext,
	allObjectsAccountedFor bool,
	emptyDuration time.Duration,
	progressReceivedCount, cachedEnqueuedCount, currentCompleted, currentFailed int,
) error {
	validationTimeout := 5 * time.Second
	if !vpc.Validator.WaitForValidationCompletion(validationTimeout) {
		logging.Fluent(vpc.Logger).Debug("Validation goroutines still running after timeout in fallback, proceeding anyway").Log()
	}
	if !allObjectsAccountedFor {
		logging.Fluent(vpc.Logger).Warn("Queue empty for extended period but object count mismatch - proceeding with completion anyway (prevents hang)").
			EmptyDuration(emptyDuration.String()).
			ProgressReceived(progressReceivedCount).
			CachedCount(cachedEnqueuedCount).
			TotalEnqueued(len(vpc.EnqueuedObjectIDs)).
			ExpectedTotal(progressReceivedCount + cachedEnqueuedCount).
			Completed(currentCompleted).
			FailedOps(currentFailed).
			Log()
	} else {
		logging.Fluent(vpc.Logger).Warn("Queue empty for extended period with all objects accounted for, stopping validator (fallback timeout)").
			EmptyDuration(emptyDuration.String()).
			Completed(currentCompleted).
			FailedOps(currentFailed).
			TotalTasks(vpc.TotalTasks).
			Log()
	}

	if err := vpc.Validator.Stop(); err != nil {
		logging.Fluent(vpc.Logger).Warn("Failed to stop validator on fallback timeout").WithError(err).Log()
	}

	drainTimer := time.NewTimer(2 * time.Second)
	select {
	case <-vpc.DrainDone:
		drainTimer.Stop()
	case <-drainTimer.C:
	}

	completedCopy := vpc.copyCompletedObjectIDs()
	failedCopy := vpc.copyFailedObjectIDs()
	results := collectResultsForFallbackTimeout(vpc, completedCopy, failedCopy)
	rawResults := results
	results = filterResultsByTierIfNeeded(vpc.Cmd, results)
	return outputResultsWithUnfiltered(vpc.Cmd, vpc.Ctx, results, rawResults, nil, nil, nil)
}

// calculateFallbackTimeout calculates fallback timeout based on cached count
// Conservative timeout: queue empty doesn't mean validation is done - workers may still be processing
func calculateFallbackTimeout(vpc *ValidationProgressContext, cachedEnqueuedCount int) time.Duration {
	// Base timeout: give workers time to finish processing dequeued tasks
	// Increased from 2s to 10s to allow workers to complete in-flight validation
	timeout := 10 * time.Second

	// If most objects are cached (>50%), they're likely already done, use shorter timeout
	if len(vpc.EnqueuedObjectIDs) > 0 && cachedEnqueuedCount > len(vpc.EnqueuedObjectIDs)/2 {
		// Many objects are cached (likely all done, just haven't sent progress) - shorter wait
		timeout = 5 * time.Second
	}

	// For very large batches, give more time for workers to finish
	if len(vpc.EnqueuedObjectIDs) > 10000 {
		timeout = 15 * time.Second
	}

	return timeout
}

// collectResultsForFallbackTimeout collects results for fallback timeout.
// Same path as normal completion so cache-hit snapshots are not dropped.
func collectResultsForFallbackTimeout(vpc *ValidationProgressContext, completedCopy map[string]bool, failedCopy map[string]string) []CheckResult {
	_ = completedCopy
	return collectResultsForCompletion(vpc, failedCopy)
}
