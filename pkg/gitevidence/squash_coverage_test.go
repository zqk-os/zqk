package gitevidence_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
)

// itemBranch is the item's branch_name; it never contains the pull request branch commits.
const itemBranch = "fix/item-branch"

// prBranchCommits creates branch from main with one product commit per subject and keeps the
// branch plus a matching remote-tracking ref, as a worktree checkout or stale fetch would.
func prBranchCommits(t *testing.T, root, branch string, subjects ...string) {
	t.Helper()
	run(t, root, "git", "checkout", "-q", "-b", branch, "main")
	for i, subject := range subjects {
		writeAndCommit(t, root, "pkg/"+branch+"/"+string(rune('a'+i))+".go", "package pr\n", subject)
	}
	run(t, root, "git", "checkout", "-q", "main")
	run(t, root, "git", "update-ref", "refs/remotes/origin/"+branch, branch)
}

func coveredPreSquashCases() []acceptanceCase {
	return []acceptanceCase{
		{
			name: "single-commit squash covers its pre-squash commit by subject while the branch survives",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-single", "fix(pr): land work ["+mergedBLI+"]")
				sha := squashOnto(t, root, "fix/pr-single", "fix(pr): land work ["+mergedBLI+"] (#31)\n\nbody")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
		{
			name: "single-commit squash with an edited title covers its pre-squash commit by patch-id",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-retitled", "wip: first cut ["+mergedBLI+"]")
				writeAndCommit(t, root, "pkg/main/m.go", "package m\n", "feat: main moves")
				sha := squashOnto(t, root, "fix/pr-retitled", "fix(pr): final title ["+mergedBLI+"] (#32)")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
		{
			name: "multi-commit squash covers a pre-squash commit listed as a '* subject' body line",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-multi", "feat(pr): part one ["+mergedBLI+"]", "test(pr): part two")
				sha := squashOnto(t, root, "fix/pr-multi",
					"feat(pr): land item (#33)\n\n* feat(pr): part one ["+mergedBLI+"]\n\n* test(pr): part two")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
		{
			name: "squash accepted only as a recorded pull request covers its pre-squash commit by patch-id",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-recorded", "wip: cut ["+mergedBLI+"]")
				sha := squashOnto(t, root, "fix/pr-recorded", "fix(pr): untagged title (#35)")
				return evidenceFor(root, sha, withBranch(itemBranch), withRecorded("Delivered by PR #35"))
			},
			wantRule:   gitevidence.RuleSquashPRRecordedOnItem,
			wantDetail: "#35",
		},
		{
			name: "regular merge covers commits reachable from its second parent",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				run(t, root, "git", "branch", "-q", itemBranch, "main")
				prBranchCommits(t, root, "fix/pr-merge", "feat(pr): merged work ["+mergedBLI+"]")
				sha := mergeNoFF(t, root, "fix/pr-merge", "Merge pull request #34 from zqk-os/fix/pr-merge\n\nmerged work "+mergedBLI)
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "patch-identical commit on abandoned remote branch with extra bot commit is covered when reachable from main",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "bot/stale-fix", "fix(bot): land work ["+mergedBLI+"]", "chore(bot): unrelated lint")
				// Cherry-pick only the BLI commit onto a feature branch and merge it to main (non-first-parent).
				botBLISHA := strings.TrimSpace(run(t, root, "git", "rev-parse", "bot/stale-fix~1"))
				run(t, root, "git", "checkout", "-q", "-b", "feat/landed", "main")
				run(t, root, "git", "cherry-pick", botBLISHA)
				run(t, root, "git", "checkout", "-q", "main")
				mainMergeSHA := mergeNoFF(t, root, "feat/landed", "Merge pull request #40 from zqk-os/feat/landed\n\n"+mergedBLI)
				return evidenceFor(root, mainMergeSHA, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleMergeNamesItem,
		},
		{
			name: "custom ref and git-generated stash subjects do not trigger duplicate implementation",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-stash", "fix(pr): land work ["+mergedBLI+"]")
				sha := squashOnto(t, root, "fix/pr-stash", "fix(pr): land work ["+mergedBLI+"] (#41)")
				// Create a custom ref (refs/keep/stash) and a branch with git-generated stash subjects.
				run(t, root, "git", "checkout", "-q", "-b", "tmp/keep-ref", "main")
				writeAndCommit(t, root, "pkg/keep/k.go", "package keep\n", "WIP on main: 12345 ["+mergedBLI+"]")
				keepSHA := strings.TrimSpace(run(t, root, "git", "rev-parse", "HEAD"))
				run(t, root, "git", "update-ref", "refs/keep/stash-1", keepSHA)
				writeAndCommit(t, root, "pkg/keep/i.go", "package keep\n", "index on main: 12345 ["+mergedBLI+"]")
				run(t, root, "git", "checkout", "-q", "main")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantRule: gitevidence.RuleCommitNamesItem,
		},
	}
}

func duplicateImplementationCases() []rejectionCase {
	return []rejectionCase{
		{
			name: "divergent unmerged branch naming the item is still a duplicate beside a squash",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-single", "fix(pr): land work ["+mergedBLI+"]")
				sha := squashOnto(t, root, "fix/pr-single", "fix(pr): land work ["+mergedBLI+"] (#31)")
				prBranchCommits(t, root, "feat/alt", "feat(alt): another take ["+mergedBLI+"]")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantReason: gitevidence.RejectDuplicateImplementation,
			wantText:   "last committer:",
		},
		{
			name: "multi-commit squash does not cover an unlisted extra commit on its branch",
			fixture: func(t *testing.T, root string) gitevidence.Evidence {
				prBranchCommits(t, root, "fix/pr-multi", "feat(pr): part one ["+mergedBLI+"]", "feat(pr): unlisted ["+mergedBLI+"]")
				sha := squashOnto(t, root, "fix/pr-multi", "feat(pr): land item ["+mergedBLI+"] (#33)\n\n* feat(pr): part one ["+mergedBLI+"]")
				return evidenceFor(root, sha, withBranch(itemBranch))
			},
			wantReason: gitevidence.RejectDuplicateImplementation,
			wantText:   "refs/remotes/origin/fix/pr-multi",
		},
	}
}
