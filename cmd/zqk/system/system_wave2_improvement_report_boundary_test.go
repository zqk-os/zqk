package system

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemImprovementReport_PathsAdaptiveAndComparative(t *testing.T) {
	cmd := NewImprovementReportCmd()
	if _, err := wave5ReadImprovementReportFlags(cmd); err != nil {
		t.Fatalf("wave5ReadImprovementReportFlags: %v", err)
	}
	dir := t.TempDir()
	txt1, json1 := wave5ResolveImprovementReportPaths(dir, "")
	if !strings.HasSuffix(txt1, ".txt") || !strings.HasSuffix(json1, ".json") {
		t.Fatalf("unexpected default report paths: %q %q", txt1, json1)
	}
	txt2, json2 := wave5ResolveImprovementReportPaths(dir, filepath.Join(dir, "custom.json"))
	if txt2 != filepath.Join(dir, "custom.txt") || json2 != filepath.Join(dir, "custom.json") {
		t.Fatalf("unexpected custom.json paths: %q %q", txt2, json2)
	}
	txt3, json3 := wave5ResolveImprovementReportPaths(dir, filepath.Join(dir, "bad.md"))
	if !strings.HasSuffix(txt3, ".txt") || !strings.HasSuffix(json3, ".json") {
		t.Fatalf("expected fallback .txt/.json for unknown ext, got %q %q", txt3, json3)
	}
	if wave5ResolveZQKBinary(dir) != "zqk" {
		t.Fatal("expected fallback zqk binary when bin/zqk absent")
	}

	// deriveAdaptivePlan: nil, stable, focused, lite
	if p := deriveAdaptivePlan(nil); p.Mode != "standard" || len(p.Reasons) == 0 {
		t.Fatalf("unexpected nil adaptive plan: %+v", p)
	}
	stablePrev := &ImprovementReportOutput{GeneratedAt: "2026-01-01T00:00:00Z"}
	if p := deriveAdaptivePlan(stablePrev); p.Mode != "standard" {
		t.Fatalf("expected standard for stable prev, got %+v", p)
	}
	focusedPrev := &ImprovementReportOutput{
		Snapshot: ImprovementReportSnapshot{
			HealthData:      map[string]any{"check_blocking": 2},
			MetricsAnalysis: &improvementMetricsSum{HighFailureCount: 1},
			Retention:       map[string]any{"over_target": []any{map[string]any{objects.FieldKeyKind: "audit_event"}, "skip"}},
		},
	}
	if p := deriveAdaptivePlan(focusedPrev); p.Mode != "focused" || p.RecommendedNextCadence != "30m" {
		t.Fatalf("expected focused/30m, got %+v", p)
	}
	litePrev := &ImprovementReportOutput{
		Snapshot: ImprovementReportSnapshot{
			HealthData:      map[string]any{"scheduler_pool_declined": float64(3), "check_blocking": float64(1)},
			MetricsAnalysis: &improvementMetricsSum{TimeoutCount: 12},
		},
	}
	if p := deriveAdaptivePlan(litePrev); p.Mode != "lite" || p.RecommendedNextCadence != "2h" || p.CollectStatus {
		t.Fatalf("expected lite/2h, got %+v", p)
	}

	// cadenceToCron, parseTimeRFC3339, getTotalObjectsFromCountMap
	if cadenceToCron("30m") != "*/30 * * * *" || cadenceToCron("2h") != "0 */2 * * *" || cadenceToCron("1h") != "0 * * * *" {
		t.Fatal("unexpected cadenceToCron")
	}
	if _, ok := parseTimeRFC3339(""); ok {
		t.Fatal("expected false for empty time")
	}
	if _, ok := parseTimeRFC3339("bad-time"); ok {
		t.Fatal("expected false for bad time")
	}
	if getTotalObjectsFromCountMap(nil) != -1 || getTotalObjectsFromCountMap(map[string]any{}) != -1 ||
		getTotalObjectsFromCountMap(map[string]any{"total_objects": 5}) != 5 ||
		getTotalObjectsFromCountMap(map[string]any{"total_objects": float64(7)}) != 7 ||
		getTotalObjectsFromCountMap(map[string]any{"total_objects": "bad"}) != -1 {
		t.Fatal("unexpected getTotalObjectsFromCountMap")
	}
}

func TestWave2SystemImprovementReport_CadenceApplyAndPreviousLoad(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	out := ImprovementReportOutput{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Snapshot: ImprovementReportSnapshot{
			AdaptivePlan: &improvementAdaptive{Mode: "focused", RecommendedNextCadence: "30m"},
		},
	}

	// Nil storage, empty recommendation, cooldown active
	if r := applyAdaptiveCadenceRecommendation(ctx, nil, out, nil, logger); r.Applied || r.SkippedReason == "" {
		t.Fatalf("expected nil-storage skip, got %+v", r)
	}
	stub := &systemWave2UpgradeStubStorage{}
	emptyRec := out
	emptyRec.Snapshot.AdaptivePlan = &improvementAdaptive{}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, emptyRec, nil, logger); r.Applied || r.SkippedReason == "" {
		t.Fatalf("expected empty-rec skip, got %+v", r)
	}
	recentPrev := &ImprovementReportOutput{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Snapshot:    ImprovementReportSnapshot{AdaptivePlan: &improvementAdaptive{RecommendedNextCadence: "1h"}},
	}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, recentPrev, logger); r.Applied || !strings.Contains(r.SkippedReason, "cooldown") {
		t.Fatalf("expected cooldown skip, got %+v", r)
	}

	// List error, not found, already matches, update error, and success
	stub.listFn = func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("list fail")
	}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, nil, logger); r.Applied || !strings.Contains(r.SkippedReason, "failed to list") {
		t.Fatalf("expected list error skip, got %+v", r)
	}
	stub.listFn = func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{}, nil
	}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, nil, logger); r.Applied || !strings.Contains(r.SkippedReason, "not found") {
		t.Fatalf("expected not-found skip, got %+v", r)
	}
	stub.listFn = func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyScheduleExpression: "*/30 * * * *"}}}, nil
	}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, nil, logger); r.Applied || !strings.Contains(r.SkippedReason, "already matches") {
		t.Fatalf("expected already-matches skip, got %+v", r)
	}
	stub.listFn = func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyScheduleExpression: "0 * * * *"}}}, nil
	}
	stub.updateFn = func(context.Context, *storage.SecurityContext, string, map[string]any) error {
		return errors.New("update fail")
	}
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, nil, logger); r.Applied || !strings.Contains(r.SkippedReason, "failed to update") {
		t.Fatalf("expected update error skip, got %+v", r)
	}
	stub.updateFn = nil
	if r := applyAdaptiveCadenceRecommendation(ctx, stub, out, nil, logger); !r.Applied || r.UpdatedSchedule != "*/30 * * * *" {
		t.Fatalf("expected applied cadence, got %+v", r)
	}
}

func TestWave2SystemImprovementReport_WorkItemsFormatSideEffectsAndPrevFile(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	dir := t.TempDir()
	if loadPreviousImprovementReport(filepath.Join(dir, "missing")) != nil {
		t.Fatal("expected nil for missing report dir")
	}
	if loadPreviousImprovementReport(dir) != nil {
		t.Fatal("expected nil for empty report dir")
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "improvement-report-20260101.json"), []byte("{bad"), 0600); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if loadPreviousImprovementReport(dir) != nil {
		t.Fatal("expected nil for bad json report")
	}

	prev := &ImprovementReportOutput{
		GeneratedAt: "2026-01-01T00:00:00Z",
		Snapshot: ImprovementReportSnapshot{
			ObjectCount: map[string]any{"total_objects": 100},
			Retention:   map[string]any{"over_target": []any{}},
			HealthData:  map[string]any{"check_blocking": 0},
		},
	}
	prevBytes, err := json.Marshal(prev)
	if err != nil {
		t.Fatalf("marshal prev: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "improvement-report-20260201.json"), prevBytes, 0600); err != nil {
		t.Fatalf("write valid prev: %v", err)
	}
	if loaded := loadPreviousImprovementReport(dir); loaded == nil || loaded.GeneratedAt != prev.GeneratedAt {
		t.Fatalf("expected valid previous report loaded, got %+v", loaded)
	}

	snap := ImprovementReportSnapshot{
		GeneratedAt:  "2026-02-02T00:00:00Z",
		AdaptivePlan: defaultAdaptivePlan(),
		ObjectCount:  map[string]any{"total_objects": float64(250), "total_kinds": 5},
		Retention:    map[string]any{"at_or_under_target": false, "over_target": []any{map[string]any{objects.FieldKeyKind: "audit_event"}}},
		HealthData:   map[string]any{"check_blocking": 2, "check_warnings": 3, "quarantine_total_files": 1},
		MetricsAnalysis: &improvementMetricsSum{
			HighFailureCount: 1, TimeoutCount: 2, SlowCount: 3, ChurnCount: 1,
		},
	}
	comp := buildComparative(prev, snap)
	items := prioritizeWorkItems(snap, comp, prev)
	if len(items) < 6 || items[0].Priority != "P0" {
		t.Fatalf("expected >=6 prioritized items starting with P0, got %+v", items)
	}
	summary := buildSummary(snap, comp, items)
	out := ImprovementReportOutput{GeneratedAt: snap.GeneratedAt, Snapshot: snap, Comparative: comp, WorkItems: items, Summary: summary}
	txt := string(formatImprovementReportTxt(out))
	if !strings.Contains(txt, "System Improvement Report") || !strings.Contains(txt, "Object count delta: 150") {
		t.Fatalf("unexpected formatted txt report:\n%s", txt)
	}
	md := compactSnapshotMetadata(out)
	if md["work_items_total"] != len(items) {
		t.Fatalf("unexpected compact metadata: %v", md)
	}
	if hd := wave5CollectHealthSnapshot(dir, logger); hd == nil {
		t.Fatal("expected non-nil health snapshot")
	}
	// Side effects + trigger remediation
	if err := fileutil.MkdirAll(filepath.Join(dir, paths.ProjectDataDir, paths.SchedulerDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scheduler dir: %v", err)
	}
	cmd := NewImprovementReportCmd()
	wave5ApplyImprovementReportSideEffects(cmd, wave5ImprovementReportFlags{
		emitEvents: true, triggerRemediation: true, applyCadence: true,
	}, dir, &systemWave2UpgradeStubStorage{}, out, prev, logger)
}
