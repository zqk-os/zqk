package scheduler

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave2AuditStorageCtx = pkgctx.StorageContext

type wave2AuditMockStorage struct {
	storagepkg.ObjectStorageProvider
	mu               sync.Mutex
	countByKind      map[string]int
	countErrByKind   map[string]error
	listFn           func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error)
	bulkDeleteFn     func(ids []string, cascade bool) (*storagepkg.BulkResult, error)
	bulkUpdateFn     func(items []storagepkg.BulkUpdateItem) (*storagepkg.BulkResult, error)
	createFn         func(obj map[string]any) error
	coverAuditEvents bool
	listCalls        int
	deleteCalls      int
	updateCalls      int
}

func (m *wave2AuditMockStorage) Count(_ context.Context, _ *pkgctx.SecurityContext, filter storagepkg.ListFilter) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err, ok := m.countErrByKind[filter.Kind]; ok && err != nil {
		return 0, err
	}
	return m.countByKind[filter.Kind], nil
}

func (m *wave2AuditMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *wave2AuditStorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	m.mu.Lock()
	cover := m.coverAuditEvents
	if !(cover && filter.Kind == objects.KindAuditAggregationMetric) {
		m.listCalls++
	}
	fn := m.listFn
	m.mu.Unlock()
	if cover && filter.Kind == objects.KindAuditAggregationMetric {
		return &storagepkg.QueryResult{
			Objects: []map[string]any{{
				objects.FieldKeyID:                     "AAM-wave2-cover",
				objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
				objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
				objects.FieldKeyAggregationWindowStart: time.Now().UTC().Add(-365 * 24 * time.Hour).Format(time.RFC3339),
				objects.FieldKeyAggregationWindowEnd:   time.Now().UTC().Add(365 * 24 * time.Hour).Format(time.RFC3339),
			}},
		}, nil
	}
	if fn != nil {
		return fn(filter)
	}
	return &storagepkg.QueryResult{}, nil
}

func (m *wave2AuditMockStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.Lock()
	cover := m.coverAuditEvents
	m.mu.Unlock()
	if cover {
		return map[string]any{
			objects.FieldKeyID:        id,
			objects.FieldKeyKind:      objects.KindAuditEvent,
			objects.FieldKeyCreatedAt: time.Now().UTC().Add(-3 * time.Hour).Format(time.RFC3339),
		}, nil
	}
	return nil, storagepkg.ErrObjectNotFound
}

func (m *wave2AuditMockStorage) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, ids []string, cascade bool) (*storagepkg.BulkResult, error) {
	m.mu.Lock()
	m.deleteCalls++
	fn := m.bulkDeleteFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ids, cascade)
	}
	return &storagepkg.BulkResult{SuccessCount: len(ids)}, nil
}

func (m *wave2AuditMockStorage) BulkUpdate(_ context.Context, _ *pkgctx.SecurityContext, items []storagepkg.BulkUpdateItem) (*storagepkg.BulkResult, error) {
	m.mu.Lock()
	m.updateCalls++
	fn := m.bulkUpdateFn
	m.mu.Unlock()
	if fn != nil {
		return fn(items)
	}
	return &storagepkg.BulkResult{SuccessCount: len(items)}, nil
}

func (m *wave2AuditMockStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	m.mu.Lock()
	fn := m.createFn
	m.mu.Unlock()
	if fn != nil {
		return fn(obj)
	}
	return nil
}

func newWave2AuditSession(
	t *testing.T,
	ctx context.Context,
	store storagepkg.ObjectStorageProvider,
	env map[string]string,
) *auditAggregationSession {
	t.Helper()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	handler := NewAuditAggregationHandler(store).(*AuditAggregationHandler)
	handler.logger = logger
	handler.projectRoot = root
	job := &ScheduledJob{
		ID:                   "SCH-audit-wave2",
		EnvironmentVariables: env,
		MaxRuntimeSeconds:    300,
	}
	session := &auditAggregationSession{
		handler:             handler,
		ctx:                 ctx,
		job:                 job,
		secCtx:              pkgctx.NewSystemSecurityContext(),
		storageCtx:          pkgctx.GetStorageContext(),
		service:             storagepkg.NewAuditAggregationServiceWithBatchSize(store, 10),
		phaseDurations:      make(map[string]float64),
		windowStart:         time.Now().UTC().Add(-time.Hour),
		windowEnd:           time.Now().UTC(),
		preAggCtx:           ctx,
		retentionMaxBatches: 8,
		catchUpMaxBatches:   8,
	}
	return session
}

func newWave2CancelledAuditSession(t *testing.T, store storagepkg.ObjectStorageProvider) *auditAggregationSession {
	t.Helper()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	return newWave2AuditSession(t, cancelCtx, store, nil)
}

func makeWave2AuditObjs(prefix string, count int) []map[string]any {
	objs := make([]map[string]any, 0, count)
	for i := 1; i <= count; i++ {
		objs = append(objs, map[string]any{
			objects.FieldKeyID:        prefix + "-" + strconv.Itoa(i),
			objects.FieldKeyKind:      objects.KindAuditEvent,
			objects.FieldKeyStatus:    "originated",
			objects.FieldKeyCreatedAt: time.Now().UTC().Add(-3 * time.Hour).Format(time.RFC3339),
			"action":                  "wave2_action",
		})
	}
	return objs
}

func TestWave2_AuditAggregation_LoadConfigAndPhaseContexts(t *testing.T) {
	t.Parallel()

	store := &wave2AuditMockStorage{}
	env := map[string]string{
		EnvKeyBatchSize:         "42",
		EnvKeyAggregationWindow: "45m",
		EnvKeyDeleteAfterDays:   "4h",
		EnvKeyArchiveEnabled:    "1",
		EnvKeyDeleteEnabled:     "0",
	}
	s := newWave2AuditSession(t, context.Background(), store, env)
	if err := s.loadConfiguration(); err != nil {
		t.Fatalf("loadConfiguration failed: %v", err)
	}
	if s.batchSize != 42 || s.windowDuration != 45*time.Minute || s.deleteAfterDuration != 4*time.Hour {
		t.Fatalf("unexpected config: batch=%d window=%v deleteAfter=%v", s.batchSize, s.windowDuration, s.deleteAfterDuration)
	}
	if !s.archiveEnabled || s.deleteEnabled {
		t.Fatalf("unexpected flags: archive=%v delete=%v", s.archiveEnabled, s.deleteEnabled)
	}

	// endPhase initializes nil map cleanly.
	s.phaseDurations = nil
	s.startPhase("init")
	s.endPhase("init")
	if _, ok := s.phaseDurations["init"]; !ok {
		t.Fatalf("expected phaseDurations to contain init")
	}

	// No deadline -> default batch caps and hasTimeRemaining true.
	s.setupPhaseContexts()
	if s.catchUpMaxBatches != 12 || s.retentionMaxBatches != 8 || !s.hasTimeRemaining() {
		t.Fatalf("unexpected no-deadline caps: catchUp=%d retention=%d remaining=%v", s.catchUpMaxBatches, s.retentionMaxBatches, s.hasTimeRemaining())
	}
	s.cleanup()

	// Tight deadline (<10m) clamps preAggDeadline to +2m, so hasTimeRemaining is false (<3m buffer).
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer shortCancel()
	sShort := newWave2AuditSession(t, shortCtx, store, nil)
	sShort.setupPhaseContexts()
	if sShort.catchUpMaxBatches != 8 || sShort.retentionMaxBatches != 6 {
		t.Fatalf("expected conservative caps with deadline, got catchUp=%d retention=%d", sShort.catchUpMaxBatches, sShort.retentionMaxBatches)
	}
	if sShort.hasTimeRemaining() {
		t.Fatalf("expected hasTimeRemaining false when clamped to 2m (< 3m buffer)")
	}
	sShort.cleanup()

	// Context without any deadline on preAggCtx returns true.
	sNoDeadline := newWave2AuditSession(t, context.Background(), store, nil)
	if !sNoDeadline.hasTimeRemaining() {
		t.Fatalf("expected hasTimeRemaining true when preAggCtx has no deadline")
	}
}

func TestWave2_AuditAggregation_DetermineEffectiveRetentionTiers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		count          int
		countErr       error
		wantRetention  time.Duration
		wantRetBatches int
		wantCatchUp    int
	}{
		{
			name:           "critical threshold preserves configured retention",
			count:          150000,
			wantRetention:  2 * time.Hour,
			wantRetBatches: 25,
			wantCatchUp:    12,
		},
		{
			name:           "very high threshold preserves configured retention",
			count:          25000,
			wantRetention:  2 * time.Hour,
			wantRetBatches: 12,
			wantCatchUp:    6,
		},
		{
			name:           "high threshold preserves configured retention",
			count:          7500,
			wantRetention:  2 * time.Hour,
			wantRetBatches: 10,
			wantCatchUp:    6,
		},
		{
			name:           "count error preserves configured retention",
			countErr:       errors.New("count unavailable"),
			wantRetention:  2 * time.Hour,
			wantRetBatches: 6,
			wantCatchUp:    6,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &wave2AuditMockStorage{
				countByKind:    map[string]int{objects.KindAuditEvent: tc.count},
				countErrByKind: map[string]error{objects.KindAuditEvent: tc.countErr},
			}
			s := newWave2AuditSession(t, context.Background(), store, nil)
			s.deleteAfterDuration = 2 * time.Hour
			s.retentionMaxBatches = 6
			s.catchUpMaxBatches = 6
			s.determineEffectiveRetention()
			if s.effectiveRetention != tc.wantRetention {
				t.Fatalf("effectiveRetention=%v, want %v", s.effectiveRetention, tc.wantRetention)
			}
			if s.retentionMaxBatches != tc.wantRetBatches || s.catchUpMaxBatches != tc.wantCatchUp {
				t.Fatalf("batches=(%d,%d), want (%d,%d)", s.retentionMaxBatches, s.catchUpMaxBatches, tc.wantRetBatches, tc.wantCatchUp)
			}
		})
	}
}

func TestWave2_AuditAggregation_PreChecksAndEnvRestore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	root := t.TempDir()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(ctx, root)
	if err != nil {
		t.Fatalf("GetOrCreate storage failed: %v", err)
	}
	t.Cleanup(func() {
		storagepkg.GetGlobalStorageProviderCache().Delete(root)
		if shutErr := provider.Shutdown(context.Background()); shutErr != nil {
			t.Logf("storage shutdown note: %v", shutErr)
		}
	})

	envKey := zqkenv.AggregationMetricCreationTimeout().Name()
	t.Setenv(envKey, "45s")

	s := newWave2AuditSession(t, ctx, provider, map[string]string{envKey: "2m"})
	s.handler.projectRoot = root
	_, checkErr := s.runPreChecks()
	if checkErr != nil {
		t.Fatalf("unexpected runPreChecks error: %v", checkErr)
	}
	if got := zqkenv.AggregationMetricCreationTimeout().Get(); got == "45s" || got == "" {
		t.Fatalf("expected timeout env to be updated during runPreChecks, got %q", got)
	}

	// Second call exercises already-populated high-volume cache branch.
	_, checkErr = s.runPreChecks()
	if checkErr != nil {
		t.Fatalf("second runPreChecks failed: %v", checkErr)
	}

	s.cleanup()
	if got := zqkenv.AggregationMetricCreationTimeout().Get(); got != "45s" {
		t.Fatalf("expected cleanup to restore env to 45s, got %q", got)
	}
}

func TestWave2_AuditAggregation_PreChecksCancelledCASRecovery(t *testing.T) {
	// Tight deadline (< 90s) triggers buildTimeout clamp to 30s and cancelled build fallback warning.
	tightCtx, tightCancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer tightCancel()

	root := t.TempDir()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(tightCtx, root)
	if err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}
	t.Cleanup(func() {
		storagepkg.GetGlobalStorageProviderCache().Delete(root)
		if shutErr := provider.Shutdown(context.Background()); shutErr != nil {
			t.Logf("shutdown note: %v", shutErr)
		}
	})

	envKey := zqkenv.AggregationMetricCreationTimeout().Name()
	t.Setenv(envKey, "")

	s := newWave2AuditSession(t, tightCtx, provider, nil)
	s.handler.projectRoot = root
	if _, retErr := s.runPreChecks(); retErr != nil {
		t.Fatalf("expected nil fatal error from runPreChecks, got %v", retErr)
	}
	s.cleanup()

	// Empty aggregation window returns a zero-count AuditAggregationResult with nil error.
	emptyRes, aggErr := newWave2AuditSession(t, context.Background(), &wave2AuditMockStorage{}, nil).runAggregation()
	if aggErr != nil || emptyRes == nil || emptyRes.EventCount != 0 || emptyRes.MetricsCreated != 0 {
		t.Fatalf("expected zero-count result and nil error for empty window, got res=%+v err=%v", emptyRes, aggErr)
	}
}

func TestWave2_AuditAggregation_RetentionFirstPassBranches(t *testing.T) {
	t.Parallel()

	// 1. Non-positive effectiveRetention returns immediately.
	emptyStore := &wave2AuditMockStorage{}
	sZero := newWave2AuditSession(t, context.Background(), emptyStore, nil)
	sZero.effectiveRetention = 0
	sZero.runRetentionFirstPass()
	if emptyStore.listCalls != 0 {
		t.Fatalf("expected 0 list calls when effectiveRetention <= 0")
	}

	// 2. Cancelled preAggCtx breaks cleanly.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sCancel := newWave2AuditSession(t, cancelCtx, emptyStore, nil)
	sCancel.effectiveRetention = time.Hour
	sCancel.archiveEnabled = true
	sCancel.runRetentionFirstPass()
	if sCancel.retentionFirstPass != 0 {
		t.Fatalf("expected 0 processed on cancelled context")
	}

	// 3. Insufficient time remaining breaks before query.
	tightCtx, tightCancel := context.WithTimeout(context.Background(), time.Minute)
	defer tightCancel()
	sTight := newWave2AuditSession(t, tightCtx, emptyStore, nil)
	sTight.effectiveRetention = time.Hour
	sTight.runRetentionFirstPass()
	if sTight.retentionFirstPass != 0 {
		t.Fatalf("expected 0 processed when time remaining < buffer")
	}

	// 4. Multi-batch progress (>5 batches) then partial batch break.
	batchNum := 0
	multiStore := &wave2AuditMockStorage{
		coverAuditEvents: true,
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			batchNum++
			if batchNum <= 6 {
				return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 2)}, nil
			}
			return &storagepkg.QueryResult{}, nil
		},
		bulkDeleteFn: func(ids []string, _ bool) (*storagepkg.BulkResult, error) {
			if batchNum == 6 {
				return &storagepkg.BulkResult{SuccessCount: len(ids) - 1}, nil
			}
			return &storagepkg.BulkResult{SuccessCount: len(ids)}, nil
		},
	}
	sMulti := newWave2AuditSession(t, context.Background(), multiStore, nil)
	sMulti.effectiveRetention = time.Hour
	sMulti.deleteEnabled = true
	sMulti.retentionMaxBatches = 8
	sMulti.runRetentionFirstPass()
	if sMulti.retentionFirstPass != 11 {
		t.Fatalf("expected 11 processed across 6 batches, got %d", sMulti.retentionFirstPass)
	}

	// 5. Cleanup error logs warning and stops.
	errStore := &wave2AuditMockStorage{
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 2)}, nil
		},
		bulkDeleteFn: func(_ []string, _ bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("delete failure")
		},
	}
	sErr := newWave2AuditSession(t, context.Background(), errStore, nil)
	sErr.effectiveRetention = time.Hour
	sErr.runRetentionFirstPass()
	if sErr.retentionFirstPass != 0 {
		t.Fatalf("expected 0 processed on delete error, got %d", sErr.retentionFirstPass)
	}
}

func TestWave2_AuditAggregation_CatchUpBranches(t *testing.T) {
	t.Parallel()

	// 1. Count failure skips catch-up.
	countErrStore := &wave2AuditMockStorage{
		countErrByKind: map[string]error{objects.KindAuditEvent: errors.New("count err")},
	}
	sCountErr := newWave2AuditSession(t, context.Background(), countErrStore, nil)
	sCountErr.runCatchUp()
	if sCountErr.catchUpProcessed != 0 {
		t.Fatalf("expected 0 catch-up processed on count error")
	}

	// 2. Over-limit multi-batch progress (>5 batches) down below auditEventLimit.
	batchNum := 0
	multiStore := &wave2AuditMockStorage{
		coverAuditEvents: true,
		countByKind:      map[string]int{objects.KindAuditEvent: 1012},
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			batchNum++
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 2)}, nil
		},
	}
	sMulti := newWave2AuditSession(t, context.Background(), multiStore, nil)
	sMulti.windowDuration = time.Hour
	sMulti.effectiveRetention = 2 * time.Hour
	sMulti.deleteEnabled = true
	sMulti.catchUpMaxBatches = 10
	sMulti.runCatchUp()
	if sMulti.catchUpProcessed != 12 {
		t.Fatalf("expected 12 catch-up processed across 6 batches, got %d", sMulti.catchUpProcessed)
	}

	// 3. Cancelled context inside catch-up loop.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelStore := &wave2AuditMockStorage{countByKind: map[string]int{objects.KindAuditEvent: 1500}}
	sCancel := newWave2AuditSession(t, cancelCtx, cancelStore, nil)
	sCancel.runCatchUp()
	if sCancel.catchUpProcessed != 0 {
		t.Fatalf("expected 0 processed on cancelled catch-up")
	}

	// 4. Low remaining time breaks early; cleanup error breaks cleanly.
	tightCtx, tightCancel := context.WithTimeout(context.Background(), time.Minute)
	defer tightCancel()
	sTight := newWave2AuditSession(t, tightCtx, cancelStore, nil)
	sTight.runCatchUp()

	errStore := &wave2AuditMockStorage{
		countByKind: map[string]int{objects.KindAuditEvent: 1500},
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 3)}, nil
		},
		bulkDeleteFn: func(_ []string, _ bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("catchup delete err")
		},
	}
	sDelErr := newWave2AuditSession(t, context.Background(), errStore, nil)
	sDelErr.runCatchUp()
	if sDelErr.catchUpProcessed != 0 {
		t.Fatalf("expected 0 processed on delete failure")
	}
}

func TestWave2_AuditAggregation_AggressiveAndProactiveCleanup(t *testing.T) {
	t.Parallel()

	// 1. Aggressive cleanup with high metrics + high audit events (query ok & delete ok).
	listStep := 0
	aggStore := &wave2AuditMockStorage{
		coverAuditEvents: true,
		countByKind: map[string]int{
			objects.KindAuditAggregationMetric: MaxAggregationObjectCountPerKind + 5,
			objects.KindAuditEvent:             1500,
		},
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			listStep++
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 3)}, nil
		},
	}
	sAgg := newWave2AuditSession(t, context.Background(), aggStore, nil)
	sAgg.windowDuration = time.Hour
	sAgg.deleteAfterDuration = 2 * time.Hour
	sAgg.effectiveRetention = time.Hour
	sAgg.runAggressiveCleanup()
	if aggStore.deleteCalls < 2 {
		t.Fatalf("expected aggressive cleanup to delete both archived aggregates and old events, got %d calls", aggStore.deleteCalls)
	}

	// 2. Aggressive cleanup query error branch + cancelled context branch.
	queryErrStore := &wave2AuditMockStorage{
		countByKind: map[string]int{
			objects.KindAuditAggregationMetric: MaxAggregationObjectCountPerKind + 5,
			objects.KindAuditEvent:             1500,
		},
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("query age err")
		},
	}
	sAggErr := newWave2AuditSession(t, context.Background(), queryErrStore, nil)
	sAggErr.deleteAfterDuration = 2 * time.Hour
	sAggErr.runAggressiveCleanup()

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sAggCancel := newWave2AuditSession(t, cancelCtx, aggStore, nil)
	sAggCancel.runAggressiveCleanup()
	sAggCancel.runProactiveCleanup()

	// 3. Proactive cleanup above softMetricLimit (>= 2500) deletes old metrics via BulkDelete.
	proactiveStore := &wave2AuditMockStorage{
		countByKind: map[string]int{objects.KindAuditAggregationMetric: 3000},
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AAM", 4)}, nil
		},
	}
	sPro := newWave2AuditSession(t, context.Background(), proactiveStore, nil)
	sPro.runProactiveCleanup()
	if proactiveStore.deleteCalls != 1 {
		t.Fatalf("expected 1 BulkDelete call in proactive cleanup, got %d", proactiveStore.deleteCalls)
	}
}

func TestWave2_AuditAggregation_RunAggregationErrorAndCleanupPaths(t *testing.T) {
	t.Parallel()

	// 1. Cancelled context skips aggregation and writes partial outcome.
	sCancel := newWave2CancelledAuditSession(t, &wave2AuditMockStorage{})
	if _, err := sCancel.runAggregation(); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 2. Error classes from AggregateAuditEvents: hash mismatch, stale CAS, generic error.
	errCases := []struct {
		name       string
		listErr    error
		wantErr    bool
		wantSubstr string
	}{
		{
			name:       "hash mismatch retryable error",
			listErr:    errors.New("failed to " + aggErrHashMismatch + " on bucket"),
			wantErr:    true,
			wantSubstr: "hash mismatch",
		},
		{
			name:    "stale CAS index treated as success",
			listErr: errors.New("stale CAS index detected"),
			wantErr: false,
		},
		{
			name:       "generic aggregation error",
			listErr:    errors.New("disk read failure"),
			wantErr:    true,
			wantSubstr: "aggregation failed",
		},
	}
	for _, tc := range errCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &wave2AuditMockStorage{
				listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
					return nil, tc.listErr
				},
			}
			s := newWave2AuditSession(t, context.Background(), store, nil)
			_, err := s.runAggregation()
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantSubstr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error for stale CAS success, got %v", err)
			}
		})
	}

	// 3. Post-aggregation cleanup (archive mode, delete mode, failure mode) and finalize degraded note.
	res := &storagepkg.AuditAggregationResult{
		EventCount:      2,
		MetricsCreated:  1,
		MetricID:        "AAM-wave2-1",
		EventsProcessed: []string{"AUD-1", "AUD-2"},
	}
	archStore := &wave2AuditMockStorage{
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 2)}, nil
		},
	}
	sArch := newWave2AuditSession(t, context.Background(), archStore, nil)
	sArch.archiveEnabled = true
	sArch.runPostAggregationCleanup(res)
	if sArch.postAggCleanupProcessed != 2 {
		t.Fatalf("expected 2 archived in post-agg cleanup, got %d", sArch.postAggCleanupProcessed)
	}

	failStore := &wave2AuditMockStorage{
		bulkDeleteFn: func(_ []string, _ bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("post agg delete failed")
		},
	}
	sFail := newWave2AuditSession(t, context.Background(), failStore, nil)
	sFail.deleteEnabled = true
	sFail.runPostAggregationCleanup(res)
	sFail.aggregationDegradedNote = OutcomeDegradedNoteHashMismatchPartial
	sFail.finalize(res)
}

func TestWave2_AuditAggregation_RetentionSecondPassBranches(t *testing.T) {
	t.Parallel()

	// 1. Non-positive retention skips immediately.
	sZero := newWave2AuditSession(t, context.Background(), &wave2AuditMockStorage{}, nil)
	sZero.effectiveRetention = 0
	sZero.runRetentionSecondPass()

	// 2. Cancelled context breaks immediately.
	sCancel := newWave2CancelledAuditSession(t, &wave2AuditMockStorage{})
	sCancel.effectiveRetention = time.Hour
	sCancel.runRetentionSecondPass()

	// 3. Tight preAggCtx breaks on !hasTimeRemaining.
	tightCtx, tightCancel := context.WithTimeout(context.Background(), time.Minute)
	defer tightCancel()
	sTight := newWave2AuditSession(t, context.Background(), &wave2AuditMockStorage{}, nil)
	sTight.preAggCtx = tightCtx
	sTight.effectiveRetention = time.Hour
	sTight.runRetentionSecondPass()

	// 4. Cleanup failure logs warning and breaks.
	errStore := &wave2AuditMockStorage{
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 2)}, nil
		},
		bulkDeleteFn: func(_ []string, _ bool) (*storagepkg.BulkResult, error) {
			return nil, errors.New("second pass delete err")
		},
	}
	sErr := newWave2AuditSession(t, context.Background(), errStore, nil)
	sErr.effectiveRetention = time.Hour
	sErr.runRetentionSecondPass()

	// 5. Partial batch stops loop and records retentionSecondPass count.
	partialStore := &wave2AuditMockStorage{
		coverAuditEvents: true,
		listFn: func(_ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: makeWave2AuditObjs("AUD", 3)}, nil
		},
		bulkDeleteFn: func(_ []string, _ bool) (*storagepkg.BulkResult, error) {
			return &storagepkg.BulkResult{SuccessCount: 2}, nil
		},
	}
	sPartial := newWave2AuditSession(t, context.Background(), partialStore, nil)
	sPartial.effectiveRetention = time.Hour
	sPartial.runRetentionSecondPass()
	if sPartial.retentionSecondPass != 2 {
		t.Fatalf("expected retentionSecondPass=2, got %d", sPartial.retentionSecondPass)
	}
}
