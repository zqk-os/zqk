package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type plan370Snapshot struct{ ops int64 }

func (s plan370Snapshot) GetTotalOperations() int64 { return s.ops }

type plan370BlockingCollector struct {
	gate chan struct{}
	done chan struct{}
}

func (b *plan370BlockingCollector) CollectMetrics(context.Context, *pkgctx.SecurityContext, time.Time, time.Time) (string, error) {
	return "", nil
}

func (b *plan370BlockingCollector) CollectAndReset(context.Context, *pkgctx.SecurityContext, time.Time, time.Time) (string, error) {
	select {
	case b.done <- struct{}{}:
	default:
	}
	<-b.gate
	return "M-1", nil
}

func newPlan370TestStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	fs, err := NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := fs.Close(); closeErr != nil {
			t.Logf("close: %v", closeErr)
		}
		ResetReverseReferenceIndexForTest(t)
	})
	return root, fs
}

func writeDraftYAML(t *testing.T, root, kind, id, content string) string {
	t.Helper()
	p := ObjectDraftPlanePath(root, kind, id)
	if err := fileutil.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", p, err)
	}
	if err := fileutil.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", p, err)
	}
	return p
}

func TestPlan370Group03_ObjectNotFoundAndLayoutHelpers(t *testing.T) {
	el := logging.NewEventLogger(context.Background())
	LogObjectReadFailure(nil, ErrObjectNotFound, "GO-1")
	LogObjectReadFailure(el, ErrObjectNotFound, "GO-1")
	LogObjectReadFailure(el, errors.New("could not infer kind for AFE-1"), "AFE-1")
	LogObjectReadFailure(el, errors.New("disk io failure"), "GO-2")

	if !IsObjectNotFound(ErrObjectNotFound) || IsObjectNotFound(nil) {
		t.Fatalf("unexpected IsObjectNotFound result")
	}
	if !IsExpectedObjectGetMiss(errors.New("ID not found")) || IsExpectedObjectGetMiss(nil) {
		t.Fatalf("unexpected IsExpectedObjectGetMiss result")
	}

	dest := t.TempDir()
	mustEnsureProcessSpecsLayout(t, dest)
	revRefPersistTimer.Store(time.NewTimer(time.Hour))
	revRefBoundRoot.Store(dest)
	ResetReverseReferenceIndexForTest(t)
	if revRefBoundRoot.Load() != emptyValue {
		t.Fatalf("expected revRefBoundRoot to be reset")
	}
}

func TestPlan370Group03_MetricsFrameworkBranches(t *testing.T) {
	_, fs := newPlan370TestStorage(t)
	cfg := MetricBuilderConfig{
		Kind:        objects.KindFileLockMetric,
		TitlePrefix: "Lock Metrics",
		MetricType:  "performance",
		Source:      "file_lock_system",
		Tags:        []string{"test"},
		IDPrefix:    "FLM",
		GetSnapshot: func() MetricsSnapshot { return plan370Snapshot{ops: 5} },
		ResetMetrics: func() {
		},
		BuildMetricObject: func(b any, snap MetricsSnapshot, _, _ time.Time) error {
			b.(instance_builders.InstanceBuilder).SetField(objects.FieldKeyTotalAcquisitions, int(snap.GetTotalOperations()))
			return nil
		},
	}
	c := NewBaseMetricsCollector(fs, cfg)
	now := time.Now().UTC()
	id, err := c.CollectMetrics(context.Background(), pkgctx.NewSystemSecurityContext(), now.Add(-time.Minute), now)
	if err != nil || id == "" {
		t.Fatalf("CollectMetrics(nil ctx) = (%q, %v)", id, err)
	}
	cfg.Kind = objects.KindGoal
	if got := NewBaseMetricsCollector(fs, cfg).generateMetricID(context.Background(), now); !strings.HasPrefix(got, "GOAL-") && !strings.HasPrefix(got, "FLM-") {
		t.Fatalf("unexpected non-CAS generated ID: %q", got)
	}
	cfg.Kind = "non_existent_kind_xyz"
	if _, err := NewBaseMetricsCollector(fs, cfg).CollectAndReset(context.Background(), nil, now, now); err == nil {
		t.Fatalf("expected CollectAndReset error for unknown kind")
	}
}

func TestPlan370Group03_AsyncMetricsOverflow(t *testing.T) {
	gate := make(chan struct{})
	done := make(chan struct{}, 1)
	ac := NewAsyncMetricsCollector(&plan370BlockingCollector{gate: gate, done: done}, 0)
	defer func() {
		close(gate)
		ac.Stop()
		ac.Stop()
	}()
	now := time.Now().UTC()
	for i := 0; i < 105; i++ {
		if err := ac.CollectMetricsAsync(context.Background(), nil, now, now, nil); err != nil {
			t.Fatalf("CollectMetricsAsync: %v", err)
		}
		if i == 0 {
			<-done
		}
	}
	ac.Disable()
	if err := ac.CollectMetricsAsync(context.Background(), nil, now, now, nil); err != nil {
		t.Fatalf("CollectMetricsAsync while disabled: %v", err)
	}
	ac.Enable()
}

func TestPlan370Group03_DraftPlaneMatchAndGates(t *testing.T) {
	root, fs := newPlan370TestStorage(t)
	writeDraftYAML(t, root, objects.KindGoal, "GOAL-101", "id: GOAL-101\nkind: goal\nstatus: draft\n")
	writeDraftYAML(t, root, objects.KindGoal, "GOAL-102", "id: GOAL-102\nkind: goal\nstatus: active\n")
	writeDraftYAML(t, root, objects.KindGoal, "BAD-103", ":\n  - [invalid")
	<-time.After(15 * time.Millisecond)

	if _, _, _, err := MatchObjectDraftPlane("", ObjectDraftPlaneMatchOptions{}); err == nil {
		t.Fatalf("expected empty projectRoot error")
	}
	matched, skipped, _, err := MatchObjectDraftPlane(root, ObjectDraftPlaneMatchOptions{
		IDPrefix: "GOAL-", Status: "draft", OlderThan: 5 * time.Millisecond, Max: 1,
	})
	if err != nil || len(matched) != 1 || len(skipped) < 2 {
		t.Fatalf("MatchObjectDraftPlane = (%d, %d, %v)", len(matched), len(skipped), err)
	}
	_, skipped2, _, err := MatchObjectDraftPlane(root, ObjectDraftPlaneMatchOptions{OlderThan: time.Hour, All: true})
	if err != nil || len(skipped2) == 0 {
		t.Fatalf("expected older_than skip, got (%d, %v)", len(skipped2), err)
	}
	if err := RequireDraftPlaneApplyGate(ObjectDraftPlaneMatchOptions{Max: 1}, "sweep"); err == nil {
		t.Fatalf("expected fail-closed gate without filters")
	}
	if err := RequireDraftPlaneApplyGate(ObjectDraftPlaneMatchOptions{Max: 1, Kind: objects.KindGoal}, "sweep"); err != nil {
		t.Fatalf("expected gate pass with filter: %v", err)
	}
	if openCASForDraftKind("", objects.KindGoal) != nil || openCASForDraftKind(root, "unknown_kind_xyz") != nil {
		t.Fatalf("expected nil CAS for invalid args")
	}
	if casStoreHasLiveObject(nil, "GOAL-101") || casBackedObjectID("", objects.KindGoal, "GOAL-101") || fs == nil {
		t.Fatalf("expected false for nil/empty CAS lookup")
	}
}

func TestPlan370Group03_DraftPlaneSweepAndPrune(t *testing.T) {
	root := t.TempDir()
	writeDraftYAML(t, root, objects.KindGoal, "GOAL-201", "id: GOAL-201\nkind: goal\nstatus: draft\n")
	writeDraftYAML(t, root, objects.KindGoal, "GOAL-202", "id: GOAL-202\nkind: goal\nstatus: draft\n")

	if _, err := SweepObjectDraftPlane("", ObjectDraftPlaneSweepOptions{}); err == nil {
		t.Fatalf("expected error for empty project root")
	}
	if _, err := SweepObjectDraftPlane(root, ObjectDraftPlaneSweepOptions{}); err == nil {
		t.Fatalf("expected gate error when DryRun=false and All=false")
	}
	dry, err := SweepObjectDraftPlane(root, ObjectDraftPlaneSweepOptions{Kind: objects.KindGoal, DryRun: true, All: true})
	if err != nil || dry.Matched != 2 || dry.Deleted != 0 {
		t.Fatalf("DryRun sweep = (%+v, %v)", dry, err)
	}
	res, err := SweepObjectDraftPlane(root, ObjectDraftPlaneSweepOptions{Kind: objects.KindGoal, Max: 1})
	if err != nil || res.Deleted != 1 || res.Skipped != 1 {
		t.Fatalf("Max=1 sweep = (%+v, %v)", res, err)
	}
	resAll, err := SweepObjectDraftPlane(root, ObjectDraftPlaneSweepOptions{All: true})
	if err != nil || resAll.Deleted != 1 {
		t.Fatalf("All sweep = (%+v, %v)", resAll, err)
	}
	wave5PruneEmptyDir(filepath.Join(root, "does-not-exist"))
}

func TestPlan370Group03_DraftPlaneListHelpers(t *testing.T) {
	root, fs := newPlan370TestStorage(t)
	writeDraftYAML(t, root, objects.KindGoal, "GOAL-301", "id: GOAL-301\nkind: goal\nstatus: draft\n")
	fs.markDraftPlaneOnlyInList(nil)
	fs.omitDraftPlaneOnlyFromList(nil)

	qr := &QueryResult{
		Objects: []map[string]any{
			{objects.FieldKeyID: "GOAL-301", objects.FieldKeyKind: objects.KindGoal},
			{objects.FieldKeyID: "GOAL-999", objects.FieldKeyKind: objects.KindGoal},
		},
		Groups: map[string][]map[string]any{
			"g1": {{objects.FieldKeyID: "GOAL-301", objects.FieldKeyKind: objects.KindGoal}},
		},
		Meta: map[string]any{"total_count": 2},
	}
	fs.markDraftPlaneOnlyInList(qr)
	if qr.Groups["g1"][0][listDraftMarkerKey] != true {
		t.Fatalf("expected group draft marker to be set")
	}
	fs.omitDraftPlaneOnlyFromList(qr)
	if len(qr.Objects) != 1 || len(qr.Groups["g1"]) != 0 {
		t.Fatalf("expected draft object omitted from objects and groups")
	}
	ids := map[string]bool{}
	fs.includeDraftPlaneOnlyIDs(objects.KindGoal, ids)
	if !ids["GOAL-301"] {
		t.Fatalf("expected GOAL-301 in idSet")
	}
	fs.dropDraftPlaneOnlyIDs(objects.KindGoal, ids, map[string]bool{})
	if ids["GOAL-301"] {
		t.Fatalf("expected GOAL-301 dropped from idSet")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if n := fs.draftPlaneOnlyMatchingCount(canceled, ListFilter{Kind: objects.KindGoal}); n != 0 {
		t.Fatalf("expected 0 count on canceled ctx, got %d", n)
	}
	if n := fs.draftPlaneOnlyMatchingCount(context.Background(), ListFilter{Kind: objects.KindGoal, Filters: map[string]any{"status": "draft"}}); n != 1 {
		t.Fatalf("expected 1 filtered draft count, got %d", n)
	}
}

func TestPlan370Group03_ComprehensiveTestHelpers(t *testing.T) {
	if minTwo(3, 5) != 3 || minTwo(7, 2) != 2 {
		t.Fatalf("unexpected minTwo result")
	}
	cases := []struct {
		a, b any
		want int
	}{
		{"a", "b", -1}, {"b", "a", 1}, {"a", "a", 0}, {"a", 1, 0},
		{1, 2, -1}, {2, 1, 1}, {1, 1, 0}, {1, "x", 0},
		{1.0, 2.0, -1}, {2.0, 1.0, 1}, {1.0, 1.0, 0}, {1.0, "x", 0},
		{true, false, 0},
	}
	for _, tc := range cases {
		if got := compareValues(tc.a, tc.b); got != tc.want {
			t.Fatalf("compareValues(%v, %v) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	verifySortOrder(t, []map[string]any{{"n": 1}}, "n", true)
	verifySortOrder(t, []map[string]any{{"n": nil}, {"n": 1}, {"n": 2}}, "n", true)
	verifySortOrder(t, []map[string]any{{"n": 2}, {"n": 1}}, "n", false)
	verifyGrouping(t, map[string][]map[string]any{
		"":      {{"id": "1", "f": nil}},
		"a":     {{"id": "2", "f": "a"}},
		"[x y]": {{"id": "3", "f": []any{"x", "y"}}},
	}, "f")
}

func TestPlan370Group03_ComprehensiveTestHelperIDs(t *testing.T) {
	_, fs := newPlan370TestStorage(t)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	kf := &objects.KindFields{
		AllFields: []objects.FieldInfo{{Name: "status"}, {Name: "priority"}, {Name: "category"}},
	}
	if ws := createTestObjectsForKind(t, fs, ctx, secCtx, objects.KindWorkstream, kf); len(ws) > 5 {
		t.Fatalf("unexpected workstream count: %d", len(ws))
	}
	if created := createTestObjectsForKind(t, fs, ctx, secCtx, objects.KindGoal, kf); len(created) == 0 {
		t.Fatalf("expected goal test objects to be created")
	}
	for _, k := range []string{"custom_alpha_beta", "a_b", "customkind", "ab"} {
		if got := generateComprehensiveTestIDFallback(k, 1); !strings.HasSuffix(got, "-001") {
			t.Fatalf("unexpected fallback id for %s: %q", k, got)
		}
	}
}
