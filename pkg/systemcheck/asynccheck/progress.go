package asynccheck

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const defaultCoordinatorDrainTimeout = 45 * time.Second

type projectCoordinatorSlot struct {
	withStorage    *coordination.Coordinator
	withoutStorage *coordination.Coordinator
}

var (
	projectCoordinatorsMu sync.Mutex
	projectCoordinators   = make(map[string]*projectCoordinatorSlot)
)

func init() {
	storage.RegisterProjectTestTeardownHook(func(projectRoot string) {
		logging.LogSwallowedError(DrainCoordinatorsForProject(projectRoot, defaultCoordinatorDrainTimeout))
	})
}

// FormatProgressSummary returns a standardized human-readable progress line.
func FormatProgressSummary(percent float64, progress, totalTasks, queueSize int, ratePerSec float64, phase string, workers, goroutines int, elapsed time.Duration) string {
	if totalTasks <= 0 || math.IsNaN(percent) || math.IsInf(percent, -1) || percent < 0 {
		percent = 0.0
	}
	if math.IsInf(percent, 1) || percent > 100.0 {
		percent = 100.0
	}
	if math.IsNaN(ratePerSec) || math.IsInf(ratePerSec, 0) || ratePerSec < 0 {
		ratePerSec = 0.0
	}

	const barWidth = 40
	completedBars := int(percent / 100.0 * float64(barWidth))
	if completedBars < 0 {
		completedBars = 0
	}
	if completedBars > barWidth {
		completedBars = barWidth
	}

	bar := make([]byte, barWidth)
	for i := 0; i < completedBars; i++ {
		bar[i] = '='
	}
	for i := completedBars; i < barWidth; i++ {
		bar[i] = ' '
	}

	phaseStr := ""
	if phase != "" {
		phaseStr = fmt.Sprintf(" (%s, workers: %d, goroutines: %d)", phase, workers, goroutines)
	}

	return fmt.Sprintf("Progress: [%s] %.1f%% (%d/%d, queue: %d) %.0f/s%s - %s",
		string(bar), percent, progress, totalTasks, queueSize, ratePerSec, phaseStr, FormatDuration(elapsed))
}

// CalculateRemainingTime estimates remaining duration based on current rate.
func CalculateRemainingTime(total, completed int, ratePerSec float64) time.Duration {
	if math.IsNaN(ratePerSec) || math.IsInf(ratePerSec, 0) || ratePerSec <= 0 || completed >= total {
		return 0
	}
	remainingTasks := total - completed
	remainingNs := (float64(remainingTasks) / ratePerSec) * float64(time.Second)
	if math.IsNaN(remainingNs) || math.IsInf(remainingNs, 0) || remainingNs >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(remainingNs)
}

// FormatDuration formats duration in a compact, human-readable string.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second

	switch {
	case h > 0:
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	case m > 0:
		return fmt.Sprintf("%02d:%02d", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// EmitCheckProgressEventViaCoordinator emits system check progress events via the coordination system.
func EmitCheckProgressEventViaCoordinator(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	eventType string,
	progress int,
	totalTasks int,
	completed int,
	failed int,
	queueSize int,
	message string,
	profile string,
) {
	if projectRoot == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	coordinator := newCoordinatorForProject(projectRoot, storageProvider)
	percent := calculatePercent(progress, totalTasks)

	loggingFields := buildProgressLoggingFields(operationID, eventType, message, progress, totalTasks, completed, failed, queueSize, percent)
	auditMetadata := buildProgressAuditMetadata(eventType, progress, totalTasks, completed, failed, queueSize, percent)

	metricsData := map[string]any{
		"progress":                      progress,
		"total_tasks":                   totalTasks,
		objects.FieldKeyPercentComplete: percent,
		"completed":                     completed,
		objects.FieldKeyFailed:          failed,
		"queue_size":                    queueSize,
	}

	status := objects.ObjectStatusSuccess
	sev := SeverityLow
	if eventType == ProgressEventTypeTimeout || eventType == ProgressEventTypeStuck {
		status = "degraded"
		sev = SeverityMedium
	}

	eventData := &coordination.EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}

	eventCtx := coordination.NewEventContext(operationID, "system_check", status).
		WithLevel(sev).
		WithEventData(eventData).
		WithContext(ctx)

	switch eventType {
	case ProgressEventTypeProgress:
		eventCtx = eventCtx.WithChannels(true, false, true, false)
	case ProgressEventTypeSummary:
		eventCtx = eventCtx.WithChannels(true, true, true, false)
	case ProgressEventTypeCompleted:
		eventCtx = eventCtx.WithChannels(true, true, true, true)
	default:
		eventCtx = eventCtx.WithChannels(true, true, true, false)
	}

	if emitErr := coordinator.Emit(ctx, eventCtx); emitErr != nil {
		// Logged or handled by caller
		logging.LogSwallowedError(emitErr)
	}
}

func newCoordinatorForProject(projectRoot string, storageProvider storage.ObjectStorageProvider) *coordination.Coordinator {
	key := filepath.Clean(projectRoot)

	projectCoordinatorsMu.Lock()
	if slot := projectCoordinators[key]; slot != nil {
		if storageProvider != nil && slot.withStorage != nil {
			coord := slot.withStorage
			projectCoordinatorsMu.Unlock()
			return coord
		}
		if storageProvider == nil && slot.withoutStorage != nil {
			coord := slot.withoutStorage
			projectCoordinatorsMu.Unlock()
			return coord
		}
	}
	projectCoordinatorsMu.Unlock()

	coord := buildCoordinatorForProject(projectRoot, storageProvider)

	projectCoordinatorsMu.Lock()
	defer projectCoordinatorsMu.Unlock()
	slot := projectCoordinators[key]
	if slot == nil {
		slot = &projectCoordinatorSlot{}
		projectCoordinators[key] = slot
	}
	if storageProvider != nil {
		if slot.withStorage != nil {
			return slot.withStorage
		}
		slot.withStorage = coord
		return coord
	}
	if slot.withoutStorage != nil {
		return slot.withoutStorage
	}
	slot.withoutStorage = coord
	return coord
}

func buildCoordinatorForProject(projectRoot string, storageProvider storage.ObjectStorageProvider) *coordination.Coordinator {
	auditRouter := coordination.StorageAuditRouterForProject(projectRoot, storageProvider)
	var metricsRouter coordination.MetricsRouter
	if storageProvider != nil {
		metricsPipeline := metrics.MetricPipelineForProject(storageProvider, projectRoot)
		metricsRouter = coordination.NewMetricPipelineRouter(metricsPipeline)
	}

	return coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		AuditRouter:       auditRouter,
		MetricsRouter:     metricsRouter,
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})
}

// DrainCoordinatorsForProject detaches and drains tracked async coordinators for projectRoot,
// waiting up to timeout for in-flight router goroutines to finish before teardown or TempDir cleanup.
// If projectRoot is empty, all tracked coordinators across all roots are drained.
func DrainCoordinatorsForProject(projectRoot string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultCoordinatorDrainTimeout
	}

	var toDrain []*coordination.Coordinator

	projectCoordinatorsMu.Lock()
	if strings.TrimSpace(projectRoot) == "" {
		for key, slot := range projectCoordinators {
			if slot != nil {
				if slot.withStorage != nil {
					toDrain = append(toDrain, slot.withStorage)
				}
				if slot.withoutStorage != nil {
					toDrain = append(toDrain, slot.withoutStorage)
				}
			}
			delete(projectCoordinators, key)
		}
	} else {
		key := filepath.Clean(projectRoot)
		if slot := projectCoordinators[key]; slot != nil {
			if slot.withStorage != nil {
				toDrain = append(toDrain, slot.withStorage)
			}
			if slot.withoutStorage != nil {
				toDrain = append(toDrain, slot.withoutStorage)
			}
			delete(projectCoordinators, key)
		}
	}
	projectCoordinatorsMu.Unlock()

	var firstErr error
	for _, coord := range toDrain {
		if err := coord.Drain(timeout); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func calculatePercent(progress, totalTasks int) float64 {
	if totalTasks <= 0 || progress <= 0 {
		return 0.0
	}
	percent := float64(progress) / float64(totalTasks) * 100.0
	if percent > 100.0 {
		return 100.0
	}
	return percent
}

func buildProgressLoggingFields(operationID, eventType, message string, progress, totalTasks, completed, failed, queueSize int, percent float64) []coordination.LoggingField {
	fields := []coordination.LoggingField{
		{Key: "operation_id", Value: operationID},
		{Key: objects.FieldKeyPhase, Value: eventType},
		{Key: "progress", Value: progress},
		{Key: "total_tasks", Value: totalTasks},
		{Key: "percent_complete", Value: percent},
		{Key: "completed", Value: completed},
		{Key: "failed", Value: failed},
		{Key: "queue_size", Value: queueSize},
	}
	if message != "" {
		fields = append(fields, coordination.LoggingField{Key: "message", Value: message})
	}
	return fields
}

func buildProgressAuditMetadata(eventType string, progress, totalTasks, completed, failed, queueSize int, percent float64) map[string]any {
	shouldAudit := eventType == ProgressEventTypeSummary || eventType == ProgressEventTypeCompleted ||
		eventType == ProgressEventTypeTimeout || eventType == ProgressEventTypeStuck
	if !shouldAudit {
		return nil
	}

	sev := SeverityLow
	if eventType == ProgressEventTypeTimeout || eventType == ProgressEventTypeStuck {
		sev = SeverityMedium
	}

	return map[string]any{
		objects.FieldKeyEventType:       "system_config_change",
		objects.FieldKeyOperation:       fmt.Sprintf("System check %s: %d/%d objects (%.1f%%)", eventType, progress, totalTasks, percent),
		objects.FieldKeySeverity:        sev,
		"progress":                      progress,
		"total_tasks":                   totalTasks,
		objects.FieldKeyPercentComplete: percent,
		"completed":                     completed,
		objects.FieldKeyFailed:          failed,
		"queue_size":                    queueSize,
	}
}
