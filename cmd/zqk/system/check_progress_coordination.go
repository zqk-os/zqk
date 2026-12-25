package system

import (
	"context"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	checkProgressEventTypeCompleted       = "completed"
	checkProgressEventTypeTimeout         = "timeout"
	checkProgressEventTypeStuck           = "stuck"
	checkProgressEventTypeProgressSummary = "progress_summary" // not objects.KindMilestone (MIL-*)
)

// emitCheckProgressEventViaCoordinator emits system check progress events via the coordination system
// This provides unified event routing for progress updates, progress-summary checkpoints, and completion events
func emitCheckProgressEventViaCoordinator(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	eventType string, // "progress", "progress_summary", "completed", "timeout", "stuck"
	progress int,
	totalTasks int,
	completed int,
	failed int,
	queueSize int,
	message string,
	profile string, // CLI context profile for logging format
) {
	ctx, coordinator, ok := setupSystemCoordinator(ctx, projectRoot, storageProvider, profile, true)
	if !ok {
		return
	}

	shouldAudit := shouldAuditCheckProgressEvent(eventType)
	eventData := buildCheckProgressEventData(operationID, eventType, progress, totalTasks, completed, failed, queueSize, message, shouldAudit)
	status := statusForCheckProgressEvent(eventType)

	eventCtx := coordination.NewEventContext(operationID, eventTypeSystemCheck, status).
		WithEventData(eventData).
		WithContext(ctx)

	// High-frequency progress: logging + operational only. Metrics Create was a
	// stream-registry lock convoy (see TRACK on streamRegistrySnapshot.refresh).
	// Progress-summary / completion / timeout / stuck: all channels enabled.
	if shouldAudit {
		eventCtx = eventCtx.WithChannels(true, true, true, true)
	} else {
		eventCtx = eventCtx.WithChannels(true, false, false, true)
	}

	bud := goroutinelabels.DefaultBudget()
	builder := goroutinelabels.NewGoroutine("check_progress_event_emit", fmt.Sprintf("emitting check progress event: %s", eventType))
	if bud != nil {
		builder = builder.WithBudget(bud)
	}
	builder.StartSimple(func() {
		logging.LogSwallowedError(coordinator.Emit(ctx, eventCtx))
	})

	emitCheckProgressOperationalSync(ctx, operationID, status, eventData)
}

func shouldAuditCheckProgressEvent(eventType string) bool {
	switch eventType {
	case checkProgressEventTypeProgressSummary,
		checkProgressEventTypeCompleted,
		checkProgressEventTypeTimeout,
		checkProgressEventTypeStuck:
		return true
	default:
		return false
	}
}

func statusForCheckProgressEvent(eventType string) string {
	switch eventType {
	case "progress":
		return eventStatusInProg
	case checkProgressEventTypeTimeout, checkProgressEventTypeStuck:
		return eventStatusError
	default:
		return eventStatusComplete
	}
}

func buildCheckProgressEventData(
	operationID, eventType string,
	progress, totalTasks, completed, failed, queueSize int,
	message string,
	shouldAudit bool,
) *coordination.EventData {
	var percent float64
	if totalTasks > 0 {
		percent = float64(progress) / float64(totalTasks) * 100
		if percent > 100 {
			percent = 100
		}
	}

	loggingFields := []coordination.LoggingField{
		{Key: "operation_id", Value: operationID},
		{Key: objects.FieldKeyPhase, Value: eventType},
		{Key: "progress", Value: progress},
		{Key: "total_tasks", Value: totalTasks},
		{Key: "percent_complete", Value: percent},
		{Key: "completed", Value: completed},
		{Key: "failed", Value: failed},
		{Key: "queue_size", Value: queueSize},
	}
	if message != emptyValue {
		loggingFields = append(loggingFields, coordination.LoggingField{Key: "message", Value: message})
	}

	auditMetadata := make(map[string]any)
	if shouldAudit {
		auditMetadata[eventKeyEventType] = eventTypeSystemConfigChange
		auditMetadata[eventKeyOperation] = fmt.Sprintf("System check %s: %d/%d objects (%.1f%%)", eventType, progress, totalTasks, percent)
		auditMetadata[eventKeySeverity] = severityLow
		if eventType == checkProgressEventTypeTimeout || eventType == checkProgressEventTypeStuck {
			auditMetadata[eventKeySeverity] = severityMedium
		}
		auditMetadata[eventKeyTargetKind] = eventTypeSystemCheck
		auditMetadata[objects.FieldKeyPhase] = eventType
		auditMetadata["progress"] = progress
		auditMetadata["total_tasks"] = totalTasks
		auditMetadata[objects.FieldKeyPercentComplete] = percent
		auditMetadata["completed"] = completed
		auditMetadata[objects.FieldKeyFailed] = failed
		auditMetadata["queue_size"] = queueSize
	}

	metricsData := map[string]any{
		eventKeyOperation:               eventTypeSystemCheck,
		eventKeyEventType:               eventType,
		objects.FieldKeyPhase:           eventType,
		"progress":                      progress,
		"total_tasks":                   totalTasks,
		objects.FieldKeyPercentComplete: percent,
		"completed":                     completed,
		objects.FieldKeyFailed:          failed,
		"queue_size":                    queueSize,
	}

	return &coordination.EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}
}

func emitCheckProgressOperationalSync(ctx context.Context, operationID, status string, eventData *coordination.EventData) {
	globalCoordinator := coordination.GetCoordinator()
	if globalCoordinator == nil {
		return
	}
	opStatus := status
	if status == eventStatusInProg {
		opStatus = eventStatusProgress
	}
	opEventCtx := coordination.NewEventContext(operationID, eventTypeSystemCheck, opStatus).
		WithEventData(eventData).
		WithContext(ctx).
		WithChannels(false, false, false, true)

	if syncCoordinator, ok := globalCoordinator.(*coordination.Coordinator); ok {
		logging.LogSwallowedError(syncCoordinator.EmitOperationalSync(ctx, opEventCtx))
	} else {
		logging.LogSwallowedError(globalCoordinator.Emit(ctx, opEventCtx))
	}
}

// emitCheckProgressSummaryEvent emits a sparse progress-summary checkpoint
// (25%, 50%, …). The log label must not say "Milestone" — that is KindMilestone (MIL-*).
func emitCheckProgressSummaryEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	threshold string, // "25%", "50%", "75%", "90%", "95%", "99%"
	progress int,
	totalTasks int,
	completed int,
	failed int,
	queueSize int,
	profile string,
) {
	emitCheckProgressEventViaCoordinator(
		ctx, projectRoot, storageProvider, operationID,
		checkProgressEventTypeProgressSummary, progress, totalTasks, completed, failed, queueSize,
		fmt.Sprintf("Progress summary: %s", threshold),
		profile,
	)
}

// emitCheckCompletionEvent emits a completion event
func emitCheckCompletionEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	totalTasks int,
	completed int,
	failed int,
	duration time.Duration,
	profile string,
) {
	emitCheckProgressEventViaCoordinator(
		ctx, projectRoot, storageProvider, operationID,
		"completed", totalTasks, totalTasks, completed, failed, 0,
		fmt.Sprintf("System check completed in %v", duration),
		profile,
	)
}

// emitCheckAggregationEvent emits a post-validation aggregation milestone event
func emitCheckAggregationEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	profile string,
) {
	emitCheckProgressEventViaCoordinator(
		ctx, projectRoot, storageProvider, operationID,
		"aggregation", 0, 0, 0, 0, 0,
		"Aggregating validation layers and checking CAS membrane...",
		profile,
	)
}

// emitCheckTimeoutEvent emits a timeout event
func emitCheckTimeoutEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	progress int,
	totalTasks int,
	completed int,
	failed int,
	queueSize int,
	timeoutDuration time.Duration,
	profile string,
) {
	emitCheckProgressEventViaCoordinator(
		ctx, projectRoot, storageProvider, operationID,
		"timeout", progress, totalTasks, completed, failed, queueSize,
		fmt.Sprintf("System check timed out after %v", timeoutDuration),
		profile,
	)
}

// emitCheckStuckEvent emits a stuck detection event
func emitCheckStuckEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	progress int,
	totalTasks int,
	completed int,
	failed int,
	queueSize int,
	stuckDuration time.Duration,
	profile string,
) {
	emitCheckProgressEventViaCoordinator(
		ctx, projectRoot, storageProvider, operationID,
		"stuck", progress, totalTasks, completed, failed, queueSize,
		fmt.Sprintf("System check appears stuck (no progress for %v)", stuckDuration),
		profile,
	)
}
