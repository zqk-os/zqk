package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// TestIssue3875_AuditAggregationCountsAllEventsAcrossBatchesAndSegments verifies
// that >1000 stream-backed audit_events (including integrity_recovery) across
// multiple stream segments and paginated batches are all counted without truncation.
func TestIssue3875_AuditAggregationCountsAllEventsAcrossBatchesAndSegments(t *testing.T) {
	ctx, cancel := context.WithTimeout(storagepkg.WithCLIOperation(context.Background()), 300*time.Second)
	defer cancel()

	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	storageCtx := pkgctx.GetStorageContext()

	const totalEvents = 1050
	const integrityRecoveryCount = 50
	windowEnd := time.Now().UTC().Truncate(time.Second)
	windowStart := windowEnd.Add(-30 * time.Minute)

	storagepkg.BuildPathAliasCacheForProject(projectRoot)
	for i := 1; i <= totalEvents; i++ {
		id := fmt.Sprintf("AUD-%d", 10000+i)
		evType := "object_creation"
		if i <= integrityRecoveryCount {
			evType = "integrity_recovery"
		}
		// Spread timestamps across the window, including same-second collisions.
		ts := windowStart.Add(time.Duration(i%1200) * time.Second)
		obj := map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          objects.KindAuditEvent,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyEventType:     evType,
			objects.FieldKeyStatus:        objects.ObjectStatusCompleted,
			objects.FieldKeyCreatedAt:     ts.Format(time.RFC3339),
			objects.FieldKeyOperation:     "test_op",
		}
		seg, offset, err := storagepkg.AppendToStream(projectRoot, objects.KindAuditEvent, id, obj, ts)
		if err != nil {
			t.Fatalf("AppendToStream %s: %v", id, err)
		}
		if err := storagepkg.AppendStreamLocationToRegistry(projectRoot, objects.KindAuditEvent, id, storagepkg.FormatStreamLocation(seg, offset)); err != nil {
			t.Fatalf("AppendStreamLocationToRegistry %s: %v", id, err)
		}
	}

	// Use a small batch size (< totalEvents) to exercise multi-batch pagination.
	svc := storagepkg.NewAuditAggregationServiceWithBatchSize(sp, 350)
	res, err := svc.AggregateAuditEvents(ctx, secCtx, storageCtx, windowStart, windowEnd)
	if err != nil {
		t.Fatalf("AggregateAuditEvents failed: %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil AuditAggregationResult")
	}
	if res.EventCount != totalEvents {
		t.Fatalf("AggregateAuditEvents EventCount = %d, want %d", res.EventCount, totalEvents)
	}

	metric, err := sp.Read(ctx, secCtx, res.MetricID)
	if err != nil {
		t.Fatalf("Read metric %s: %v", res.MetricID, err)
	}
	if got := toIntMetricField(metric[objects.FieldKeyEventCount]); got != totalEvents {
		t.Fatalf("metric event_count = %d, want %d", got, totalEvents)
	}
	etc, _ := metric[objects.FieldKeyEventTypeCounts].(map[string]any)
	if got := toIntMetricField(etc["integrity_recovery"]); got != integrityRecoveryCount {
		t.Fatalf("metric integrity_recovery count = %d, want %d", got, integrityRecoveryCount)
	}
}

// TestIssue3875_ContiguousWindowsAndLateArrivingEvents verifies that consecutive
// aggregation runs produce contiguous [prev_end, next_end] windows with zero gaps
// and that late-arriving events inside an already-aggregated window are folded
// into the existing metric rather than dropped.
func TestIssue3875_ContiguousWindowsAndLateArrivingEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(storagepkg.WithCLIOperation(context.Background()), 90*time.Second)
	defer cancel()

	env := setupSchedulerCompleteTestEnvironment(t, nil)
	projectRoot := env.TestRoot
	sp := env.Storage.(storagepkg.ObjectStorageProvider)
	secCtx := env.SecurityContext
	storageCtx := pkgctx.GetStorageContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	prevStart := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	prevEnd := prevStart.Add(30 * time.Minute)

	// Seed Run 1's metric [prevStart, prevEnd] with 2 events.
	seedMetric := map[string]any{
		objects.FieldKeyID:                     "AAM-3875-PREV",
		objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
		objects.FieldKeySchemaVersion:          objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:                 objects.ObjectStatusCompleted,
		objects.FieldKeyTitle:                  "Audit Event Aggregation: 2 events",
		objects.FieldKeyMetricType:             "system",
		objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
		objects.FieldKeyAggregationWindowStart: prevStart.Format(time.RFC3339),
		objects.FieldKeyAggregationWindowEnd:   prevEnd.Format(time.RFC3339),
		objects.FieldKeyFirstSeen:              prevStart.Format(time.RFC3339),
		objects.FieldKeyLastSeen:               prevEnd.Format(time.RFC3339),
		objects.FieldKeyEventCount:             2,
		objects.FieldKeyAggregatedEventIDs:     []string{"AUD-3875-1", "AUD-3875-2"},
		objects.FieldKeyEventTypeCounts:        map[string]any{"object_creation": 2},
		objects.FieldKeyCollectionCount:        1,
	}
	if err := sp.Create(ctx, secCtx, seedMetric); err != nil {
		t.Fatalf("Create seedMetric: %v", err)
	}

	// Seed 1 late-arriving event inside [prevStart, prevEnd], and 1 event in the
	// gap (prevEnd .. now-1h) that would be missed if windowStart = now - 1h.
	lateTime := prevStart.Add(10 * time.Minute)
	gapTime := prevEnd.Add(5 * time.Minute)
	storagepkg.BuildPathAliasCacheForProject(projectRoot)
	for _, tc := range []struct {
		id     string
		evType string
		ts     time.Time
	}{
		{id: "AUD-3875-LATE", evType: "integrity_recovery", ts: lateTime},
		{id: "AUD-3875-GAP", evType: "object_update", ts: gapTime},
	} {
		obj := map[string]any{
			objects.FieldKeyID:            tc.id,
			objects.FieldKeyKind:          objects.KindAuditEvent,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyEventType:     tc.evType,
			objects.FieldKeyStatus:        objects.ObjectStatusCompleted,
			objects.FieldKeyCreatedAt:     tc.ts.Format(time.RFC3339),
		}
		seg, off, err := storagepkg.AppendToStream(projectRoot, objects.KindAuditEvent, tc.id, obj, tc.ts)
		if err != nil {
			t.Fatalf("AppendToStream %s: %v", tc.id, err)
		}
		if err := storagepkg.AppendStreamLocationToRegistry(projectRoot, objects.KindAuditEvent, tc.id, storagepkg.FormatStreamLocation(seg, off)); err != nil {
			t.Fatalf("AppendStreamLocationToRegistry %s: %v", tc.id, err)
		}
	}

	handler := NewAuditAggregationHandlerWithProjectRoot(sp, projectRoot).(*AuditAggregationHandler)
	handler.logger = logger
	job := &ScheduledJob{
		ID:      DefaultAuditEventAggregationSchedulerJobID,
		JobType: JobTypeAuditEventAggregation,
		EnvironmentVariables: map[string]string{
			EnvKeyAggregationWindow: "1h",
			EnvKeyRetentionDuration: "24h",
			EnvKeyDeleteEnabled:     "false",
		},
		MaxRuntimeSeconds: 300,
	}
	if err := RunAuditAggregationViaPipeline(ctx, handler, job); err != nil {
		t.Fatalf("RunAuditAggregationViaPipeline failed: %v", err)
	}

	// Verify Run 2's metric started contiguously at prevEnd (no gap).
	metricsRes, err := sp.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{
		Kind: objects.KindAuditAggregationMetric,
	})
	if err != nil {
		t.Fatalf("List metrics: %v", err)
	}
	var newMetric map[string]any
	for _, m := range metricsRes.Objects {
		id := objects.GetString(m, objects.FieldKeyID)
		if id != "AAM-3875-PREV" && objects.GetString(m, objects.FieldKeySource) == storagepkg.AuditAggregationMetricSource {
			newMetric = m
		}
	}
	if newMetric == nil {
		t.Fatal("expected new audit_aggregation_metric to be created for gap window")
	}
	gotStart, ok := parseAuditCoverageTimestamp(newMetric[objects.FieldKeyAggregationWindowStart])
	if !ok || !gotStart.Equal(prevEnd) {
		t.Fatalf("new metric window_start = %v (ok=%v), want contiguous prevEnd %v", gotStart, ok, prevEnd)
	}
	if got := toIntMetricField(newMetric[objects.FieldKeyEventCount]); got < 1 {
		t.Fatalf("new metric event_count = %d, want >= 1", got)
	}
	newIDs, _ := extractCountedEventIDSet(newMetric)
	if _, ok := newIDs["AUD-3875-GAP"]; !ok {
		t.Fatalf("expected AUD-3875-GAP in new metric aggregated_event_ids, got %v", newMetric[objects.FieldKeyAggregatedEventIDs])
	}

	// Verify late-arriving event was folded into AAM-3875-PREV.
	updatedPrev, err := sp.Read(ctx, secCtx, "AAM-3875-PREV")
	if err != nil {
		t.Fatalf("Read AAM-3875-PREV: %v", err)
	}
	if got := toIntMetricField(updatedPrev[objects.FieldKeyEventCount]); got != 3 {
		t.Fatalf("updated AAM-3875-PREV event_count = %d, want 3 (2 original + 1 late)", got)
	}
}

// TestIssue3875_CoverageParsesUnixSecondsAndPreservesUncountedEvents verifies:
//  1. parseAuditCoverageTimestamp / loadAuditAggregationCoverage / coversObject
//     handle Unix-second integer/float/numeric-string timestamps as well as RFC3339.
//  2. Events inside a metric's time window are NOT covered (and thus preserved by
//     retention) if their IDs were not counted in aggregated_event_ids.
func TestIssue3875_CoverageParsesUnixSecondsAndPreservesUncountedEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	winStart := base
	winEnd := base.Add(time.Hour)

	stub := &wave1RetentionStorageStub{
		listFn: func(filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{}, nil
		},
	}
	_ = stub

	// Test Unix-second timestamp parsing variants directly.
	for _, tc := range []struct {
		name string
		raw  any
		want time.Time
	}{
		{"int64", base.Unix(), base},
		{"int", int(base.Unix()), base},
		{"float64", float64(base.Unix()), base},
		{"json.Number", json.Number(fmt.Sprintf("%d", base.Unix())), base},
		{"numeric_string", fmt.Sprintf("%d", base.Unix()), base},
		{"rfc3339", base.Format(time.RFC3339), base},
	} {
		got, ok := parseAuditCoverageTimestamp(tc.raw)
		if !ok || !got.Equal(tc.want) {
			t.Fatalf("%s: parseAuditCoverageTimestamp(%T %v) = (%v, %v), want (%v, true)", tc.name, tc.raw, tc.raw, got, ok, tc.want)
		}
	}

	// Build coverage with Unix-second integer window bounds and counted IDs AUD-1..AUD-3.
	sp := &issue3875MetricStub{
		metrics: []map[string]any{
			{
				objects.FieldKeyID:                     "AAM-3875-UNIX",
				objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
				objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
				objects.FieldKeyAggregationWindowStart: winStart.Unix(),
				objects.FieldKeyAggregationWindowEnd:   winEnd.Unix(),
				objects.FieldKeyEventCount:             3,
				objects.FieldKeyAggregatedEventIDs:     []any{"AUD-1..AUD-3"},
			},
			{
				objects.FieldKeyID:                     "AAM-3875-ZERO",
				objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
				objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
				objects.FieldKeyAggregationWindowStart: winStart.Unix(),
				objects.FieldKeyAggregationWindowEnd:   winEnd.Unix(),
				objects.FieldKeyEventCount:             0,
			},
		},
	}

	cov, ok := loadAuditAggregationCoverage(ctx, sp, secCtx, pkgctx.GetStorageContext())
	if !ok || len(cov) != 1 {
		t.Fatalf("loadAuditAggregationCoverage = (len=%d, ok=%v), want (len=1, true)", len(cov), ok)
	}

	evCounted := map[string]any{
		objects.FieldKeyID:        "AUD-2",
		objects.FieldKeyCreatedAt: base.Add(15 * time.Minute).Unix(),
	}
	if !cov.coversObject(evCounted) {
		t.Fatalf("expected counted event AUD-2 with Unix-second created_at to be covered")
	}

	evUncountedInWindow := map[string]any{
		objects.FieldKeyID:        "AUD-999",
		objects.FieldKeyCreatedAt: base.Add(15 * time.Minute).Unix(),
	}
	if cov.coversObject(evUncountedInWindow) {
		t.Fatalf("expected uncounted event AUD-999 inside window to NOT be covered")
	}

	filtered := cov.filterObjects([]map[string]any{evCounted, evUncountedInWindow})
	if len(filtered) != 1 || objects.GetString(filtered[0], objects.FieldKeyID) != "AUD-2" {
		t.Fatalf("filterObjects = %v, want only AUD-2", filtered)
	}
}

type issue3875MetricStub struct {
	storagepkg.ObjectStorageProvider
	metrics []map[string]any
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *issue3875MetricStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ *storagepkg.StorageContext, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if filter.Kind == objects.KindAuditAggregationMetric {
		return &storagepkg.QueryResult{Objects: s.metrics}, nil
	}
	return &storagepkg.QueryResult{}, nil
}

func toIntMetricField(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
