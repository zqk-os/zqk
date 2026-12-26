package validation

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestGitMutationEvidenceMatches_MergedPullRequest proves the validator feeds the plan
// branch_name (via ObjectLookup) and the item's recorded issue/PR text into the gate.
func TestGitMutationEvidenceMatches_MergedPullRequest(t *testing.T) {
	t.Parallel()

	const (
		bliID      = "BLI-VAL-MERGED-PR-001"
		planID     = "PRI-VAL-MERGED-PR-001"
		planBranch = "integration/plan-val-merged-pr"
	)
	root := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		out, err := gitCmdOutput(root, args...)
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	commitFile := func(rel, msg string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := fileutil.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		runGit("add", "-A")
		runGit("commit", "-q", "-m", msg)
	}
	mergeBranch := func(branch, file string, mergeArgs ...string) string {
		t.Helper()
		runGit("checkout", "-q", "-b", branch, "main")
		commitFile(file, "feat: delivery without ids")
		runGit("checkout", "-q", "main")
		runGit(append([]string{"merge", "-q", "--no-ff"}, append(mergeArgs, branch)...)...)
		sha := runGit("rev-parse", "HEAD")
		runGit("branch", "-q", "-D", branch)
		return sha
	}

	runGit("init", "-q", "-b", "main")
	runGit("config", "user.email", "test@zqk.local")
	runGit("config", "user.name", "ZQK Test")
	commitFile("README.md", "docs: init")
	planMerge := mergeBranch(planBranch, "pkg/a/a.go", "--no-edit")
	issueMerge := mergeBranch("integration/other-a", "pkg/b/b.go", "-m", "fix(auth): follow-up (#3150)\n\nFixes #3118")
	prMerge := mergeBranch("integration/other-b", "pkg/c/c.go", "-m", "fix(mcp): loopback (#3151)")

	plan := map[string]any{objects.FieldKeyID: planID, objects.FieldKeyBranchName: planBranch}
	opts := &ValidationOptions{
		ProjectRoot:  root,
		CurrentState: objects.ObjectStatusInProgress,
		ObjectLookup: func(id string) (map[string]any, error) {
			if id == planID {
				return plan, nil
			}
			return nil, fmt.Errorf("not found: %s", id)
		},
	}
	item := func(sha string, extra map[string]any) map[string]any {
		obj := map[string]any{
			objects.FieldKeyID:              bliID,
			objects.FieldKeyPriorityPlanRef: planID,
			objects.FieldKeyBranchName:      "fix/item-branch",
			objects.FieldKeyCommitHashes:    []string{sha},
		}
		for k, v := range extra {
			obj[k] = v
		}
		return obj
	}

	cases := []struct {
		name     string
		obj      map[string]any
		wantRule gitevidence.Rule
	}{
		{"plan branch_name from ObjectLookup", item(planMerge, nil), gitevidence.RuleMergeHeadBranch},
		{"issue recorded in title", item(issueMerge, map[string]any{objects.FieldKeyTitle: "Fix onboarding (GitHub #3118)"}), gitevidence.RuleMergeClosesRecordedIssue},
		{"pull request recorded in notes", item(prMerge, map[string]any{objects.FieldKeyNotes: "Delivered by PR #3151."}), gitevidence.RuleMergePRRecordedOnItem},
	}
	gv := NewGoValidator()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			matches, err := GitMutationEvidenceMatches(tc.obj, opts)
			if err != nil {
				t.Fatalf("expected acceptance, got %v", err)
			}
			if len(matches) != 1 || matches[0].Rule != tc.wantRule {
				t.Fatalf("matches = %+v, want rule %q", matches, tc.wantRule)
			}
			if err := gv.commitHashesGitMutationEvidenceErr(tc.obj, opts); err != nil {
				t.Fatalf("gate should accept: %v", err)
			}
		})
	}

	t.Run("untied merge stays rejected", func(t *testing.T) {
		obj := item(prMerge, map[string]any{objects.FieldKeyNotes: "See PR #9999"})
		matches, err := GitMutationEvidenceMatches(obj, opts)
		if err == nil {
			t.Fatalf("expected rejection, got %+v", matches)
		}
		if gateErr := gv.commitHashesGitMutationEvidenceErr(obj, opts); gateErr == nil {
			t.Fatal("gate should reject an untied merge")
		}
	})
}
