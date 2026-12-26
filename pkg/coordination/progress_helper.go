package coordination

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// Field keys for logging, audit metadata, and metrics (consistent with diagnostics.jsonl and consumers).
const (
	keyOperationID     = "operation_id"
	keyOperationType   = "operation_type"
	keyProgress        = "progress"
	keyTotal           = "total"
	keyPercentComplete = "percent_complete"
	keyMessage         = "message"
	keyEventType       = "event_type"
	keyOperation       = "operation"
	keySeverity        = "severity"
	keyTargetKind      = "target_kind"
	keyOldStatus       = "old_status"
	keyNewStatus       = "new_status"
	keyDuration        = "duration"
	keyError           = "error"
)

// Audit event_type value used for progress/status events (valid enum from audit_event spec).
const auditEventTypeSystemConfigChange = "system_config_change"

// DefaultNoOpHeartbeatInterval is the minimum interval between identical no-op status transitions
// (oldStatus == newStatus) so steady-state liveness pings do not flood human logs.
const DefaultNoOpHeartbeatInterval = 5 * time.Minute

// ProgressHelper provides a unified interface for emitting progress events through the coordinator
// This enables progress-based coordination across all systems.
// EmitStatusChange deduplicates by (oldStatus, newStatus) so repeated heartbeats with the same
// transition (e.g. "started" -> "in_progress") do not produce duplicate events and inflate metrics.
type ProgressHelper struct {
	coordinator   *Coordinator
	projectRoot   string
	operationID   string
	operationType string
	profile       string // CLI context profile for logging format

	// statusChangeMu guards lastEmittedStatus and no-op heartbeat suppression state
	statusChangeMu       sync.Mutex
	lastEmittedOldStatus string
	lastEmittedNewStatus string
	lastNoOpStatus       string
	lastNoOpMessage      string
	lastNoOpEmittedAt    time.Time
	noOpHeartbeatWindow  time.Duration
}

// NewProgressHelper creates a new progress helper for a specific operation
func NewProgressHelper(
	coordinator *Coordinator,
	projectRoot string,
	operationID string,
	operationType string,
	profile string,
) *ProgressHelper {
	return &ProgressHelper{
		coordinator:   coordinator,
		projectRoot:   projectRoot,
		operationID:   operationID,
		operationType: operationType,
		profile:       profile,
	}
}

// NewCoordinatorProgressHelper creates a progress helper using the global coordinator if available.
func NewCoordinatorProgressHelper(
	projectRoot string,
	operationID string,
	operationType string,
	profile string,
) *ProgressHelper {
	var coord *Coordinator
	if c, ok := GetCoordinator().(*Coordinator); ok {
		coord = c
	}
	return NewProgressHelper(coord, projectRoot, operationID, operationType, profile)
}

// EmitProgress emits a progress update event
// This routes progress updates to logging, metrics, and operational channels
// Audit events are only emitted for progress-summary checkpoints (configurable thresholds)
func (h *ProgressHelper) EmitProgress(
	ctx context.Context,
	progress int,
	total int,
	message string,
	fields map[string]any,
	emitAudit bool, // Whether to emit audit event (for milestones)
) error {
	if h.coordinator == nil {
		return nil // Best effort - skip if no coordinator
	}

	// Calculate percentage safely without division by zero
	percent := 0.0
	if total > 0 {
		percent = float64(progress) / float64(total) * 100
		if percent > 100 {
			percent = 100
		}
	}

	// Build logging fields
	loggingFields := []LoggingField{
		{Key: keyOperationID, Value: h.operationID},
		{Key: keyOperationType, Value: h.operationType},
		{Key: keyProgress, Value: progress},
		{Key: keyTotal, Value: total},
		{Key: keyPercentComplete, Value: percent},
	}
	loggingFields = appendOptionalMessageAndCustomFields(loggingFields, message, fields)

	// Build audit metadata (only if emitAudit is true)
	var auditMetadata map[string]any
	if emitAudit {
		auditMetadata = make(map[string]any)
		auditMetadata[keyEventType] = auditEventTypeSystemConfigChange
		auditMetadata[keyOperation] = fmt.Sprintf("%s progress: %d/%d (%.1f%%)", h.operationType, progress, total, percent)
		auditMetadata[keySeverity] = "low"
		auditMetadata[keyTargetKind] = h.operationType
		auditMetadata[keyProgress] = progress
		auditMetadata[keyTotal] = total
		auditMetadata[keyPercentComplete] = percent
		maps.Copy(auditMetadata, fields)
	}

	// Build metrics data
	metricsData := make(map[string]any)
	metricsData[keyOperation] = h.operationType
	metricsData[keyEventType] = "progress"
	metricsData[keyProgress] = progress
	metricsData[keyTotal] = total
	metricsData[keyPercentComplete] = percent
	maps.Copy(metricsData, fields)

	// Create event data
	eventData := &EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}

	// Determine status
	status := "in_progress"
	if total > 0 && progress >= total {
		status = "complete"
	}

	// Create event context
	eventCtx := NewEventContext(h.operationID, h.operationType, status).
		WithEventData(eventData).
		WithContext(ctx)

	// Enable channels: logging + metrics + operational always, audit only if emitAudit
	eventCtx = eventCtx.WithChannels(true, emitAudit, true, true)

	h.emitAsync(ctx, eventCtx)
	return nil
}

func (h *ProgressHelper) emitSyncBestEffort(ctx context.Context, eventCtx *EventContext) {
	if err := h.coordinator.Emit(ctx, eventCtx); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (h *ProgressHelper) emitAsync(ctx context.Context, eventCtx *EventContext) {
	goroutinelabels.NewGoroutine("progress_helper_emitter", "emitting progress event").
		StartSimple(func() {
			h.emitSyncBestEffort(ctx, eventCtx)
		})
}

func appendOptionalMessageAndCustomFields(loggingFields []LoggingField, message string, fields map[string]any) []LoggingField {
	if message != emptyValue {
		loggingFields = append(loggingFields, LoggingField{Key: keyMessage, Value: message})
	}
	for k, v := range fields {
		loggingFields = append(loggingFields, LoggingField{Key: k, Value: v})
	}
	return loggingFields
}

func (h *ProgressHelper) buildStatusLoggingFields(oldStatus, newStatus, message string, err error, fields map[string]any) []LoggingField {
	loggingFields := []LoggingField{
		{Key: keyOperationID, Value: h.operationID},
		{Key: keyOperationType, Value: h.operationType},
		{Key: keyOldStatus, Value: oldStatus},
		{Key: keyNewStatus, Value: newStatus},
	}
	if err != nil {
		loggingFields = append(loggingFields, LoggingField{Key: keyError, Value: err.Error()})
	}
	return appendOptionalMessageAndCustomFields(loggingFields, message, fields)
}

// EmitProgressSummary emits a sparse progress-summary checkpoint (e.g. 25%, 50%).
// Do not call this "milestone" — that is objects.KindMilestone (MIL-*).
func (h *ProgressHelper) EmitProgressSummary(
	ctx context.Context,
	threshold string, // e.g., "25%", "50%", "75%", "complete"
	progress int,
	total int,
	message string,
	fields map[string]any,
) error {
	return h.EmitProgress(ctx, progress, total, fmt.Sprintf("Progress summary: %s - %s", threshold, message), fields, true)
}

func (h *ProgressHelper) newStatusMap(op, oldStatus, newStatus string, fields map[string]any) map[string]any {
	m := make(map[string]any, len(fields))
	m[keyOperation] = op
	m[keyOldStatus] = oldStatus
	m[keyNewStatus] = newStatus
	maps.Copy(m, fields)
	return m
}

func (h *ProgressHelper) buildStatusAuditMetadata(op, severity, oldStatus, newStatus string, fields map[string]any) map[string]any {
	m := h.newStatusMap(op, oldStatus, newStatus, fields)
	m[keyEventType] = auditEventTypeSystemConfigChange
	m[keySeverity] = severity
	m[keyTargetKind] = h.operationType
	return m
}

func (h *ProgressHelper) buildStatusMetricsData(eventType, oldStatus, newStatus string, fields map[string]any) map[string]any {
	m := h.newStatusMap(h.operationType, oldStatus, newStatus, fields)
	m[keyEventType] = eventType
	return m
}

// EmitStatusChange emits a status change event.
// Deduplicates: only one event per (oldStatus, newStatus) transition per operation,
// so heartbeat callers that repeatedly emit "started" -> "in_progress" do not inflate event counts.
func (h *ProgressHelper) EmitStatusChange(
	ctx context.Context,
	oldStatus string,
	newStatus string,
	message string,
	fields map[string]any,
) error {
	if h.coordinator == nil {
		return nil // Best effort
	}

	isNoOp := oldStatus == newStatus

	var shouldEmit bool
	if lockErr := concurrency.RunInLock(&h.statusChangeMu, func() error {
		if isNoOp {
			window := h.noOpHeartbeatWindow
			if window <= 0 {
				window = DefaultNoOpHeartbeatInterval
			}
			now := time.Now()
			if h.lastNoOpStatus == oldStatus && h.lastNoOpMessage == message && !h.lastNoOpEmittedAt.IsZero() && now.Sub(h.lastNoOpEmittedAt) < window {
				shouldEmit = false
				return nil // Suppress repetitive identical no-op liveness spam
			}
			h.lastNoOpStatus = oldStatus
			h.lastNoOpMessage = message
			h.lastNoOpEmittedAt = now
			shouldEmit = true
			return nil
		}
		if h.lastEmittedOldStatus == oldStatus && h.lastEmittedNewStatus == newStatus {
			shouldEmit = false
			return nil // Already emitted this transition; avoid duplicate events
		}
		h.lastEmittedOldStatus = oldStatus
		h.lastEmittedNewStatus = newStatus
		shouldEmit = true
		return nil
	}); lockErr != nil {
		logging.LogSwallowedError(lockErr)
	}
	if !shouldEmit {
		return nil
	}

	loggingFields := h.buildStatusLoggingFields(oldStatus, newStatus, message, nil, fields)
	op := fmt.Sprintf("%s status change: %s -> %s", h.operationType, oldStatus, newStatus)
	auditMetadata := h.buildStatusAuditMetadata(op, "low", oldStatus, newStatus, fields)
	metricsData := h.buildStatusMetricsData("status_change", oldStatus, newStatus, fields)

	// Create event data
	eventData := &EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}

	// Determine status based on new status
	status := newStatus
	switch newStatus {
	case objects.ObjectStatusError, objects.ObjectStatusFailed:
		status = OperationStatusError
	case OperationStatusComplete, objects.ObjectStatusCompleted:
		status = OperationStatusComplete
	}

	// Create event context. No-op transitions (oldStatus == newStatus) are liveness pings:
	// skip audit channel and default to debug level so human logs are not spammed at info level.
	emitAudit := !isNoOp
	eventCtx := NewEventContext(h.operationID, h.operationType, status).
		WithEventData(eventData).
		WithContext(ctx).
		WithChannels(true, emitAudit, true, true)

	if lvl := resolveStatusLogLevel(fields, isNoOp); lvl != emptyValue {
		eventCtx.WithLevel(lvl)
	}

	h.emitAsync(ctx, eventCtx)
	return nil
}

// EmitError emits an error event
func (h *ProgressHelper) EmitError(
	ctx context.Context,
	err error,
	message string,
	fields map[string]any,
) error {
	if h.coordinator == nil {
		return nil // Best effort
	}

	loggingFields := h.buildStatusLoggingFields(objects.ObjectStatusInProgress, objects.ObjectStatusError, message, err, fields)

	op := fmt.Sprintf("%s error", h.operationType)
	if message != emptyValue {
		op = fmt.Sprintf("%s error: %s", h.operationType, message)
	}
	auditMetadata := h.buildStatusAuditMetadata(op, "high", "in_progress", "error", fields)
	if err != nil {
		auditMetadata[keyError] = err.Error()
	}

	metricsData := h.buildStatusMetricsData("error", "in_progress", "error", fields)
	if err != nil {
		metricsData[keyError] = err.Error()
	}

	// Create event data
	eventData := &EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}

	// Create event context with error
	eventCtx := NewEventContext(h.operationID, h.operationType, "error").
		WithEventData(eventData).
		WithContext(ctx).
		WithError(err).
		WithChannels(true, true, true, true) // All channels for errors

	// Emit synchronously so event is written before process exits (coordinator logs terminal events sync)
	h.emitSyncBestEffort(ctx, eventCtx)

	return nil
}

func resolveStatusLogLevel(fields map[string]any, isNoOp bool) string {
	if lvl := objects.GetString(fields, "level"); lvl != emptyValue {
		return lvl
	}
	if lvl := objects.GetString(fields, "log_level"); lvl != emptyValue {
		return lvl
	}
	if isNoOp {
		return "debug"
	}
	return emptyValue
}

// EmitCompletion emits a completion event
func (h *ProgressHelper) EmitCompletion(
	ctx context.Context,
	duration time.Duration,
	message string,
	fields map[string]any,
) error {
	if h.coordinator == nil {
		return nil // Best effort
	}

	// Build logging fields (include old_status/new_status for consistent diagnostics.jsonl)
	loggingFields := appendOptionalMessageAndCustomFields([]LoggingField{
		{Key: keyOperationID, Value: h.operationID},
		{Key: keyOperationType, Value: h.operationType},
		{Key: keyOldStatus, Value: "in_progress"},
		{Key: keyNewStatus, Value: "complete"},
		{Key: keyDuration, Value: duration.String()},
	}, message, fields)

	op := fmt.Sprintf("%s completed", h.operationType)
	if message != emptyValue {
		op = fmt.Sprintf("%s completed: %s", h.operationType, message)
	}
	auditMetadata := h.buildStatusAuditMetadata(op, "medium", "in_progress", "complete", fields)
	auditMetadata[keyDuration] = duration.String()

	metricsData := h.buildStatusMetricsData("completion", "in_progress", "complete", fields)
	metricsData[keyDuration] = duration.Seconds()

	// Create event data
	eventData := &EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}

	// Create event context
	eventCtx := NewEventContext(h.operationID, h.operationType, "complete").
		WithEventData(eventData).
		WithContext(ctx).
		WithDuration(duration).
		WithChannels(true, true, true, true) // All channels for completion

	// Emit synchronously so event is written before process exits (coordinator logs terminal events sync)
	h.emitSyncBestEffort(ctx, eventCtx)

	return nil
}

// Drain waits up to timeout for all in-flight coordinator router and subscriber goroutines to complete.
func (h *ProgressHelper) Drain(timeout time.Duration) error {
	if h != nil && h.coordinator != nil {
		return h.coordinator.Drain(timeout)
	}
	return nil
}
