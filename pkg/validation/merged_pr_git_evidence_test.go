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

const (
	mergedPRValBLI        = "BLI-VAL-MERGED-PR-001"
	mergedPRValPlan       = "PRI-VAL-MERGED-PR-001"
	mergedPRValPlanBranch = "integration/plan-val-merged-pr"
)

type mergedPRValRepo struct {
	t    *testing.T
	root string
}

func (r mergedPRValRepo) git(args ...string) string {
	r.t.Helper()
	out, err := gitCmdOutput(r.root, args...)
	if err != nil {
		r.t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (r mergedPRValRepo) commitFile(rel, msg string) {
	r.t.Helper()
	path := filepath.Join(r.root, rel)
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
		r.t.Fatalf("write: %v", err)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
}

// mergeBranch lands a product-only branch into main with --no-ff, deletes the branch, and returns the merge SHA.
func (r mergedPRValRepo) mergeBranch(branch, file string, mergeArgs ...string) string {
	r.t.Helper()
	r.git("checkout", "-q", "-b", branch, "main")
	r.commitFile(file, "feat: delivery without ids")
	r.git("checkout", "-q", "main")
	r.git(append([]string{"merge", "-q", "--no-ff"}, append(mergeArgs, branch)...)...)
	sha := r.git("rev-parse", "HEAD")
	r.git("branch", "-q", "-D", branch)
	return sha
}

func newMergedPRValRepo(t *testing.T) mergedPRValRepo {
	t.Helper()
	r := mergedPRValRepo{t: t, root: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.email", "test@zqk.local")
	r.git("config", "user.name", "ZQK Test")
	r.commitFile("README.md", "docs: init")
	return r
}

func mergedPRValOptions(root string) *ValidationOptions {
	plan := map[string]any{objects.FieldKeyID: mergedPRValPlan, objects.FieldKeyBranchName: mergedPRValPlanBranch}
	return &ValidationOptions{
		ProjectRoot:  root,
		CurrentState: objects.ObjectStatusInProgress,
		ObjectLookup: func(id string) (map[string]any, error) {
			if id == mergedPRValPlan {
				return plan, nil
			}
			return nil, fmt.Errorf("not found: %s", id)
		},
	}
}

func mergedPRValItem(sha string, extra map[string]any) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:              mergedPRValBLI,
		objects.FieldKeyPriorityPlanRef: mergedPRValPlan,
		objects.FieldKeyBranchName:      "fix/item-branch",
		objects.FieldKeyCommitHashes:    []string{sha},
	}
	for k, v := range extra {
		obj[k] = v
	}
	return obj
}

// TestGitMutationEvidenceMatches_MergedPullRequest proves the validator feeds the plan
// branch_name (via ObjectLookup) and the item's recorded issue/PR text into the gate.
func TestGitMutationEvidenceMatches_MergedPullRequest(t *testing.T) {
	t.Parallel()

	repo := newMergedPRValRepo(t)
	planMerge := repo.mergeBranch(mergedPRValPlanBranch, "pkg/a/a.go", "--no-edit")
	issueMerge := repo.mergeBranch("integration/other-a", "pkg/b/b.go", "-m", "fix(auth): follow-up (#3150)\n\nFixes #3118")
	prMerge := repo.mergeBranch("integration/other-b", "pkg/c/c.go", "-m", "fix(mcp): loopback (#3151)")
	opts := mergedPRValOptions(repo.root)

	cases := []struct {
		name     string
		obj      map[string]any
		wantRule gitevidence.Rule
	}{
		{"plan branch_name from ObjectLookup", mergedPRValItem(planMerge, nil), gitevidence.RuleMergeHeadBranch},
		{"issue recorded in title", mergedPRValItem(issueMerge, map[string]any{objects.FieldKeyTitle: "Fix onboarding (GitHub #3118)"}), gitevidence.RuleMergeClosesRecordedIssue},
		{"pull request recorded in notes", mergedPRValItem(prMerge, map[string]any{objects.FieldKeyNotes: "Delivered by PR #3151."}), gitevidence.RuleMergePRRecordedOnItem},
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
		obj := mergedPRValItem(prMerge, map[string]any{objects.FieldKeyNotes: "See PR #9999"})
		matches, err := GitMutationEvidenceMatches(obj, opts)
		if err == nil {
			t.Fatalf("expected rejection, got %+v", matches)
		}
		if gateErr := gv.commitHashesGitMutationEvidenceErr(obj, opts); gateErr == nil {
			t.Fatal("gate should reject an untied merge")
		}
	})
}
