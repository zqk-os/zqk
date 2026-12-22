package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

func TestReleaseCoverageExtraAuditAggregationExecution(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	old := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	for i := 1; i <= 6; i++ {
		obj := map[string]any{
			"id":         fmt.Sprintf("AUD-aggregation-%d", i),
			"kind":       objects.KindAuditEvent,
			"event_type": "object_update",
			"created_at": old,
			"status":     "completed",
		}
		if err := store.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("create audit event %d: %v", i, err)
		}
	}
	if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(root); queue != nil {
		if err := queue.FlushKind(objects.KindAuditEvent, 5*time.Second); err != nil {
			t.Fatalf("flush audit index: %v", err)
		}
	}

	handler := NewAuditAggregationHandlerWithProjectRoot(store, root)
	job := &ScheduledJob{
		ID: "SCH-audit-aggregation-coverage",
		EnvironmentVariables: map[string]string{
			EnvKeyAggregationWindow: "72h",
			EnvKeyRetentionDuration: "1h",
			EnvKeyBatchSize:         "3",
			EnvKeyArchiveEnabled:    "true",
			EnvKeyDeleteEnabled:     "1",
		},
		MaxRuntimeSeconds: 120,
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("audit aggregation execution: %v", err)
	}

	archiveJob := &ScheduledJob{
		ID: "SCH-audit-aggregation-archive",
		EnvironmentVariables: map[string]string{
			EnvKeyAggregationWindow: "invalid",
			EnvKeyDeleteAfterDays:   "3h",
			EnvKeyBatchSize:         "invalid",
			EnvKeyArchiveEnabled:    "1",
		},
	}
	if err := handler.Execute(ctx, archiveJob); err != nil {
		t.Fatalf("archive-only audit aggregation execution: %v", err)
	}

	if _, err := store.Count(ctx, secCtx, storagepkg.ListFilter{Kind: objects.KindAuditAggregationMetric}); err != nil {
		t.Fatalf("count aggregation metrics: %v", err)
	}
}

func TestReleaseCoverageExtraAuditAggregationConfiguration(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	handler := NewAuditAggregationHandlerWithProjectRoot(store, root).(*AuditAggregationHandler)
	session := &auditAggregationSession{
		handler: handler,
		ctx:     context.Background(),
		job: &ScheduledJob{
			ID: "SCH-audit-config",
			EnvironmentVariables: map[string]string{
				EnvKeyAggregationWindow: "30m",
				EnvKeyRetentionDuration: "4h",
				EnvKeyBatchSize:         "7",
				EnvKeyArchiveEnabled:    "true",
			},
		},
		phaseDurations: map[string]float64{},
	}
	if err := session.loadConfiguration(); err != nil {
		t.Fatalf("load configuration: %v", err)
	}
	defer session.cleanup()
	if session.batchSize != 7 || session.windowDuration != 30*time.Minute || session.deleteAfterDuration != 4*time.Hour || !session.archiveEnabled || session.deleteEnabled {
		t.Fatalf("configuration = batch %d window %s retention %s archive %v delete %v",
			session.batchSize, session.windowDuration, session.deleteAfterDuration, session.archiveEnabled, session.deleteEnabled)
	}

	deadlineCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	session.ctx = deadlineCtx
	session.setupPhaseContexts()
	if session.catchUpMaxBatches != 8 || session.retentionMaxBatches != 6 {
		t.Fatalf("deadline batch caps = catch-up %d retention %d", session.catchUpMaxBatches, session.retentionMaxBatches)
	}
	if !session.hasTimeRemaining() {
		t.Fatal("deadline with 30 minutes remaining reported no time")
	}
	session.determineEffectiveRetention()
	if session.effectiveRetention != 4*time.Hour {
		t.Fatalf("effective retention = %s", session.effectiveRetention)
	}
	if session.retentionOutcomeFields == nil {
		t.Fatal("retention outcome fields were not recorded")
	}
}
