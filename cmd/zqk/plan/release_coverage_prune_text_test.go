package plan

import (
	"context"
	"strings"
	"testing"
)

func TestReleaseCoverageFormatPlanPruneText(t *testing.T) {
	dry := formatPlanPruneText(&PlanPruneResult{
		BaseRef: "release/v0.15.2-integration",
		DryRun:  true,
		WouldPrune: []PlanPruneCandidate{
			{Path: "/tmp/wt-a", Branch: "task/a"},
		},
		Skipped: []PlanPruneSkipped{
			{Path: "/tmp/wt-b", Reason: "dirty"},
		},
	})
	for _, want := range []string{
		"[dry-run] Plan worktree prune (base release/v0.15.2-integration)",
		"[dry-run] Would prune worktree /tmp/wt-a (branch task/a)",
		"[dry-run] Skipping worktree /tmp/wt-b: dirty",
		"[dry-run] 1 worktree(s) would be pruned; 1 skipped.",
	} {
		if !strings.Contains(dry, want) {
			t.Errorf("dry-run text missing %q:\n%s", want, dry)
		}
	}

	applied := formatPlanPruneText(&PlanPruneResult{
		BaseRef: "main",
		Pruned:  []PlanPruneCandidate{{Path: "/tmp/wt-c", Branch: "task/c"}},
		Skipped: []PlanPruneSkipped{{Path: "/tmp/wt-d", Reason: "unmerged"}},
	})
	for _, want := range []string{
		"Plan worktree prune complete (base main)",
		"Pruned worktree /tmp/wt-c (branch task/c)",
		"Skipped worktree /tmp/wt-d: unmerged",
		"1 worktree(s) pruned; 1 skipped.",
	} {
		if !strings.Contains(applied, want) {
			t.Errorf("applied text missing %q:\n%s", want, applied)
		}
	}
}

func TestReleaseCoverageSafeGitRefArg(t *testing.T) {
	for _, ref := range []string{"main", "release/v0.15.2-integration", "abc123"} {
		if !isSafeGitRefArg(ref) {
			t.Errorf("%q should be a safe git ref", ref)
		}
	}
	for _, ref := range []string{"", "-delete", "main\nnext", "main\x00"} {
		if isSafeGitRefArg(ref) {
			t.Errorf("%q should be rejected", ref)
		}
	}
	if _, err := commitIsAncestor(context.Background(), t.TempDir(), "--all", "main"); err == nil || !strings.Contains(err.Error(), "unsafe git ref") {
		t.Fatalf("unsafe ancestry ref error = %v", err)
	}
}
