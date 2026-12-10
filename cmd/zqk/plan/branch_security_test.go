package plan

import (
	"context"
	"strings"
	"testing"
)

func TestProvisionPlanBranch_RejectsGitFlagInjection(t *testing.T) {
	dir := t.TempDir()

	badBaseRefs := []string{
		"--upload-pack=evil",
		"-c",
		"origin/--upload-pack=evil",
		"main..HEAD",
		"main\n--evil",
		"main\x00evil",
	}
	for _, ref := range badBaseRefs {
		_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:  "PRI-1234",
			BaseRef: ref,
			RepoDir: dir,
			DryRun:  true,
			NoFetch: true,
		})
		if err == nil {
			t.Fatalf("expected error for malicious --base %q, got nil", ref)
		}
		if !strings.Contains(err.Error(), "invalid base ref") {
			t.Fatalf("base=%q expected invalid base ref error, got: %v", ref, err)
		}
	}

	badWorktrees := []string{
		"--detach",
		"-b",
		"/tmp/wt\n--evil",
		"/tmp/wt\x00evil",
	}
	for _, wt := range badWorktrees {
		_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:       "PRI-1234",
			BaseRef:      "main",
			RepoDir:      dir,
			WorktreePath: wt,
			DryRun:       true,
			NoFetch:      true,
		})
		if err == nil {
			t.Fatalf("expected error for malicious --worktree %q, got nil", wt)
		}
		if !strings.Contains(err.Error(), "invalid --worktree path") {
			t.Fatalf("worktree=%q expected invalid --worktree path error, got: %v", wt, err)
		}
	}
}
