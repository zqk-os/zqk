package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type wave1RetentionStorageStub struct {
	storagepkg.NoopObjectStorage
	mu           sync.Mutex
	countVal     int
	countErr     error
	listFn       func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error)
	readFn       func(id string) (map[string]any, error)
	bulkDeleteFn func(ids []string, force bool) (*storagepkg.BulkResult, error)
	deletedIDs   []string
	listCalls    int
}

func newWave1RetentionStub() *wave1RetentionStorageStub {
	return &wave1RetentionStorageStub{}
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave1RetentionStorageStub) Count(_ context.Context, _ *pkgctx.SecurityContext, _ storagepkg.ListFilter) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countVal, s.countErr
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave1RetentionStorageStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ wave1StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if filter.Kind == objects.KindAuditAggregationMetric {
		return &storagepkg.QueryResult{
			Objects: []map[string]any{{
				objects.FieldKeyID:                     "AAM-wave1-cover",
				objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
				objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
				objects.FieldKeyAggregationWindowStart: time.Now().UTC().Add(-365 * 24 * time.Hour).Format(time.RFC3339),
				objects.FieldKeyAggregationWindowEnd:   time.Now().UTC().Add(365 * 24 * time.Hour).Format(time.RFC3339),
			}},
		}, nil
	}
	s.mu.Lock()
	s.listCalls++
	fn := s.listFn
	s.mu.Unlock()
	if fn != nil {
		return fn(filter)
	}
	return &storagepkg.QueryResult{Objects: []map[string]any{}}, nil
}

func (s *wave1RetentionStorageStub) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.mu.Lock()
	fn := s.readFn
	s.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return map[string]any{
		objects.FieldKeyID:        id,
		objects.FieldKeyCreatedAt: time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339),
	}, nil
}

func (s *wave1RetentionStorageStub) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, ids []string, force bool) (*storagepkg.BulkResult, error) {
	s.mu.Lock()
	fn := s.bulkDeleteFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ids, force)
	}
	s.mu.Lock()
	s.deletedIDs = append(s.deletedIDs, ids...)
	s.mu.Unlock()
	return &storagepkg.BulkResult{SuccessCount: len(ids)}, nil
}

type wave1RetentionEnv struct {
	ctx          context.Context
	nonCLICtx    context.Context
	secCtx       *pkgctx.SecurityContext
	nonCLISecCtx *pkgctx.SecurityContext
	storageCtx   wave1StorageCtx
	logger       logging.Logger
	root         string
	oldTime      time.Time
}

func newWave1RetentionEnv(t *testing.T) *wave1RetentionEnv {
	t.Helper()
	return &wave1RetentionEnv{
		ctx:          storagepkg.WithTestHardDelete(context.Background()),
		nonCLICtx:    context.Background(),
		secCtx:       pkgctx.NewSystemSecurityContext(),
		nonCLISecCtx: &pkgctx.SecurityContext{},
		storageCtx:   wave1NewStorageCtx(),
		logger:       logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		root:         t.TempDir(),
		oldTime:      time.Now().UTC().Add(-48 * time.Hour),
	}
}

func wave1CancelAfterFirstBulkDelete(cancel context.CancelFunc) func([]string, bool) (*storagepkg.BulkResult, error) {
	return func(batch []string, _ bool) (*storagepkg.BulkResult, error) {
		cancel()
		time.Sleep(110 * time.Millisecond)
		return &storagepkg.BulkResult{SuccessCount: len(batch)}, nil
	}
}

func wave1PopulateHVCacheEntries(t *testing.T, projectRoot string, entries []*storagepkg.HighVolumeEventCacheEntry) *storagepkg.HighVolumeEventCache {
	t.Helper()
	storagepkg.ResetGlobalHighVolumeEventCacheForTesting()
	t.Cleanup(storagepkg.ResetGlobalHighVolumeEventCacheForTesting)

	const seedDummyID = "AUD-wave1-bootstrap-seed"
	seedStub := newWave1RetentionStub()
	seedStub.listFn = func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
		if filter.Kind == objects.KindAuditEvent {
			return &storagepkg.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyID:        seedDummyID,
						objects.FieldKeyKind:      objects.KindAuditEvent,
						objects.FieldKeyCreatedAt: time.Now().UTC().Format(time.RFC3339),
					},
				},
			}, nil
		}
		return &storagepkg.QueryResult{Objects: []map[string]any{}}, nil
	}
	cache := storagepkg.GetGlobalHighVolumeEventCache()
	if err := cache.BuildCache(context.Background(), projectRoot, seedStub); err != nil {
		t.Fatalf("build HV cache: %v", err)
	}
	cache.Invalidate(seedDummyID)
	for _, e := range entries {
		cache.Set(e)
	}
	if !cache.IsPopulatedForProject(projectRoot) {
		t.Fatalf("expected HV cache populated for %s", projectRoot)
	}
	return cache
}

func wave1SeedFileObjects(t *testing.T, sp storagepkg.ObjectStorageProvider, kind, prefix, status string, count int, age time.Duration) []string {
	t.Helper()
	ctx := pkgctx.WithLifecycleBreakGlass(pkgctx.WithAllowCoreObjectDelete(context.Background()), "wave1-seed")
	secCtx := pkgctx.NewSystemSecurityContext()
	ids := make([]string, 0, count)
	baseTime := time.Now().UTC().Add(-age)
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("%s-%03d", prefix, i)
		ids = append(ids, id)
		obj := map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          kind,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyStatus:        status,
			objects.FieldKeyTitle:         fmt.Sprintf("Wave1 Object %d", i),
			objects.FieldKeyDescription:   fmt.Sprintf("Hermetic wave1 retention seed fixture object %d", i),
			objects.FieldKeyCreatedAt:     baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
		}
		if err := sp.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("seed object %s: %v", id, err)
		}
	}
	return ids
}

func wave1BuildHVEntries(kind, status string, ids []string, ts time.Time) []*storagepkg.HighVolumeEventCacheEntry {
	entries := make([]*storagepkg.HighVolumeEventCacheEntry, 0, len(ids))
	for i, id := range ids {
		entries = append(entries, &storagepkg.HighVolumeEventCacheEntry{
			ID:        id,
			Kind:      kind,
			Status:    status,
			CreatedAt: ts.Add(time.Duration(i) * time.Second),
			Exists:    true,
		})
	}
	return entries
}

func TestWave1_RetentionCleanup_HVCacheFastPath(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("no_entries_older_than_cutoff_returns_zero_without_fallback", func(t *testing.T) {
		wave1PopulateHVCacheEntries(t, env.root, wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusCompleted, []string{"CMD-recent-1"}, time.Now().UTC()))
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}
		got := h.cleanupOldObjects(env.ctx, env.secCtx, env.storageCtx, "SCH-hv-none", objects.KindCommandMetric, time.Now().UTC().Add(-24*time.Hour), nil, 5, 2, 2)
		if got != 0 || stub.listCalls != 0 {
			t.Fatalf("expected 0 deleted and 0 slow-path list calls, got del=%d lists=%d", got, stub.listCalls)
		}
	})

	t.Run("all_protected_returns_zero_without_fallback", func(t *testing.T) {
		wave1PopulateHVCacheEntries(t, env.root, wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusActive, []string{"CMD-prot-1"}, env.oldTime))
		stub := newWave1RetentionStub()
		stub.readFn = func(id string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
		}
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}
		got := h.cleanupOldObjects(env.ctx, env.secCtx, env.storageCtx, "SCH-hv-prot", objects.KindCommandMetric, time.Now().UTC().Add(-1*time.Hour), []string{objects.ObjectStatusActive}, 5, 2, 2)
		if got != 0 || stub.listCalls != 0 {
			t.Fatalf("expected 0 deleted and 0 list calls, got del=%d lists=%d", got, stub.listCalls)
		}
	})

	t.Run("mixed_protected_deletable_phantom_and_interrupt", func(t *testing.T) {
		ids := []string{"CMD-mix-1", "CMD-mix-2", "CMD-mix-3", "CMD-mix-4", "CMD-mix-5"}
		wave1PopulateHVCacheEntries(t, env.root, wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusCompleted, ids, env.oldTime))
		stub := newWave1RetentionStub()
		stub.readFn = func(id string) (map[string]any, error) {
			switch id {
			case "CMD-mix-1":
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
			case "CMD-mix-3", "CMD-mix-4":
				return nil, storagepkg.ErrObjectNotFound
			default:
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: objects.ObjectStatusCompleted, objects.FieldKeyCreatedAt: env.oldTime.Format(time.RFC3339)}, nil
			}
		}
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}
		got := h.cleanupOldObjects(env.ctx, env.secCtx, env.storageCtx, "SCH-hv-mix", objects.KindCommandMetric, time.Now().UTC().Add(-1*time.Hour), []string{objects.ObjectStatusActive}, 2, 1, 2)
		if got != 2 {
			t.Fatalf("expected 2 deleted capped by toDelete=2, got %d", got)
		}

		// Unlimited maxBatches with interrupt firing on batch 2.
		wave1PopulateHVCacheEntries(t, env.root, wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusCompleted, ids, env.oldTime))
		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		gotInt := h.cleanupOldObjects(cancelCtx, env.secCtx, env.storageCtx, "SCH-hv-int", objects.KindCommandMetric, time.Now().UTC().Add(-1*time.Hour), nil, 1, -1, 2)
		if gotInt != 1 {
			t.Fatalf("expected 1 deleted before interrupt break, got %d", gotInt)
		}
	})
}

func TestWave1_RetentionCleanup_HVCacheFileStorage(t *testing.T) {
	env := newWave1RetentionEnv(t)
	sp, tmpDir := wave1SetupFileStorage(t)
	ids := wave1SeedFileObjects(t, sp, objects.KindSchedulerJob, "SCH-wave1-hvfs", objects.ObjectStatusError, 3, 48*time.Hour)
	wave1PopulateHVCacheEntries(t, tmpDir, wave1BuildHVEntries(objects.KindSchedulerJob, objects.ObjectStatusError, ids, env.oldTime))

	h := &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}
	got := h.cleanupOldObjects(env.ctx, env.secCtx, env.storageCtx, "SCH-hv-fs", objects.KindSchedulerJob, time.Now().UTC().Add(-1*time.Hour), []string{objects.ObjectStatusActive}, 2, 2, 2)
	if got != 3 {
		t.Fatalf("expected 3 deleted via FileObjectStorage HV fast path, got %d", got)
	}
}

func newWave1SeededRetentionHandler(t *testing.T, env *wave1RetentionEnv, kind, prefix, status string, count int, age time.Duration) *RetentionToleranceHandler {
	t.Helper()
	sp, tmpDir := wave1SetupCleanCASStorage(t)
	wave1SeedFileObjects(t, sp, kind, prefix, status, count, age)
	return &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}
}

func TestWave1_RetentionCleanup_SlowPathCASAndErrorBranches(t *testing.T) {
	env := newWave1RetentionEnv(t)
	cutoffStr := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)

	t.Run("non_cli_error_and_capped_cas_pagination", func(t *testing.T) {
		h := newWave1SeededRetentionHandler(t, env, objects.KindSchedulerJob, "SCH-wave1-slow", objects.ObjectStatusError, 5, 48*time.Hour)

		// Non-CLI ctx/secCtx triggers FileObjectStorage BulkDeleteOptimized error and breaks cleanly.
		if got := h.cleanupOldObjectsSlowPath(env.nonCLICtx, env.nonCLISecCtx, env.storageCtx, "SCH-slow-delerr", objects.KindSchedulerJob, []string{objects.ObjectStatusActive}, 2, 2, 2, cutoffStr); got != 0 {
			t.Fatalf("expected 0 deleted when BulkDeleteOptimized fails, got %d", got)
		}

		// Positive CAS pagination via cleanupOldObjects -> slow path (HV cache unpopulated) with maxBatches cap.
		firstPass := h.cleanupOldObjects(env.ctx, env.secCtx, env.storageCtx, "SCH-slow-cap", objects.KindSchedulerJob, time.Now().UTC().Add(2*time.Hour), []string{objects.ObjectStatusActive}, 2, 1, 2)
		if firstPass != 2 {
			t.Fatalf("expected 2 deleted on capped CAS slow path, got %d", firstPass)
		}
	})

	t.Run("unlimited_max_batches_clears_all_seeded_objects", func(t *testing.T) {
		h := newWave1SeededRetentionHandler(t, env, objects.KindSchedulerJob, "SCH-wave1-unlim", objects.ObjectStatusError, 3, 48*time.Hour)

		secondPass := h.cleanupOldObjectsSlowPath(env.ctx, env.secCtx, env.storageCtx, "SCH-slow-unlim", objects.KindSchedulerJob, nil, 2, retentionToleranceUnlimitedMaxBatches, 2, cutoffStr)
		if secondPass != 3 {
			t.Fatalf("expected 3 deleted on unlimited CAS slow path, got %d", secondPass)
		}
	})
}

func TestWave1_RetentionCleanup_SlowPathFallbackListLoop(t *testing.T) {
	env := newWave1RetentionEnv(t)
	cutoffStr := time.Now().UTC().Format(time.RFC3339)

	t.Run("empty_ids_bulk_delete_error_and_interrupt", func(t *testing.T) {
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		if got := h.cleanupOldObjectsSlowPath(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-emptyid", objects.KindCommandMetric, nil, 2, 2, 2, cutoffStr); got != 0 {
			t.Fatalf("expected 0 on empty IDs, got %d", got)
		}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "CMD-fb-1", objects.FieldKeyCreatedAt: env.oldTime.Format(time.RFC3339)}}}, nil
		}
		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("fallback bulk delete error")
		}
		if got := h.cleanupOldObjectsSlowPath(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-delerr", objects.KindCommandMetric, nil, 2, retentionToleranceUnlimitedMaxBatches, 2, cutoffStr); got != 0 {
			t.Fatalf("expected 0 on BulkDelete error, got %d", got)
		}

		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		if got := h.cleanupOldObjectsSlowPath(cancelCtx, env.secCtx, env.storageCtx, "SCH-fb-int", objects.KindCommandMetric, nil, 1, 5, 2, cutoffStr); got != 1 {
			t.Fatalf("expected 1 deleted before interrupt break, got %d", got)
		}
	})

	t.Run("partial_delete_stops_loop_and_invalidates_hv_cache", func(t *testing.T) {
		stub := newWave1RetentionStub()
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{
				Objects: []map[string]any{
					{objects.FieldKeyID: "CMD-fb-a", objects.FieldKeyCreatedAt: env.oldTime.Format(time.RFC3339)},
					{objects.FieldKeyID: "CMD-fb-b", objects.FieldKeyCreatedAt: env.oldTime.Format(time.RFC3339)},
				},
			}, nil
		}
		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return &storagepkg.BulkResult{SuccessCount: 1, FailureCount: 1}, nil
		}
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}
		got := h.cleanupOldObjectsSlowPath(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-partial", objects.KindCommandMetric, nil, 2, 5, 2, cutoffStr)
		if got != 1 {
			t.Fatalf("expected 1 deleted before partial break, got %d", got)
		}
	})
}
