package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type metricStubStorage struct {
	ObjectStorageProvider
	createFn func(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error
	listFn   func(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error)
}

func (m *metricStubStorage) Create(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error {
	if m.createFn != nil {
		return m.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (m *metricStubStorage) Update(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error {
	if m.updateFn != nil {
		return m.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (m *metricStubStorage) List(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &QueryResult{}, nil
}

type stubTSDBProvider struct {
	points []TSDBPoint
	err    error
}

func (s *stubTSDBProvider) Initialize(context.Context) error { return nil }
func (s *stubTSDBProvider) WritePoint(_ context.Context, point TSDBPoint) error {
	s.points = append(s.points, point)
	return s.err
}
func (s *stubTSDBProvider) WriteBatch(context.Context, []TSDBPoint) error { return nil }
func (s *stubTSDBProvider) Query(context.Context, TSDBQuery) (*TSDBQueryResult, error) {
	return &TSDBQueryResult{}, nil
}
func (s *stubTSDBProvider) Close(context.Context) error { return nil }

func sampleAggMetric(id, start, end, source string) map[string]any {
	m := map[string]any{
		objects.FieldKeyKind:                   MetricKindAuditAggregation,
		objects.FieldKeyAggregationWindowStart: start,
		objects.FieldKeyAggregationWindowEnd:   end,
		objects.FieldKeySource:                 source,
		objects.FieldKeyEventCount:             5,
		objects.FieldKeyCreatedAt:              "2026-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:              "ACC-SYS",
		objects.FieldKeyUpdatedAt:              "2026-01-01T00:00:00Z",
		objects.FieldKeyUpdatedBy:              "ACC-SYS",
	}
	if id != "" {
		m[objects.FieldKeyID] = id
	}
	return m
}

func TestStorageBoundary_AuditAggMetric_UpsertAndOverlap(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := "2026-02-01T00:00:00Z"
	wEnd := "2026-02-01T01:00:00Z"

	// 1. Exact window match -> Update succeeds.
	var updatedID string
	stub := &metricStubStorage{
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
			if f.Limit == 1 {
				return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AAM-EXACT-1"}}}, nil
			}
			return &QueryResult{}, nil
		},
		updateFn: func(_ context.Context, _ *SecurityContext, id string, _ map[string]any) error {
			updatedID = id
			return nil
		},
	}
	svc := NewAuditAggregationService(stub)
	gotID, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ValueAuditAggregationJob))
	require.NoError(t, err)
	require.Equal(t, "AAM-EXACT-1", gotID)
	require.Equal(t, "AAM-EXACT-1", updatedID)

	// 2. Exact window match -> Update fails.
	stub.updateFn = func(_ context.Context, _ *SecurityContext, _ string, _ map[string]any) error {
		return errors.New("disk full")
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ValueAuditAggregationJob))
	require.Error(t, err)

	// 3. No exact match -> overlapping window rejected.
	stub.listFn = func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
		if f.Limit == 1 {
			return &QueryResult{}, nil
		}
		return &QueryResult{Objects: []map[string]any{{
			objects.FieldKeyID:                     "AAM-OVERLAP-1",
			objects.FieldKeyAggregationWindowStart: "2026-02-01T00:30:00Z",
			objects.FieldKeyAggregationWindowEnd:   "2026-02-01T01:30:00Z",
		}}}, nil
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ValueAuditAggregationJob))
	require.Error(t, err)
	require.Contains(t, err.Error(), "AAM-OVERLAP-1")
}

func TestStorageBoundary_AuditAggMetric_CreatePathsAndMissingID(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Direct create succeeds with ID.
	stub := &metricStubStorage{}
	svc := NewAuditAggregationService(stub)
	id, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("AAM-NEW-1", "", "", ""))
	require.NoError(t, err)
	require.Equal(t, "AAM-NEW-1", id)

	// 2. Direct create succeeds but ID not set -> error.
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", "", "", ""))
	require.Error(t, err)

	// 3. Direct create fails with non-conflict error.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error {
		return errors.New("permission denied")
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("AAM-FAIL-1", "", "", ""))
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")

	// 4. findMetricIDByAggregationWindow branches.
	exactNil := func(context.Context, *pkgctx.SecurityContext, string, string) (map[string]any, error) {
		return nil, errors.New("not found")
	}
	overlapHit := func(context.Context, *pkgctx.SecurityContext, string, string) string {
		return "AAM-FALLBACK"
	}
	require.Empty(t, findMetricIDByAggregationWindow(ctx, secCtx, map[string]any{}, exactNil, overlapHit))
	require.Equal(t, "AAM-FALLBACK", findMetricIDByAggregationWindow(ctx, secCtx,
		sampleAggMetric("", "2026-02-01T00:00:00Z", "2026-02-01T01:00:00Z", ""), exactNil, overlapHit))
	exactHit := func(context.Context, *pkgctx.SecurityContext, string, string) (map[string]any, error) {
		return map[string]any{objects.FieldKeyID: "AAM-EXACT-ID"}, nil
	}
	require.Equal(t, "AAM-EXACT-ID", findMetricIDByAggregationWindow(ctx, secCtx,
		sampleAggMetric("", "2026-02-01T00:00:00Z", "2026-02-01T01:00:00Z", ""), exactHit, overlapHit))
}

func TestStorageBoundary_AuditAggMetric_ConflictAndUpdateFailures(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := "2026-03-01T00:00:00Z"
	wEnd := "2026-03-01T01:00:00Z"

	// 1. Conflict with no ID and unlocatable window -> error.
	stub := &metricStubStorage{
		createFn: func(context.Context, *SecurityContext, map[string]any) error {
			return ErrObjectExists
		},
	}
	svc := NewAuditAggregationService(stub)
	_, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", "", "", ""))
	require.Error(t, err)

	// 2. Conflict resolved by window lookup and update succeeds.
	stub.listFn = func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
		if f.Limit == 1 {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AAM-WIN-2"}}}, nil
		}
		return &QueryResult{}, nil
	}
	gotID, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ""))
	require.NoError(t, err)
	require.Equal(t, "AAM-WIN-2", gotID)

	// 3. Conflict with non-stale update error -> wrapped update error.
	stub.updateFn = func(context.Context, *SecurityContext, string, map[string]any) error {
		return errors.New("unexpected validation error")
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("AAM-NONSTALE", "", "", ""))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unexpected validation error")

	// 4. Stale error classifier.
	require.True(t, isStaleAuditMetricUpdateError("hash mismatch detected"))
	require.True(t, isStaleAuditMetricUpdateError(ErrMsgReadHashFile))
	require.True(t, isStaleAuditMetricUpdateError(ErrMsgNoExist))
	require.True(t, isStaleAuditMetricUpdateError(ErrMsgBlockingIssues))
	require.False(t, isStaleAuditMetricUpdateError("other error"))
}

func TestStorageBoundary_AuditAggMetric_StaleRecreateBranches(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := "2026-04-01T00:00:00Z"
	wEnd := "2026-04-01T01:00:00Z"

	// 1. Hash mismatch -> recreate succeeds with generated ID.
	calls := 0
	stub := &metricStubStorage{
		createFn: func(_ context.Context, _ *SecurityContext, obj map[string]any) error {
			calls++
			if calls == 1 {
				return errors.New(ErrMsgAlreadyExists)
			}
			obj[objects.FieldKeyID] = "AAM-RECREATED-1"
			return nil
		},
		updateFn: func(context.Context, *SecurityContext, string, map[string]any) error {
			return errors.New("hash mismatch on file")
		},
	}
	svc := NewAuditAggregationService(stub)
	gotID, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("AAM-OLD-1", "", "", ""))
	require.NoError(t, err)
	require.Equal(t, "AAM-RECREATED-1", gotID)

	// 2. Stale CAS index (non-hash-mismatch) -> recreate succeeds without ID -> error.
	calls = 0
	stub.createFn = func(_ context.Context, _ *SecurityContext, _ map[string]any) error {
		calls++
		if calls == 1 {
			return ErrObjectExists
		}
		return nil
	}
	stub.updateFn = func(context.Context, *SecurityContext, string, map[string]any) error {
		return errors.New(ErrMsgNoExist)
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("AAM-OLD-2", "", "", ""))
	require.Error(t, err)

	// 3. Stale recreate hits conflict again -> recovers via findExistingMetricIDByWindow.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error {
		return ErrObjectExists
	}
	stub.listFn = func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
		if f.Limit == 1 {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "AAM-RECOVERED-3"}}}, nil
		}
		return &QueryResult{}, nil
	}
	gotID, err = svc.recreateAfterStaleAuditMetricUpdate(ctx, secCtx, "AAM-OLD-3", ErrMsgNoExist, sampleAggMetric("AAM-OLD-3", wStart, wEnd, ""))
	require.NoError(t, err)
	require.Equal(t, "AAM-RECOVERED-3", gotID)

	// 4. Stale recreate fails with non-conflict error -> wrapped error.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error {
		return errors.New("io error")
	}
	_, err = svc.recreateAfterStaleAuditMetricUpdate(ctx, secCtx, "AAM-OLD-4", "hash mismatch", sampleAggMetric("AAM-OLD-4", "", "", ""))
	require.Error(t, err)
	require.Contains(t, err.Error(), "io error")
}

func TestStorageBoundary_CleanupStaleMetricCASIndex_FileStorage(t *testing.T) {
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// Non-FileObjectStorage returns immediately.
	cleanupStaleMetricCASIndexByKind(&metricStubStorage{}, logger, MetricKindAuditAggregation, "AAM-NONFILE")

	// Missing object in real FileObjectStorage exercises ErrMsgObjectNotFound branch.
	cleanupStaleMetricCASIndexByKind(fos, logger, MetricKindAuditAggregation, "AAM-MISSING-CAS")

	// Existing object in CAS exercises cas.Delete == nil and updateReverseReferenceIndexOnDelete.
	casStore, casErr := fos.getContentAddressableStorage(MetricKindAuditAggregation)
	require.NoError(t, casErr)
	require.NoError(t, casStore.Create("AAM-STALE-1", []byte("id: AAM-STALE-1\nkind: audit_aggregation_metric\n")))
	cleanupStaleMetricCASIndexByKind(fos, logger, MetricKindAuditAggregation, "AAM-STALE-1")

	// Invalid kind exercises getContentAddressableStorage error return.
	cleanupStaleMetricCASIndexByKind(fos, logger, "", "AAM-EMPTY-KIND")
}

func TestStorageBoundary_ChangeJournalAggMetric_CreateAndConflictPaths(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := "2026-05-01T00:00:00Z"
	wEnd := "2026-05-01T01:00:00Z"

	// 1. Create success with ID, success without ID, and non-conflict error.
	stub := &metricStubStorage{}
	svc := NewChangeJournalAggregationService(stub)
	id, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("CJA-OK-1", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.NoError(t, err)
	require.Equal(t, "CJA-OK-1", id)

	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.Error(t, err)

	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error {
		return errors.New("write failure")
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("CJA-ERR-1", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.Error(t, err)

	// 2. Conflict without ID & no window match -> error.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error {
		return ErrObjectExists
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", "", "", ""))
	require.Error(t, err)

	// 3. Conflict without ID -> located by window -> Update succeeds.
	stub.listFn = func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
		if f.Limit == 1 {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "CJA-WIN-1"}}}, nil
		}
		return &QueryResult{}, nil
	}
	gotID, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.NoError(t, err)
	require.Equal(t, "CJA-WIN-1", gotID)

	// 4. Conflict -> non-stale update error.
	stub.updateFn = func(context.Context, *SecurityContext, string, map[string]any) error {
		return errors.New("schema rejected")
	}
	_, err = svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("CJA-UPD-ERR", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.Error(t, err)
	require.Contains(t, err.Error(), "schema rejected")
}

func TestStorageBoundary_ChangeJournalAggMetric_StaleRecreateAndHelpers(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := "2026-06-01T00:00:00Z"
	wEnd := "2026-06-01T01:00:00Z"

	// Helper checks.
	updates := buildChangeJournalMetricUpdateMap(sampleAggMetric("CJA-MAP-1", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.NotContains(t, updates, objects.FieldKeyID)
	require.NotContains(t, updates, objects.FieldKeyCreatedAt)
	require.NotContains(t, updates, objects.FieldKeyUpdatedAt)
	require.Contains(t, updates, objects.FieldKeyEventCount)

	require.True(t, isStaleChangeJournalMetricUpdateError("hash mismatch"))
	require.True(t, isStaleChangeJournalMetricUpdateError(ConstAuditFailedToReadHashFile))
	require.True(t, isStaleChangeJournalMetricUpdateError(ConstAuditNoSuchFileOrDirectory))
	require.True(t, isStaleChangeJournalMetricUpdateError(ConstAuditBlockingIssuesDetected))
	require.False(t, isStaleChangeJournalMetricUpdateError("unrelated"))

	// 1. Hash mismatch stale recreate succeeds with new ID.
	calls := 0
	stub := &metricStubStorage{
		createFn: func(_ context.Context, _ *SecurityContext, obj map[string]any) error {
			calls++
			if calls == 1 {
				return errors.New(ConstAuditAlreadyExists)
			}
			obj[objects.FieldKeyID] = "CJA-RECREATED-1"
			return nil
		},
		updateFn: func(context.Context, *SecurityContext, string, map[string]any) error {
			return errors.New("hash mismatch")
		},
	}
	svc := NewChangeJournalAggregationService(stub)
	gotID, err := svc.createAggregationMetricSync(ctx, secCtx, sampleAggMetric("CJA-OLD-1", wStart, wEnd, ChangeJournalAggregationMetricSource))
	require.NoError(t, err)
	require.Equal(t, "CJA-RECREATED-1", gotID)

	// 2. Non-hash-mismatch stale recreate succeeds without ID -> error.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error { return nil }
	_, err = svc.recreateAfterStaleChangeJournalMetricUpdate(ctx, secCtx, "CJA-OLD-2", ConstAuditNoSuchFileOrDirectory, sampleAggMetric("CJA-OLD-2", wStart, wEnd, ""))
	require.Error(t, err)

	// 3. Stale recreate conflict -> recovers via window lookup.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error { return ErrObjectExists }
	stub.listFn = func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
		if f.Limit == 1 {
			return &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "CJA-REC-3"}}}, nil
		}
		return &QueryResult{}, nil
	}
	gotID, err = svc.recreateAfterStaleChangeJournalMetricUpdate(ctx, secCtx, "CJA-OLD-3", ConstAuditNoSuchFileOrDirectory, sampleAggMetric("CJA-OLD-3", wStart, wEnd, ""))
	require.NoError(t, err)
	require.Equal(t, "CJA-REC-3", gotID)

	// 4. Stale recreate fails with non-conflict error.
	stub.createFn = func(context.Context, *SecurityContext, map[string]any) error { return errors.New("storage offline") }
	_, err = svc.recreateAfterStaleChangeJournalMetricUpdate(ctx, secCtx, "CJA-OLD-4", "hash mismatch", sampleAggMetric("CJA-OLD-4", "", "", ""))
	require.Error(t, err)
}

func TestStorageBoundary_AuditFlushSink_TSDBAndStorageModes(t *testing.T) {
	ctx := context.Background()
	event := map[string]any{
		objects.FieldKeyID:        "AUD-SUM-1",
		objects.FieldKeyKind:      objects.KindAuditEvent,
		objects.FieldKeyEventType: "aggregated_summary",
		objects.FieldKeyStatus:    objects.ObjectStatusCompleted,
	}
	tags := map[string]string{"source": "boundary_test"}

	// 1. TSDB path (success & error).
	tsdb := &stubTSDBProvider{}
	sinkTSDB := auditFlushSink{tsdb: tsdb}
	res := sinkTSDB.WriteSummary(ctx, "", "AUD-SUM-1", event, tags)
	require.NoError(t, res.Err)
	require.Len(t, tsdb.points, 1)

	tsdb.err = errors.New("tsdb unavailable")
	res = sinkTSDB.WriteSummary(ctx, "", "AUD-SUM-1", event, tags)
	require.Error(t, res.Err)

	// 2. Stream storage enabled: nil fileStorage errors; non-nil writes to storage.
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	if StreamStorageEnabledForKind(objects.KindAuditEvent) {
		resNil := (auditFlushSink{}).WriteSummary(ctx, filepath.Join(tmpDir, "audit", "2026"), "AUD-SUM-NIL", event, tags)
		require.Error(t, resNil.Err)

		resStream := (auditFlushSink{fileStorage: fos}).WriteSummary(ctx, filepath.Join(tmpDir, "audit", "2026"), "AUD-SUM-STRM", event, tags)
		require.NoError(t, resStream.Err)
	}

	// 3. Stream storage disabled: writes via WriteSystemObjectAndRegisterHash (both CAS and non-CAS paths).
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	auditKindDir := objects.GetDirectoryFromKind(objects.KindAuditEvent)
	summaryDir := filepath.Join(tmpDir, paths.ProcessDir, auditKindDir, "2026-01")
	require.NoError(t, fileutil.EnsureDir(summaryDir))
	resDisk := (auditFlushSink{fileStorage: fos}).WriteSummary(ctx, summaryDir, "AUD-SUM-DISK", event, tags)
	require.NoError(t, resDisk.Err)
	resDirect := (auditFlushSink{}).WriteSummary(ctx, summaryDir, "AUD-SUM-DIRECT", event, tags)
	require.NoError(t, resDirect.Err)
	require.False(t, resDirect.UsedCAS)
}
