package scheduler

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func wave1SetupCleanCASStorage(t *testing.T) (storagepkg.ObjectStorageProvider, string) {
	t.Helper()
	storagepkg.ResetGlobalHighVolumeEventCacheForTesting()
	t.Cleanup(storagepkg.ResetGlobalHighVolumeEventCacheForTesting)
	return wave1SetupFileStorage(t)
}

func wave1SeedStreamRegistry(t *testing.T, projectRoot, kind string, ids []string) {
	t.Helper()
	storagepkg.BuildPathAliasCacheForProject(projectRoot)
	createdAt := time.Now().UTC().Add(-24 * time.Hour)
	for _, id := range ids {
		obj := map[string]any{
			objects.FieldKeyID:        id,
			objects.FieldKeyKind:      kind,
			objects.FieldKeyCreatedAt: createdAt.Format(time.RFC3339),
		}
		seg, off, err := storagepkg.AppendToStream(projectRoot, kind, id, obj, createdAt)
		if err != nil {
			t.Fatalf("AppendToStream %s: %v", id, err)
		}
		if err := storagepkg.AppendStreamLocationToRegistry(projectRoot, kind, id, seg+"::"+strconv.FormatInt(off, 10)); err != nil {
			t.Fatalf("AppendStreamLocationToRegistry %s: %v", id, err)
		}
	}
}

func TestWave1_RetentionMaxCount_KindAndSkipHelpers(t *testing.T) {
	if !isHighVolumeKind(objects.KindAuditEvent) {
		t.Fatal("expected audit_event to be a high-volume kind")
	}
	if isHighVolumeKind("nonexistent_custom_kind") {
		t.Fatal("expected nonexistent_custom_kind not to be high-volume")
	}
	if !skipArchiveForOldestIDsPath(objects.KindAuditEvent, nil) {
		t.Fatal("expected skipArchiveForOldestIDsPath true for HV kind without protect_statuses")
	}
	if skipArchiveForOldestIDsPath(objects.KindAuditEvent, []string{objects.ObjectStatusActive}) {
		t.Fatal("expected skipArchiveForOldestIDsPath false when protect_statuses non-empty")
	}
	if skipArchiveForOldestIDsPath("nonexistent_custom_kind", nil) {
		t.Fatal("expected skipArchiveForOldestIDsPath false for non-HV kind")
	}
}

func TestWave1_RetentionMaxCount_HVNoProtectSourcesAndErrors(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("stream_registry_source_errors_zero_and_interrupt", func(t *testing.T) {
		t.Setenv("ZQK_STREAM_STORAGE_ENABLED", "true")
		root := t.TempDir()
		ids := []string{"AGI-stream-001", "AGI-stream-002", "AGI-stream-003"}
		wave1SeedStreamRegistry(t, root, objects.KindAgentInstruction, ids)

		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: root}

		if del, handled := h.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-empty", objects.KindAuditEvent, 2, 1, 2, 1); del != 0 || handled {
			t.Fatalf("expected (0, false) when no source yields IDs, got (%d, %v)", del, handled)
		}

		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("stream bulk delete failed")
		}
		if del, handled := h.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-err", objects.KindAgentInstruction, 2, 1, 2, 1); del != 0 || handled {
			t.Fatalf("expected (0, false) on BulkDelete error, got (%d, %v)", del, handled)
		}

		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return &storagepkg.BulkResult{SuccessCount: 0}, nil
		}
		if del, handled := h.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-zero", objects.KindAgentInstruction, 2, 1, 2, 1); del != 0 || handled {
			t.Fatalf("expected (0, false) on zero progress, got (%d, %v)", del, handled)
		}

		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		if del, handled := h.enforceMaxCountViaHVNoProtect(cancelCtx, env.secCtx, "SCH-mc-int", objects.KindAgentInstruction, 3, 1, 2, 1); !handled || del != 1 {
			t.Fatalf("expected (1, true) before interrupt break, got (%d, %v)", del, handled)
		}

		stub.bulkDeleteFn = nil
		if del, handled := h.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-ok", objects.KindAgentInstruction, 2, 3, 2, 1); !handled || del != 2 {
			t.Fatalf("expected (2, true) from stream registry source, got (%d, %v)", del, handled)
		}
	})

	t.Run("cas_oldest_ids_and_hv_cache_sources", func(t *testing.T) {
		sp, tmpDir := wave1SetupCleanCASStorage(t)
		wave1SeedFileObjects(t, sp, objects.KindSchedulerJob, "SCH-mc-cas", objects.ObjectStatusError, 4, 24*time.Hour)
		h := &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}

		if del, handled := h.enforceMaxCountViaHVNoProtect(env.nonCLICtx, env.nonCLISecCtx, "SCH-mc-cas-err", objects.KindSchedulerJob, 2, 1, 2, 2); del != 0 || handled {
			t.Fatalf("expected (0, false) on non-CLI BulkDeleteOptimized error, got (%d, %v)", del, handled)
		}
		if del, handled := h.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-cas-ok", objects.KindSchedulerJob, 3, 2, 2, 1); !handled || del != 3 {
			t.Fatalf("expected (3, true) from CAS OldestIDs, got (%d, %v)", del, handled)
		}

		cacheRoot := t.TempDir()
		wave1PopulateHVCacheEntries(t, cacheRoot, wave1BuildHVEntries(objects.KindSchedulerJob, objects.ObjectStatusError, []string{"SCH-hvc-1", "SCH-hvc-2", "SCH-hvc-3"}, env.oldTime))
		stub := newWave1RetentionStub()
		hCache := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: cacheRoot}
		if del, handled := hCache.enforceMaxCountViaHVNoProtect(env.ctx, env.secCtx, "SCH-mc-hvc", objects.KindSchedulerJob, 2, 1, 2, 1); !handled || del != 2 {
			t.Fatalf("expected (2, true) from HV cache source, got (%d, %v)", del, handled)
		}
	})
}

func TestWave1_RetentionMaxCount_HVWithProtectPaths(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("unpopulated_all_protected_stub_errors_and_interrupt", func(t *testing.T) {
		storagepkg.ResetGlobalHighVolumeEventCacheForTesting()
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}

		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-unpop", objects.KindCommandMetric, 2, 1, 2, 1, []string{objects.ObjectStatusActive}); del != 0 || handled {
			t.Fatalf("expected (0, false) when unpopulated, got (%d, %v)", del, handled)
		}

		wave1PopulateHVCacheEntries(t, env.root, wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusActive, []string{"CMD-p-1"}, env.oldTime))
		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-none", objects.KindCommandMetric, 2, 1, 2, 1, []string{objects.ObjectStatusActive}); del != 0 || handled {
			t.Fatalf("expected (0, false) when all protected, got (%d, %v)", del, handled)
		}

		entries := append(
			wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusActive, []string{"CMD-p-1"}, env.oldTime),
			wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusCompleted, []string{"CMD-p-2", "CMD-p-3", "CMD-p-4"}, env.oldTime)...,
		)
		wave1PopulateHVCacheEntries(t, env.root, entries)

		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("hv protect bulk delete failed")
		}
		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-err", objects.KindCommandMetric, 2, 1, 2, 1, []string{objects.ObjectStatusActive}); del != 0 || handled {
			t.Fatalf("expected (0, false) on BulkDelete err, got (%d, %v)", del, handled)
		}

		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return &storagepkg.BulkResult{SuccessCount: 0}, nil
		}
		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-zero", objects.KindCommandMetric, 2, 1, 2, 1, []string{objects.ObjectStatusActive}); del != 0 || handled {
			t.Fatalf("expected (0, false) on zero progress, got (%d, %v)", del, handled)
		}

		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		if del, handled := h.enforceMaxCountViaHVWithProtect(cancelCtx, env.secCtx, "SCH-hvp-int", objects.KindCommandMetric, 3, 1, 2, 1, []string{objects.ObjectStatusActive}); !handled || del != 1 {
			t.Fatalf("expected (1, true) before interrupt break, got (%d, %v)", del, handled)
		}

		wave1PopulateHVCacheEntries(t, env.root, entries)
		stub.bulkDeleteFn = nil
		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-ok", objects.KindCommandMetric, 2, 3, 2, 1, []string{objects.ObjectStatusActive}); !handled || del != 2 {
			t.Fatalf("expected (2, true) excluding protected status, got (%d, %v)", del, handled)
		}
	})

	t.Run("file_storage_optimized_and_error", func(t *testing.T) {
		sp, tmpDir := wave1SetupFileStorage(t)
		ids := wave1SeedFileObjects(t, sp, objects.KindSchedulerJob, "SCH-hvp-fs", objects.ObjectStatusError, 3, 24*time.Hour)
		wave1PopulateHVCacheEntries(t, tmpDir, wave1BuildHVEntries(objects.KindSchedulerJob, objects.ObjectStatusError, ids, env.oldTime))
		h := &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}

		if del, handled := h.enforceMaxCountViaHVWithProtect(env.nonCLICtx, env.nonCLISecCtx, "SCH-hvp-fserr", objects.KindSchedulerJob, 2, 2, 2, 1, []string{objects.ObjectStatusActive}); del != 0 || handled {
			t.Fatalf("expected (0, false) on non-CLI BulkDeleteOptimized error, got (%d, %v)", del, handled)
		}
		if del, handled := h.enforceMaxCountViaHVWithProtect(env.ctx, env.secCtx, "SCH-hvp-fsok", objects.KindSchedulerJob, 2, 1, 2, 1, []string{objects.ObjectStatusActive}); !handled || del != 2 {
			t.Fatalf("expected (2, true) on FileObjectStorage HV protect path, got (%d, %v)", del, handled)
		}
	})
}

func TestWave1_RetentionMaxCount_EnforceDispatchAndCASFastPath(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("hv_cache_count_stream_override_and_batch_cap", func(t *testing.T) {
		t.Setenv("ZQK_STREAM_STORAGE_ENABLED", "true")
		root := t.TempDir()
		wave1PopulateHVCacheEntries(t, root, wave1BuildHVEntries(objects.KindAgentInstruction, objects.ObjectStatusCompleted, []string{"AGI-reg-001"}, env.oldTime))
		wave1SeedStreamRegistry(t, root, objects.KindAgentInstruction, []string{"AGI-reg-001", "AGI-reg-002", "AGI-reg-003", "AGI-reg-004"})
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: root}

		if del, err := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-reg", objects.KindAgentInstruction, 1, nil, 1, 2, 2); err != nil || del != 2 {
			t.Fatalf("expected (2, nil) capped by batchSize*maxBatches, got (%d, %v)", del, err)
		}
	})

	t.Run("hv_with_protect_dispatch_and_count_error_noop", func(t *testing.T) {
		root := t.TempDir()
		entries := append(
			wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusCompleted, []string{"CMD-disp-1", "CMD-disp-2"}, env.oldTime),
			wave1BuildHVEntries(objects.KindCommandMetric, objects.ObjectStatusActive, []string{"CMD-disp-3"}, env.oldTime)...,
		)
		wave1PopulateHVCacheEntries(t, root, entries)
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: root}

		if del, err := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-disp", objects.KindCommandMetric, 1, []string{objects.ObjectStatusActive}, 0, -1, 2); err != nil || del != 2 {
			t.Fatalf("expected (2, nil) via HVWithProtect, got (%d, %v)", del, err)
		}

		stub.countErr = errors.New("count backend timeout")
		if delZero, errZero := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-cnterr", objects.KindBacklogItem, 1, nil, 0, 0, 2); errZero != nil || delZero != 0 {
			t.Fatalf("expected (0, nil) on count error fallback, got (%d, %v)", delZero, errZero)
		}

		// Stub slow-path fallback (CAS unavailable) returns ErrObjectOverfill when objects lack IDs.
		stub.countErr = nil
		stub.countVal = 4
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		if _, errOvf := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-stubovf", objects.KindBacklogItem, 1, nil, 2, 2, 2); !errors.Is(errOvf, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill on stub slow-path fallback, got %v", errOvf)
		}
	})

	t.Run("cas_fast_path_no_protect_and_protect_on_file_storage", func(t *testing.T) {
		sp, tmpDir := wave1SetupCleanCASStorage(t)
		if tmpDir == "" {
			t.Fatal("expected non-empty temp storage root")
		}
		wave1SeedFileObjects(t, sp, objects.KindSchedulerJob, "SCH-cas-fast", objects.ObjectStatusError, 5, 24*time.Hour)
		// Empty projectRoot bypasses HV-cache dispatch so enforceMaxCount exercises the CAS OldestIDs fast path directly.
		h := &RetentionToleranceHandler{storage: sp, logger: env.logger}

		if delErr, err := h.enforceMaxCount(env.nonCLICtx, env.nonCLISecCtx, env.storageCtx, "SCH-mc-caserr", objects.KindSchedulerJob, 2, nil, 2, 2, 2); err != nil || delErr != 0 {
			t.Fatalf("expected (0, nil) when CAS fast path delete fails, got (%d, %v)", delErr, err)
		}

		if delOK, errOK := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-casok", objects.KindSchedulerJob, 3, nil, 1, -1, 2); errOK != nil || delOK != 2 {
			t.Fatalf("expected (2, nil) on CAS fast path, got (%d, %v)", delOK, errOK)
		}

		if delOvf, errOvf := h.enforceMaxCount(env.ctx, env.secCtx, env.storageCtx, "SCH-mc-casovf", objects.KindSchedulerJob, 1, []string{objects.ObjectStatusError}, 2, 2, 2); !errors.Is(errOvf, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill when all CAS items protected, got del=%d err=%v", delOvf, errOvf)
		}
	})
}

func TestWave1_RetentionMaxCount_BatchedListAllIDs(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("stub_branches_overfill_truncation_and_interrupt", func(t *testing.T) {
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}
		allIDs := []string{"BLI-1", "BLI-2", "BLI-3"}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		if _, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-bl-overfill", objects.KindBacklogItem, 2, []string{objects.ObjectStatusActive}, 2, 2, 2, 3, 1, allIDs); !errors.Is(err, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill, got %v", err)
		}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "BLI-1"}, {objects.FieldKeyID: "BLI-2"}}}, nil
		}
		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("batched stub bulk delete failed")
		}
		if _, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-bl-delerr", objects.KindBacklogItem, 1, nil, 2, 2, 2, 3, 2, allIDs); !errors.Is(err, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill after BulkDelete error, got %v", err)
		}

		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		if del, err := h.enforceMaxCountBatchedList(cancelCtx, env.secCtx, env.storageCtx, "SCH-bl-int", objects.KindBacklogItem, 3, nil, 1, 5, 2, 4, 1, allIDs); err != nil || del != 2 {
			t.Fatalf("expected (2, nil) before interrupt break, got (%d, %v)", del, err)
		}

		stub.bulkDeleteFn = nil
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-bl-ok", objects.KindBacklogItem, 1, []string{objects.ObjectStatusActive}, 2, 2, 2, 3, 2, allIDs); err != nil || del != 1 {
			t.Fatalf("expected (1, nil) with truncation, got (%d, %v)", del, err)
		}
	})

	t.Run("file_storage_delete_error_and_success", func(t *testing.T) {
		sp, tmpDir := wave1SetupFileStorage(t)
		ids := wave1SeedFileObjects(t, sp, objects.KindAgentTask, "ATK-bl-fs", objects.ObjectStatusError, 3, 24*time.Hour)
		h := &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}

		if _, err := h.enforceMaxCountBatchedList(env.nonCLICtx, env.nonCLISecCtx, env.storageCtx, "SCH-bl-fserr", objects.KindAgentTask, 2, []string{objects.ObjectStatusActive}, 2, 2, 2, 3, 1, ids); !errors.Is(err, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill on non-CLI BulkDeleteOptimized error, got %v", err)
		}
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-bl-fsok", objects.KindAgentTask, 2, []string{objects.ObjectStatusActive}, 2, 2, 2, 3, 1, ids); err != nil || del != 2 {
			t.Fatalf("expected (2, nil) on FileObjectStorage batched list, got (%d, %v)", del, err)
		}
	})
}

func TestWave1_RetentionMaxCount_BatchedListFallback(t *testing.T) {
	env := newWave1RetentionEnv(t)

	t.Run("file_storage_fallback_delete_error_and_success", func(t *testing.T) {
		sp, tmpDir := wave1SetupFileStorage(t)
		wave1SeedFileObjects(t, sp, objects.KindAgentTask, "ATK-fb-fs", objects.ObjectStatusError, 3, 24*time.Hour)
		h := &RetentionToleranceHandler{storage: sp, logger: env.logger, projectRoot: tmpDir}

		if del, err := h.enforceMaxCountBatchedList(env.nonCLICtx, env.nonCLISecCtx, env.storageCtx, "SCH-fb-fserr", objects.KindAgentTask, 2, []string{objects.ObjectStatusActive}, 2, retentionToleranceUnlimitedMaxBatches, 2, 3, 1, nil); err != nil || del != 0 {
			t.Fatalf("expected (0, nil) on fallback FileObjectStorage delete error, got (%d, %v)", del, err)
		}
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-fsok", objects.KindAgentTask, 1, []string{objects.ObjectStatusActive}, 2, retentionToleranceUnlimitedMaxBatches, 2, 3, 2, nil); err != nil || del != 1 {
			t.Fatalf("expected (1, nil) on fallback FileObjectStorage delete, got (%d, %v)", del, err)
		}
	})

	t.Run("stub_overfill_second_batch_break_partial_and_interrupt", func(t *testing.T) {
		stub := newWave1RetentionStub()
		h := &RetentionToleranceHandler{storage: stub, logger: env.logger, projectRoot: env.root}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		if _, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-ovf", objects.KindBacklogItem, 2, nil, 2, 2, 2, 3, 1, nil); !errors.Is(err, ErrObjectOverfill) {
			t.Fatalf("expected ErrObjectOverfill on empty IDs, got %v", err)
		}

		callIdx := 0
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			callIdx++
			if callIdx == 1 {
				return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "BLI-fb-1"}}}, nil
			}
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-b2", objects.KindBacklogItem, 3, nil, 1, 5, 2, 4, 1, nil); err != nil || del != 1 {
			t.Fatalf("expected (1, nil) when second batch has empty IDs, got (%d, %v)", del, err)
		}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "BLI-fb-a"}, {objects.FieldKeyID: "BLI-fb-b"}}}, nil
		}
		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("fallback bulk delete failure")
		}
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-delerr", objects.KindBacklogItem, 2, nil, 2, 2, 2, 3, 1, nil); err != nil || del != 0 {
			t.Fatalf("expected (0, nil) on fallback BulkDelete error, got (%d, %v)", del, err)
		}

		cancelCtx, cancel := context.WithCancel(env.ctx)
		stub.bulkDeleteFn = wave1CancelAfterFirstBulkDelete(cancel)
		if del, err := h.enforceMaxCountBatchedList(cancelCtx, env.secCtx, env.storageCtx, "SCH-fb-int", objects.KindBacklogItem, 4, nil, 2, 5, 2, 5, 1, nil); err != nil || del != 2 {
			t.Fatalf("expected (2, nil) before interrupt break, got (%d, %v)", del, err)
		}

		stub.bulkDeleteFn = func([]string, bool) (*storagepkg.BulkResult, error) {
			return &storagepkg.BulkResult{SuccessCount: 1, FailureCount: 1}, nil
		}
		if del, err := h.enforceMaxCountBatchedList(env.ctx, env.secCtx, env.storageCtx, "SCH-fb-part", objects.KindBacklogItem, 4, nil, 2, 5, 2, 5, 1, nil); err != nil || del != 1 {
			t.Fatalf("expected (1, nil) on partial delete break, got (%d, %v)", del, err)
		}
	})
}
