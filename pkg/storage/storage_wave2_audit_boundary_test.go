package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave2FailingBuilder struct {
	instance_builders.InstanceBuilder
	err error
}

func (b *wave2FailingBuilder) SetID(string) instance_builders.InstanceBuilder         { return b }
func (b *wave2FailingBuilder) SetStatus(string) instance_builders.InstanceBuilder     { return b }
func (b *wave2FailingBuilder) SetField(string, any) instance_builders.InstanceBuilder { return b }
func (b *wave2FailingBuilder) Build() (map[string]any, error)                         { return nil, b.err }

type wave2StorageStub struct {
	ObjectStorageProvider
	listFn       func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error)
	createFn     func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	updateFn     func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	bulkCreateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, objs []map[string]any) (*BulkResult, error)
	bulkUpdateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, updates []BulkUpdateItem) (*BulkResult, error)
	bulkDeleteFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string, cascade bool) (*BulkResult, error)
}

func (s *wave2StorageStub) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (s *wave2StorageStub) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &QueryResult{}, nil
}

func (s *wave2StorageStub) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *wave2StorageStub) BulkCreate(ctx context.Context, secCtx *pkgctx.SecurityContext, objs []map[string]any) (*BulkResult, error) {
	if s.bulkCreateFn != nil {
		return s.bulkCreateFn(ctx, secCtx, objs)
	}
	return &BulkResult{SuccessCount: len(objs), TotalCount: len(objs), Results: objs}, nil
}

func (s *wave2StorageStub) BulkUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, updates []BulkUpdateItem) (*BulkResult, error) {
	if s.bulkUpdateFn != nil {
		return s.bulkUpdateFn(ctx, secCtx, updates)
	}
	return &BulkResult{SuccessCount: len(updates), TotalCount: len(updates)}, nil
}

func (s *wave2StorageStub) BulkDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string, cascade bool) (*BulkResult, error) {
	if s.bulkDeleteFn != nil {
		return s.bulkDeleteFn(ctx, secCtx, ids, cascade)
	}
	return &BulkResult{SuccessCount: len(ids), TotalCount: len(ids)}, nil
}

func newWave2FileStorage(t *testing.T, withSpecs bool) (string, *FileObjectStorage) {
	t.Helper()
	projectRoot := filepath.Join(t.TempDir(), "wave2-proj")
	if withSpecs {
		mustEnsureProcessSpecsLayout(t, projectRoot)
	} else {
		if err := fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProcessDir), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir process dir: %v", err)
		}
	}
	fos, err := NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		if shutErr := fos.Shutdown(context.Background()); shutErr != nil {
			t.Errorf("shutdown storage: %v", shutErr)
		}
		if tdErr := RunProjectTestTeardown(TempProjectTeardown(projectRoot, fos)); tdErr != nil {
			t.Errorf("project teardown: %v", tdErr)
		}
	})
	return projectRoot, fos
}

func makeWave2AuditEvent(id, status, eventType string, createdAt time.Time) map[string]any {
	ts := createdAt.UTC().Format(time.RFC3339)
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindAuditEvent,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        status,
		objects.FieldKeyEventType:     eventType,
		objects.FieldKeyTargetKind:    "goal",
		objects.FieldKeyOperation:     "wave2 op " + id,
		objects.FieldKeyCreatedAt:     ts,
		objects.FieldKeyUpdatedAt:     ts,
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyOriginSystem:  "test",
		objects.FieldKeyOriginProject: "test",
	}
}

func newWave2AuditTestEnv() (context.Context, *pkgctx.SecurityContext, *StorageContext, time.Time) {
	return context.Background(), pkgctx.NewSystemSecurityContext(), &StorageContext{}, time.Now().UTC()
}

func TestWave2AuditAggregation_ConstructorsAndAggregateEventsBranches(t *testing.T) {
	_, fos := newWave2FileStorage(t, true)
	ctx, secCtx, storageCtx, now := newWave2AuditTestEnv()

	svcDefault := NewAuditAggregationServiceWithBatchSize(fos, 0)
	if svcDefault.batchSize != DefaultBatchSize {
		t.Fatalf("expected default batch size %d, got %d", DefaultBatchSize, svcDefault.batchSize)
	}

	events := []map[string]any{
		makeWave2AuditEvent("AUD-11", objects.ObjectStatusCompleted, "object_creation", now),
	}

	// FileObjectStorage branch (CAS or generateID)
	metric, ids, err := svcDefault.aggregateEvents(ctx, secCtx, events, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatalf("aggregateEvents(fos) failed: %v", err)
	}
	if len(ids) != 1 || metric == nil {
		t.Fatalf("expected 1 id and non-nil metric, got ids=%v metric=%v", ids, metric)
	}

	// Non-FileObjectStorage branch
	stubSvc := NewAuditAggregationService(&wave2StorageStub{})
	metricStub, idsStub, err := stubSvc.aggregateEvents(ctx, secCtx, events, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatalf("aggregateEvents(stub) failed: %v", err)
	}
	if len(idsStub) != 1 || objects.GetString(metricStub, objects.FieldKeyID) == "" {
		t.Fatalf("expected generated ID for stub metric, got %#v", metricStub)
	}

	// Legacy queryAuditEventsInWindow with stub
	stubQuery := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return &QueryResult{Objects: events}, nil
		},
	}
	got, err := NewAuditAggregationService(stubQuery).queryAuditEventsInWindow(ctx, secCtx, storageCtx, now.Add(-time.Hour), now)
	if err != nil || len(got) != 1 {
		t.Fatalf("queryAuditEventsInWindow: got=%d err=%v", len(got), err)
	}
}

func TestWave2AuditAggregation_PipelineBatchesAndErrorPaths(t *testing.T) {
	ctx, secCtx, storageCtx, now := newWave2AuditTestEnv()
	winStart, winEnd := now.Add(-time.Hour), now

	// 1. Multi-batch merge + BulkUpdate failure (swallowed, result still returned)
	allEvents := []map[string]any{
		makeWave2AuditEvent("AUD-1", objects.ObjectStatusCompleted, "object_creation", now.Add(-30*time.Minute)),
		makeWave2AuditEvent("AUD-2", objects.ObjectStatusCompleted, "object_update", now.Add(-20*time.Minute)),
		makeWave2AuditEvent("AUD-3", objects.ObjectStatusFailed, "object_deletion", now.Add(-10*time.Minute)),
	}
	batchStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, filter ListFilter) (*QueryResult, error) {
			if filter.Kind != MetricKindAuditEvent || filter.Offset >= len(allEvents) {
				return &QueryResult{}, nil
			}
			end := filter.Offset + filter.Limit
			if filter.Limit <= 0 || end > len(allEvents) {
				end = len(allEvents)
			}
			return &QueryResult{Objects: allEvents[filter.Offset:end]}, nil
		},
		bulkUpdateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []BulkUpdateItem) (*BulkResult, error) {
			return nil, errors.New("mark update failure")
		},
	}
	svc := NewAuditAggregationServiceWithBatchSize(batchStub, 2)
	res, err := svc.AggregateAuditEvents(ctx, secCtx, storageCtx, winStart, winEnd)
	if err != nil {
		t.Fatalf("AggregateAuditEvents multi-batch failed: %v", err)
	}
	if res.EventCount != 3 || res.MetricsCreated != 1 {
		t.Fatalf("unexpected aggregation result: %+v", res)
	}

	// 2. Empty events path
	emptyRes, err := NewAuditAggregationService(&wave2StorageStub{}).AggregateAuditEvents(ctx, secCtx, storageCtx, winStart, winEnd)
	if err != nil || emptyRes.EventCount != 0 {
		t.Fatalf("expected empty aggregation result, got %+v err=%v", emptyRes, err)
	}

	// 3. Ingest List error path
	errStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("list boom")
		},
	}
	if _, err := NewAuditAggregationService(errStub).AggregateAuditEvents(ctx, secCtx, storageCtx, winStart, winEnd); err == nil {
		t.Fatal("expected error from AggregateAuditEvents on List failure")
	}
}

func TestWave2AuditAggregation_CommitAndValidatorBoundaries(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	winStart, winEnd := now.Add(-time.Hour), now

	// Invalid metric map type
	svc := NewAuditAggregationService(&wave2StorageStub{})
	if _, err := svc.commitAuditAggregation(ctx, secCtx, winStart, winEnd, "not-a-map", []string{"AUD-1"}); err == nil {
		t.Fatal("expected error for invalid metric type")
	}

	// Context cancelled before Create
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.commitAuditAggregation(cancelledCtx, secCtx, winStart, winEnd, map[string]any{"id": "AAM-1"}, []string{"AUD-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled before Create, got %v", err)
	}

	// Create failure
	createFailSvc := NewAuditAggregationService(&wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("create boom")
		},
	})
	if _, err := createFailSvc.commitAuditAggregation(ctx, secCtx, winStart, winEnd, map[string]any{"id": "AAM-2"}, []string{"AUD-1"}); err == nil {
		t.Fatal("expected error when Create fails")
	}

	// Context cancelled during Create
	cancelDuringCtx, cancelDuring := context.WithCancel(ctx)
	cancelDuringSvc := NewAuditAggregationService(&wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			cancelDuring()
			return nil
		},
	})
	if _, err := cancelDuringSvc.commitAuditAggregation(cancelDuringCtx, secCtx, winStart, winEnd, map[string]any{"id": "AAM-3"}, []string{"AUD-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after Create, got %v", err)
	}

	// resolveAuditAggregationIDValidator with FileObjectStorage missing specs dir
	_, fosNoSpecs := newWave2FileStorage(t, false)
	fosNoSpecsSvc := NewAuditAggregationService(fosNoSpecs)
	if _, err := fosNoSpecsSvc.resolveAuditAggregationIDValidator(); err != nil {
		t.Fatalf("resolveAuditAggregationIDValidator without local specs dir failed: %v", err)
	}
	fosNoSpecsSvc.ensureAuditEventCASIndexPopulated(ctx)
	svc.ensureAuditEventCASIndexPopulated(ctx)
}

func TestWave2AuditAggregationQuery_QueryAndFilterBoundaries(t *testing.T) {
	ctx, secCtx, storageCtx, cutoff := newWave2AuditTestEnv()

	// QueryOldAggregatedEvents success and error
	okStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AUD-10"}, {objects.FieldKeyID: "AUD-11"}}}, nil
		},
	}
	ids, err := NewAuditAggregationService(okStub).QueryOldAggregatedEvents(ctx, secCtx, storageCtx, cutoff)
	if err != nil || len(ids) != 2 {
		t.Fatalf("QueryOldAggregatedEvents: ids=%v err=%v", ids, err)
	}

	errStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("query failure")
		},
	}
	if _, err := NewAuditAggregationService(errStub).QueryOldAggregatedEvents(ctx, secCtx, storageCtx, cutoff); err == nil {
		t.Fatal("expected QueryOldAggregatedEvents error")
	}

	// QueryOldAuditEventsByAge: success, generic error, and DeadlineExceeded error
	ageIDs, err := NewAuditAggregationService(okStub).QueryOldAuditEventsByAge(ctx, secCtx, storageCtx, cutoff, 10)
	if err != nil || len(ageIDs) != 2 {
		t.Fatalf("QueryOldAuditEventsByAge: ids=%v err=%v", ageIDs, err)
	}
	if _, err := NewAuditAggregationService(errStub).QueryOldAuditEventsByAge(ctx, secCtx, storageCtx, cutoff, 10); err == nil {
		t.Fatal("expected QueryOldAuditEventsByAge generic error")
	}

	expiredCtx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	timeoutIDs, err := NewAuditAggregationService(errStub).QueryOldAuditEventsByAge(expiredCtx, secCtx, storageCtx, cutoff, 10)
	if err != nil || len(timeoutIDs) != 0 {
		t.Fatalf("expected empty slice on DeadlineExceeded, got ids=%v err=%v", timeoutIDs, err)
	}

	// filterOutArchivedEvents: timeout & generic error
	if got := NewAuditAggregationService(errStub).filterOutArchivedEvents(expiredCtx, secCtx, storageCtx, []string{"AUD-1"}); len(got) != 0 {
		t.Fatalf("expected empty on filter timeout, got %v", got)
	}
	if got := NewAuditAggregationService(errStub).filterOutArchivedEvents(ctx, secCtx, storageCtx, []string{"AUD-1"}); len(got) != 0 {
		t.Fatalf("expected empty on filter error, got %v", got)
	}
}

func TestWave2AuditAggregationQuery_CacheAndCleanupBoundaries(t *testing.T) {
	ctx, secCtx, storageCtx, now := newWave2AuditTestEnv()

	// Populated and unpopulated high-volume cache paths with FileObjectStorage
	projectRoot, fos := newWave2FileStorage(t, true)
	cache := GetGlobalHighVolumeEventCache()
	cache.InvalidateForProject(projectRoot)
	fosSvc := NewAuditAggregationService(fos)
	if _, err := fosSvc.QueryOldAuditEventsByAge(ctx, secCtx, storageCtx, now, 5); err != nil {
		t.Fatalf("QueryOldAuditEventsByAge unpopulated cache failed: %v", err)
	}
	if err := cache.BuildCache(ctx, projectRoot, fos); err != nil {
		t.Fatalf("BuildCache failed: %v", err)
	}
	cache.Set(&HighVolumeEventCacheEntry{
		ID: "AUD-901", Kind: MetricKindAuditEvent, CreatedAt: now.Add(-2 * time.Hour), Exists: true,
	})
	if _, err := fosSvc.QueryOldAuditEventsByAge(ctx, secCtx, storageCtx, now, 5); err != nil {
		t.Fatalf("QueryOldAuditEventsByAge populated cache failed: %v", err)
	}

	// CleanupAggregatedEvents: cancelled context
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fosSvc.CleanupAggregatedEvents(cancelledCtx, secCtx, []string{"AUD-1"}, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// CleanupAggregatedEvents archive=true: none remaining, then 1 remaining
	archiveStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AUD-2"}}}, nil
		},
	}
	if n, err := NewAuditAggregationService(&wave2StorageStub{}).CleanupAggregatedEvents(ctx, secCtx, []string{"AUD-1"}, true); err != nil || n != 0 {
		t.Fatalf("archive all-already-archived: n=%d err=%v", n, err)
	}
	if n, err := NewAuditAggregationService(archiveStub).CleanupAggregatedEvents(ctx, secCtx, []string{"AUD-2"}, true); err != nil || n != 1 {
		t.Fatalf("archive non-archived: n=%d err=%v", n, err)
	}

	// CleanupAggregatedEvents archive=false: DeleteIDs error, WrapAllFailed with/without detail, success
	delErrSvc := NewAuditAggregationService(&wave2StorageStub{
		bulkDeleteFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*BulkResult, error) {
			return nil, errors.New("delete boom")
		},
	})
	if _, err := delErrSvc.CleanupAggregatedEvents(ctx, secCtx, []string{"AUD-1..AUD-2"}, false); err == nil {
		t.Fatal("expected delete error")
	}

	for _, msg := range []string{"locked file", ""} {
		failMsg := msg
		allFailSvc := NewAuditAggregationService(&wave2StorageStub{
			bulkDeleteFn: func(_ context.Context, _ *pkgctx.SecurityContext, ids []string, _ bool) (*BulkResult, error) {
				return &BulkResult{
					FailureCount: len(ids),
					TotalCount:   len(ids),
					Errors:       []BulkOperationError{{ID: ids[0], Message: failMsg}},
				}, nil
			},
		})
		if _, err := allFailSvc.CleanupAggregatedEvents(ctx, secCtx, []string{"AUD-1"}, false); err == nil {
			t.Fatalf("expected WrapAllFailed error for msg=%q", failMsg)
		}
	}

	// Success with FileObjectStorage invalidates cache
	if _, err := fosSvc.CleanupAggregatedEvents(WithCLIOperation(ctx), secCtx, []string{}, false); err != nil {
		t.Fatalf("CleanupAggregatedEvents on fos failed: %v", err)
	}
}

func TestWave2AuditEventsBulk_DeferFlushAndStreamBatch(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// WithDeferAuditEvents(nil) and IsDeferAuditEvents
	var nilCtx context.Context
	deferredNil := WithDeferAuditEvents(nilCtx)
	if !IsDeferAuditEvents(deferredNil) || IsDeferAuditEvents(ctx) {
		t.Fatal("unexpected defer audit context state")
	}
	// Enqueue with nil options is a no-op
	EnqueuePendingAuditEvent(PendingAuditItem{ProjectRoot: "ignored", Options: nil})
	// Flush with nil provider or empty root is a no-op
	FlushPendingAuditEvents(ctx, "", &wave2StorageStub{}, secCtx)
	FlushPendingAuditEvents(ctx, "proj", nil, secCtx)

	// Non-stream BulkCreate success & error + preserving other project's queued items
	disableStreamStorageForTest(t)
	rootA := filepath.Join(t.TempDir(), "proj-a")
	rootB := filepath.Join(t.TempDir(), "proj-b")
	mustEnsureProcessSpecsLayout(t, rootA)
	mustEnsureProcessSpecsLayout(t, rootB)

	EnqueuePendingAuditEvent(PendingAuditItem{
		ProjectRoot: rootA,
		SecCtx:      secCtx,
		Options:     &AuditEventOptions{EventType: "object_creation", Operation: "opA"},
	})
	EnqueuePendingAuditEvent(PendingAuditItem{
		ProjectRoot: rootB,
		SecCtx:      secCtx,
		Options:     &AuditEventOptions{EventType: "object_update", Operation: "opB"},
	})
	FlushPendingAuditEvents(ctx, rootA, &wave2StorageStub{}, nil)

	// Drain rootB with failing BulkCreate
	failBulk := &wave2StorageStub{
		bulkCreateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []map[string]any) (*BulkResult, error) {
			return nil, errors.New("bulk create fail")
		},
	}
	FlushPendingAuditEvents(ctx, rootB, failBulk, secCtx)
	// Empty flush after drain
	FlushPendingAuditEvents(ctx, rootB, failBulk, secCtx)
}

func TestWave2AuditEventsBulk_StreamDirectAndBuildFallback(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	projectRoot, fos := newWave2FileStorage(t, true)

	// nil receiver and empty instances
	var nilFOS *FileObjectStorage
	if err := nilFOS.writeStreamBatchDirect(objects.KindAuditEvent, nil); err != nil {
		t.Fatalf("nil receiver writeStreamBatchDirect failed: %v", err)
	}
	if err := fos.writeStreamBatchDirect(objects.KindAuditEvent, []map[string]any{{objects.FieldKeyKind: objects.KindAuditEvent}}); err != nil {
		t.Fatalf("missing ID writeStreamBatchDirect failed: %v", err)
	}

	inst := makeWave2AuditEvent("AUD-7001", objects.ObjectStatusCompleted, "object_creation", now)
	if err := fos.writeStreamBatchDirect(objects.KindAuditEvent, []map[string]any{inst}); err != nil {
		t.Fatalf("writeStreamBatchDirect first call failed: %v", err)
	}
	// Second call skips duplicate stream location
	if err := fos.writeStreamBatchDirect(objects.KindAuditEvent, []map[string]any{inst}); err != nil {
		t.Fatalf("writeStreamBatchDirect duplicate skip failed: %v", err)
	}

	// buildPendingAuditInstances: empty, nil option skip, and MkdirAll failure fallback
	if got := buildPendingAuditInstances(ctx, projectRoot, nil, fos); got != nil {
		t.Fatalf("expected nil for empty batch, got %v", got)
	}
	items := []PendingAuditItem{
		{ProjectRoot: projectRoot, SecCtx: secCtx, FileStorage: fos, Options: nil},
		{ProjectRoot: projectRoot, SecCtx: secCtx, FileStorage: fos, Options: &AuditEventOptions{EventType: "object_creation", Operation: "ok"}},
	}
	built := buildPendingAuditInstances(ctx, projectRoot, items, nil)
	if len(built) != 1 {
		t.Fatalf("expected 1 built instance, got %d", len(built))
	}

	// Blocking regular file triggers MkdirAll error and fallback loop
	blockedRoot := filepath.Join(t.TempDir(), "blocked")
	if err := fileutil.WriteFile(blockedRoot, []byte("file-not-dir"), 0600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	fallbackItems := []PendingAuditItem{
		{ProjectRoot: blockedRoot, SecCtx: secCtx, Options: &AuditEventOptions{EventType: "object_creation", Operation: "fail"}},
	}
	if got := buildPendingAuditInstances(ctx, blockedRoot, fallbackItems, &wave2StorageStub{}); len(got) != 0 {
		t.Fatalf("expected 0 instances on blocked dir fallback, got %d", len(got))
	}
}

func TestWave2AuditEventsHelper_NormalizeAndBuildInstance(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	norm, meta := NormalizeAuditEventType("definitely_unknown_event_type_xyz", nil)
	if norm == "" || meta == nil {
		t.Fatalf("expected normalized event type and metadata, got norm=%q meta=%v", norm, meta)
	}

	// Empty root and nil options return nil, nil
	if inst, err := BuildAuditEventInstance(ctx, "", secCtx, &AuditEventOptions{}, nil); err != nil || inst != nil {
		t.Fatalf("empty root: inst=%v err=%v", inst, err)
	}
	if inst, err := BuildAuditEventInstance(ctx, t.TempDir(), secCtx, nil, nil); err != nil || inst != nil {
		t.Fatalf("nil options: inst=%v err=%v", inst, err)
	}

	// With storageProvider == nil (uses cachedStorageProviders.GetOrCreate)
	projectRoot, fos := newWave2FileStorage(t, true)
	if fos == nil {
		t.Fatal("expected non-nil FileObjectStorage")
	}
	inst, err := BuildAuditEventInstance(ctx, projectRoot, secCtx, &AuditEventOptions{
		EventType: "object_creation",
		Operation: "wave2 build",
	}, nil)
	if err != nil || inst == nil {
		t.Fatalf("BuildAuditEventInstance(nil provider) failed: inst=%v err=%v", inst, err)
	}

	// Blocked project root fails MkdirAll
	blockedRoot := filepath.Join(t.TempDir(), "blocked-root")
	if err := fileutil.WriteFile(blockedRoot, []byte("x"), 0600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, err := BuildAuditEventInstance(ctx, blockedRoot, secCtx, &AuditEventOptions{EventType: "object_creation"}, &wave2StorageStub{}); err == nil {
		t.Fatal("expected MkdirAll error on blocked root")
	}
}

func TestWave2AuditEventsHelperCreate_FullLifecycleAndOutcomes(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	if now.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
	projectRoot, fos := newWave2FileStorage(t, true)

	// Re-entrant creating context returns nil immediately
	if err := CreateAuditEventWithBuilder(audit.WithCreatingEvent(ctx), projectRoot, secCtx, fos, &AuditEventOptions{
		EventType: "object_creation",
		Severity:  audit.SeverityHigh,
	}); err != nil {
		t.Fatalf("re-entrant context should return nil, got %v", err)
	}

	// Success with FileObjectStorage and with nil provider (resolved via cache)
	if err := CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, fos, &AuditEventOptions{
		EventType: "object_creation",
		Operation: "create on fos",
	}); err != nil {
		t.Fatalf("CreateAuditEventWithBuilder(fos) failed: %v", err)
	}
	if err := CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, nil, &AuditEventOptions{
		EventType: "object_update",
		Operation: "create with cached provider",
	}); err != nil {
		t.Fatalf("CreateAuditEventWithBuilder(nil provider) failed: %v", err)
	}

	// Duplicate and error persist paths via stub storage
	dupStub := &wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return ErrObjectExists
		},
	}
	if err := CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, dupStub, &AuditEventOptions{
		EventType: "object_creation",
		Operation: "dup test",
	}); err != nil {
		t.Fatalf("duplicate create should succeed best-effort, got %v", err)
	}

	var onErrCalled bool
	failStub := &wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("disk full")
		},
	}
	err := CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, failStub, &AuditEventOptions{
		EventType: "security_alert",
		Severity:  audit.SeverityHigh,
		Operation: "fail closed test",
		OnError:   func(error) { onErrCalled = true },
	})
	if err == nil || !onErrCalled {
		t.Fatalf("expected fail-closed error and OnError callback, got err=%v called=%v", err, onErrCalled)
	}
}

func TestWave2AuditEventsHelperCreate_DispatchAndPersistClassifiers(t *testing.T) {
	opts := &AuditEventOptions{
		EventType:  "object_creation",
		TargetID:   "GOAL-1",
		TargetKind: "goal",
		Operation:  "op",
	}

	// handleAuditEventDispatchOutcome branches
	if done, err := handleAuditEventDispatchOutcome("AUD-1", opts, true, audit.DispatchResult{BufferBuildErr: errors.New("buf build")}); !done || err == nil {
		t.Fatalf("DispatchBufferBuildFailed: done=%v err=%v", done, err)
	}
	if done, err := handleAuditEventDispatchOutcome("AUD-2", opts, false, audit.DispatchResult{ImmediateBuildErr: errors.New("imm build")}); !done || err != nil {
		t.Fatalf("DispatchImmediateBuildFailed(best-effort): done=%v err=%v", done, err)
	}
	if done, err := handleAuditEventDispatchOutcome("AUD-3", opts, false, audit.DispatchResult{Buffered: true}); !done || err != nil {
		t.Fatalf("DispatchBuffered: done=%v err=%v", done, err)
	}
	if done, err := handleAuditEventDispatchOutcome("AUD-4", opts, false, audit.DispatchResult{}); done || err != nil {
		t.Fatalf("DispatchDefault: done=%v err=%v", done, err)
	}

	// handleAuditEventPersistOutcome branches
	dupRes := audit.DispatchResult{Persist: audit.PersistResult{Err: ErrObjectExists, AlreadyExists: true}}
	if err := handleAuditEventPersistOutcome("AUD-5", opts, true, dupRes); err != nil {
		t.Fatalf("PersistLogDuplicate should return nil, got %v", err)
	}
	errRes := audit.DispatchResult{Persist: audit.PersistResult{Err: errors.New("write err")}}
	if err := handleAuditEventPersistOutcome("AUD-6", opts, false, errRes); err != nil {
		t.Fatalf("PersistLogError(best-effort) should return nil, got %v", err)
	}
	if err := handleAuditEventPersistOutcome("AUD-7", opts, true, errRes); err == nil {
		t.Fatal("PersistLogError(failClosed) should return error")
	}
}

func TestWave2AuditAggregation_SeamsAndErrorBranches(t *testing.T) {
	_, fos := newWave2FileStorage(t, true)
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	events := []map[string]any{makeWave2AuditEvent("AUD-71", objects.ObjectStatusCompleted, "object_creation", now)}

	svc := NewAuditAggregationService(fos)
	if a, e := svc.GetAuditAggregationStats(); a < 0 || e < 0 {
		t.Fatalf("unexpected stats: %d %d", a, e)
	}

	origSchema := auditAggregationSchemaVersion
	origBuilder := auditAggregationNewBuilder
	origCAS := auditAggregationUsesCAS
	t.Cleanup(func() {
		auditAggregationSchemaVersion = origSchema
		auditAggregationNewBuilder = origBuilder
		auditAggregationUsesCAS = origCAS
	})

	// SchemaVersion fallback + non-CAS generateID success path
	auditAggregationSchemaVersion = func(string) (string, error) { return "", errors.New("schema err") }
	auditAggregationUsesCAS = func(*FileObjectStorage, string) bool { return false }
	metric, ids, err := svc.aggregateEvents(ctx, secCtx, events, now.Add(-time.Hour), now)
	if err != nil || len(ids) != 1 || metric == nil {
		t.Fatalf("aggregateEvents fallback failed: metric=%v ids=%v err=%v", metric, ids, err)
	}

	// Non-CAS generateID error fallback + builder.Build error
	auditAggregationNewBuilder = func(string, string) instance_builders.InstanceBuilder {
		return &wave2FailingBuilder{err: errors.New("build boom")}
	}
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if m, _, err := svc.aggregateEvents(cancelledCtx, secCtx, events, now.Add(-time.Hour), now); err == nil || m != nil {
		t.Fatalf("expected build error, got m=%v err=%v", m, err)
	}
}

func TestWave2AuditEventsHelper_SpecLoadAndCreateErrorBranches(t *testing.T) {
	origLoad := loadAuditEventSpec
	t.Cleanup(func() { loadAuditEventSpec = origLoad })

	cases := []struct {
		name string
		spec *objects.Spec
		err  error
		want string
	}{
		{"load error", nil, errors.New("missing"), ""},
		{"missing field", &objects.Spec{ResolvedFields: map[string]any{}}, nil, ""},
		{"missing validation", &objects.Spec{ResolvedFields: map[string]any{auditFieldEventType: map[string]any{}}}, nil, ""},
		{"missing enum", &objects.Spec{ResolvedFields: map[string]any{auditFieldEventType: map[string]any{"validation": map[string]any{}}}}, nil, ""},
		{"custom enum", &objects.Spec{ResolvedFields: map[string]any{auditFieldEventType: map[string]any{"validation": map[string]any{"enum": []any{"custom_only"}}}}}, nil, "custom_only"},
	}
	for _, tc := range cases {
		loadAuditEventSpec = func() (*objects.Spec, error) { return tc.spec, tc.err }
		info := loadAllowedAuditEventTypeInfo()
		if info.fallback != tc.want {
			t.Fatalf("%s: fallback = %q, want %q", tc.name, info.fallback, tc.want)
		}
	}
	loadAuditEventSpec = origLoad

	// CreateAuditEventWithBuilder: fail-closed empty root, blocked MkdirAll, and nil options fail-closed check
	if isFailClosedAuditEvent(nil) || !isFailClosedAuditEvent(&AuditEventOptions{TargetID: "SCH-1", TargetKind: objects.KindSchedulerJob}) {
		t.Fatal("unexpected isFailClosedAuditEvent result")
	}
	var onErr bool
	if err := CreateAuditEventWithBuilder(context.Background(), "", pkgctx.NewSystemSecurityContext(), nil, &AuditEventOptions{
		Severity: audit.SeverityHigh,
		OnError:  func(error) { onErr = true },
	}); err == nil || !onErr {
		t.Fatalf("expected fail-closed empty root error, err=%v onErr=%v", err, onErr)
	}
	blockedRoot := filepath.Join(t.TempDir(), "blocked-create")
	if err := fileutil.WriteFile(blockedRoot, []byte("x"), 0600); err != nil {
		t.Fatalf("write blocked file: %v", err)
	}
	if err := CreateAuditEventWithBuilder(context.Background(), blockedRoot, pkgctx.NewSystemSecurityContext(), &wave2StorageStub{}, &AuditEventOptions{
		EventType: "object_creation",
		Severity:  audit.SeverityHigh,
	}); err == nil {
		t.Fatal("expected fail-closed MkdirAll error on blocked root")
	}
	if _, err := resolveAuditEventStorageProvider(context.Background(), blockedRoot, nil); err == nil {
		t.Fatal("expected resolveAuditEventStorageProvider error on blocked root")
	}
	if _, err := BuildAuditEventInstance(context.Background(), blockedRoot, pkgctx.NewSystemSecurityContext(), &AuditEventOptions{EventType: "object_creation"}, nil); err == nil {
		t.Fatal("expected BuildAuditEventInstance error on blocked root with nil provider")
	}
}
