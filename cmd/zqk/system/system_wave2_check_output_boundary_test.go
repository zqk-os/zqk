package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemCheckOutput_FlagsIDsBatchesSummaryAndDispatch(t *testing.T) {
	if checkBoolFlag(nil, "x") || checkStringFlag(nil, "x") != "" || checkIntFlag(nil, "x") != 0 {
		t.Fatal("expected zero defaults for nil cmd flag reads")
	}
	cmd := &cobra.Command{Use: "check"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("auto-fix-scheduler", true, "")
	cmd.Flags().String("delimiter", `\t`, "")
	cmd.Flags().Int("tier", 1, "")
	if !checkBoolFlag(cmd, "auto-fix") || checkStringFlag(cmd, "delimiter") != `\t` || checkIntFlag(cmd, "tier") != 1 {
		t.Fatal("unexpected flag reader values")
	}

	// resolveEffectiveAutoFix: >=10 batch-fixable issues disables inline auto-fix
	manyIssues := make([]Issue, 10)
	for i := range manyIssues {
		manyIssues[i] = Issue{Tier: 2, Category: "instance_validation", Message: "Field title is required", AutoFixable: true}
	}
	if resolveEffectiveAutoFix(cmd, []CheckResult{{ObjectID: "GOAL-1", Issues: manyIssues}}) {
		t.Fatal("expected resolveEffectiveAutoFix=false when >=10 batch-fixable issues")
	}

	// outputResultsIDs with escaped delimiter
	if err := outputResultsIDs(cmd, []CheckResult{{ObjectID: "GOAL-1"}, {ObjectID: "GOAL-2"}}); err != nil {
		t.Fatalf("outputResultsIDs: %v", err)
	}
	if out.String() != "GOAL-1\tGOAL-2\n" {
		t.Fatalf("unexpected outputResultsIDs: %q", out.String())
	}

	// countUnprocessedAutofixBatches + clearUnprocessedAutofixBatchesWhenGreen
	root := t.TempDir()
	if countUnprocessedAutofixBatches("") != 0 || countUnprocessedAutofixBatches(root) != 0 {
		t.Fatal("expected 0 unprocessed batches on empty root")
	}
	afDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(afDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir autofix: %v", err)
	}
	for _, name := range []string{"AUTOFIX-1.json", "PROCESSED_AUTOFIX-2.json"} {
		if err := fileutil.WriteFile(filepath.Join(afDir, name), []byte("{}"), 0600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if got := countUnprocessedAutofixBatches(root); got != 1 {
		t.Fatalf("expected 1 unprocessed batch, got %d", got)
	}
	clearUnprocessedAutofixBatchesWhenGreen(root)
	if got := countUnprocessedAutofixBatches(root); got != 0 {
		t.Fatalf("expected 0 unprocessed batches after clear, got %d", got)
	}

	// dispatchViolationsToInbox + determineRoleForViolation + isStaticConfigKind
	results := []CheckResult{
		{ObjectID: "POL-1", ObjectKind: objects.KindPolicy, Issues: []Issue{{Tier: 1, Category: categoryPolicy, Message: "bad policy", FixCommand: "zqk fix"}}},
		{ObjectID: "TC-1", ObjectKind: objects.KindTestCase, Issues: []Issue{{Tier: 2, Category: categoryReference, Message: "dangling ref"}}},
		{ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 3, Category: "info", Message: "hint"}}},
		{ObjectID: "GOAL-OK", ObjectKind: objects.KindGoal},
	}
	if determineRoleForViolation(results[0]) != roleSecurityEngineer ||
		determineRoleForViolation(results[1]) != roleQAEngineer ||
		determineRoleForViolation(results[2]) != roleTechnicalProgramManager {
		t.Fatal("unexpected determineRoleForViolation routing")
	}
	if !isStaticConfigKind("policy") || isStaticConfigKind(objects.KindGoal) {
		t.Fatal("unexpected isStaticConfigKind result")
	}
	if err := dispatchViolationsToInbox(root, results, dispatchAuto); err != nil {
		t.Fatalf("dispatchViolationsToInbox: %v", err)
	}
}

func TestWave2SystemCheckOutput_JSONJSONLYAMLAndRunIssues(t *testing.T) {
	root := t.TempDir()
	results := []CheckResult{
		{
			ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, Status: objects.ObjectStatusError,
			FilePath: filepath.Join(root, ".zqk", "process", "goals", "g1.yaml"),
			Issues: []Issue{
				{Tier: 1, Category: "GhostRef", Message: "ghost"},
				{Tier: 2, Category: "schema", Message: "warn"},
				{Tier: 3, Category: "info", Message: "info"},
				{Tier: 4, Category: "rec", Message: "rec"},
			},
			AutoFixed: []string{"fixed hash"},
		},
		{ObjectID: "AUD-1", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 1, Category: "integrity", Message: "bad"}}},
	}
	summary := compactCheckSummary{TotalObjects: len(results)}
	tallyCompactSummary(results, &summary)
	if summary.GhostRefCount != 1 || summary.ErrorStatusObjects != 1 || summary.Recommendations != 1 || summary.InternalBlocking != 1 {
		t.Fatalf("unexpected tallyCompactSummary: %+v", summary)
	}
	if buildCompactCheckMessage(true, 2) == "" || buildCompactCheckMessage(true, 0) == "" ||
		buildCompactCheckMessage(false, 2) == "" || buildCompactCheckMessage(false, 0) != "" {
		t.Fatal("unexpected buildCompactCheckMessage variants")
	}
	if objectDraftPlaneInventoryPtr(storage.ObjectDraftPlaneInventory{}) != nil ||
		objectDraftPlaneInventoryPtr(storage.ObjectDraftPlaneInventory{Total: 1}) == nil {
		t.Fatal("unexpected objectDraftPlaneInventoryPtr")
	}
	byKind := buildResultsByKind(results, root)
	if len(byKind[objects.KindGoal]) != 1 || byKind[objects.KindGoal][0].Path != ".zqk/process/goals/g1.yaml" {
		t.Fatalf("unexpected buildResultsByKind: %+v", byKind)
	}

	var out bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.Flags().String("format", "json", "")
	cmd.Flags().String("output", "", "")
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))

	if err := outputJSONL(cmd, nil, 0, nil); err != nil {
		t.Fatalf("outputJSONL(empty): %v", err)
	}
	if err := outputJSONL(cmd, results, 1, map[string]int{"fix": 1}); err != nil || !strings.Contains(out.String(), "buffer_info") {
		t.Fatalf("outputJSONL(stdout): out=%q err=%v", out.String(), err)
	}
	jsonlPath := filepath.Join(root, "out.jsonl")
	if err := cmd.Flags().Set("output", jsonlPath); err != nil {
		t.Fatalf("set output: %v", err)
	}
	if err := outputJSONL(cmd, results, 0, nil); err != nil || !fileutil.Exists(jsonlPath) {
		t.Fatalf("outputJSONL(file): err=%v", err)
	}
	if err := cmd.Flags().Set("output", ""); err != nil {
		t.Fatalf("clear output: %v", err)
	}
	out.Reset()
	if err := outputJSON(cmd, results, 1, map[string]int{"fix": 1}); err != nil || !strings.Contains(out.String(), "results_by_kind") {
		t.Fatalf("outputJSON: out=%q err=%v", out.String(), err)
	}
	out.Reset()
	if err := outputYAML(cmd, results, 1, map[string]int{"fix": 1}); err != nil || !strings.Contains(out.String(), "blocking_issues") {
		t.Fatalf("outputYAML: out=%q err=%v", out.String(), err)
	}

	var buf strings.Builder
	writeValidationRunIssues(&buf, &ValidationRunIssues{ForceComplete: true, WorkerStopTimedOut: true, CacheSaveTimedOut: true}, 80)
	writeUnprocessedAutofixBatches(&buf, 2, 80)
	if !strings.Contains(buf.String(), "Force-complete") || !strings.Contains(buf.String(), "2 unprocessed batch file") {
		t.Fatalf("unexpected run/batch issue output:\n%s", buf.String())
	}
}
