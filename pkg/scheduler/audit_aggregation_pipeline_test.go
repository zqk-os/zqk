package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func TestRunAuditAggregationViaPipeline_NilHandler(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	job := &ScheduledJob{ID: "SCH-test", JobType: JobTypeAuditEventAggregation}

	err := RunAuditAggregationViaPipeline(ctx, nil, job)
	if err == nil {
		t.Error("expected error when handler is nil")
	}
}

func TestRunAuditAggregationViaPipeline_NilJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler := &AuditAggregationHandler{logger: nil}

	err := RunAuditAggregationViaPipeline(ctx, handler, nil)
	if err == nil {
		t.Error("expected error when job is nil")
	}
}

func TestRunAuditAggregationViaPipeline_AggregatesOldEventsBeforeRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	sp, err := storagepkg.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer func() {
		_ = sp.Shutdown(context.Background())
	}()

	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	handler := NewAuditAggregationHandler(sp).(*AuditAggregationHandler)
	handler.logger = logger
	handler.projectRoot = tmpDir

	// Seed completed audit events older than both AGGREGATION_WINDOW (1h) and RETENTION_DURATION (2h).
	const seededCount = 3
	oldTime := time.Now().UTC().Add(-3 * time.Hour)
	for i := 1; i <= seededCount; i++ {
		evObj := map[string]any{
			objects.FieldKeyID:            fmt.Sprintf("AUD-issue3858-%d", i),
			objects.FieldKeyKind:          objects.KindAuditEvent,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyStatus:        "completed",
			objects.FieldKeyCreatedAt:     oldTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			"action":                      "test_retention_order",
		}
		if err := sp.Create(ctx, secCtx, evObj); err != nil {
			t.Fatalf("failed to seed audit event %d: %v", i, err)
		}
	}

	job := &ScheduledJob{
		ID:      "SCH-audit-event-aggregation",
		JobType: JobTypeAuditEventAggregation,
		EnvironmentVariables: map[string]string{
			EnvKeyAggregationWindow: "1h",
			EnvKeyRetentionDuration: "2h",
			EnvKeyDeleteEnabled:     "true",
		},
		MaxRuntimeSeconds: 300,
	}

	if err := RunAuditAggregationViaPipeline(ctx, handler, job); err != nil {
		t.Fatalf("RunAuditAggregationViaPipeline failed: %v", err)
	}

	// Verify an audit_aggregation_metric summary was created covering the old events.
	metricsRes, err := sp.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{
		Kind: objects.KindAuditAggregationMetric,
	})
	if err != nil {
		t.Fatalf("failed to list audit_aggregation_metric: %v", err)
	}
	if metricsRes == nil || len(metricsRes.Objects) == 0 {
		t.Fatalf("expected at least 1 audit_aggregation_metric summarizing old events, got 0 (retention deleted before aggregation)")
	}

	totalSummarized := 0
	for _, m := range metricsRes.Objects {
		if cnt, ok := m["event_count"].(int); ok {
			totalSummarized += cnt
		} else if cntF, ok := m["event_count"].(float64); ok {
			totalSummarized += int(cntF)
		}
	}
	if totalSummarized < seededCount {
		t.Fatalf("expected at least %d summarized events across metrics, got %d", seededCount, totalSummarized)
	}

	// Verify the seeded old events were deleted after aggregation.
	seededIDs := make([]string, 0, seededCount)
	for i := 1; i <= seededCount; i++ {
		seededIDs = append(seededIDs, fmt.Sprintf("AUD-issue3858-%d", i))
	}
	remainingRes, err := sp.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{
		Kind: objects.KindAuditEvent,
		Filters: map[string]any{
			objects.FieldKeyID: map[string]any{"$in": seededIDs},
		},
	})
	if err != nil {
		t.Fatalf("failed to list remaining seeded audit_event objects: %v", err)
	}
	if remainingRes != nil && len(remainingRes.Objects) != 0 {
		t.Fatalf("expected 0 remaining seeded audit_event objects after aggregation + delete, got %d", len(remainingRes.Objects))
	}
}

func TestDetermineEffectiveRetention_DoesNotShortenForHighEventCounts(t *testing.T) {
	t.Parallel()

	configured := 24 * time.Hour
	for _, count := range []int{5001, 20001, 100001} {
		store := &wave2AuditMockStorage{
			countByKind: map[string]int{objects.KindAuditEvent: count},
		}
		s := newWave2AuditSession(t, context.Background(), store, nil)
		s.deleteAfterDuration = configured
		s.determineEffectiveRetention()
		if s.effectiveRetention != configured {
			t.Fatalf("count=%d: effectiveRetention=%v, want %v (must not silently shorten)", count, s.effectiveRetention, configured)
		}
	}
}
