package gitevidence_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	mergedBLI  = "BLI-MERGED-PR-001"
	mergedPlan = "PRI-MERGED-PR-001"
	// planBranch deliberately omits the plan id so head-branch rules are isolated from id naming.
	planBranch = "integration/plan-merged-pr-evidence"
)

// mergedPRFixture builds a hermetic repository and returns the evidence input to validate.
type mergedPRFixture func(t *testing.T, root string) gitevidence.Evidence

func baseEvidence(root, sha string) gitevidence.Evidence {
	return gitevidence.Evidence{
		RepoRoot:      root,
		BacklogItemID: mergedBLI,
		PlanID:        mergedPlan,
		CommitHashes:  []string{sha},
	}
}

// branchWithProductCommit creates branch from main with one product commit whose message omits every ID.
func branchWithProductCommit(t *testing.T, root, branch, file string) {
	t.Helper()
	run(t, root, "git", "checkout", "-q", "-b", branch, "main")
	writeAndCommit(t, root, file, "package x\n", "feat: delivery commit without ids")
	run(t, root, "git", "checkout", "-q", "main")
}

func mergeNoFF(t *testing.T, root, branch, msg string) string {
	t.Helper()
	run(t, root, "git", "merge", "-q", "--no-ff", "-m", msg, branch)
	return head(t, root)
}

func squashOnto(t *testing.T, root, branch, msg string) string {
	t.Helper()
	run(t, root, "git", "merge", "-q", "--squash", branch)
	run(t, root, "git", "commit", "-q", "-m", msg)
	return head(t, root)
}

func TestValidateEvidence_MergedPullRequestAcceptance(t *testing.T) {
	cases := []struct {
		name       string
		fixture    mergedPRFixture
		wantRule   gitevidence.Rule
		wantDetail string
	}{
		{
			name: "non-merge commit naming the item keeps the existing rule",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				writeAndCommit(t, root, "pkg/a/a.go", "package a\n", "feat: work ["+mergedBLI+"]")
				return baseEvidence(root, head(t, root))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
		{
			name: "merge message names the backlog item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/x", "pkg/x/x.go")
				return baseEvidence(root, mergeNoFF(t, root, "feat/x", "Land feat/x for "+mergedBLI))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "merge message names the priority_plan_ref",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/x", "pkg/x/x.go")
				return baseEvidence(root, mergeNoFF(t, root, "feat/x", "Land plan "+mergedPlan+" (#7)"))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "merged head is the plan branch_name from the git merge message",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/x/x.go")
				run(t, root, "git", "merge", "-q", "--no-ff", "--no-edit", planBranch)
				run(t, root, "git", "branch", "-q", "-D", planBranch)
				ev := baseEvidence(root, head(t, root))
				ev.PlanBranchName = planBranch
				return ev
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "merge message",
		},
		{
			name: "merged head is the item branch_name from a GitHub merge message after branch deletion",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "fix/issue-12", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "fix/issue-12", "Merge pull request #12 from zqk-os/fix/issue-12\n\nfix things")
				run(t, root, "git", "branch", "-q", "-D", "fix/issue-12")
				ev := baseEvidence(root, sha)
				ev.BranchName = "fix/issue-12"
				return ev
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "merge message",
		},
		{
			name: "merged head is the item branch_name from the local branch ref",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "fix/local-ref", "pkg/x/x.go")
				ev := baseEvidence(root, mergeNoFF(t, root, "fix/local-ref", "fix: land work (#13)"))
				ev.BranchName = "fix/local-ref"
				return ev
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "refs/heads/fix/local-ref",
		},
		{
			name: "merged head is the plan branch_name from a Head-Branch trailer",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/x/x.go")
				sha := mergeNoFF(t, root, planBranch, "feat: thing (#14)\n\nbody\n\nHead-Branch: "+planBranch)
				run(t, root, "git", "branch", "-q", "-D", planBranch)
				ev := baseEvidence(root, sha)
				ev.PlanBranchName = planBranch
				return ev
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "Head-Branch trailer",
		},
		{
			name: "merge message closes a GitHub issue recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "integration/other", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "integration/other", "fix(auth): follow-up (#3150)\n\nFixes #3118\nFixes #3119")
				run(t, root, "git", "branch", "-q", "-D", "integration/other")
				ev := baseEvidence(root, sha)
				ev.BranchName = "fix/issue-3118-3119-agent-onboard"
				ev.RecordedText = []string{"Fix agent-onboard behavior (GitHub #3118 and #3119)"}
				return ev
			},
			wantRule:   gitevidence.RuleMergeClosesRecordedIssue,
			wantDetail: "#3118",
		},
		{
			name: "merge of a pull request recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "integration/other", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "integration/other", "fix(auth): follow-up (#3150)")
				run(t, root, "git", "branch", "-q", "-D", "integration/other")
				ev := baseEvidence(root, sha)
				ev.RecordedText = []string{"Delivered by PR #3150 (merge 1a4e28f41)."}
				return ev
			},
			wantRule:   gitevidence.RuleMergePRRecordedOnItem,
			wantDetail: "#3150",
		},
		{
			name: "squash whose Head-Branch trailer is the plan branch_name",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/q/q.go")
				sha := squashOnto(t, root, planBranch, "feat(query): land operators (#3520)\n\n* sub commit\n\nHead-Branch: "+planBranch)
				run(t, root, "git", "branch", "-q", "-D", planBranch)
				ev := baseEvidence(root, sha)
				ev.PlanBranchName = planBranch
				return ev
			},
			wantRule:   gitevidence.RuleSquashHeadBranch,
			wantDetail: "Head-Branch trailer",
		},
		{
			name: "squash whose tree equals the surviving item branch tip",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/sq", "pkg/q/q.go")
				ev := baseEvidence(root, squashOnto(t, root, "feat/sq", "feat(query): land operators (#21)"))
				ev.BranchName = "feat/sq"
				return ev
			},
			wantRule:   gitevidence.RuleSquashHeadBranch,
			wantDetail: "refs/heads/feat/sq",
		},
		{
			name: "squash of a pull request recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/q/q.go")
				sha := squashOnto(t, root, planBranch, "feat(query): land operators [Plan 342] (#3520)")
				run(t, root, "git", "branch", "-q", "-D", planBranch)
				ev := baseEvidence(root, sha)
				ev.BranchName = planBranch
				ev.RecordedText = []string{"Landed on main by squash pull request #3520."}
				return ev
			},
			wantRule:   gitevidence.RuleSquashPRRecordedOnItem,
			wantDetail: "#3520",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := initRepo(t)
			writeAndCommit(t, root, "README.md", "init\n", "docs: init")
			ev := tc.fixture(t, root)
			matches, err := gitevidence.ValidateEvidence(ev)
			if err != nil {
				t.Fatalf("expected acceptance, got %v", err)
			}
			if len(matches) != 1 {
				t.Fatalf("expected one match, got %+v", matches)
			}
			m := matches[0]
			if m.Rule != tc.wantRule {
				t.Fatalf("rule = %q, want %q (detail %q)", m.Rule, tc.wantRule, m.Detail)
			}
			if !strings.Contains(m.Detail, tc.wantDetail) {
				t.Fatalf("detail %q does not contain %q", m.Detail, tc.wantDetail)
			}
			if !strings.HasPrefix(ev.CommitHashes[0], m.Commit) && !strings.HasPrefix(m.Commit, ev.CommitHashes[0]) {
				t.Fatalf("match commit %q does not identify cited %q", m.Commit, ev.CommitHashes[0])
			}
			if !strings.Contains(m.String(), string(tc.wantRule)) {
				t.Fatalf("String() %q does not report rule %q", m.String(), tc.wantRule)
			}
		})
	}
}

func TestValidateEvidence_MergedPullRequestRejections(t *testing.T) {
	cases := []struct {
		name       string
		fixture    mergedPRFixture
		wantReason gitevidence.RejectReason
	}{
		{
			name: "merge whose merged side only changes .zqk/process",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				run(t, root, "git", "checkout", "-q", "-b", "cas-only", "main")
				writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "x.yaml"), "cas\n", "chore: cas")
				run(t, root, "git", "checkout", "-q", "main")
				return baseEvidence(root, mergeNoFF(t, root, "cas-only", "Land "+mergedBLI))
			},
			wantReason: gitevidence.RejectMergeNoProductChange,
		},
		{
			name: "untied merge",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "side", "pkg/x/x.go")
				ev := baseEvidence(root, mergeNoFF(t, root, "side", "Merge branch side (#44)\n\nFixes #42"))
				ev.BranchName = "fix/elsewhere"
				ev.PlanBranchName = planBranch
				ev.RecordedText = []string{"Tracks GitHub #43 and PR #45"}
				return ev
			},
			wantReason: gitevidence.RejectMergeNotTied,
		},
		{
			name: "local ref created after the merge does not prove the merged head",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "side", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "side", "feat: land (#46)")
				run(t, root, "git", "branch", "-q", "fix/later", "main")
				ev := baseEvidence(root, sha)
				ev.BranchName = "fix/later"
				return ev
			},
			wantReason: gitevidence.RejectMergeNotTied,
		},
		{
			name: "unresolvable SHA",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				return baseEvidence(root, "0123456789abcdef0123456789abcdef01234567")
			},
			wantReason: gitevidence.RejectUnresolvable,
		},
		{
			name: "merge whose first parent is off the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/y", "pkg/y/y.go")
				writeAndCommit(t, root, "pkg/main/m.go", "package m\n", "feat: main moves")
				run(t, root, "git", "checkout", "-q", "feat/y")
				return baseEvidence(root, mergeNoFF(t, root, "main", "Merge main into feat/y for "+mergedBLI))
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
		{
			name: "sync merge reachable from main only through a second parent",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/y", "pkg/y/y.go")
				writeAndCommit(t, root, "pkg/main/m.go", "package m\n", "feat: main moves")
				run(t, root, "git", "checkout", "-q", "feat/y")
				sync := mergeNoFF(t, root, "main", "Merge main into feat/y for "+mergedBLI)
				run(t, root, "git", "checkout", "-q", "main")
				mergeNoFF(t, root, "feat/y", "Land feat/y")
				return baseEvidence(root, sync)
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
		{
			name: "dangling merge no longer reachable from the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/z", "pkg/z/z.go")
				sha := mergeNoFF(t, root, "feat/z", "Land "+mergedBLI)
				run(t, root, "git", "reset", "-q", "--hard", "HEAD~1")
				return baseEvidence(root, sha)
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
		{
			name: "squash not tied to the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/other", "pkg/q/q.go")
				sha := squashOnto(t, root, "feat/other", "feat: unrelated squash (#99)\n\nHead-Branch: feat/other")
				run(t, root, "git", "branch", "-q", "-D", "feat/other")
				ev := baseEvidence(root, sha)
				ev.BranchName = "feat/mine"
				ev.RecordedText = []string{"See PR #98"}
				return ev
			},
			wantReason: gitevidence.RejectSquashNotTied,
		},
		{
			name: "squash recorded on the item without product change",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "y.yaml"), "cas\n", "chore: cas only (#77)")
				ev := baseEvidence(root, head(t, root))
				ev.RecordedText = []string{"PR #77"}
				return ev
			},
			wantReason: gitevidence.RejectNoProductChange,
		},
		{
			name: "squash-style commit off the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				run(t, root, "git", "checkout", "-q", "-b", "feat/off", "main")
				writeAndCommit(t, root, "pkg/off/off.go", "package off\n", "feat: off main (#88)")
				ev := baseEvidence(root, head(t, root))
				ev.RecordedText = []string{"PR #88"}
				return ev
			},
			wantReason: gitevidence.RejectSquashNotOnDefaultBranch,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := initRepo(t)
			writeAndCommit(t, root, "README.md", "init\n", "docs: init")
			ev := tc.fixture(t, root)
			matches, err := gitevidence.ValidateEvidence(ev)
			if err == nil {
				t.Fatalf("expected rejection %q, got matches %+v", tc.wantReason, matches)
			}
			var rej *gitevidence.RejectionError
			if !errors.As(err, &rej) {
				t.Fatalf("expected *RejectionError, got %T: %v", err, err)
			}
			if rej.Reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q (%v)", rej.Reason, tc.wantReason, err)
			}
			if !strings.Contains(err.Error(), mergedBLI) && tc.wantReason != gitevidence.RejectUnresolvable {
				t.Fatalf("rejection should name %s: %v", mergedBLI, err)
			}
		})
	}
}

func TestRecordedNumbers(t *testing.T) {
	texts := []string{"Fix onboarding (GitHub #3118 and #3119)", "Landed via PR #3150; see https://github.com/zqk-os/zqk/pull/3151", "pull request #3152"}
	issues := gitevidence.RecordedIssueNumbers(texts)
	for _, want := range []int{3118, 3119} {
		if !containsInt(issues, want) {
			t.Fatalf("issues %v missing %d", issues, want)
		}
	}
	prs := gitevidence.RecordedPullRequestNumbers(texts)
	for _, want := range []int{3150, 3151, 3152} {
		if !containsInt(prs, want) {
			t.Fatalf("pull requests %v missing %d", prs, want)
		}
	}
	if containsInt(prs, 3118) {
		t.Fatalf("bare issue mention must not count as a pull request record: %v", prs)
	}
}

func containsInt(xs []int, want int) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
