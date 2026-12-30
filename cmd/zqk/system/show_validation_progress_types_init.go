package system

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

// ValidationProgressContext groups state for validation progress tracking
type ValidationProgressContext struct {
	Cmd                        *cobra.Command
	Ctx                        *cli.Context
	Validator                  *validation.AsyncValidator
	TotalTasks                 int
	Metrics                    *validation.ValidationMetrics
	EnqueuedObjectIDs          map[string]bool
	EnqueuedObjectInfo         map[string]struct{ Kind, FilePath string } // optional; used when building final results for objects with no cached state (e.g. SHM)
	CachedCheckResults         map[string]CheckResult                     // cache-hit snapshots for accurate summary
	OutputQueue                *validation.OutputQueue
	OutputWriter               *validation.OutputWriter
	SuppressProgress           bool
	Timeout                    time.Duration
	ProgressChan               <-chan validation.ValidationProgress
	Completed                  int
	Failed                     int
	StartTime                  time.Time
	ValidationStart            time.Time
	CompletedObjectIDs         map[string]bool
	FailedObjectIDs            map[string]string
	Mu                         sync.RWMutex
	QueueEmptySince            *time.Time
	CompletionCheckDone        bool
	LastPrintedCompleted       int
	LastPrintedQueueSize       int
	LastPrintedTime            time.Time // When we last printed progress (for heartbeat so UI never appears hung)
	LastProgressTime           time.Time
	LastProgressCount          int
	StuckTimeout               time.Duration
	Logger                     logging.Logger
	DrainDone                  chan struct{}
	QueueEmpty                 chan struct{} // Channel signaled when queue becomes empty (prevents hangs)
	ForceComplete              bool          // When true, complete with current results (queue empty for long time, some tasks unaccounted)
	ProjectRoot                string
	StorageProvider            storage.ObjectStorageProvider // For coordination events
	OperationID                string                        // Unique operation ID for coordination
	LastProgressSummaryPercent int                           // Last sparse progress-summary threshold emitted (not MIL-*)
}

// initializeValidationProgressContext sets up the validation progress context
func initializeValidationProgressContext(cmd *cobra.Command, ctx *cli.Context, validator *validation.AsyncValidator, totalTasks int, metrics *validation.ValidationMetrics, enqueuedObjectIDs map[string]bool, enqueuedObjectInfo map[string]struct{ Kind, FilePath string }, cachedCheckResults map[string]CheckResult, outputQueue *validation.OutputQueue, outputWriter *validation.OutputWriter, operationID string) (*ValidationProgressContext, error) {
	format := cli.GetFormat(cmd)
	outputPath := cli.GetOutputPath(cmd)
	suppressProgress := (format == cli.FormatJSON || format == cli.FormatJSONL) && outputPath != emptyValue

	timeout, err := calculateValidationTimeout(cmd, totalTasks)
	if err != nil {
		return nil, err
	}

	opProfile := systemProfileHuman
	var projectRoot string
	if ctx != nil {
		if ctx.Profile != emptyValue {
			opProfile = ctx.Profile
		}
		projectRoot = ctx.ProjectRoot
	}
	logger := getLoggerForSystemCheck(cmd, opProfile)
	projectRoot = ProjectRootOrResolve(projectRoot)

	var storageProvider storage.ObjectStorageProvider
	if projectRoot != emptyValue {
		factory, storageErr := openWave9StorageFactory(cmd.Context(), projectRoot)
		if storageErr == nil && factory != nil {
			storageProvider = factory.GetStorage()
			if storageProvider != nil {
				defer func() {
					wave9ShutdownBestEffort(context.Background(), storageProvider, logger, "validation_progress") // Background: request-or-shutdown derived
				}()
			}
		}
	}

	if operationID == emptyValue {
		operationID = fmt.Sprintf("check_%d", time.Now().Unix())
	}

	startValidationOperationCallback(projectRoot, storageProvider, opProfile, operationID, totalTasks)
	attachValidationEventCallback(validator, ctx, projectRoot, storageProvider, operationID)

	vpc := &ValidationProgressContext{
		Cmd:                        cmd,
		Ctx:                        ctx,
		Validator:                  validator,
		TotalTasks:                 totalTasks,
		Metrics:                    metrics,
		EnqueuedObjectIDs:          enqueuedObjectIDs,
		EnqueuedObjectInfo:         enqueuedObjectInfo,
		CachedCheckResults:         cachedCheckResults,
		OutputQueue:                outputQueue,
		OutputWriter:               outputWriter,
		SuppressProgress:           suppressProgress,
		Timeout:                    timeout,
		ProgressChan:               validator.GetProgress(),
		StartTime:                  time.Now(),
		ValidationStart:            time.Now(),
		CompletedObjectIDs:         make(map[string]bool),
		FailedObjectIDs:            make(map[string]string),
		LastProgressTime:           time.Now(),
		StuckTimeout:               validation.GetGlobalValidationTimeoutConfig().StuckTimeout(), // From config or default 30s
		Logger:                     logger,
		DrainDone:                  make(chan struct{}),
		QueueEmpty:                 make(chan struct{}, 1), // Buffered to prevent blocking
		ProjectRoot:                projectRoot,
		StorageProvider:            storageProvider,
		OperationID:                operationID,
		LastProgressSummaryPercent: 0,
	}

	attachValidationQueueEmptyCallback(vpc)
	return vpc, nil
}

func startValidationOperationCallback(
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	opProfile, operationID string,
	totalTasks int,
) {
	if projectRoot == emptyValue || storageProvider == nil {
		return
	}
	opCallback := coordination.NewCoordinatorOperationCallback(
		pkgctx.NewSystemContext(),
		projectRoot,
		storageProvider,
		"system_check",
		opProfile,
	)
	opCallback.OnStart(operationID, map[string]any{
		"operation_type": "system_check",
		"total_tasks":    totalTasks,
	})
}

func validationFieldInt(fields map[string]any, key string, defaultValue int) int {
	if val, ok := fields[key]; ok {
		if intVal, ok := val.(int); ok {
			return intVal
		}
	}
	return defaultValue
}

func validationFieldString(fields map[string]any, key, defaultValue string) string {
	if val, ok := fields[key]; ok {
		if strVal, ok := val.(string); ok {
			return strVal
		}
	}
	return defaultValue
}

func attachValidationEventCallback(
	validator *validation.AsyncValidator,
	ctx *cli.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
) {
	// Set event callback on validator for coordinator event emission
	// This allows async validator to emit events without import cycles
	validator.SetEventCallback(func(eventType, objectID, message string, fields map[string]any, severity string) {
		emitBud := goroutinelabels.DefaultBudget()
		emitBuilder := goroutinelabels.NewGoroutine("validation_event_emit", fmt.Sprintf("emitting validation %s event for %s", eventType, objectID))
		if emitBud != nil {
			emitBuilder = emitBuilder.WithBudget(emitBud)
		}
		emitBuilder.StartSimple(func() {
			dispatchValidationEvent(eventType, objectID, fields, ctx.Profile, projectRoot, storageProvider, operationID)
		})
	})
}

func dispatchValidationEvent(
	eventType, objectID string,
	fields map[string]any,
	profile, projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
) {
	switch eventType {
	case "semaphore_full":
		emitSemaphoreFullWarningViaCoordinator(
			pkgctx.NewSystemContext(), projectRoot, storageProvider,
			operationID, objectID,
			validationFieldInt(fields, "queue_size", 0),
			validationFieldInt(fields, "semaphore_capacity", 0),
			profile,
		)
	case "validation_timeout":
		timeoutDuration := 30 * time.Second
		if timeoutStr := validationFieldString(fields, "timeout_duration", ""); timeoutStr != emptyValue {
			if parsed, err := time.ParseDuration(timeoutStr); err == nil {
				timeoutDuration = parsed
			}
		}
		emitValidationTimeoutViaCoordinator(
			pkgctx.NewSystemContext(), projectRoot, storageProvider,
			operationID, objectID, timeoutDuration, profile,
		)
	case "file_read_error":
		filePath := validationFieldString(fields, "file_path", "")
		errMsg := validationFieldString(fields, "error", "")
		var err error
		if errMsg != emptyValue {
			err = errfmt.Errorf("%s", errMsg)
		}
		emitFileReadErrorViaCoordinator(
			pkgctx.NewSystemContext(), projectRoot, storageProvider,
			operationID, objectID, filePath, err, profile,
		)
	}
}

func attachValidationQueueEmptyCallback(vpc *ValidationProgressContext) {
	// Set up queue empty callback AFTER vpc is created (needs reference to vpc.QueueEmpty)
	// This prevents hangs when queue becomes empty but completion isn't detected immediately
	vpc.Validator.SetQueueEmptyCallback(func() {
		handleValidationQueueEmpty(vpc)
	})
}

func handleValidationQueueEmpty(vpc *ValidationProgressContext) {
	select {
	case vpc.QueueEmpty <- struct{}{}:
	default:
	}

	// Emit an immediate progress event when the queue becomes empty.
	if vpc.ProjectRoot != emptyValue && vpc.StorageProvider != nil {
		profile := systemProfileHuman
		if vpc.Ctx != nil && vpc.Ctx.Profile != emptyValue {
			profile = vpc.Ctx.Profile
		}
		vpc.Mu.RLock()
		currentCompleted := vpc.Completed
		currentFailed := vpc.Failed
		progressReceivedCount := len(vpc.CompletedObjectIDs)
		vpc.Mu.RUnlock()
		_, _, _, queueSize := vpc.Validator.GetValidationStats()

		emitCheckProgressEventViaCoordinator(
			pkgctx.NewSystemContext(),
			vpc.ProjectRoot,
			vpc.StorageProvider,
			vpc.OperationID,
			"queue_empty",
			progressReceivedCount,
			vpc.TotalTasks,
			currentCompleted,
			currentFailed,
			queueSize,
			"Validation queue is empty (awaiting in-flight workers and finalization)",
			profile,
		)
	}
}

// calculateValidationTimeout calculates the validation timeout
func calculateValidationTimeout(cmd *cobra.Command, totalTasks int) (time.Duration, error) {
	timeout := cli.GetTimeout(cmd)

	if timeout == 0 {
		// Dynamic auto-calculated timeout scaled to object graph volume: max(30s, totalTasks * 10ms) (GH-1018)
		volumeScaled := time.Duration(totalTasks) * 10 * time.Millisecond
		if volumeScaled < 30*time.Second {
			volumeScaled = 30 * time.Second
		}

		baseTimePerObject := 100 * time.Millisecond
		workerCount := 4
		estimatedTime := time.Duration(totalTasks) * baseTimePerObject / time.Duration(workerCount)
		timeout = estimatedTime*2 + 30*time.Second

		if volumeScaled > timeout {
			timeout = volumeScaled
		}
		if timeout < 30*time.Second {
			timeout = 30 * time.Second
		}
		if timeout > 30*time.Minute {
			timeout = 30 * time.Minute
		}
	}

	return timeout, nil
}

// copyCompletedObjectIDs safely copies the completed object IDs map
func (vpc *ValidationProgressContext) copyCompletedObjectIDs() map[string]bool {
	vpc.Mu.RLock()
	defer vpc.Mu.RUnlock()
	completedCopy := make(map[string]bool, len(vpc.CompletedObjectIDs))
	maps.Copy(completedCopy, vpc.CompletedObjectIDs)
	return completedCopy
}

// copyFailedObjectIDs safely copies the failed object IDs map
func (vpc *ValidationProgressContext) copyFailedObjectIDs() map[string]string {
	vpc.Mu.RLock()
	defer vpc.Mu.RUnlock()
	failedCopy := make(map[string]string, len(vpc.FailedObjectIDs))
	maps.Copy(failedCopy, vpc.FailedObjectIDs)
	return failedCopy
}
