package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave2StorageCtx = pkgctx.StorageContext

type wave2ListOnlyStorage struct {
	ObjectStorageProvider
	objects []map[string]any
	listErr error
}

func (w *wave2ListOnlyStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *wave2StorageCtx, _ ListFilter) (*QueryResult, error) {
	if w.listErr != nil {
		return nil, w.listErr
	}
	return &QueryResult{Objects: w.objects}, nil
}

func seedWave2SchedulerJobCAS(t *testing.T, fs *FileObjectStorage, id, createdAt, status string) {
	t.Helper()
	cas, err := fs.GetContentAddressableStorage(objects.KindSchedulerJob)
	if err != nil || cas == nil {
		t.Fatalf("GetContentAddressableStorage(scheduler_job): cas=%v err=%v", cas, err)
	}
	payload := "id: " + id + "\nkind: scheduler_job\nstatus: " + status + "\nevent_type: scheduled_run\n"
	if createdAt != "" {
		payload += "created_at: " + createdAt + "\n"
	}
	if err := cas.Create(id, []byte(payload)); err != nil {
		t.Fatalf("cas.Create(%s): %v", id, err)
	}
}

func TestHighVolumeEventCacheWave2_BuildCache_CASAndStreamAndCorruptRecovery(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	tmpDir, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	// Seed a corrupt cache file first and verify LoadCache safely rejects it.
	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, highVolumeEventCacheFile)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache dir: %v", err)
	}
	if err := fileutil.WriteFile(cachePath, []byte("{corrupt-json-wave2"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt cache: %v", err)
	}

	cache := NewHighVolumeEventCache()
	loaded, loadErr := cache.LoadCache(tmpDir)
	if loadErr != nil || loaded {
		t.Fatalf("expected corrupt cache to be ignored cleanly, loaded=%v err=%v", loaded, loadErr)
	}

	// Seed CAS-backed HV kind (scheduler_job): valid timestamp, missing timestamp, and dangling CAS blob.
	t1 := time.Date(2030, 3, 1, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	t2 := time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	seedWave2SchedulerJobCAS(t, fs, "SCH-WAVE2-01", t2, objects.ObjectStatusCompleted)
	seedWave2SchedulerJobCAS(t, fs, "SCH-WAVE2-02", "", objects.ObjectStatusPending)
	seedWave2SchedulerJobCAS(t, fs, "SCH-WAVE2-CORRUPT", t1, objects.ObjectStatusPending)

	// Delete the underlying CAS file for SCH-WAVE2-CORRUPT to simulate a missing/corrupt blob while indexed.
	if corruptPath, pathErr := fs.GetFilePathForObject("SCH-WAVE2-CORRUPT", objects.KindSchedulerJob); pathErr == nil && corruptPath != "" {
		if rmErr := fileutil.Remove(corruptPath); rmErr != nil {
			t.Fatalf("remove corrupt blob %s: %v", corruptPath, rmErr)
		}
	}

	// Seed stream-backed HV kind (command_metric).
	cmdMetric := CreateCleanupTestCommandMetricForTest("CMD-WAVE2-HV-01", time.Date(2030, 3, 1, 9, 0, 0, 0, time.UTC))
	if err := fs.Create(ctx, secCtx, cmdMetric); err != nil {
		t.Fatalf("create command_metric: %v", err)
	}

	if err := cache.BuildCache(ctx, tmpDir, fs); err != nil {
		t.Fatalf("BuildCache failed: %v", err)
	}
	if _, ok := cache.Get("SCH-WAVE2-01"); !ok {
		t.Fatal("expected SCH-WAVE2-01 in built cache")
	}
	if _, ok := cache.Get("SCH-WAVE2-02"); !ok {
		t.Fatal("expected SCH-WAVE2-02 (fallback timestamp) in built cache")
	}
	if _, ok := cache.Get("SCH-WAVE2-CORRUPT"); ok {
		t.Fatal("expected unreadable CAS blob SCH-WAVE2-CORRUPT to be skipped")
	}
	if _, ok := cache.Get("CMD-WAVE2-HV-01"); !ok {
		t.Fatal("expected stream-backed CMD-WAVE2-HV-01 in built cache")
	}
	if !cache.IsPopulatedForProject(tmpDir) {
		t.Fatal("expected cache to report populated after BuildCache")
	}

	// Verify persisted cache now loads cleanly after replacing corrupt file.
	reloaded := NewHighVolumeEventCache()
	okReload, reloadErr := reloaded.LoadCache(tmpDir)
	if reloadErr != nil || !okReload {
		t.Fatalf("expected rebuilt cache to load cleanly, loaded=%v err=%v", okReload, reloadErr)
	}
}

func TestHighVolumeEventCacheWave2_BuildCache_ListFallbackAndSorting(t *testing.T) {
	tmpDir := t.TempDir()
	cache := NewHighVolumeEventCache()
	ctx := context.Background()

	earlier := time.Date(2020, 4, 1, 8, 0, 0, 0, time.UTC)
	later := time.Date(2020, 4, 1, 14, 0, 0, 0, time.UTC)

	provider := &wave2ListOnlyStorage{
		objects: []map[string]any{
			{
				objects.FieldKeyID:        "",
				objects.FieldKeyKind:      objects.KindAuditEvent,
				objects.FieldKeyCreatedAt: earlier.Format(time.RFC3339),
			},
			{
				objects.FieldKeyID:        "AUD-WAVE2-LATE",
				objects.FieldKeyKind:      objects.KindAuditEvent,
				objects.FieldKeyCreatedAt: later.Format(time.RFC3339),
				objects.FieldKeyEventType: "object_updated",
			},
			{
				objects.FieldKeyID:        "AUD-WAVE2-EARLY",
				objects.FieldKeyKind:      objects.KindAuditEvent,
				objects.FieldKeyCreatedAt: earlier.Format(time.RFC3339),
				objects.FieldKeyEventType: "object_created",
			},
			{
				objects.FieldKeyID:        "AUD-WAVE2-NOTIME",
				objects.FieldKeyKind:      objects.KindAuditEvent,
				objects.FieldKeyCreatedAt: "not-a-timestamp",
				objects.FieldKeyEventType: "object_deleted",
			},
		},
	}

	if err := cache.BuildCache(ctx, tmpDir, provider); err != nil {
		t.Fatalf("BuildCache list fallback failed: %v", err)
	}
	if cache.Count() != 3 {
		t.Fatalf("expected 3 cached entries (skipping empty ID), got %d", cache.Count())
	}
	ordered := cache.QueryOldestByKind(objects.KindAuditEvent, 3)
	if len(ordered) != 3 || ordered[0] != "AUD-WAVE2-EARLY" || ordered[1] != "AUD-WAVE2-LATE" {
		t.Fatalf("expected chronological order [EARLY LATE NOTIME], got %v", ordered)
	}
}

func TestHighVolumeEventCacheWave2_BuildCache_ErrorAndCancellationBoundaries(t *testing.T) {
	t.Run("pre_canceled_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		cache := NewHighVolumeEventCache()
		err := cache.BuildCache(ctx, t.TempDir(), &wave2ListOnlyStorage{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("list_error_is_nonfatal", func(t *testing.T) {
		cache := NewHighVolumeEventCache()
		provider := &wave2ListOnlyStorage{listErr: errors.New("simulated list backend failure")}
		if err := cache.BuildCache(context.Background(), t.TempDir(), provider); err != nil {
			t.Fatalf("expected non-fatal list error, got %v", err)
		}
		if cache.Count() != 0 {
			t.Fatalf("expected 0 entries after list error, got %d", cache.Count())
		}
	})

	t.Run("cancel_during_slow_build", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		slow := &slowListStorage{
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		t.Cleanup(func() { close(slow.release) })

		cache := NewHighVolumeEventCache()
		errCh := make(chan error, 1)
		newHighVolumeCacheGoroutine("wave2_test", "cancel during slow build").StartSimple(func() {
			errCh <- cache.BuildCache(ctx, t.TempDir(), slow)
		})

		select {
		case <-slow.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for slowListStorage.List")
		}
		cancel()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for canceled BuildCache to return")
		}
	})

	t.Run("save_cache_warning_on_file_project_root", func(t *testing.T) {
		fileRoot := filepath.Join(t.TempDir(), "not-a-directory")
		if err := fileutil.WriteFile(fileRoot, []byte("blocker"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}
		cache := NewHighVolumeEventCache()
		if err := cache.BuildCache(context.Background(), fileRoot, &wave2ListOnlyStorage{}); err != nil {
			t.Fatalf("expected SaveCache warning not to fail BuildCache, got %v", err)
		}
	})

	t.Run("empty_file_storage_falls_through_to_list_and_canceled_helper", func(t *testing.T) {
		tmpDir, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
		if secCtx == nil {
			t.Fatal("expected non-nil security context")
		}
		cache := NewHighVolumeEventCache()
		if err := cache.BuildCache(context.Background(), tmpDir, fs); err != nil {
			t.Fatalf("BuildCache on empty FileObjectStorage failed: %v", err)
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		if _, err := cache.buildOneKindForHighVolumeCache(canceledCtx, fs, objects.KindSchedulerJob, logger); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from buildOneKindForHighVolumeCache, got %v", err)
		}
		if _, _, err := cache.buildCacheData(canceledCtx, tmpDir, &wave2ListOnlyStorage{}, logger); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from buildCacheData, got %v", err)
		}
	})
}
