package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestImprovementReport_WritesTextAndJSONReports(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.improvement-report",
		SeedSchemaPlane: true,
	})
	report := filepath.Join(project.Root, "improvement.json")

	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().StringP("format", "f", "", "")
	systemCmd := &cobra.Command{Use: "system"}
	systemCmd.AddCommand(NewImprovementReportCmd())
	root.AddCommand(systemCmd)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	if project.FileStorage != nil {
		ctx = cli.WithStorageProvider(ctx, project.FileStorage)
	}
	root.SetContext(ctx)
	root.SetArgs([]string{"system", "improvement-report", "--report-file", report, "--emit-events", "--apply-adaptive-cadence", "--persist-snapshot-audit", "--format", "json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("improvement-report failed: %v\n%s", err, buf.String())
	}

	data, err := fileutil.ReadFile(report)
	if err != nil {
		t.Fatalf("JSON report was not written: %v", err)
	}
	var out ImprovementReportOutput
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("JSON report invalid: %v\n%s", err, data)
	}
	if out.GeneratedAt == "" || out.ProjectRoot == "" {
		t.Errorf("report metadata = generated_at %q project_root %q", out.GeneratedAt, out.ProjectRoot)
	}
	if out.Snapshot.AdaptivePlan == nil || out.Snapshot.AdaptivePlan.Mode == "" {
		t.Errorf("report snapshot has no adaptive plan: %+v", out.Snapshot)
	}
	text, err := fileutil.ReadFile(strings.TrimSuffix(report, ".json") + ".txt")
	if err != nil {
		t.Fatalf("text report was not written: %v", err)
	}
	if len(bytes.TrimSpace(text)) == 0 || !bytes.Equal(bytes.TrimSpace(text), bytes.TrimSpace(formatImprovementReportTxt(out))) {
		t.Errorf("text report does not match formatted report:\n%s", text)
	}

	previous := loadPreviousImprovementReport(filepath.Join(project.Root, paths.ProjectDataDir, paths.LogsDir, paths.LogsReportsSubdir))
	_ = previous

	loaded := loadPreviousImprovementReport(project.Root)
	if loaded == nil || loaded.GeneratedAt != out.GeneratedAt {
		// The report was written outside the reports directory, so place a copy there.
		reportDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.LogsDir, paths.LogsReportsSubdir)
		if err := fileutil.WriteStandardFile(filepath.Join(reportDir, "improvement-report-20261220-000000.json"), data); err != nil {
			t.Fatal(err)
		}
		loaded = loadPreviousImprovementReport(reportDir)
	}
	if loaded == nil || loaded.GeneratedAt != out.GeneratedAt {
		t.Errorf("previous report = %+v, want generated_at %s", loaded, out.GeneratedAt)
	}
}

func TestImprovementReportHelpers_DeriveAdaptivePlansAndCadence(t *testing.T) {
	plan := deriveAdaptivePlan(nil)
	if len(plan.Reasons) != 1 || !strings.Contains(plan.Reasons[0], "no previous report") {
		t.Errorf("plan without previous report = %+v", plan)
	}

	highLoad := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		HealthData: map[string]any{"scheduler_pool_declined": float64(2)},
	}})
	if highLoad.Mode != "lite" || highLoad.RecommendedNextCadence != "2h" || highLoad.CollectStatus {
		t.Errorf("high load plan = %+v", highLoad)
	}
	highLoadInt := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		HealthData: map[string]any{"scheduler_pool_declined": int64(1)},
	}})
	if highLoadInt.Mode != "lite" {
		t.Errorf("int64 high load plan = %+v", highLoadInt)
	}

	focused := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		HealthData: map[string]any{"check_blocking": 3},
	}})
	if focused.Mode != "focused" || focused.RecommendedNextCadence != "30m" {
		t.Errorf("blocking plan = %+v", focused)
	}
	focusedFloat := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		HealthData: map[string]any{"check_blocking": float64(1)},
	}})
	if focusedFloat.Mode != "focused" {
		t.Errorf("float blocking plan = %+v", focusedFloat)
	}

	metrics := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		MetricsAnalysis: &improvementMetricsSum{TimeoutCount: 10},
	}})
	if metrics.Mode != "lite" {
		t.Errorf("timeout plan = %+v", metrics)
	}
	failures := deriveAdaptivePlan(&ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{
		MetricsAnalysis: &improvementMetricsSum{HighFailureCount: 1},
	}})
	if failures.Mode != "focused" {
		t.Errorf("failure plan = %+v", failures)
	}
	stable := deriveAdaptivePlan(&ImprovementReportOutput{})
	if !strings.Contains(strings.Join(stable.Reasons, " "), "stable") {
		t.Errorf("stable plan = %+v", stable)
	}

	for cadence, want := range map[string]string{"30m": "*/30 * * * *", "2h": "0 */2 * * *", "1h": "0 * * * *"} {
		if got := cadenceToCron(cadence); got != want {
			t.Errorf("cadenceToCron(%q) = %q, want %q", cadence, got, want)
		}
	}
	if _, ok := parseTimeRFC3339(""); ok {
		t.Error("empty time should not parse")
	}
	if _, ok := parseTimeRFC3339("yesterday"); ok {
		t.Error("invalid time should not parse")
	}
	if ts, ok := parseTimeRFC3339("2026-12-20T00:00:00Z"); !ok || ts.Year() != 2026 {
		t.Errorf("valid time = %v, %v", ts, ok)
	}

	if got := getTotalObjectsFromCountMap(nil); got != -1 {
		t.Errorf("nil count = %d", got)
	}
	if got := getTotalObjectsFromCountMap(map[string]any{}); got != -1 {
		t.Errorf("missing count = %d", got)
	}
	if got := getTotalObjectsFromCountMap(map[string]any{"total_objects": 4}); got != 4 {
		t.Errorf("int count = %d", got)
	}
	if got := getTotalObjectsFromCountMap(map[string]any{"total_objects": 5.0}); got != 5 {
		t.Errorf("float count = %d", got)
	}
	if got := getTotalObjectsFromCountMap(map[string]any{"total_objects": "6"}); got != -1 {
		t.Errorf("string count = %d", got)
	}

	counts := countWorkItemsByPriority([]ImprovementWorkItem{{Priority: "P0"}, {Priority: "P1"}, {Priority: "P1"}, {Priority: "other"}})
	if counts["P0"] != 1 || counts["P1"] != 2 || counts["P2"] != 0 {
		t.Errorf("priority counts = %v", counts)
	}

	comp := buildComparative(&ImprovementReportOutput{
		GeneratedAt: "2026-12-19T00:00:00Z",
		Snapshot:    ImprovementReportSnapshot{ObjectCount: map[string]any{"total_objects": 10}},
	}, ImprovementReportSnapshot{ObjectCount: map[string]any{"total_objects": 13}})
	if comp.PreviousAt != "2026-12-19T00:00:00Z" || comp.ObjectCountDelta != 3 {
		t.Errorf("comparative = %+v", comp)
	}
	if empty := buildComparative(nil, ImprovementReportSnapshot{}); empty.PreviousAt != "" {
		t.Errorf("comparative without previous = %+v", empty)
	}

	md := compactSnapshotMetadata(ImprovementReportOutput{
		GeneratedAt: "2026-12-20T00:00:00Z",
		Summary:     "summary",
		Snapshot: ImprovementReportSnapshot{
			AdaptivePlan:    &improvementAdaptive{Mode: "lite", RecommendedNextCadence: "2h"},
			MetricsAnalysis: &improvementMetricsSum{TimeoutCount: 2},
			ObjectCount:     map[string]any{"total_objects": 9, "total_kinds": 3},
		},
		WorkItems: []ImprovementWorkItem{{Priority: "P2"}},
	})
	if md["adaptive_mode"] != "lite" || md["total_objects"] != 9 || md["total_kinds"] != 3 || md["work_items_total"] != 1 {
		t.Errorf("compact metadata = %#v", md)
	}

	logger := logging.GetLoggerFromProfile("system")
	nilPlan := ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{AdaptivePlan: &improvementAdaptive{RecommendedNextCadence: "1h"}}}
	if res := applyAdaptiveCadenceRecommendation(context.Background(), nil, nilPlan, nil, logger); res.SkippedReason != "storage provider unavailable" {
		t.Errorf("nil storage cadence result = %+v", res)
	}

	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.improvement-report.cadence",
		SeedSchemaPlane: true,
	})
	provider := storage.ObjectStorageProvider(project.FileStorage)
	current := ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{AdaptivePlan: &improvementAdaptive{RecommendedNextCadence: "2h"}}}
	emptyRec := ImprovementReportOutput{Snapshot: ImprovementReportSnapshot{AdaptivePlan: &improvementAdaptive{}}}
	if res := applyAdaptiveCadenceRecommendation(context.Background(), provider, emptyRec, nil, logger); res.SkippedReason != "adaptive recommendation empty" {
		t.Errorf("empty recommendation cadence result = %+v", res)
	}
	previous := &ImprovementReportOutput{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Snapshot:    ImprovementReportSnapshot{AdaptivePlan: &improvementAdaptive{RecommendedNextCadence: "1h"}},
	}
	if res := applyAdaptiveCadenceRecommendation(context.Background(), provider, current, previous, logger); res.SkippedReason != "cadence change cooldown active" {
		t.Errorf("cooldown cadence result = %+v", res)
	}
	res := applyAdaptiveCadenceRecommendation(context.Background(), provider, current, nil, logger)
	if !res.Applied && res.SkippedReason == "" {
		t.Errorf("cadence result neither applied nor skipped: %+v", res)
	}
	if res.Applied && res.UpdatedSchedule != "0 */2 * * *" {
		t.Errorf("applied cadence schedule = %q", res.UpdatedSchedule)
	}

	if loadPreviousImprovementReport(filepath.Join(t.TempDir(), "missing")) != nil {
		t.Error("missing report directory should return nil")
	}
	dir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "improvement-report-20261220-010101.json"), []byte("{invalid")); err != nil {
		t.Fatal(err)
	}
	if loadPreviousImprovementReport(dir) != nil {
		t.Error("invalid previous report should return nil")
	}
}
