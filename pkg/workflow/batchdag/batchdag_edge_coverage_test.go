package batchdag

import (
	"testing"
)

func TestBatchDAGEdgeBranches(t *testing.T) {
	t.Parallel()

	// Batches on nil and empty plan.
	var nilPlan *Plan
	if got := nilPlan.Batches(); got != nil {
		t.Fatalf("nil Plan.Batches() = %v, want nil", got)
	}
	if got := (&Plan{}).Batches(); got != nil {
		t.Fatalf("empty Plan.Batches() = %v, want nil", got)
	}

	// PlanBranchName & TaskBranchName & sanitizeBranchSegment edge cases.
	if got := PlanBranchName("   "); got != "" {
		t.Fatalf("PlanBranchName(blank) = %q, want empty", got)
	}
	if got := TaskBranchName("..."); got != TaskBranchPrefix+"unnamed" {
		t.Fatalf("TaskBranchName(...) = %q, want task/unnamed", got)
	}
	if got := sanitizeBranchSegment("a..b/c!d"); got != "a-b-c-d" {
		t.Fatalf("sanitizeBranchSegment = %q, want a-b-c-d", got)
	}

	// normalizeDomain edge cases.
	if got := normalizeDomain("   "); got != "" {
		t.Fatalf("normalizeDomain(blank) = %q, want empty", got)
	}
	if got := normalizeDomain("."); got != "" {
		t.Fatalf("normalizeDomain(.) = %q, want empty", got)
	}
	if got := normalizeDomain("./pkg/foo/"); got != "pkg/foo" {
		t.Fatalf("normalizeDomain(./pkg/foo/) = %q, want pkg/foo", got)
	}

	// extractStringSlice: nil, blank, "none", string, []string, []any, unsupported default.
	if got := extractStringSlice(nil); got != nil {
		t.Fatalf("extractStringSlice(nil) = %v, want nil", got)
	}
	if got := extractStringSlice("none"); got != nil {
		t.Fatalf("extractStringSlice(none) = %v, want nil", got)
	}
	if got := extractStringSlice("  pkg/a  "); len(got) != 1 || got[0] != "pkg/a" {
		t.Fatalf("extractStringSlice(str) = %v", got)
	}
	if got := extractStringSlice([]string{" a ", " "}); len(got) != 1 || got[0] != "a" {
		t.Fatalf("extractStringSlice([]string) = %v", got)
	}
	if got := extractStringSlice([]any{" ", "NONE", "ok", 42}); len(got) != 1 || got[0] != "ok" {
		t.Fatalf("extractStringSlice([]any) = %v", got)
	}
	if got := extractStringSlice(123); got != nil {
		t.Fatalf("extractStringSlice(int) = %v, want nil", got)
	}

	// TaskInputFromObject: persona_refs fallback when persona_ref is absent.
	in := TaskInputFromObject(map[string]any{
		"id":           "BLI-1",
		"title":        "Task 1",
		"persona_refs": []any{"PER-1", "PER-2"},
		"depends_on":   "BLI-0",
		"target_files": []string{"./pkg/a/file.go"},
	}, "AT-1")
	if in.PersonaRef != "PER-1" {
		t.Fatalf("TaskInputFromObject persona_refs fallback = %q, want PER-1", in.PersonaRef)
	}

	// Build: blank ID skipped, duplicate ID skipped, self-dependency ignored, cycle broken deterministically.
	plan := Build(t.TempDir(), "PRI-1", []TaskInput{
		{ID: "   ", Title: "ignored"},
		{ID: "B", Title: "B", DependsOn: []string{"B", "A"}, ConflictDomains: []string{"."}},
		{ID: "B", Title: "duplicate B"},
		{ID: "A", Title: "A", DependsOn: []string{"B"}},
	})
	if plan.TotalTasks != 2 || plan.TotalWaves != 2 {
		t.Fatalf("cycle plan = totalTasks=%d totalWaves=%d, want 2/2", plan.TotalTasks, plan.TotalWaves)
	}
	batches := plan.Batches()
	if len(batches) != 2 || batches[0][0].ID != "A" || batches[1][0].ID != "B" {
		t.Fatalf("unexpected cycle batches: %+v", batches)
	}
}
