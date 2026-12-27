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

type acceptanceCase struct {
	name       string
	fixture    mergedPRFixture
	wantRule   gitevidence.Rule
	wantDetail string
}

type rejectionCase struct {
	name       string
	fixture    mergedPRFixture
	wantReason gitevidence.RejectReason
	wantText   string
}

type evidenceOption func(*gitevidence.Evidence)

func withBranch(branch string) evidenceOption {
	return func(ev *gitevidence.Evidence) { ev.BranchName = branch }
}

func withPlanBranch(branch string) evidenceOption {
	return func(ev *gitevidence.Evidence) { ev.PlanBranchName = branch }
}

func withRecorded(texts ...string) evidenceOption {
	return func(ev *gitevidence.Evidence) { ev.RecordedText = texts }
}

func evidenceFor(root, sha string, opts ...evidenceOption) gitevidence.Evidence {
	ev := gitevidence.Evidence{
		RepoRoot:      root,
		BacklogItemID: mergedBLI,
		PlanID:        mergedPlan,
		CommitHashes:  []string{sha},
	}
	for _, opt := range opts {
		opt(&ev)
	}
	return ev
}

// branchWithProductCommit creates branch from main with one product commit whose message omits every ID.
func branchWithProductCommit(t *testing.T, root, branch, file string) {
	t.Helper()
	run(t, root, "git", "checkout", "-q", "-b", branch, "main")
	writeAndCommit(t, root, file, "package x\n", "feat: delivery commit without ids")
	run(t, root, "git", "checkout", "-q", "main")
}

// divergeFromMain leaves feat/y checked out with a product commit while main has moved on.
func divergeFromMain(t *testing.T, root string) {
	t.Helper()
	branchWithProductCommit(t, root, "feat/y", "pkg/y/y.go")
	writeAndCommit(t, root, "pkg/main/m.go", "package m\n", "feat: main moves")
	run(t, root, "git", "checkout", "-q", "feat/y")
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

// deleted removes branch after it landed, mirroring GitHub's delete-branch-on-merge, and returns sha.
func deleted(t *testing.T, root, branch, sha string) string {
	t.Helper()
	run(t, root, "git", "branch", "-q", "-D", branch)
	return sha
}

// validateFixture seeds a fresh repository, applies fixture, and validates the evidence it returns.
func validateFixture(t *testing.T, fixture mergedPRFixture) (gitevidence.Evidence, []gitevidence.Match, error) {
	t.Helper()
	root := initRepo(t)
	writeAndCommit(t, root, "README.md", "init\n", "docs: init")
	ev := fixture(t, root)
	matches, err := gitevidence.ValidateEvidence(ev)
	return ev, matches, err
}

func mergeAcceptanceCases() []acceptanceCase {
	return []acceptanceCase{
		{
			name: "non-merge commit naming the item keeps the existing rule",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				writeAndCommit(t, root, "pkg/a/a.go", "package a\n", "feat: work ["+mergedBLI+"]")
				return evidenceFor(root, head(t, root))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
		{
			name: "merge message names the backlog item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/x", "pkg/x/x.go")
				return evidenceFor(root, mergeNoFF(t, root, "feat/x", "Land feat/x for "+mergedBLI))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "merge message names the priority_plan_ref",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/x", "pkg/x/x.go")
				return evidenceFor(root, mergeNoFF(t, root, "feat/x", "Land plan "+mergedPlan+" (#7)"))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "merged head is the plan branch_name from the git merge message",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/x/x.go")
				run(t, root, "git", "merge", "-q", "--no-ff", "--no-edit", planBranch)
				return evidenceFor(root, deleted(t, root, planBranch, head(t, root)), withPlanBranch(planBranch))
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "merge message",
		},
		{
			name: "merged head is the item branch_name from a GitHub merge message after branch deletion",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "fix/issue-12", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "fix/issue-12", "Merge pull request #12 from zqk-os/fix/issue-12\n\nfix things")
				return evidenceFor(root, deleted(t, root, "fix/issue-12", sha), withBranch("fix/issue-12"))
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "merge message",
		},
		{
			name: "merged head is the item branch_name from the local branch ref",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "fix/local-ref", "pkg/x/x.go")
				return evidenceFor(root, mergeNoFF(t, root, "fix/local-ref", "fix: land work (#13)"), withBranch("fix/local-ref"))
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "refs/heads/fix/local-ref",
		},
		{
			name: "merged head is the plan branch_name from a Head-Branch trailer",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/x/x.go")
				sha := mergeNoFF(t, root, planBranch, "feat: thing (#14)\n\nbody\n\nHead-Branch: "+planBranch)
				return evidenceFor(root, deleted(t, root, planBranch, sha), withPlanBranch(planBranch))
			},
			wantRule:   gitevidence.RuleMergeHeadBranch,
			wantDetail: "Head-Branch trailer",
		},
		{
			name: "merge message closes a GitHub issue recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "integration/other", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "integration/other", "fix(auth): follow-up (#3150)\n\nFixes #3118\nFixes #3119")
				return evidenceFor(root, deleted(t, root, "integration/other", sha),
					withBranch("fix/issue-3118-3119-agent-onboard"),
					withRecorded("Fix agent-onboard behavior (GitHub #3118 and #3119)"))
			},
			wantRule:   gitevidence.RuleMergeClosesRecordedIssue,
			wantDetail: "#3118",
		},
		{
			name: "merge of a pull request recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "integration/other", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "integration/other", "fix(auth): follow-up (#3150)")
				return evidenceFor(root, deleted(t, root, "integration/other", sha), withRecorded("Delivered by PR #3150 (merge 1a4e28f41)."))
			},
			wantRule:   gitevidence.RuleMergePRRecordedOnItem,
			wantDetail: "#3150",
		},
	}
}

func squashAcceptanceCases() []acceptanceCase {
	return []acceptanceCase{
		{
			name: "squash whose Head-Branch trailer is the plan branch_name",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/q/q.go")
				sha := squashOnto(t, root, planBranch, "feat(query): land operators (#3520)\n\n* sub commit\n\nHead-Branch: "+planBranch)
				return evidenceFor(root, deleted(t, root, planBranch, sha), withPlanBranch(planBranch))
			},
			wantRule:   gitevidence.RuleSquashHeadBranch,
			wantDetail: "Head-Branch trailer",
		},
		{
			name: "squash whose tree equals the surviving item branch tip",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/sq", "pkg/q/q.go")
				return evidenceFor(root, squashOnto(t, root, "feat/sq", "feat(query): land operators (#21)"), withBranch("feat/sq"))
			},
			wantRule:   gitevidence.RuleSquashHeadBranch,
			wantDetail: "refs/heads/feat/sq",
		},
		{
			name: "squash of a pull request recorded on the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, planBranch, "pkg/q/q.go")
				sha := squashOnto(t, root, planBranch, "feat(query): land operators [Plan 342] (#3520)")
				return evidenceFor(root, deleted(t, root, planBranch, sha),
					withBranch(planBranch), withRecorded("Landed on main by squash pull request #3520."))
			},
			wantRule:   gitevidence.RuleSquashPRRecordedOnItem,
			wantDetail: "#3520",
		},
	}
}

func TestValidateEvidence_MergedPullRequestAcceptance(t *testing.T) {
	cases := append(mergeAcceptanceCases(), squashAcceptanceCases()...)
	for _, tc := range append(cases, coveredPreSquashCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			ev, matches, err := validateFixture(t, tc.fixture)
			if err != nil {
				t.Fatalf("expected acceptance, got %v", err)
			}
			if len(matches) != 1 {
				t.Fatalf("expected one match, got %+v", matches)
			}
			assertMatch(t, ev.CommitHashes[0], matches[0], tc)
		})
	}
}

func assertMatch(t *testing.T, cited string, m gitevidence.Match, tc acceptanceCase) {
	t.Helper()
	if m.Rule != tc.wantRule {
		t.Fatalf("rule = %q, want %q (detail %q)", m.Rule, tc.wantRule, m.Detail)
	}
	if !strings.Contains(m.Detail, tc.wantDetail) {
		t.Fatalf("detail %q does not contain %q", m.Detail, tc.wantDetail)
	}
	if !strings.HasPrefix(cited, m.Commit) && !strings.HasPrefix(m.Commit, cited) {
		t.Fatalf("match commit %q does not identify cited %q", m.Commit, cited)
	}
	if !strings.Contains(m.String(), string(tc.wantRule)) {
		t.Fatalf("String() %q does not report rule %q", m.String(), tc.wantRule)
	}
}

func mergeRejectionCases() []rejectionCase {
	return []rejectionCase{
		{
			name: "merge whose merged side only changes .zqk/process",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				run(t, root, "git", "checkout", "-q", "-b", "cas-only", "main")
				writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "x.yaml"), "cas\n", "chore: cas")
				run(t, root, "git", "checkout", "-q", "main")
				return evidenceFor(root, mergeNoFF(t, root, "cas-only", "Land "+mergedBLI))
			},
			wantReason: gitevidence.RejectMergeNoProductChange,
		},
		{
			name: "untied merge",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "side", "pkg/x/x.go")
				return evidenceFor(root, mergeNoFF(t, root, "side", "Merge branch side (#44)\n\nFixes #42"),
					withBranch("fix/elsewhere"), withPlanBranch(planBranch), withRecorded("Tracks GitHub #43 and PR #45"))
			},
			wantReason: gitevidence.RejectMergeNotTied,
		},
		{
			name: "local ref created after the merge does not prove the merged head",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "side", "pkg/x/x.go")
				sha := mergeNoFF(t, root, "side", "feat: land (#46)")
				run(t, root, "git", "branch", "-q", "fix/later", "main")
				return evidenceFor(root, sha, withBranch("fix/later"))
			},
			wantReason: gitevidence.RejectMergeNotTied,
		},
		{
			name: "unresolvable SHA",
			fixture: func(_ *testing.T, root string) gitevidence.Evidence {
				return evidenceFor(root, "0123456789abcdef0123456789abcdef01234567")
			},
			wantReason: gitevidence.RejectUnresolvable,
		},
		{
			name: "merge whose first parent is off the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				divergeFromMain(t, root)
				return evidenceFor(root, mergeNoFF(t, root, "main", "Merge main into feat/y for "+mergedBLI))
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
		{
			name: "sync merge reachable from main only through a second parent",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				divergeFromMain(t, root)
				sync := mergeNoFF(t, root, "main", "Merge main into feat/y for "+mergedBLI)
				run(t, root, "git", "checkout", "-q", "main")
				mergeNoFF(t, root, "feat/y", "Land feat/y")
				return evidenceFor(root, sync)
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
		{
			name: "dangling merge no longer reachable from the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/z", "pkg/z/z.go")
				sha := mergeNoFF(t, root, "feat/z", "Land "+mergedBLI)
				run(t, root, "git", "reset", "-q", "--hard", "HEAD~1")
				return evidenceFor(root, sha)
			},
			wantReason: gitevidence.RejectMergeNotOnDefaultBranch,
		},
	}
}

func squashRejectionCases() []rejectionCase {
	return []rejectionCase{
		{
			name: "squash not tied to the item",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				branchWithProductCommit(t, root, "feat/other", "pkg/q/q.go")
				sha := squashOnto(t, root, "feat/other", "feat: unrelated squash (#99)\n\nHead-Branch: feat/other")
				return evidenceFor(root, deleted(t, root, "feat/other", sha), withBranch("feat/mine"), withRecorded("See PR #98"))
			},
			wantReason: gitevidence.RejectSquashNotTied,
		},
		{
			name: "squash recorded on the item without product change",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "y.yaml"), "cas\n", "chore: cas only (#77)")
				return evidenceFor(root, head(t, root), withRecorded("PR #77"))
			},
			wantReason: gitevidence.RejectNoProductChange,
		},
		{
			name: "squash-style commit off the default branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				run(t, root, "git", "checkout", "-q", "-b", "feat/off", "main")
				writeAndCommit(t, root, "pkg/off/off.go", "package off\n", "feat: off main (#88)")
				return evidenceFor(root, head(t, root), withRecorded("PR #88"))
			},
			wantReason: gitevidence.RejectSquashNotOnDefaultBranch,
		},
	}
}

func TestValidateEvidence_MergedPullRequestRejections(t *testing.T) {
	cases := append(mergeRejectionCases(), squashRejectionCases()...)
	for _, tc := range append(cases, duplicateImplementationCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			_, matches, err := validateFixture(t, tc.fixture)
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
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("rejection should contain %q: %v", tc.wantText, err)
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
