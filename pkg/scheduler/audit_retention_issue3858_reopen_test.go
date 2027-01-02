package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedIssue3858AuditEventsInStream(
	t *testing.T,
	projectRoot string,
	prefix string,
	count int,
	baseTime time.Time,
) []string {
	t.Helper()
	storagepkg.BuildPathAliasCacheForProject(projectRoot)
	ids := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("%s-%d", prefix, i)
		createdAt := baseTime.Add(time.Duration(i) * time.Second)
		obj := map[string]any{
			objects.FieldKeyID:        id,
			objects.FieldKeyKind:      objects.KindAuditEvent,
			objects.FieldKeyEventType: "object_creation",
			objects.FieldKeyStatus:    objects.ObjectStatusCompleted,
			objects.FieldKeyCreatedAt: createdAt.UTC().Format(time.RFC3339),
		}
		seg, offset, err := storagepkg.AppendToStream(projectRoot, objects.KindAuditEvent, id, obj, createdAt)
		if err != nil {
			t.Fatalf("AppendToStream %s: %v", id, err)
		}
		loc := storagepkg.FormatStreamLocation(seg, offset)
		if err := storagepkg.AppendStreamLocationToRegistry(projectRoot, objects.KindAuditEvent, id, loc); err != nil {
			t.Fatalf("AppendStreamLocationToRegistry %s: %v", id, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func seedIssue3858AuditAggregationMetric(
	t *testing.T,
	ctx context.Context,
	sp storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	id string,
	source string,
	windowStart time.Time,
	windowEnd time.Time,
) {
	t.Helper()
	metric := map[string]any{
		objects.FieldKeyID:                     id,
		objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
		objects.FieldKeySchemaVersion:          objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:                 objects.ObjectStatusCompleted,
		objects.FieldKeyTitle:                  "Test audit aggregation metric " + id,
		objects.FieldKeyMetricType:             "system",
		objects.FieldKeySource:                 source,
		objects.FieldKeyAggregationWindowStart: windowStart.UTC().Format(time.RFC3339),
		objects.FieldKeyAggregationWindowEnd:   windowEnd.UTC().Format(time.RFC3339),
		objects.FieldKeyEventCount:             5,
	}
	if err := sp.Create(ctx, secCtx, metric); err != nil {
		t.Fatalf("seed audit_aggregation_metric %s: %v", id, err)
	}
}

func writeIssue3858RetentionConfig(t *testing.T, projectRoot, configYAML string) {
	t.Helper()
	configDir := filepath.Join(projectRoot, paths.ProcessInternalConfigsDir)
	if err := fileutil.MkdirAll(configDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	configPath := filepath.Join(configDir, "retention_tolerance.yaml")
	if err := fileutil.WriteFile(configPath, []byte(configYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write retention_tolerance.yaml: %v", err)
	}
}

func countAuditEventStreamFiles(t *testing.T, projectRoot string) int {
	t.Helper()
	streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, objects.KindAuditEvent)
	entries, err := os.ReadDir(streamDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("ReadDir %s: %v", streamDir, err)
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() {
			count++
		}
	}
	return count
}

func TestIssue3858_RetentionTolerancePreservesUnaggregatedAuditEventsWhenAggregationDisabled(t *testing.T) {
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	ctx := storagepkg.WithCLIOperation(context.Background())

	// Seed disabled SCH-audit-event-aggregation job to mirror the reopened #3858 setup.
	aggJob := map[string]any{
		objects.FieldKeyID:            DefaultAuditEventAggregationSchedulerJobID,
		objects.FieldKeyKind:          objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:         "Audit Event Aggregation (disabled)",
		objects.FieldKeyJobType:       JobTypeAuditEventAggregation,
		"trigger_type":                "timer",
		"schedule_expression":         "*/15 * * * *",
		"enabled":                     false,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
	}
	if err := sp.Create(ctx, secCtx, aggJob); err != nil {
		t.Fatalf("create disabled aggregation job: %v", err)
	}

	// Seed 12 old audit_events (> archive_after 72h, > cleanup_after 168h, > max_count 5), 0 metrics.
	const totalEvents = 12
	oldTime := time.Now().UTC().Add(-200 * time.Hour)
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-UNAGG", totalEvents, oldTime)

	// Also seed 2 error scheduler_jobs so we verify retention_tolerance still processes other kinds cleanly (max_count: 1).
	for i := 1; i <= 2; i++ {
		jobID := fmt.Sprintf("SCH-3858-ERR-%d", i)
		errJob := map[string]any{
			objects.FieldKeyID:            jobID,
			objects.FieldKeyKind:          objects.KindSchedulerJob,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyTitle:         "Old error job " + jobID,
			objects.FieldKeyJobType:       JobTypeCleanup,
			objects.FieldKeyTriggerType:   "manual",
			objects.FieldKeyCategory:      CategoryMaintenance,
			objects.FieldKeyStatus:        objects.ObjectStatusError,
		}
		if err := sp.Create(ctx, secCtx, errJob); err != nil {
			t.Fatalf("create error scheduler_job %d: %v", i, err)
		}
	}

	writeIssue3858RetentionConfig(t, projectRoot, `kinds:
  audit_event:
    archive_after: "72h"
    cleanup_after: "168h"
    max_count: 5
    protect_statuses: ["pending"]
  scheduler_job:
    max_count: 1
    protect_statuses: ["active"]
`)

	handler := NewRetentionToleranceHandler(sp, projectRoot)
	handler.(*RetentionToleranceHandler).SetProgressFunc(func(msg string) { t.Logf("[progress] %s", msg) })
	job := &ScheduledJob{
		ID:      "SCH-retention-tolerance",
		JobType: objects.FieldKeyRetentionTolerance,
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("SCH-retention-tolerance Execute failed: %v", err)
	}

	listed, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("List audit_event: %v", err)
	}
	if len(listed.Objects) < totalEvents {
		t.Fatalf("expected at least %d unaggregated audit_events preserved, got %d", totalEvents, len(listed.Objects))
	}
	if segFiles := countAuditEventStreamFiles(t, projectRoot); segFiles == 0 {
		t.Fatalf("expected audit_event stream segment files to remain on disk")
	}

	// Verify scheduler_job was still cleaned up down to max_count=1 (retention_tolerance did not abort).
	sjRes, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{
		Kind:    objects.KindSchedulerJob,
		Filters: map[string]any{objects.FieldKeyStatus: objects.ObjectStatusError},
	})
	if err != nil {
		t.Fatalf("List error scheduler_job: %v", err)
	}
	if len(sjRes.Objects) != 0 {
		t.Fatalf("expected error scheduler_jobs to be cleaned up, got %d", len(sjRes.Objects))
	}
}

func TestIssue3858_ChangeJournalMetricDoesNotAllowAuditEventDeletion(t *testing.T) {
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	ctx := storagepkg.WithCLIOperation(context.Background())

	const totalEvents = 6
	oldTime := time.Now().UTC().Add(-200 * time.Hour)
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-CJ", totalEvents, oldTime)

	// Seed a change_journal_aggregation metric covering the same window: must NOT authorize audit_event deletion.
	seedIssue3858AuditAggregationMetric(
		t, ctx, sp, secCtx,
		"AAM-3858-CJ-ONLY",
		storagepkg.ChangeJournalAggregationMetricSource,
		oldTime.Add(-time.Hour),
		oldTime.Add(time.Hour),
	)

	writeIssue3858RetentionConfig(t, projectRoot, `kinds:
  audit_event:
    archive_after: "72h"
    cleanup_after: "168h"
    max_count: 2
    protect_statuses: ["pending"]
`)

	listedBefore, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("List before Execute: %v", err)
	}

	handler := NewRetentionToleranceHandler(sp, projectRoot)
	handler.(*RetentionToleranceHandler).SetProgressFunc(func(msg string) { t.Logf("[progress] %s", msg) })
	job := &ScheduledJob{
		ID:      "SCH-retention-tolerance",
		JobType: objects.FieldKeyRetentionTolerance,
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	listedAfter, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("List audit_event: %v", err)
	}
	if len(listedAfter.Objects) != len(listedBefore.Objects) {
		t.Fatalf("expected all %d audit_events preserved when only change_journal_aggregation metric exists, got %d", len(listedBefore.Objects), len(listedAfter.Objects))
	}
}

func TestIssue3858_CleanupJobPreservesAuditEventStreams(t *testing.T) {
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	ctx := storagepkg.WithCLIOperation(context.Background())
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	const totalEvents = 5
	oldTime := time.Now().UTC().Add(-200 * time.Hour)
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-CLN", totalEvents, oldTime)

	cleanupDir := filepath.Join(projectRoot, paths.ProjectDataDir, "cleanup")
	if err := fileutil.MkdirAll(cleanupDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cleanup dir: %v", err)
	}
	cleanupYAML := `working_directory: "."
steps:
  - type: reap_temp_files
    older_than: 1m
  - type: reap_stale_locks
    older_than: 1m
  - type: enforce_log_retention
    max_age: 1h
    max_size_bytes: 1024
  - type: reap_orphaned_processes
`
	if err := fileutil.WriteFile(filepath.Join(cleanupDir, "config.yaml"), []byte(cleanupYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write cleanup config: %v", err)
	}

	handler := NewCleanupConfigHandlerWithStorage(projectRoot, logger, sp)
	job := &ScheduledJob{
		ID:      "SCH-cleanup",
		JobType: JobTypeCleanup,
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("SCH-cleanup Execute failed: %v", err)
	}

	listed, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("List audit_event: %v", err)
	}
	if len(listed.Objects) < totalEvents {
		t.Fatalf("expected at least %d audit_events preserved after SCH-cleanup, got %d", totalEvents, len(listed.Objects))
	}
	if segFiles := countAuditEventStreamFiles(t, projectRoot); segFiles == 0 {
		t.Fatalf("expected audit_event stream files preserved after SCH-cleanup")
	}
}

func TestIssue3858_AuditAggregationSessionNeverDeletesUnaggregatedEvents(t *testing.T) {
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	ctx := storagepkg.WithCLIOperation(context.Background())
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	const totalEvents = 5
	oldTime := time.Now().UTC().Add(-48 * time.Hour)
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-SESS", totalEvents, oldTime)

	handler := NewAuditAggregationHandlerWithProjectRoot(sp, projectRoot).(*AuditAggregationHandler)
	handler.logger = logger
	session := &auditAggregationSession{
		handler:             handler,
		ctx:                 ctx,
		preAggCtx:           ctx,
		job:                 &ScheduledJob{ID: DefaultAuditEventAggregationSchedulerJobID, MaxRuntimeSeconds: 300},
		secCtx:              secCtx,
		storageCtx:          pkgctx.GetStorageContext(),
		service:             storagepkg.NewAuditAggregationServiceWithBatchSize(sp, 10),
		phaseDurations:      make(map[string]float64),
		windowDuration:      time.Hour,
		deleteAfterDuration: 2 * time.Hour,
		effectiveRetention:  2 * time.Hour,
		deleteEnabled:       true,
		retentionMaxBatches: 5,
		catchUpMaxBatches:   5,
	}

	session.runRetentionFirstPass()
	session.runCatchUp()
	session.runAggressiveCleanup()
	session.runRetentionSecondPass()

	listed, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("List audit_event: %v", err)
	}
	if len(listed.Objects) < totalEvents {
		t.Fatalf("expected at least %d unaggregated audit_events preserved when 0 metrics exist, got %d", totalEvents, len(listed.Objects))
	}
}

func TestIssue3858_RetentionToleranceDeletesOnlyCoveredAuditEventsAfterAggregation(t *testing.T) {
	storagepkg.ResetGlobalHighVolumeEventCacheForTesting()
	t.Cleanup(storagepkg.ResetGlobalHighVolumeEventCacheForTesting)
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	ctx := storagepkg.WithCLIOperation(context.Background())

	coveredTime := time.Now().UTC().Add(-220 * time.Hour)
	uncoveredTime := time.Now().UTC().Add(-190 * time.Hour)

	const coveredCount = 4
	const uncoveredCount = 3
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-COV", coveredCount, coveredTime)
	seedIssue3858AuditEventsInStream(t, projectRoot, "AUD-3858-UNCOV", uncoveredCount, uncoveredTime)

	// Cover only the first group [coveredTime - 1h, coveredTime + 1h].
	seedIssue3858AuditAggregationMetric(
		t, ctx, sp, secCtx,
		"AAM-3858-COV-1",
		storagepkg.AuditAggregationMetricSource,
		coveredTime.Add(-time.Hour),
		coveredTime.Add(time.Hour),
	)
	if err := storagepkg.EnsureHighVolumeEventCacheReady(ctx, projectRoot, sp, true); err != nil {
		t.Fatalf("EnsureHighVolumeEventCacheReady: %v", err)
	}

	writeIssue3858RetentionConfig(t, projectRoot, `kinds:
  audit_event:
    cleanup_after: "168h"
    protect_statuses: ["pending"]
`)

	handler := NewRetentionToleranceHandler(sp, projectRoot)
	handler.(*RetentionToleranceHandler).SetProgressFunc(func(msg string) { t.Logf("[progress] %s", msg) })
	job := &ScheduledJob{
		ID:      "SCH-retention-tolerance",
		JobType: objects.FieldKeyRetentionTolerance,
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	remaining, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{
		Kind: objects.KindAuditEvent,
	})
	if err != nil {
		t.Fatalf("List remaining audit_event: %v", err)
	}
	cov, covOK := loadAuditAggregationCoverage(ctx, sp, secCtx, pkgctx.GetStorageContext())
	t.Logf("DeletesOnlyCovered: ok=%v cov=%+v remaining=%d", covOK, cov, len(remaining.Objects))
	for _, obj := range remaining.Objects {
		id := objects.GetString(obj, objects.FieldKeyID)
		if len(id) >= len("AUD-3858-COV") && id[:len("AUD-3858-COV")] == "AUD-3858-COV" {
			t.Fatalf("expected covered audit_event %q to be deleted, but it remained", id)
		}
	}
	uncoveredRemaining := 0
	for _, obj := range remaining.Objects {
		id := objects.GetString(obj, objects.FieldKeyID)
		if len(id) >= len("AUD-3858-UNCOV") && id[:len("AUD-3858-UNCOV")] == "AUD-3858-UNCOV" {
			uncoveredRemaining++
		}
	}
	if uncoveredRemaining != uncoveredCount {
		t.Fatalf("expected %d uncovered audit_events remaining, got %d (total=%d)", uncoveredCount, uncoveredRemaining, len(remaining.Objects))
	}
}
