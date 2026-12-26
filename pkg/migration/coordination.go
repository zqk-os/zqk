package migration

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type migrationEventTracker struct {
	mu       sync.Mutex
	cond     *sync.Cond
	inFlight map[string]int
}

func newMigrationEventTracker() *migrationEventTracker {
	t := &migrationEventTracker{
		inFlight: make(map[string]int),
	}
	t.cond = sync.NewCond(&t.mu)
	return t
}

func (t *migrationEventTracker) add(projectRoot string) {
	key := filepath.Clean(projectRoot)
	t.mu.Lock()
	t.inFlight[key]++
	t.mu.Unlock()
}

func (t *migrationEventTracker) done(projectRoot string) {
	key := filepath.Clean(projectRoot)
	t.mu.Lock()
	if n := t.inFlight[key]; n <= 1 {
		delete(t.inFlight, key)
	} else {
		t.inFlight[key] = n - 1
	}
	t.cond.Broadcast()
	t.mu.Unlock()
}

func (t *migrationEventTracker) drain(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	key := filepath.Clean(projectRoot)
	t.mu.Lock()
	for t.inFlight[key] > 0 {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

func (t *migrationEventTracker) drainAll() {
	t.mu.Lock()
	for len(t.inFlight) > 0 {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

func (t *migrationEventTracker) count(projectRoot string) int {
	if projectRoot == emptyValue {
		return 0
	}
	key := filepath.Clean(projectRoot)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.inFlight[key]
}

var migrationEvents = newMigrationEventTracker()

func init() {
	storage.RegisterProjectTestTeardownHook(DrainMigrationEvents)
}

// DrainMigrationEvents blocks until all asynchronous migration coordinator event
// emitters for projectRoot have completed. Call before tearing down storage or
// removing a temporary project directory.
func DrainMigrationEvents(projectRoot string) {
	migrationEvents.drain(projectRoot)
}

// DrainAllMigrationEvents blocks until all asynchronous migration coordinator
// event emitters across all project roots have completed.
func DrainAllMigrationEvents() {
	migrationEvents.drainAll()
}

func inFlightMigrationEvents(projectRoot string) int {
	return migrationEvents.count(projectRoot)
}

// createContextWithLoggingProfile creates a context with LoggingContext embedded from profile string
// This ensures coordinator logging events respect --context profile settings
func createContextWithLoggingProfile(ctx context.Context, profile string) context.Context {
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}

	if profile == emptyValue {
		profile = string(pkgctx.ProfileHuman) // Default
	}

	// Convert profile string to LoggingProfile enum
	var loggingCtx *pkgctx.LoggingContext
	switch profile {
	case string(pkgctx.ProfileMCP):
		loggingCtx = pkgctx.NewLoggingContext(pkgctx.ProfileMCP)
	case string(pkgctx.ProfileSystem):
		loggingCtx = pkgctx.NewSystemLoggingContext()
	case string(pkgctx.ProfileAIAgent):
		loggingCtx = pkgctx.NewLoggingContext(pkgctx.ProfileAIAgent)
	case string(pkgctx.ProfileDebug):
		loggingCtx = pkgctx.NewLoggingContext(pkgctx.ProfileDebug)
	case string(pkgctx.ProfileHuman), "":
		loggingCtx = pkgctx.NewHumanLoggingContext()
	default:
		loggingCtx = pkgctx.NewHumanLoggingContext()
	}

	return pkgctx.WithLoggingContext(ctx, loggingCtx)
}

// buildMigrationCoordinator wires an ephemeral coordinator with storage audit, metrics,
// logging, and operational routers for migration event emission.
func buildMigrationCoordinator(projectRoot string, storageProvider storage.ObjectStorageProvider) *coordination.Coordinator {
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

func migrationEventSeverity(status string) string {
	switch status {
	case objects.ObjectStatusError, objects.ObjectStatusFailed:
		return "high"
	case objects.ObjectStatusCompleted:
		return "medium"
	default:
		return "low"
	}
}

// buildMigrationEventData constructs logging, audit, and metrics payloads for a migration event.
func buildMigrationEventData(operationType, status, migrationID string, metadata map[string]any, duration time.Duration) *coordination.EventData {
	auditMetadata := map[string]any{
		objects.FieldKeyEventType:  fmt.Sprintf("migration_%s", status),
		objects.FieldKeyOperation:  fmt.Sprintf("Migration: %s", operationType),
		objects.FieldKeyTargetKind: "migration",
		"migration_id":             migrationID,
		objects.FieldKeySeverity:   migrationEventSeverity(status),
	}
	for k, v := range metadata {
		auditMetadata[k] = v
	}

	loggingFields := []coordination.LoggingField{
		{Key: "migration_id", Value: migrationID},
		{Key: "operation_type", Value: operationType},
		{Key: "status", Value: status},
	}
	if duration > 0 {
		loggingFields = append(loggingFields, coordination.LoggingField{Key: "duration_seconds", Value: duration.Seconds()})
	}

	metricsData := map[string]any{
		"migration_id":   migrationID,
		"operation_type": operationType,
	}
	if duration > 0 {
		metricsData[objects.FieldKeyDurationSeconds] = duration.Seconds()
	}
	for k, v := range metadata {
		metricsData[k] = v
	}

	return &coordination.EventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}
}

// emitMigrationEventViaCoordinator emits migration events via the coordination system.
// This provides unified event routing for migration operations.
func emitMigrationEventViaCoordinator(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	operationID string,
	operationType string,
	status string,
	migrationID string,
	metadata map[string]any,
	err error,
	duration time.Duration,
	profile string, // CLI context profile for logging format (optional, defaults to "human")
) {
	if projectRoot == emptyValue || projectRoot == "." {
		// Best effort - skip if no project root
		return
	}

	// Embed LoggingContext in context so coordinator logging respects --context profile
	ctx = createContextWithLoggingProfile(ctx, profile)
	coordinator := buildMigrationCoordinator(projectRoot, storageProvider)
	eventData := buildMigrationEventData(operationType, status, migrationID, metadata, duration)

	// Create event context (enable all channels for migrations)
	eventCtx := coordination.NewEventContext(operationID, operationType, status).
		WithEventData(eventData).
		WithContext(ctx).
		WithChannels(true, true, true, true) // All channels enabled for migration operations

	if err != nil {
		eventCtx = eventCtx.WithError(err)
	}
	if duration > 0 {
		eventCtx = eventCtx.WithDuration(duration)
	}

	// Emit via coordinator (async, non-blocking, tracked for clean teardown).
	// Wait for the ephemeral coordinator's async router goroutines (audit, metrics,
	// logging, operational) to finish before marking this migration event done so
	// DrainMigrationEvents guarantees no background writers outlive teardown.
	migrationEvents.add(projectRoot)
	goroutinelabels.NewGoroutine("migration_event_emitter", "emitting migration event").
		StartSimple(func() {
			defer migrationEvents.done(projectRoot)
			if emitErr := coordinator.Emit(ctx, eventCtx); emitErr != nil {
				logging.LogSwallowedError(emitErr)
			}
			coordinator.Wait()
		})
}
