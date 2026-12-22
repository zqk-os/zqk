package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

func TestReleaseCoverageExtraMetricsCleanupAndChangeJournalAggregation(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	if err := store.Create(ctx, secCtx, map[string]any{
		"id": "BST-metrics-source", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": true,
	}); err != nil {
		t.Fatalf("create source object: %v", err)
	}
	if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(root); queue != nil {
		for _, kind := range []string{objects.KindChangeJournalEntry, objects.KindAuditEvent} {
			if err := queue.FlushKind(kind, 5*time.Second); err != nil {
				t.Fatalf("flush %s: %v", kind, err)
			}
		}
	}

	journal := NewChangeJournalAggregationHandler(store)
	if err := journal.Execute(ctx, &ScheduledJob{
		ID: "SCH-change-journal-aggregation",
		EnvironmentVariables: map[string]string{
			EnvKeyAggregationWindow: "72h",
			EnvKeyBatchSize:         "5",
		},
	}); err != nil {
		t.Fatalf("change journal aggregation: %v", err)
	}

	aggregationCleanup := NewAggregationMetricsCleanupHandler(store)
	if err := aggregationCleanup.Execute(ctx, &ScheduledJob{
		ID:                   "SCH-aggregation-cleanup-skip",
		EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "0"},
	}); err != nil {
		t.Fatalf("aggregation cleanup with zero retention: %v", err)
	}
	if err := aggregationCleanup.Execute(ctx, &ScheduledJob{
		ID:                   "SCH-aggregation-cleanup",
		EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "1"},
	}); err != nil {
		t.Fatalf("aggregation metrics cleanup: %v", err)
	}
	if err := aggregationCleanup.Execute(ctx, &ScheduledJob{
		ID:                   "SCH-aggregation-cleanup-future",
		EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "-0"},
	}); err != nil {
		t.Fatalf("aggregation cleanup with invalid retention: %v", err)
	}

	generic := NewGenericMetricsCleanupHandler(store)
	err = generic.Execute(ctx, &ScheduledJob{ID: "SCH-generic-cleanup-missing-kind"})
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("generic cleanup without metric kind error = %v", err)
	}
	if err := generic.Execute(ctx, &ScheduledJob{
		ID: "SCH-generic-cleanup-skip",
		EnvironmentVariables: map[string]string{
			EnvKeyMetricKind:    objects.KindAuditAggregationMetric,
			EnvKeyRetentionDays: "0",
		},
	}); err != nil {
		t.Fatalf("generic cleanup with zero retention: %v", err)
	}
	for _, kind := range []string{objects.KindAuditAggregationMetric, objects.KindChangeJournalEntry, objects.KindAuditEvent} {
		if err := generic.Execute(ctx, &ScheduledJob{
			ID: "SCH-generic-cleanup-" + kind,
			EnvironmentVariables: map[string]string{
				EnvKeyMetricKind:        kind,
				EnvKeyRetentionDuration: "24h",
			},
		}); err != nil {
			t.Fatalf("generic cleanup for %s: %v", kind, err)
		}
	}

	if days := retentionDaysFromJobEnv(map[string]string{EnvKeyRetentionDays: "invalid"}, 9); days != 9 {
		t.Fatalf("invalid retention days = %d, want default 9", days)
	}
	if days := retentionDaysFromJobEnv(map[string]string{EnvKeyRetentionDuration: "72h"}, 9); days != 3 {
		t.Fatalf("retention duration = %d days, want 3", days)
	}
	if days := retentionDaysFromJobEnv(nil, 4); days != 4 {
		t.Fatalf("nil retention environment = %d, want 4", days)
	}
}
