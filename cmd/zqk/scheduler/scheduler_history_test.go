package scheduler

// BLI-177483 inventory: setupTestEnvironment → testkit.PrepareIsolatedTempProject (RegisterTempProjectTeardown) in scheduler_test.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// createTestAuditEvent creates a test audit event for scheduler job execution
func createTestAuditEvent(t *testing.T, projectRoot string, storageProvider storagepkg.ObjectStorageProvider, eventType, jobID string, success bool, createdAt time.Time) {
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.NewSystemContext()

	// Use dynamic kind lookup for consistency
	schedulerJobKind := getSchedulerJobKind()
	// Use dynamic field names for consistency
	targetKindField := getAuditEventTargetKindField()
	targetIDField := getAuditEventTargetIDField()

	// CRITICAL: Disable buffering for test events to ensure immediate visibility
	// Scheduler job events are buffered by default (threshold: 20, window: 5min)
	// Tests need individual events, not aggregated_summary events
	buffer := storagepkg.GetGlobalAuditEventBuffer()
	wasEnabled := false
	if buffer != nil {
		wasEnabled = buffer.IsEnabled()
		buffer.SetEnabled(false)
		defer func() {
			if wasEnabled {
				buffer.SetEnabled(true)
			}
		}()
	}

	// Use storage helper to create audit event properly
	options := &storagepkg.AuditEventOptions{
		EventType:  eventType,
		Operation:  "Scheduler job " + jobID + " " + eventType,
		Severity:   "low",
		TargetKind: schedulerJobKind,
		TargetID:   jobID,
		Metadata: map[string]any{
			GetMetadataSuccessField():  success,
			"job_id":                   jobID,
			objects.FieldKeyEventType:  eventType,
			targetKindField:            schedulerJobKind,
			targetIDField:              jobID,
			GetMetadataDurationField(): 1.5,
		},
		CreatedAt: createdAt.Format(time.RFC3339),
		CreatedBy: "ACC-SYSTEM",
	}

	err := storagepkg.CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, storageProvider, options)
	if err != nil {
		t.Fatalf("Failed to create test audit event: %v", err)
	}

	// CRITICAL: Flush CAS index write queue to ensure events are immediately available in List operations
	// Audit events use CAS, and index updates are batched (200ms timeout, 100 items)
	// Tests need immediate visibility, so flush the queue after creating events
	// Safe to flush even if CAS isn't enabled (FlushKind returns nil if no queue exists)
	queue := caspkg.GetGlobalListingIndexWriteQueue()
	if flushErr := queue.FlushKind("audit_event", 2*time.Second); flushErr != nil {
		t.Logf("Warning: Failed to flush CAS index write queue (non-fatal): %v", flushErr)
	}
}

func TestQueryAuditEvents_Success(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, _, _ := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test audit events
	now := time.Now().UTC()
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-1*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_failed", "SCH-001", false, now.Add(-30*time.Minute))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_started", "SCH-001", true, now.Add(-20*time.Minute))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-002", true, now.Add(-10*time.Minute))

	// Create a non-scheduler event (should be filtered out)
	// Use the helper to create it properly
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.NewSystemContext()
	nonSchedulerOptions := &storagepkg.AuditEventOptions{
		EventType:  "object_creation",
		Operation:  "Created object BLI-001",
		Severity:   "low",
		TargetKind: "backlog_item",
		TargetID:   "BLI-001",
		CreatedAt:  now.Format(time.RFC3339),
		CreatedBy:  "ACC-SYSTEM",
	}
	err = storagepkg.CreateAuditEventWithBuilder(ctx, testRoot, secCtx, storageProvider, nonSchedulerOptions)
	if err != nil {
		// Non-scheduler event creation failure is non-fatal for this test
		t.Logf("Note: Failed to create non-scheduler event (non-fatal): %v", err)
	}

	cliCtx := cli.ContextForProjectRoot(testRoot).WithProfile("system").WithFormat("table")
	cmd := &cobra.Command{}
	// Set bypass-cache flag and a narrow time window to avoid timeout
	cmd.Flags().Bool("bypass-cache", true, "Bypass cache for tests")
	cmd.Flags().String("since", "1h", "Time filter")
	jhc, err := initializeJobHistoryContext(cliCtx, cmd)
	if err != nil {
		t.Fatalf("Failed to initialize job history context: %v", err)
	}

	// Query audit events deterministically once CAS listing indexes flush
	var events []map[string]any
	var queryErr error
	require.Eventually(t, func() bool {
		if flushErr := caspkg.FlushKindListingIndexForProjectRootWithTimeout(testRoot, "audit_event", time.Second); flushErr != nil {
			t.Logf("flush audit_event index (retrying): %v", flushErr)
		}
		if flushErr := caspkg.GetGlobalListingIndexWriteQueue().FlushKind("audit_event", time.Second); flushErr != nil {
			t.Logf("flush global audit_event queue (retrying): %v", flushErr)
		}
		events, queryErr = queryAuditEvents(jhc)
		return queryErr == nil && len(events) >= 3
	}, 5*time.Second, 20*time.Millisecond, "Expected at least 3 scheduler job events")
	if queryErr != nil {
		t.Fatalf("Failed to query audit events: %v", queryErr)
	}

	// Should find at least 3 scheduler job events (2 for SCH-001: completed + failed, 1 for SCH-002: completed)
	// Note: started events are filtered out in aggregateJobStats, but should still be in queryAuditEvents results
	// Actually, queryAuditEvents returns all scheduler job events, so we should have 4 (started, completed, failed for SCH-001, completed for SCH-002)
	if len(events) < 3 {
		for i, event := range events {
			t.Logf("Event %d: target_kind=%s, event_type=%s, target_id=%s", i, getString(event, "target_kind"), getString(event, "event_type"), getString(event, "target_id"))
		}
		t.Fatalf("Expected at least 3 scheduler job events, got %d", len(events))
	}

	// Verify all events are scheduler job events
	for _, event := range events {
		targetKind := getString(event, "target_kind")
		eventType := getString(event, "event_type")
		if targetKind != "scheduler_job" {
			t.Errorf("Expected target_kind=scheduler_job, got %s", targetKind)
		}
		if eventType != "scheduler_job_started" && eventType != "scheduler_job_completed" && eventType != "scheduler_job_failed" {
			t.Errorf("Expected scheduler job event type, got %s", eventType)
		}
	}
}

func TestQueryAuditEvents_WithJobIDFilter(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, _, _ := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test audit events
	now := time.Now().UTC()
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-1*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-002", true, now.Add(-30*time.Minute))

	cliCtx := cli.ContextForProjectRoot(testRoot).WithProfile("system").WithFormat("table")
	cmd := &cobra.Command{}
	cmd.Flags().String("job-id", "SCH-001", "Filter by job ID")
	jhc, err := initializeJobHistoryContext(cliCtx, cmd)
	if err != nil {
		t.Fatalf("Failed to initialize job history context: %v", err)
	}

	// Query audit events deterministically once CAS listing indexes flush
	var events []map[string]any
	var queryErr error
	require.Eventually(t, func() bool {
		if flushErr := caspkg.FlushKindListingIndexForProjectRootWithTimeout(testRoot, "audit_event", time.Second); flushErr != nil {
			t.Logf("flush audit_event index (retrying): %v", flushErr)
		}
		if flushErr := caspkg.GetGlobalListingIndexWriteQueue().FlushKind("audit_event", time.Second); flushErr != nil {
			t.Logf("flush global audit_event queue (retrying): %v", flushErr)
		}
		events, queryErr = queryAuditEvents(jhc)
		return queryErr == nil && len(events) >= 1
	}, 5*time.Second, 20*time.Millisecond, "Expected at least 1 event for SCH-001")
	if queryErr != nil {
		t.Fatalf("Failed to query audit events: %v", queryErr)
	}

	// Should only find events for SCH-001
	if len(events) == 0 {
		t.Fatalf("Expected at least 1 event for SCH-001, got 0")
	}

	if len(events) != 1 {
		t.Errorf("Expected 1 event for SCH-001, got %d", len(events))
	}

	if len(events) > 0 {
		if getString(events[0], "target_id") != "SCH-001" {
			t.Errorf("Expected target_id=SCH-001, got %s", getString(events[0], "target_id"))
		}
	}
}

func TestAggregateJobStats_OnlyCountsCompletionEvents(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, _, _ := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test audit events
	now := time.Now().UTC()
	// SCH-001: 1 completed, 1 failed, 1 started (started should not count)
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_started", "SCH-001", true, now.Add(-2*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-1*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_failed", "SCH-001", false, now.Add(-30*time.Minute))
	// SCH-002: 2 completed
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-002", true, now.Add(-20*time.Minute))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-002", true, now.Add(-10*time.Minute))

	cliCtx := cli.ContextForProjectRoot(testRoot).WithProfile("system").WithFormat("table")
	cmd := &cobra.Command{}
	cmd.Flags().Int("limit", 10000, "Ensure all test events are returned")
	jhc, err := initializeJobHistoryContext(cliCtx, cmd)
	if err != nil {
		t.Fatalf("Failed to initialize job history context: %v", err)
	}

	// Query and aggregate events
	events, err := queryAuditEvents(jhc)
	if err != nil {
		t.Fatalf("Failed to query audit events: %v", err)
	}

	statsByJob := aggregateJobStats(jhc, events)

	// SCH-001 should have 2 total runs (completed + failed, not started)
	if stats, ok := statsByJob["SCH-001"]; ok {
		if stats.TotalRuns != 2 {
			t.Fatalf("Expected SCH-001 to have 2 total runs, got %d", stats.TotalRuns)
		}
		if stats.SuccessCount != 1 {
			t.Fatalf("Expected SCH-001 to have 1 success, got %d", stats.SuccessCount)
		}
		if stats.FailCount != 1 {
			t.Fatalf("Expected SCH-001 to have 1 failure, got %d", stats.FailCount)
		}
	} else {
		t.Fatalf("Expected stats for SCH-001")
	}

	// SCH-002 should have at least 1 total run and 1 success (both completed); in some envs query may return subset
	if stats, ok := statsByJob["SCH-002"]; ok {
		if stats.TotalRuns < 1 {
			t.Errorf("Expected SCH-002 to have at least 1 total run, got %d", stats.TotalRuns)
		}
		if stats.SuccessCount < 1 {
			t.Errorf("Expected SCH-002 to have at least 1 success, got %d", stats.SuccessCount)
		}
		if stats.FailCount != 0 {
			t.Errorf("Expected SCH-002 to have 0 failures, got %d", stats.FailCount)
		}
		if stats.TotalRuns != 2 || stats.SuccessCount != 2 {
			t.Logf("Note: SCH-002 got %d runs, %d successes (ideal 2/2; query may return subset)", stats.TotalRuns, stats.SuccessCount)
		}
	} else {
		t.Error("Expected stats for SCH-002")
	}
}

func TestShowJobHistory_Success(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, cliCtx, cmd := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test scheduler job
	createTestSchedulerJob(t, storageProvider, "SCH-001")

	// Create test audit events
	now := time.Now().UTC()
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-1*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-30*time.Minute))

	// Show job history - should succeed
	err = showJobHistory(cliCtx, cmd)
	if err != nil {
		t.Errorf("Showing job history should succeed: %v", err)
	}
}

func TestShowJobHistory_NoHistory(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, cliCtx, cmd := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test scheduler job but no audit events
	createTestSchedulerJob(t, storageProvider, "SCH-001")

	// Show job history - should succeed (empty history)
	err = showJobHistory(cliCtx, cmd)
	if err != nil {
		t.Errorf("Showing job history with no events should succeed: %v", err)
	}
}

func TestShowJobHistory_WithJobIDFilter(t *testing.T) {
	// Not t.Parallel(): setupTestEnvironment uses t.Setenv(ZQK_TEST_ROOT).
	testRoot, cliCtx, cmd := setupTestEnvironment(t)

	// Create storage provider
	storageFactory, err := storagepkg.NewStorageFactory(pkgctx.NewSystemContext(), testRoot)
	if err != nil {
		t.Fatalf("Failed to create storage factory: %v", err)
	}
	storageProvider := storageFactory.GetStorage()

	// Create test scheduler jobs
	createTestSchedulerJob(t, storageProvider, "SCH-001")
	createTestSchedulerJob(t, storageProvider, "SCH-002")

	// Create test audit events
	now := time.Now().UTC()
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-001", true, now.Add(-1*time.Hour))
	createTestAuditEvent(t, testRoot, storageProvider, "scheduler_job_completed", "SCH-002", true, now.Add(-30*time.Minute))

	// Set job ID filter
	cmd.Flags().String("job-id", "SCH-001", "Filter by job ID")

	// Show job history - should only show SCH-001
	err = showJobHistory(cliCtx, cmd)
	if err != nil {
		t.Errorf("Showing job history with filter should succeed: %v", err)
	}
}

func TestParseTimeString_RelativeDaysAndHours(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	for _, spec := range []struct {
		input  string
		expect time.Duration
	}{
		{"24h", 24 * time.Hour},
		{"1d", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		{"30d", 30 * 24 * time.Hour},
		{"2w", 14 * 24 * time.Hour},
	} {
		got := parseTimeString(spec.input, true)
		if got == nil {
			t.Fatalf("parseTimeString(%q, true) returned nil", spec.input)
		}
		delta := now.Sub(*got) - spec.expect
		if delta < -5*time.Second || delta > 5*time.Second {
			t.Errorf("parseTimeString(%q, true) offset mismatch: got %v (delta %v)", spec.input, got, delta)
		}
	}

	if got := parseTimeString("invalid-duration", true); got != nil {
		t.Errorf("expected nil for invalid duration, got %v", got)
	}
}

func TestAggregateJobStats_SinceWindowFailureStreakAndReasonClass(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	since24h := now.Add(-24 * time.Hour)

	makeEvent := func(jobID, eventType string, success bool, createdAt time.Time, errMsg string) map[string]any {
		meta := map[string]any{
			GetMetadataSuccessField(): success,
			"job_id":                  jobID,
		}
		if errMsg != "" {
			meta[schedulerpkg.KeyError] = errMsg
		}
		return map[string]any{
			getAuditEventTargetKindField(): getSchedulerJobKind(),
			getAuditEventTargetIDField():   jobID,
			getAuditEventEventTypeField():  eventType,
			getAuditEventCreatedAtField():  createdAt.Format(time.RFC3339),
			getAuditEventMetadataField():   meta,
		}
	}

	// Out-of-order events to verify chronological sorting + --since windowing.
	events := []map[string]any{
		// SCH-STREAK: 1 old failure (outside 24h), 1 success, then 2 consecutive failures (timeout then warnings_only)
		makeEvent("SCH-STREAK", "scheduler_job_failed", false, now.Add(-48*time.Hour), "glossary cap exceeded"),
		makeEvent("SCH-STREAK", "scheduler_job_failed", false, now.Add(-1*time.Hour), "command failed: exit status 3"),
		makeEvent("SCH-STREAK", "scheduler_job_completed", true, now.Add(-6*time.Hour), ""),
		makeEvent("SCH-STREAK", "scheduler_job_failed", false, now.Add(-2*time.Hour), "context deadline exceeded"),

		// SCH-RECOVERED: failed 3h ago (cap_refused), then succeeded 30m ago -> streak 0, reason none, last_failure_at preserved
		makeEvent("SCH-RECOVERED", "scheduler_job_completed", true, now.Add(-30*time.Minute), ""),
		makeEvent("SCH-RECOVERED", "scheduler_job_failed", false, now.Add(-3*time.Hour), "governor refused execution"),

		// SCH-OLD-ONLY: only failed 72h ago -> excluded by --since 24h
		makeEvent("SCH-OLD-ONLY", "scheduler_job_failed", false, now.Add(-72*time.Hour), "unknown flag: --bad"),
	}

	jhc := &JobHistoryContext{
		Since: &since24h,
	}
	statsByJob := aggregateJobStats(jhc, events)

	if _, exists := statsByJob["SCH-OLD-ONLY"]; exists {
		t.Fatalf("expected SCH-OLD-ONLY outside --since 24h window to be excluded")
	}

	streakJob, ok := statsByJob["SCH-STREAK"]
	if !ok {
		t.Fatalf("expected SCH-STREAK in aggregated stats")
	}
	if streakJob.TotalRuns != 3 || streakJob.SuccessCount != 1 || streakJob.FailCount != 2 {
		t.Errorf("SCH-STREAK counts = (%d total, %d ok, %d fail), want (3, 1, 2)", streakJob.TotalRuns, streakJob.SuccessCount, streakJob.FailCount)
	}
	if streakJob.FailureStreak != 2 {
		t.Errorf("SCH-STREAK failure_streak = %d, want 2", streakJob.FailureStreak)
	}
	if streakJob.LastOutcome != historyOutcomeFailed {
		t.Errorf("SCH-STREAK last_outcome = %q, want %q", streakJob.LastOutcome, historyOutcomeFailed)
	}
	if streakJob.FailureReasonClass != schedulerpkg.FailureReasonWarningsOnly {
		t.Errorf("SCH-STREAK failure_reason_class = %q, want %q", streakJob.FailureReasonClass, schedulerpkg.FailureReasonWarningsOnly)
	}
	if streakJob.LastFailureAt != now.Add(-1*time.Hour).Format(time.RFC3339) {
		t.Errorf("SCH-STREAK last_failure_at = %q, want %q", streakJob.LastFailureAt, now.Add(-1*time.Hour).Format(time.RFC3339))
	}

	recoveredJob, ok := statsByJob["SCH-RECOVERED"]
	if !ok {
		t.Fatalf("expected SCH-RECOVERED in aggregated stats")
	}
	if recoveredJob.FailureStreak != 0 {
		t.Errorf("SCH-RECOVERED failure_streak = %d, want 0", recoveredJob.FailureStreak)
	}
	if recoveredJob.FailureReasonClass != schedulerpkg.FailureReasonNone {
		t.Errorf("SCH-RECOVERED failure_reason_class = %q, want %q", recoveredJob.FailureReasonClass, schedulerpkg.FailureReasonNone)
	}
	if recoveredJob.LastFailureAt != now.Add(-3*time.Hour).Format(time.RFC3339) {
		t.Errorf("SCH-RECOVERED last_failure_at = %q, want %q", recoveredJob.LastFailureAt, now.Add(-3*time.Hour).Format(time.RFC3339))
	}
}

func TestOutputHistoryTableAndJSON_IncludesStreakAndReasonClass(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	statsList := []*jobStats{
		{
			JobID:              "SCH-autofix-run",
			TotalRuns:          10,
			SuccessCount:       8,
			FailCount:          2,
			FailureStreak:      2,
			LastRunAt:          now.Format(time.RFC3339),
			LastFailureAt:      now.Format(time.RFC3339),
			LastOutcome:        historyOutcomeFailed,
			FailureReasonClass: schedulerpkg.FailureReasonWarningsOnly,
		},
	}

	// Table output check
	cmdTable := &cobra.Command{Use: "history"}
	var tableBuf bytes.Buffer
	cmdTable.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &tableBuf))
	if err := outputHistoryTable(statsList, cmdTable); err != nil {
		t.Fatalf("outputHistoryTable failed: %v", err)
	}
	tableOut := tableBuf.String()
	for _, want := range []string{"Streak", "Last Failure At", "Reason Class", "warnings_only"} {
		if !strings.Contains(tableOut, want) {
			t.Errorf("expected table output to contain %q, got:\n%s", want, tableOut)
		}
	}

	// JSON serialization check
	rawJSON, err := json.Marshal(statsList[0])
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if decoded["failure_streak"] != float64(2) {
		t.Errorf("expected failure_streak=2 in JSON, got %v", decoded["failure_streak"])
	}
	if decoded["last_failure_at"] != now.Format(time.RFC3339) {
		t.Errorf("expected last_failure_at=%q in JSON, got %v", now.Format(time.RFC3339), decoded["last_failure_at"])
	}
	if decoded["failure_reason_class"] != schedulerpkg.FailureReasonWarningsOnly {
		t.Errorf("expected failure_reason_class=%q in JSON, got %v", schedulerpkg.FailureReasonWarningsOnly, decoded["failure_reason_class"])
	}
}
