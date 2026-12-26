package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2ChangeJournalAggregation_BatchesMergeAndErrors(t *testing.T) {
	ctx, secCtx, storageCtx, now := newWave2AuditTestEnv()
	winStart, winEnd := now.Add(-time.Hour), now

	svcDefault := NewChangeJournalAggregationServiceWithBatchSize(&wave2StorageStub{}, 0)
	if svcDefault.batchSize != DefaultBatchSize {
		t.Fatalf("expected default batch size %d, got %d", DefaultBatchSize, svcDefault.batchSize)
	}

	entries := []map[string]any{
		{objects.FieldKeyID: "CJE-1", objects.FieldKeyChangeType: "create"},
		{objects.FieldKeyID: "CJE-2", objects.FieldKeyChangeType: "update"},
		{objects.FieldKeyID: "CJE-3", objects.FieldKeyChangeType: ""},
	}
	multiStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, filter ListFilter) (*QueryResult, error) {
			if filter.Kind == objects.KindAuditAggregationMetric {
				return &QueryResult{}, nil
			}
			if filter.Offset >= len(entries) {
				return &QueryResult{}, nil
			}
			end := filter.Offset + filter.Limit
			if filter.Limit <= 0 || end > len(entries) {
				end = len(entries)
			}
			return &QueryResult{Objects: entries[filter.Offset:end]}, nil
		},
		bulkUpdateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []BulkUpdateItem) (*BulkResult, error) {
			return nil, errors.New("mark failed")
		},
	}
	svc := NewChangeJournalAggregationServiceWithBatchSize(multiStub, 2)
	res, err := svc.AggregateChangeJournalEntries(ctx, secCtx, storageCtx, winStart, winEnd)
	if err != nil {
		t.Fatalf("AggregateChangeJournalEntries multi-batch failed: %v", err)
	}
	if res.EntryCount != 3 || res.MetricsCreated != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// List error and Create error paths
	listErrSvc := NewChangeJournalAggregationService(&wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("list boom")
		},
	})
	if _, err := listErrSvc.AggregateChangeJournalEntries(ctx, secCtx, storageCtx, winStart, winEnd); err == nil {
		t.Fatal("expected error when List fails")
	}

	createErrStub := &wave2StorageStub{
		listFn: multiStub.listFn,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("create metric boom")
		},
	}
	if _, err := NewChangeJournalAggregationService(createErrStub).AggregateChangeJournalEntries(ctx, secCtx, storageCtx, winStart, winEnd); err == nil {
		t.Fatal("expected error when Create fails")
	}
}

func TestWave2ChangeJournalAggregation_MetricLookupMergeAndContext(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	winStart := now.Add(-time.Hour).Format(time.RFC3339)
	winEnd := now.Format(time.RFC3339)

	// mergeAggregationMetrics with nil type counts and later last_seen
	svc := NewChangeJournalAggregationService(&wave2StorageStub{})
	merged := svc.mergeAggregationMetrics(
		map[string]any{
			objects.FieldKeyEventCount:             1,
			objects.FieldKeyLastSeen:               "2025-01-01T00:00:00Z",
			objects.FieldKeyAggregationWindowStart: winStart,
			objects.FieldKeyAggregationWindowEnd:   winEnd,
		},
		map[string]any{
			objects.FieldKeyEventCount: 2,
			objects.FieldKeyLastSeen:   "2025-01-02T00:00:00Z",
		},
	)
	if merged[objects.FieldKeyLastSeen] != "2025-01-02T00:00:00Z" || merged[objects.FieldKeyEventCount] != 3 {
		t.Fatalf("unexpected merged metric: %#v", merged)
	}

	// findExistingMetricByWindow: found, not found, and error
	foundSvc := NewChangeJournalAggregationService(&wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "CJA-1"}}}, nil
		},
	})
	if m, err := foundSvc.findExistingMetricByWindow(ctx, secCtx, winStart, winEnd); err != nil || m[objects.FieldKeyID] != "CJA-1" {
		t.Fatalf("findExistingMetricByWindow found: m=%v err=%v", m, err)
	}
	if _, err := svc.findExistingMetricByWindow(ctx, secCtx, winStart, winEnd); err == nil {
		t.Fatal("expected not-found error from findExistingMetricByWindow")
	}
	errSvc := NewChangeJournalAggregationService(&wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("window list err")
		},
	})
	if _, err := errSvc.findExistingMetricByWindow(ctx, secCtx, winStart, winEnd); err == nil {
		t.Fatal("expected list error from findExistingMetricByWindow")
	}

	// findExistingMetricByOverlappingWindow and markEntriesAsAggregated(empty)
	if overlapID := svc.findExistingMetricByOverlappingWindow(ctx, secCtx, winStart, winEnd); overlapID != "" {
		t.Fatalf("expected empty overlap ID, got %q", overlapID)
	}
	if n, err := svc.markEntriesAsAggregated(ctx, secCtx, nil); err != nil || n != 0 {
		t.Fatalf("markEntriesAsAggregated(nil): n=%d err=%v", n, err)
	}

	// createAggregationMetric cancelled context path
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.createAggregationMetric(cancelledCtx, secCtx, map[string]any{objects.FieldKeyID: "CJA-2"}); err == nil {
		t.Fatal("expected error for cancelled createAggregationMetric")
	}
}

func TestWave2ChangeJournalAggregationQuery_Branches(t *testing.T) {
	ctx, secCtx, storageCtx, cutoff := newWave2AuditTestEnv()

	// QueryOldAggregatedEntries & QueryOldEntriesByAge with valid + empty ID objects
	okStub := &wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return &QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "CJE-1"},
				{objects.FieldKeyKind: objects.KindChangeJournalEntry},
			}}, nil
		},
	}
	svc := NewChangeJournalAggregationService(okStub)
	ids, err := svc.QueryOldAggregatedEntries(ctx, secCtx, storageCtx, cutoff)
	if err != nil || len(ids) != 1 || ids[0] != "CJE-1" {
		t.Fatalf("QueryOldAggregatedEntries: ids=%v err=%v", ids, err)
	}
	ageIDs, err := svc.QueryOldEntriesByAge(ctx, secCtx, storageCtx, cutoff, 5)
	if err != nil || len(ageIDs) != 1 {
		t.Fatalf("QueryOldEntriesByAge: ids=%v err=%v", ageIDs, err)
	}

	// Query errors
	errSvc := NewChangeJournalAggregationService(&wave2StorageStub{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
			return nil, errors.New("query err")
		},
		bulkUpdateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []BulkUpdateItem) (*BulkResult, error) {
			return nil, errors.New("archive err")
		},
		bulkDeleteFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*BulkResult, error) {
			return nil, errors.New("delete err")
		},
	})
	if _, err := errSvc.QueryOldAggregatedEntries(ctx, secCtx, storageCtx, cutoff); err == nil {
		t.Fatal("expected QueryOldAggregatedEntries error")
	}
	if _, err := errSvc.QueryOldEntriesByAge(ctx, secCtx, storageCtx, cutoff, 5); err == nil {
		t.Fatal("expected QueryOldEntriesByAge error")
	}

	// CleanupAggregatedEntries: archive success/error, non-FOS bulk delete success/error
	if n, err := svc.CleanupAggregatedEntries(ctx, secCtx, []string{"CJE-1"}, true); err != nil || n != 1 {
		t.Fatalf("CleanupAggregatedEntries(archive): n=%d err=%v", n, err)
	}
	if _, err := errSvc.CleanupAggregatedEntries(ctx, secCtx, []string{"CJE-1"}, true); err == nil {
		t.Fatal("expected archive error")
	}
	if n, err := svc.CleanupAggregatedEntries(ctx, secCtx, []string{"CJE-1", "CJE-2"}, false); err != nil || n != 2 {
		t.Fatalf("CleanupAggregatedEntries(stub delete): n=%d err=%v", n, err)
	}
	if _, err := errSvc.CleanupAggregatedEntries(ctx, secCtx, []string{"CJE-1"}, false); err == nil {
		t.Fatal("expected stub delete error")
	}
}

func TestWave2ChangeJournalHelper_CreateIdentityCallbackAndTimestamps(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	if now.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
	projectRoot, fos := newWave2FileStorage(t, true)
	if fos == nil {
		t.Fatal("expected non-nil FileObjectStorage")
	}

	// Empty project root is a best-effort no-op
	if err := CreateChangeJournalEntryWithBuilder(ctx, "", secCtx, nil, &ChangeJournalEntryOptions{}); err != nil {
		t.Fatalf("empty root should return nil, got %v", err)
	}

	// Callback synchronization channel (zero time.Sleep)
	cbCh := make(chan string, 2)
	SetChangeJournalEventCallback(func(_ context.Context, _ string, _ ObjectStorageProvider, _, _, status, _, objectRef, _, _ string, _ time.Duration, _ error) {
		cbCh <- status + "|" + objectRef
	})
	t.Cleanup(func() { SetChangeJournalEventCallback(nil) })

	fullOpts := &ChangeJournalEntryOptions{
		ChangeType:      OpUpdate,
		ObjectRef:       "goal:GOAL-42",
		DiffSummary:     "persona switch",
		ChangedPaths:    []string{"status", "meta.owner"},
		PreviousState:   map[string]any{"status": "draft"},
		CreatedAt:       "2025-06-01T12:00:00.123456Z",
		AccountID:       "ACC-WAVE2",
		Roles:           []string{"engineer"},
		PersonaID:       "PER-NEW",
		AgentID:         "AGT-WAVE2",
		SessionID:       "SES-1",
		HostSessionID:   "HSES-1",
		ParentSessionID: "PSES-1",
		OldPersonaID:    "PER-OLD",
		NewPersonaID:    "PER-NEW",
	}

	// Success via stub storage + nil storageProvider resolution check
	if err := CreateChangeJournalEntryWithBuilder(ctx, projectRoot, secCtx, &wave2StorageStub{}, fullOpts); err != nil {
		t.Fatalf("CreateChangeJournalEntryWithBuilder(stub) failed: %v", err)
	}
	gotComplete := <-cbCh
	if gotComplete != "complete|goal:GOAL-42" {
		t.Fatalf("unexpected callback status: %q", gotComplete)
	}
	resolved := resolveChangeJournalStorageProvider(ctx, projectRoot, nil)
	if resolved == nil {
		t.Fatal("expected non-nil resolved storage provider")
	}
	t.Cleanup(func() {
		if shutErr := resolved.Shutdown(context.Background()); shutErr != nil {
			t.Errorf("shutdown resolved provider: %v", shutErr)
		}
	})

	// Failure via stub storage returning Create error + single-segment ObjectRef
	failStub := &wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("persist err")
		},
	}
	errOpts := &ChangeJournalEntryOptions{
		ChangeType:  "update",
		ObjectRef:   "UNQUALIFIED-ID",
		DiffSummary: "err test",
		CreatedAt:   "not-a-timestamp",
	}
	if err := CreateChangeJournalEntryWithBuilder(ctx, projectRoot, nil, failStub, errOpts); err != nil {
		t.Fatalf("CreateChangeJournalEntryWithBuilder(failStub) should be best-effort nil, got %v", err)
	}
	gotErr := <-cbCh
	if gotErr != "error|UNQUALIFIED-ID" {
		t.Fatalf("unexpected error callback status: %q", gotErr)
	}
}

func TestWave2ChangeJournalHelper_NonStreamIDAndTimestamps(t *testing.T) {
	disableStreamStorageForTest(t)
	ctx := context.Background()
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	// resolveChangeJournalCreatedAt all 4 branches
	if got := resolveChangeJournalCreatedAt(now, ""); got != now.Format(time.RFC3339) {
		t.Fatalf("empty created_at = %q", got)
	}
	if got := resolveChangeJournalCreatedAt(now, "2026-01-01T00:00:00Z"); got != "2026-01-01T00:00:00Z" {
		t.Fatalf("rfc3339 created_at = %q", got)
	}
	if got := resolveChangeJournalCreatedAt(now, "2026-01-01T00:00:00.5Z"); got != "2026-01-01T00:00:00Z" {
		t.Fatalf("rfc3339nano created_at = %q", got)
	}
	if got := resolveChangeJournalCreatedAt(now, "invalid"); got != now.Format(time.RFC3339) {
		t.Fatalf("invalid created_at = %q", got)
	}

	// Non-stream allocateChangeJournalID success & MkdirAll error
	projectRoot, fos := newWave2FileStorage(t, true)
	if fos == nil {
		t.Fatal("expected non-nil FileObjectStorage")
	}
	id, ok := allocateChangeJournalID(ctx, projectRoot, now)
	if !ok || id == "" {
		t.Fatalf("allocateChangeJournalID(non-stream) failed: id=%q ok=%v", id, ok)
	}

	blockedRoot := filepath.Join(t.TempDir(), "blocked-cj")
	if err := fileutil.WriteFile(blockedRoot, []byte("file"), 0600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, ok := allocateChangeJournalID(ctx, blockedRoot, now); ok {
		t.Fatal("expected allocateChangeJournalID to fail on blocked directory")
	}

	// parseObjectRef branches
	k, oid := parseObjectRef("goal:G-1")
	if k != "goal" || oid != "G-1" {
		t.Fatalf("parseObjectRef(goal:G-1) = (%q, %q)", k, oid)
	}
	k2, oid2 := parseObjectRef("ONLY-ID")
	if k2 != "" || oid2 != "ONLY-ID" {
		t.Fatalf("parseObjectRef(ONLY-ID) = (%q, %q)", k2, oid2)
	}
}

func TestWave2FileLockMetricsCollector_CollectAndResetBranches(t *testing.T) {
	ctx, secCtx, _, now := newWave2AuditTestEnv()
	winStart, winEnd := now.Add(-time.Hour), now

	// Disabled metrics recording path (deterministic via EnterHotPathNoPersist)
	metricsrecording.EnterHotPathNoPersist()
	disabledCollector := NewFileLockMetricsCollector(&wave2StorageStub{})
	if id, err := disabledCollector.CollectAndReset(ctx, secCtx, winStart, winEnd); err != nil || id != "" {
		metricsrecording.LeaveHotPathNoPersist()
		t.Fatalf("expected empty id when metrics disabled, got id=%q err=%v", id, err)
	}
	if id, err := disabledCollector.CollectMetrics(ctx, secCtx, winStart, winEnd); err != nil || id != "" {
		metricsrecording.LeaveHotPathNoPersist()
		t.Fatalf("expected empty id from CollectMetrics when disabled, got id=%q err=%v", id, err)
	}
	metricsrecording.LeaveHotPathNoPersist()

	// Enable metrics recording for this test
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)

	// Stub storage success + CollectAndReset
	stubCollector := NewFileLockMetricsCollector(&wave2StorageStub{})
	metricID, err := stubCollector.CollectAndReset(ctx, secCtx, winStart, winEnd)
	if err != nil || metricID == "" {
		t.Fatalf("CollectAndReset(stub) failed: id=%q err=%v", metricID, err)
	}
	cols, mets := stubCollector.GetCollectorStats()
	if cols != 1 || mets != 1 {
		t.Fatalf("expected stats (1,1), got (%d,%d)", cols, mets)
	}

	// Stub storage Create error
	failCollector := NewFileLockMetricsCollector(&wave2StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("create lock metric fail")
		},
	})
	if _, err := failCollector.CollectMetrics(ctx, secCtx, winStart, winEnd); err == nil {
		t.Fatal("expected CollectMetrics error on Create failure")
	}

	// FileObjectStorage ID resolution path
	_, fos := newWave2FileStorage(t, true)
	fosCollector := NewFileLockMetricsCollector(fos)
	if resolved := fosCollector.resolveFileLockMetricID(ctx, now); resolved == "" {
		t.Fatal("expected non-empty resolved file lock metric ID for fos")
	}

	// Non-CAS generateID + SchemaVersion error + builder.Build error seams
	origSchema := fileLockSchemaVersion
	origBuilder := fileLockNewBuilder
	origCAS := fileLockUsesCAS
	t.Cleanup(func() {
		fileLockSchemaVersion = origSchema
		fileLockNewBuilder = origBuilder
		fileLockUsesCAS = origCAS
	})
	fileLockUsesCAS = func(*FileObjectStorage, string) bool { return false }
	if id := fosCollector.resolveFileLockMetricID(ctx, now); id == "" {
		t.Fatal("expected non-empty non-CAS generated file lock metric ID")
	}
	fileLockSchemaVersion = func(string) (string, error) { return "", errors.New("schema fail") }
	if _, err := stubCollector.CollectMetrics(ctx, secCtx, winStart, winEnd); err == nil {
		t.Fatal("expected schema version error")
	}
	fileLockSchemaVersion = origSchema
	fileLockNewBuilder = func(string, string) instance_builders.InstanceBuilder {
		return &wave2FailingBuilder{err: errors.New("build fail")}
	}
	if _, err := stubCollector.CollectMetrics(ctx, secCtx, winStart, winEnd); err == nil {
		t.Fatal("expected builder.Build error")
	}
}

func TestWave2ChangeJournalHelper_ErrorAndFallbackBranches(t *testing.T) {
	disableStreamStorageForTest(t)
	ctx := context.Background()

	// Lifetime stats + nil callback guard
	SetChangeJournalEventCallback(nil)
	if getChangeJournalEventCallback() != nil {
		t.Fatal("expected nil callback after reset")
	}
	if created, failed := GetChangeJournalHelperStats(); created < 0 || failed < 0 {
		t.Fatalf("unexpected stats: %d %d", created, failed)
	}
	emitChangeJournalEvent(ctx, "", nil, "CJE-1", OpUpdate, "complete", "goal", "G-1", 0, nil)

	// Blocked project root fails factory resolution and ID allocation
	blockedRoot := filepath.Join(t.TempDir(), "blocked-cj-factory")
	if err := fileutil.WriteFile(blockedRoot, []byte("file"), 0600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if sp := resolveChangeJournalStorageProvider(ctx, blockedRoot, nil); sp != nil {
		t.Fatal("expected nil storage provider on blocked root")
	}
	if err := CreateChangeJournalEntryWithBuilder(ctx, blockedRoot, nil, nil, &ChangeJournalEntryOptions{
		ChangeType:  OpUpdate,
		ObjectRef:   "goal:G-1",
		DiffSummary: "blocked factory",
	}); err != nil {
		t.Fatalf("expected best-effort nil on factory failure, got %v", err)
	}
	if err := CreateChangeJournalEntryWithBuilder(ctx, blockedRoot, nil, &wave2StorageStub{}, &ChangeJournalEntryOptions{
		ChangeType:  OpUpdate,
		ObjectRef:   "goal:G-1",
		DiffSummary: "blocked id alloc",
	}); err != nil {
		t.Fatalf("expected best-effort nil on ID alloc failure, got %v", err)
	}

	// Empty AccountID in stampChangeJournalIdentity populates a non-empty account ID
	inst := map[string]any{}
	stampChangeJournalIdentity(ctx, nil, "ACC-FALLBACK", &ChangeJournalEntryOptions{}, inst)
	if got, _ := inst[objects.FieldKeyAccountID].(string); got == "" {
		t.Fatal("expected non-empty account_id from stampChangeJournalIdentity")
	}
}
