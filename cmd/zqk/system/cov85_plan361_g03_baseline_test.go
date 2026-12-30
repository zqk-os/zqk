package system

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func plan361G03BaselineCmd(t *testing.T, root string) (*cobra.Command, *cli.Context) {
	t.Helper()
	return plan361G03BufferedCmd(t, root, NewCheckBaselineCmd())
}

func plan361G03ReadBaselineOutput(t *testing.T, path string) []byte {
	t.Helper()
	saved, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read baseline output: %v", err)
	}
	return saved
}

func TestPlan361G03Baseline_CollectSaveAndErrors(t *testing.T) {
	root := plan361G03Wave2Root(t)
	plan361G03KindFile(t, root, objects.KindGoal, "GOAL-BASE-G03.yaml", "id: GOAL-BASE-G03\nkind: goal\ntitle: Baseline\nstatus: originated\n")

	cmd, cliCtx := plan361G03BaselineCmd(t, root)
	outPath := filepath.Join(root, "out", "baseline.json")
	if err := cmd.Flags().Set("baseline-output", outPath); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("include-results", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheckBaseline(cmd, cliCtx, nil); err != nil {
		t.Fatalf("runCheckBaseline: %v", err)
	}
	saved := plan361G03ReadBaselineOutput(t, outPath)
	if !bytes.Contains(saved, []byte(`"total_objects"`)) {
		t.Fatalf("baseline output missing metrics: %s", saved)
	}
	plan361G03JoinRoot(t, root)

	missingRoot := t.TempDir()
	missCmd, missCtx := plan361G03BaselineCmd(t, missingRoot)
	if err := runCheckBaseline(missCmd, missCtx, nil); err == nil {
		t.Fatal("missing process directory should fail")
	}

	metrics := collectBaselineMetrics([]CheckResult{{
		ObjectID: "GOAL-BASE-G03", ObjectKind: objects.KindGoal,
		Issues: []Issue{{Tier: 1, Category: "lifecycle", Message: "blocked"}, {Tier: 2, Category: "", Message: "note"}},
	}}, 0, true)
	if metrics.TotalObjects != 1 || metrics.TotalIssues != 2 || metrics.ObjectsPerSec != 0 {
		t.Fatalf("zero duration metrics = %+v", metrics)
	}

	blocked := cov85BlockedPath(t, "baseline.json")
	if err := saveBaselineMetrics(blocked, &metrics); err == nil {
		t.Fatal("save into blocked parent should fail")
	}
	if err := writeJSONFile(filepath.Join(t.TempDir(), "x.json"), make(chan int)); err == nil {
		t.Fatal("unmarshalable value should fail")
	}
	dirPath := t.TempDir()
	if err := writeJSONFile(dirPath, map[string]int{"a": 1}); err == nil {
		t.Fatal("writing JSON onto a directory should fail")
	}
}

func TestPlan361G03AsyncBaseline_HelpersAndCommandErrors(t *testing.T) {
	root := plan361G03Wave2Root(t)
	plan361G03KindFile(t, root, objects.KindGoal, "GOAL-ASYNC-G03.yaml", "id: GOAL-ASYNC-G03\nkind: goal\ntitle: Async\nstatus: originated\n")

	cmd, cliCtx := plan361G03BufferedCmd(t, root, NewCheckAsyncBaselineCmd())

	if err := runCheckAsyncBaseline(cmd, cliCtx, nil); err == nil {
		t.Fatal("missing default baseline file should fail")
	}

	bad := filepath.Join(root, "bad-baseline.json")
	plan361G03WriteFile(t, bad, "{not-json")
	if err := cmd.Flags().Set("baseline-file", bad); err != nil {
		t.Fatal(err)
	}
	if err := runCheckAsyncBaseline(cmd, cliCtx, nil); err == nil {
		t.Fatal("invalid baseline JSON should fail")
	}

	baselinePath := filepath.Join(root, "baseline.json")
	plan361G03WriteFile(t, baselinePath, `{
		"timestamp": "not-a-time",
		"total_objects": 1,
		"total_results": 1,
		"duration_ms": 0,
		"objects_per_second": 0,
		"issues_by_tier": {"x": 1, "1": 0},
		"total_issues": 0,
		"object_kinds": {"goal": 1},
		"issue_categories": {}
	}`)
	loaded, err := loadBaselineMetrics(baselinePath)
	if err != nil {
		t.Fatalf("loadBaselineMetrics: %v", err)
	}
	if loaded.TotalObjects != 1 || !loaded.Timestamp.IsZero() {
		t.Fatalf("parsed baseline = %+v", loaded)
	}

	if err := cmd.Flags().Set("baseline-file", baselinePath); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("workers", "0"); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(root, "cmp", "comparison.json")
	if err := cmd.Flags().Set("comparison-output", outPath); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("include-results", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheckAsyncBaseline(cmd, cliCtx, nil); err != nil {
		t.Fatalf("runCheckAsyncBaseline: %v", err)
	}
	if !fileutil.Exists(outPath) {
		t.Fatal("expected comparison output")
	}
	plan361G03JoinRoot(t, root)

	withBaselineCoordinatorStorage("", cliCtx, func(storage.ObjectStorageProvider, string, string) {
		t.Fatal("empty root should not emit")
	})
	withBaselineCoordinatorStorage(root, nil, func(_ storage.ObjectStorageProvider, operationID, profile string) {
		if operationID == "" || profile != systemProfileSystem {
			t.Fatalf("unexpected emit args op=%q profile=%q", operationID, profile)
		}
	})
	cliCtx.Profile = "debug"
	withBaselineCoordinatorStorage(root, cliCtx, func(_ storage.ObjectStorageProvider, _, profile string) {
		if profile != "debug" {
			t.Fatalf("profile = %q, want debug", profile)
		}
	})

	if _, err := enqueueAsyncBaselineObjects(validation.NewAsyncValidator(context.Background(), root, 1, validation.DefaultValidationStateCacheMaxAge), ""); err == nil {
		t.Fatal("blank process dir should fail scan")
	}

	zero := compareBaselines(&BaselineMetrics{}, &AsyncBaselineMetrics{Duration: time.Millisecond})
	if zero.Improvement.Speedup != 0 || zero.Improvement.DurationImprovement != 0 {
		t.Fatalf("zero baseline duration should skip improvement math: %+v", zero.Improvement)
	}

	blocked := cov85BlockedPath(t, "comparison.json")
	if err := saveComparisonResult(blocked, &ComparisonResult{}); err == nil {
		t.Fatal("save comparison into blocked parent should fail")
	}
}
