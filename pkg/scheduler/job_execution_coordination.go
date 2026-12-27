package scheduler

import (
	"context"
	"fmt"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// emitJobExecutionEventViaCoordinator emits scheduler job execution events via the coordination system.
// This provides unified event routing for job lifecycle operations (started, completed, failed).
// AUD emission is fail-closed: it is persisted before ActivityCache dual-write to ensure AUD is SSOT.
func emitJobExecutionEventViaCoordinator(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	eventType string, // "scheduler_job_started", "scheduler_job_completed", "scheduler_job_failed"
	jobID, jobType, category string,
	success bool,
	duration time.Duration,
	jobErr error,
) error {
	if projectRoot == emptyValue || projectRoot == "." {
		return fmt.Errorf("cannot emit job execution event %s for job %s: empty project root", eventType, jobID)
	}

	// Use "system" profile for scheduler operations (no CLI context available)
	// Embed LoggingContext in context so coordinator logging respects profile
	loggingCtx := pkgctx.NewSystemLoggingContext()
	ctx = pkgctx.WithLoggingContext(ctx, loggingCtx)

	// Create routers via DI provider (we call them synchronously, not via coordinator.Emit which spawns goroutines)
	auditRouter := coordination.StorageAuditRouterForProject(projectRoot, storageProvider)
	eventCtx := buildJobExecutionEventContext(ctx, eventType, jobID, jobType, category, success, duration, jobErr)

	// CRITICAL (BLI-TDE-AUDIT-FAILCLOSED-001): Emit to auditRouter first. AUD is the SSOT.
	// If AUD persist fails, we fail-closed immediately and do not update ActivityCache.
	if err := auditRouter.Emit(ctx, eventCtx); err != nil {
		return fmt.Errorf("fail-closed: failed to emit audit event %s for job %s: %w", eventType, jobID, err)
	}

	// Dual-write to ActivityCache only after AUD persist is proven successful (AUD is SSOT).
	if projectRoot != emptyValue {
		cache := GetGlobalActivityCache()
		if cache.GetMetadata() == nil {
			logging.LogSwallowedError(cache.LoadCache(projectRoot))
		}
		cache.UpdateEvent(jobID, eventType, duration, jobErr)
		recordActivityDefinitionRevision(ctx, cache, jobID, eventType)
		logging.LogSwallowedError(cache.SaveCache(projectRoot))
	}

	loggingRouter := &coordination.DefaultLoggingRouter{}
	logging.LogSwallowedError(loggingRouter.Emit(ctx, eventCtx))
	return nil
}

func buildJobExecutionEventContext(
	ctx context.Context,
	eventType, jobID, jobType, category string,
	success bool,
	duration time.Duration,
	jobErr error,
) *coordination.EventContext {
	operation := fmt.Sprintf("Scheduler job %s (%s) %s", jobID, jobType, eventType)
	switch {
	case eventType == "scheduler_job_completed" && success:
		operation = fmt.Sprintf("Scheduler job %s (%s) completed successfully in %s", jobID, jobType, duration)
	case eventType == "scheduler_job_failed" && jobErr != nil:
		operation = fmt.Sprintf("Scheduler job %s (%s) failed: %v", jobID, jobType, jobErr)
	}

	severity := "low"
	if !success {
		severity = "medium" // Job failures are medium severity
	}

	auditMetadata := map[string]any{
		objects.FieldKeyEventType:       eventType,
		objects.FieldKeyOperation:       operation,
		objects.FieldKeyTargetKind:      objects.KindSchedulerJob,
		objects.FieldKeyTargetID:        jobID,
		KeyJobID:                        jobID,
		KeyJobType:                      jobType,
		KeyCategory:                     category,
		objects.FieldKeyDurationSeconds: duration.Seconds(),
		KeySuccess:                      success,
		KeySeverity:                     severity,
		objects.FieldKeySource:          "scheduler",
	}
	if jobErr != nil {
		auditMetadata[KeyError] = jobErr.Error()
		auditMetadata[KeyFailureReasonClass] = ClassifyFailureReason(jobErr.Error())
	}
	addJobDefinitionMetadata(ctx, auditMetadata)

	loggingFields := []coordination.LoggingField{
		{Key: KeyJobID, Value: jobID},
		{Key: KeyJobType, Value: jobType},
		{Key: KeyCategory, Value: category},
		{Key: KeyEventType, Value: eventType},
	}
	if duration > 0 {
		loggingFields = append(loggingFields, coordination.LoggingField{Key: "duration_seconds", Value: duration.Seconds()})
	}
	if !success && jobErr != nil {
		loggingFields = append(loggingFields, coordination.LoggingField{Key: KeyError, Value: jobErr.Error()})
	}

	eventData := &coordination.EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   nil, // Job execution events don't create metrics (metrics tracked separately)
	}

	status := "complete"
	switch {
	case !success:
		status = "error"
	case eventType == "scheduler_job_started":
		status = "start"
	}

	operationID := fmt.Sprintf("scheduler_job_%s_%s_%d", eventType, jobID, time.Now().UnixNano())
	eventCtx := coordination.NewEventContext(operationID, "scheduler_job_execution", status).
		WithEventData(eventData).
		WithContext(ctx).
		WithChannels(true, true, false, false) // Audit and logging, no metrics/operational

	if jobErr != nil {
		eventCtx = eventCtx.WithError(jobErr)
	}
	if duration > 0 {
		eventCtx = eventCtx.WithDuration(duration)
	}
	return eventCtx
}
