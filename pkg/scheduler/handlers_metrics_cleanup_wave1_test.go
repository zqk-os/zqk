package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

var (
	wave1OpenFileStorage = storagepkg.NewFileObjectStorageForTest
	wave1NewStorageCtx   = pkgctx.NewStorageContext
)

type wave1MetricsStorageStub struct {
	storagepkg.NoopObjectStorage
	mu            sync.Mutex
	countVal      int
	countErr      error
	listFn        func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error)
	readFn        func(id string) (map[string]any, error)
	createErr     error
	bulkDeleteRes *storagepkg.BulkResult
	bulkDeleteErr error
	bulkDelCalls  int
	lastDelIDs    []string
}

func newWave1MetricsStub() *wave1MetricsStorageStub {
	return &wave1MetricsStorageStub{}
}

func (s *wave1MetricsStorageStub) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createErr
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave1MetricsStorageStub) Count(_ context.Context, _ *pkgctx.SecurityContext, _ storagepkg.ListFilter) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countVal, s.countErr
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave1MetricsStorageStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ wave1StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	s.mu.Lock()
	fn := s.listFn
	s.mu.Unlock()
	if fn != nil {
		return fn(filter)
	}
	return &storagepkg.QueryResult{Objects: []map[string]any{}}, nil
}

func (s *wave1MetricsStorageStub) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.mu.Lock()
	fn := s.readFn
	s.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return nil, storagepkg.ErrObjectNotFound
}

func (s *wave1MetricsStorageStub) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, ids []string, _ bool) (*storagepkg.BulkResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bulkDelCalls++
	s.lastDelIDs = append([]string(nil), ids...)
	if s.bulkDeleteErr != nil {
		return nil, s.bulkDeleteErr
	}
	if s.bulkDeleteRes != nil {
		return s.bulkDeleteRes, nil
	}
	return &storagepkg.BulkResult{SuccessCount: len(ids)}, nil
}

func wave1SetupFileStorage(t *testing.T) (storagepkg.ObjectStorageProvider, string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", tmpDir)
	sp, err := wave1OpenFileStorage(tmpDir)
	if err != nil {
		t.Fatalf("open test file storage: %v", err)
	}
	if cleanup := sp.GetTestCleanup(); cleanup != nil {
		t.Cleanup(cleanup)
	}
	t.Cleanup(func() {
		if shutErr := sp.Shutdown(context.Background()); shutErr != nil {
			t.Logf("shutdown test storage: %v", shutErr)
		}
	})
	return sp, tmpDir
}

func TestWave1_ChangeJournalAggregation_ExecuteOutcomes(t *testing.T) {
	ctx := context.Background()
	job := &ScheduledJob{ID: "SCH-wave1-cj-agg", JobType: "change_journal_aggregation"}

	cases := []struct {
		name      string
		listErr   error
		wantErr   bool
		errSubstr string
	}{
		{name: "no_entries_succeeds", listErr: nil, wantErr: false},
		{name: "hash_mismatch_retries", listErr: errors.New("hash mismatch on blob"), wantErr: true, errSubstr: "hash mismatch"},
		{name: "read_hash_file_retries", listErr: errors.New("failed to read hash file: eof"), wantErr: true, errSubstr: "hash mismatch"},
		{name: "object_already_exists_ok", listErr: errors.New("object already exists"), wantErr: false},
		{name: "stale_cas_index_ok", listErr: errors.New("stale CAS index detected"), wantErr: false},
		{name: "generic_failure", listErr: errors.New("disk io timeout"), wantErr: true, errSubstr: "aggregation failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newWave1MetricsStub()
			stub.listFn = func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
				if filter.Kind == objects.KindChangeJournalEntry && tc.listErr != nil {
					return nil, tc.listErr
				}
				return &storagepkg.QueryResult{Objects: []map[string]any{}}, nil
			}
			h := NewChangeJournalAggregationHandler(stub)
			err := h.Execute(ctx, job)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errSubstr)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
			if tc.wantErr && !strings.Contains(err.Error(), tc.errSubstr) {
				t.Fatalf("expected error containing %q, got %v", tc.errSubstr, err)
			}
		})
	}
}

func TestWave1_AggregationMetricsCleanup_StubAndPipelineBranches(t *testing.T) {
	ctx := context.Background()

	t.Run("non_positive_retention_and_empty_list_skip", func(t *testing.T) {
		stub := newWave1MetricsStub()
		h := NewAggregationMetricsCleanupHandler(stub)
		jobZero := &ScheduledJob{
			ID:                   "SCH-wave1-agg-skip",
			EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "0"},
		}
		if err := h.Execute(ctx, jobZero); err != nil {
			t.Fatalf("expected nil for zero retention, got %v", err)
		}
		jobEmpty := &ScheduledJob{
			ID:                   "SCH-wave1-agg-empty",
			EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "7"},
		}
		if err := h.Execute(ctx, jobEmpty); err != nil {
			t.Fatalf("expected nil for empty metrics list, got %v", err)
		}
	})

	t.Run("list_error_fails_closed", func(t *testing.T) {
		stub := newWave1MetricsStub()
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("list failure")
		}
		h := NewAggregationMetricsCleanupHandler(stub)
		job := &ScheduledJob{ID: "SCH-wave1-agg-listerr", EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "7"}}
		if err := h.Execute(ctx, job); err == nil {
			t.Fatal("expected Execute error on list failure")
		}
	})

	t.Run("bulk_delete_error_and_partial_failure", func(t *testing.T) {
		stub := newWave1MetricsStub()
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{
				Objects: []map[string]any{
					{objects.FieldKeyID: "AAM-wave1-1"},
					{objects.FieldKeyID: ""},
					{objects.FieldKeyID: "AAM-wave1-2"},
				},
			}, nil
		}
		stub.bulkDeleteErr = errors.New("bulk delete boom")
		h := NewAggregationMetricsCleanupHandler(stub)
		job := &ScheduledJob{ID: "SCH-wave1-agg-delerr", EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "7"}}
		if err := h.Execute(ctx, job); err == nil {
			t.Fatal("expected error when BulkDelete fails")
		}

		stub.bulkDeleteErr = nil
		stub.bulkDeleteRes = &storagepkg.BulkResult{SuccessCount: 1, FailureCount: 1}
		if err := h.Execute(ctx, job); err != nil {
			t.Fatalf("expected partial failure to warn and succeed, got %v", err)
		}
		if len(stub.lastDelIDs) != 2 {
			t.Fatalf("expected 2 non-empty metric IDs, got %v", stub.lastDelIDs)
		}
	})
}

func TestWave1_MetricsCleanup_FileStorageOptimizedPaths(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ZQK_STREAM_STORAGE_ENABLED", "false")
	sp, _ := wave1SetupFileStorage(t)
	secCtx := pkgctx.NewSystemSecurityContext()
	createCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.WithAllowCoreObjectDelete(ctx), "wave1-metrics-test")

	oldTS := time.Now().UTC().Add(-15 * 24 * time.Hour).Format(time.RFC3339)
	seedMetrics := func(prefix string) {
		for i := 1; i <= 2; i++ {
			obj := map[string]any{
				objects.FieldKeyID:            fmt.Sprintf("%s-%d", prefix, i),
				objects.FieldKeyKind:          objects.KindAuditAggregationMetric,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyStatus:        objects.ObjectStatusError,
				objects.FieldKeyTitle:         fmt.Sprintf("Old Metric %s %d", prefix, i),
				objects.FieldKeyCreatedAt:     oldTS,
			}
			if err := sp.Create(createCtx, secCtx, obj); err != nil {
				t.Fatalf("seed old metric %s-%d: %v", prefix, i, err)
			}
		}
	}

	seedMetrics("AAM-wave1-agg")
	aggHandler := NewAggregationMetricsCleanupHandler(sp)
	aggJob := &ScheduledJob{
		ID:                   "SCH-wave1-agg-fs",
		EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "7"},
	}
	if err := aggHandler.Execute(ctx, aggJob); err != nil {
		t.Fatalf("AggregationMetricsCleanup Execute on FileObjectStorage failed: %v", err)
	}

	seedMetrics("AAM-wave1-gen")
	genHandler := NewGenericMetricsCleanupHandler(sp)
	genJob := &ScheduledJob{
		ID: "SCH-wave1-gen-fs",
		EnvironmentVariables: map[string]string{
			EnvKeyMetricKind:    objects.KindAuditAggregationMetric,
			EnvKeyRetentionDays: "7",
		},
	}
	if err := genHandler.Execute(ctx, genJob); err != nil {
		t.Fatalf("GenericMetricsCleanup Execute on FileObjectStorage failed: %v", err)
	}
}

func TestWave1_GenericMetricsCleanup_StubAndAggressivePaths(t *testing.T) {
	ctx := context.Background()

	t.Run("missing_kind_and_zero_retention", func(t *testing.T) {
		stub := newWave1MetricsStub()
		h := NewGenericMetricsCleanupHandler(stub)
		if err := h.Execute(ctx, &ScheduledJob{ID: "SCH-wave1-gen-nokind"}); err == nil {
			t.Fatal("expected error when METRIC_KIND is missing")
		}
		jobZero := &ScheduledJob{
			ID: "SCH-wave1-gen-zero",
			EnvironmentVariables: map[string]string{
				EnvKeyMetricKind:    objects.KindAuditAggregationMetric,
				EnvKeyRetentionDays: "0",
			},
		}
		if err := h.Execute(ctx, jobZero); err != nil {
			t.Fatalf("expected nil for zero retention, got %v", err)
		}
	})

	t.Run("aggressive_clamp_and_list_error", func(t *testing.T) {
		stub := newWave1MetricsStub()
		stub.countVal = MaxAggregationObjectCountPerKind + 50
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("query old metrics failed")
		}
		h := NewGenericMetricsCleanupHandler(stub)
		job := &ScheduledJob{
			ID: "SCH-wave1-gen-aggr-err",
			EnvironmentVariables: map[string]string{
				EnvKeyMetricKind:    objects.KindAuditAggregationMetric,
				EnvKeyRetentionDays: "1",
			},
		}
		if err := h.Execute(ctx, job); err == nil {
			t.Fatal("expected error when List fails")
		}
	})

	t.Run("aggressive_empty_and_bulk_delete_branches", func(t *testing.T) {
		stub := newWave1MetricsStub()
		stub.countVal = MaxAggregationObjectCountPerKind
		h := NewGenericMetricsCleanupHandler(stub)
		job := &ScheduledJob{
			ID: "SCH-wave1-gen-aggr-ok",
			EnvironmentVariables: map[string]string{
				EnvKeyMetricKind:    objects.KindAuditAggregationMetric,
				EnvKeyRetentionDays: "10",
			},
		}
		if err := h.Execute(ctx, job); err != nil {
			t.Fatalf("expected nil on empty metrics list, got %v", err)
		}

		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{
				Objects: []map[string]any{{objects.FieldKeyID: "AAM-gen-1"}, {objects.FieldKeyID: "AAM-gen-2"}},
			}, nil
		}
		stub.bulkDeleteErr = errors.New("generic bulk delete failed")
		if err := h.Execute(ctx, job); err == nil {
			t.Fatal("expected error on BulkDelete failure")
		}

		stub.bulkDeleteErr = nil
		stub.bulkDeleteRes = &storagepkg.BulkResult{SuccessCount: 1, FailureCount: 1}
		if err := h.Execute(ctx, job); err != nil {
			t.Fatalf("expected nil on partial delete warning, got %v", err)
		}
	})
}

func TestWave1_PreExecutionHealthCheck_Branches(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	job := &ScheduledJob{ID: "SCH-wave1-health"}

	t.Run("list_error_and_nil_result_are_advisory", func(t *testing.T) {
		stub := newWave1MetricsStub()
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("transient list failure")
		}
		if err := preExecutionHealthCheck(ctx, stub, logger, job, objects.KindAuditAggregationMetric); err != nil {
			t.Fatalf("expected advisory nil, got %v", err)
		}
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, nil
		}
		if err := preExecutionHealthCheck(ctx, stub, logger, job, objects.KindAuditAggregationMetric); err != nil {
			t.Fatalf("expected nil on nil result, got %v", err)
		}
	})

	t.Run("sample_cap_and_hash_mismatch_warnings", func(t *testing.T) {
		objs := make([]map[string]any, 0, 12)
		objs = append(objs, map[string]any{objects.FieldKeyID: ""})
		for i := 1; i <= 11; i++ {
			objs = append(objs, map[string]any{objects.FieldKeyID: fmt.Sprintf("AAM-hc-%d", i)})
		}
		stub := newWave1MetricsStub()
		stub.listFn = func(storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: objs}, nil
		}
		readCount := 0
		stub.readFn = func(id string) (map[string]any, error) {
			readCount++
			switch id {
			case "AAM-hc-1":
				return nil, errors.New("hash mismatch detected")
			case "AAM-hc-2":
				return nil, errors.New("failed to read hash file: eof")
			case "AAM-hc-3":
				return nil, errors.New("benign transient timeout")
			default:
				return map[string]any{objects.FieldKeyID: id}, nil
			}
		}
		if err := preExecutionHealthCheck(ctx, stub, logger, job, objects.KindAuditAggregationMetric); err != nil {
			t.Fatalf("expected nil advisory result, got %v", err)
		}
		if readCount != 9 {
			t.Fatalf("expected 9 sampled reads (10 minus 1 empty ID), got %d", readCount)
		}
	})
}
