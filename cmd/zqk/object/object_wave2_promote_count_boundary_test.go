package object

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestWave2ObjectPromoteDryRun_HintsGateAndReportFormats(t *testing.T) {
	// buildFixHintForValidationError branches
	veCases := []validation.ValidationError{
		{Message: "cross-plane draft reference prohibited", Rule: "membrane"},
		{Field: "title", Message: "required field missing", Rule: "required"},
		{Field: "priority", Message: "invalid enum"},
		{Message: "generic"},
	}
	if h := buildFixHintForValidationError("G-1", veCases[0]); !strings.Contains(h, "--family") {
		t.Fatalf("expected --family hint, got %q", h)
	}
	if h := buildFixHintForValidationError("G-1", veCases[1]); !strings.Contains(h, "--set") {
		t.Fatalf("expected --set hint, got %q", h)
	}
	if h := buildFixHintForValidationError("G-1", veCases[2]); !strings.Contains(h, "update field") {
		t.Fatalf("expected update field hint, got %q", h)
	}
	if h := buildFixHintForValidationError("G-1", veCases[3]); h != "" {
		t.Fatalf("expected empty hint, got %q", h)
	}

	// isDeliverableArtifactsLatchError & formatCompleteGateFailure
	if isDeliverableArtifactsLatchError(nil) || !isDeliverableArtifactsLatchError(qa.ErrMissingDeliverables) || !isDeliverableArtifactsLatchError(errors.New("latch 1 failed")) || isDeliverableArtifactsLatchError(errors.New("other")) {
		t.Fatal("unexpected isDeliverableArtifactsLatchError result")
	}
	if !strings.Contains(formatCompleteGateFailure("G-1", "complete", qa.ErrMissingDeliverables), "deliverable artifacts") {
		t.Fatal("expected deliverable artifacts blocker message")
	}
	if !strings.Contains(formatCompleteGateFailure("G-1", "complete", errors.New("qa missing")), "qa_success") {
		t.Fatal("expected qa_success blocker message")
	}

	// buildFixHintFromBlockerText all switch branches
	blockerInputs := []string{
		"deliverable artifacts missing",
		"qa_success required",
		"cross-plane reference",
		"object not found",
		"missing required field",
		"unrecognized text",
	}
	for i, bl := range blockerInputs {
		h := buildFixHintFromBlockerText("G-1", bl)
		if i < 5 && h == "" {
			t.Fatalf("expected hint for blocker %q", bl)
		}
		if i == 5 && h != "" {
			t.Fatalf("expected empty hint for %q, got %q", bl, h)
		}
	}

	// formatPromoteDryRunText & writePromoteDryRunReport across JSON/YAML/table
}

func TestWave2ObjectPromoteDryRun_ReportFormats(t *testing.T) {
	report := PromoteDryRunReport{
		DryRun:                  true,
		Cascade:                 true,
		TargetStatus:            "active",
		OrderedIDs:              []string{"G-1", "G-2", "G-3"},
		CyclesBroken:            []string{"G-2"},
		AffectedDependents:      []string{"DEP-1"},
		TotalObjects:            3,
		ReadyCount:              1,
		AlreadyAtTargetCount:    1,
		BlockedCount:            1,
		TotalAffectedDependents: 1,
		Steps: []PromoteDryRunStep{
			{Order: 1, ID: "G-1", Kind: "goal", CurrentStatus: "draft", NextStatus: "active", PlannedHops: []string{"active"}, Action: promoteDryRunActionPromote, DependentsCount: 1},
			{Order: 2, ID: "G-2", Kind: "goal", CurrentStatus: "active", NextStatus: "active", Action: promoteDryRunActionAlreadyAtTarget},
			{Order: 3, ID: "G-3", Kind: "goal", CurrentStatus: "draft", Action: promoteDryRunActionBlocked, Blockers: []string{"missing title"}, FixHints: []string{"set title"}},
		},
	}
	txt := formatPromoteDryRunText(report)
	for _, want := range []string{"Cascade: enabled", "Topological order:", "Cycle guard:", "Blast radius dependents:", "[READY]", "[NOOP]", "[BLOCKED]", "fix: set title"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in promote dry-run text:\n%s", want, txt)
		}
	}
	for _, fmtName := range []string{promoteFormatJSON, promoteFormatYAML, "table"} {
		cmd, out := newWave2OutputCmd(t, fmtName)
		if err := writePromoteDryRunReport(cmd, report); err != nil || out.Len() == 0 {
			t.Fatalf("writePromoteDryRunReport(%s): err=%v len=%d", fmtName, err, out.Len())
		}
	}
}

func TestWave2ObjectPromoteTopo_GraphRankCyclesAndCascadeFlags(t *testing.T) {
	if isCascadeEnabled(nil) {
		t.Fatal("nil cmd must not enable cascade")
	}
	cmd := &cobra.Command{Use: "promote"}
	cmd.Flags().Bool(promoteFlagCascade, false, "")
	cmd.Flags().Bool(promoteFlagFamily, false, "")
	if isCascadeEnabled(cmd) {
		t.Fatal("expected cascade false by default")
	}
	if err := cmd.Flags().Set(promoteFlagFamily, "true"); err != nil || !isCascadeEnabled(cmd) {
		t.Fatalf("expected family to enable cascade, err=%v", err)
	}

	// extractObjectReferenceIDs filters out system/non-kernel fields and deduplicates
	if extractObjectReferenceIDs(nil) != nil {
		t.Fatal("expected nil refs for nil obj")
	}
	refs := extractObjectReferenceIDs(map[string]any{
		"goal_ref":        "GOAL-1",
		"criteria_refs":   []any{"CRIT-1", "GOAL-1"},
		"dependencies":    []string{"DEP-1"},
		"created_by":      "ACC-1",
		"unrelated_field": "IGNORED",
	})
	if len(refs) != 3 {
		t.Fatalf("expected 3 unique refs, got %v", refs)
	}

	// kindPromotionRank covers all ontological tiers
	allKinds := []string{
		objects.KindCriteria, objects.KindTestCase, objects.KindRequirement, objects.KindPolicy,
		objects.KindGoal, objects.KindMilestone, objects.KindWorkstream, objects.KindEpic,
		objects.KindPriorityPlan, objects.KindBacklogItem, objects.KindAgentTask, objects.KindTechnicalDebt,
		"custom_kind",
	}
	for i := 1; i < len(allKinds); i++ {
		if kindPromotionRank(allKinds[i-1]) >= kindPromotionRank(allKinds[i]) {
			t.Fatalf("rank order broken between %s and %s", allKinds[i-1], allKinds[i])
		}
	}

	// dedupeResolvePromoteIDs + promoteDepGraph drainQueue + breakCycles
	ids, origIdx := dedupeResolvePromoteIDs(context.Background(), nil, []string{"A", "B", "A", "C"})
	if len(ids) != 3 || origIdx["C"] != 2 {
		t.Fatalf("unexpected dedupeResolvePromoteIDs: ids=%v origIdx=%v", ids, origIdx)
	}
	g := &promoteDepGraph{
		ids:       []string{"A", "B", "C"},
		origIndex: map[string]int{"A": 0, "B": 1, "C": 2},
		kindsMap:  map[string]string{"A": objects.KindBacklogItem, "B": objects.KindGoal, "C": objects.KindCriteria},
		inDegree:  map[string]int{"A": 2, "B": 1, "C": 0},
		dependents: map[string][]string{
			"C": {"A"},
			"A": {"B"},
			"B": {"A"},
		},
	}
	var sorted []string
	visited := map[string]bool{}
	g.drainQueue([]string{"C"}, visited, &sorted)
	broken := g.breakCycles(visited, &sorted)
	if len(sorted) != 3 || len(broken) == 0 {
		t.Fatalf("expected cycle broken and all 3 sorted, sorted=%v broken=%v", sorted, broken)
	}
}

func TestWave2ObjectCountHelpers_NotesYAMLWalkAndMeta(t *testing.T) {
	if !strings.Contains(allKindsCountScopeNote(true), "--internal") || !strings.Contains(allKindsCountScopeNote(false), "public kinds") {
		t.Fatal("unexpected allKindsCountScopeNote")
	}
	if hv := rollupHighVolumeInventory(nil); hv.Stream != 0 || hv.CASDisk != 0 || hv.Orphan != 0 {
		t.Fatalf("expected zero rollup for nil proc, got %+v", hv)
	}

	// countProcessDirYAMLFiles
	if countProcessDirYAMLFiles("", objects.KindGoal) != 0 || countProcessDirYAMLFiles(t.TempDir(), objects.KindGoal) != 0 {
		t.Fatal("expected 0 yaml files for empty/missing dir")
	}
	root := t.TempDir()
	goalsDir := filepath.Join(root, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindGoal))
	if err := fileutil.MkdirAll(filepath.Join(goalsDir, "sub"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals dir: %v", err)
	}
	for p, body := range map[string]string{
		filepath.Join(goalsDir, "a.yaml"):       "id: 1\n",
		filepath.Join(goalsDir, "sub", "b.yml"): "id: 2\n",
		filepath.Join(goalsDir, "notes.txt"):    "skip\n",
	} {
		if err := fileutil.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	if n := countProcessDirYAMLFiles(root, objects.KindGoal); n != 2 {
		t.Fatalf("countProcessDirYAMLFiles = %d, want 2", n)
	}

	// buildAllKindsCountMeta with <=80 and >80 skippedInternal + skippedErrors + elevated
	many := make([]string, 85)
	for i := range many {
		many[i] = "k"
	}
	scope := NamespaceQueryScope{Mode: namespaceScopeModeDefault, NamespaceScope: "zqk:kernel", IsolationActive: true}
	metaSample := buildAllKindsCountMeta(scope, true, 100, many, []string{"err_kind"}, 3, true, hvInventoryRollup{Stream: 5, CASDisk: 2, Orphan: 1})
	if metaSample["visibility_scope"] != "elevated_includes_internal" || metaSample["skipped_internal_kinds_sample"] == nil || metaSample["kinds_skipped_on_count_error"] == nil {
		t.Fatalf("unexpected sampled meta: %v", metaSample)
	}
	metaFull := buildAllKindsCountMeta(scope, false, 10, []string{"int_k"}, nil, 1, false, hvInventoryRollup{})
	if metaFull["skipped_internal_kinds"] == nil {
		t.Fatalf("expected skipped_internal_kinds in meta: %v", metaFull)
	}
}
