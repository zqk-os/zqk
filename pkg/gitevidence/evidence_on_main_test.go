package gitevidence_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/gitevidence"
)

// initRepoWithOrigin creates a bare origin remote and a local clone with an initial commit on origin/main.
func initRepoWithOrigin(t *testing.T) (bare string, local string) {
	t.Helper()
	bare = t.TempDir()
	run(t, bare, "git", "init", "--bare", "-b", "main")

	local = t.TempDir()
	run(t, local, "git", "clone", bare, ".")
	run(t, local, "git", "checkout", "-B", "main")
	run(t, local, "git", "config", "user.email", "test@example.com")
	run(t, local, "git", "config", "user.name", "test")
	writeAndCommit(t, local, "README.md", "init\n", "chore: initial commit")
	run(t, local, "git", "push", "-u", "origin", "main")
	return bare, local
}

func TestValidateEvidence_RemoteMainReachability(t *testing.T) {
	const bliID = "BLI-344-REMOTE-001"
	const planID = "PRI-344-REMOTE-001"

	t.Run("local-only feature branch fails closed", func(t *testing.T) {
		_, local := initRepoWithOrigin(t)
		run(t, local, "git", "checkout", "-b", "feat/local-only")
		writeAndCommit(t, local, "pkg/a/a.go", "package a\n", "feat: ["+bliID+"] local only")
		sha := head(t, local)

		_, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/local-only",
			CommitHashes:  []string{sha},
		})
		var rej *gitevidence.RejectionError
		if !errors.As(err, &rej) || rej.Reason != gitevidence.RejectNotOnDefaultBranch {
			t.Fatalf("expected RejectNotOnDefaultBranch, got %v", err)
		}
	})

	t.Run("local-only unpushed main fails closed", func(t *testing.T) {
		_, local := initRepoWithOrigin(t)
		writeAndCommit(t, local, "pkg/a/b.go", "package a\n", "feat: ["+bliID+"] unpushed main")
		sha := head(t, local)

		_, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			CommitHashes:  []string{sha},
		})
		var rej *gitevidence.RejectionError
		if !errors.As(err, &rej) || rej.Reason != gitevidence.RejectNotOnDefaultBranch {
			t.Fatalf("expected RejectNotOnDefaultBranch for unpushed local main, got %v", err)
		}
	})

	t.Run("pushed-unmerged feature branch fails closed", func(t *testing.T) {
		_, local := initRepoWithOrigin(t)
		run(t, local, "git", "checkout", "-b", "feat/pushed-unmerged")
		writeAndCommit(t, local, "pkg/a/c.go", "package a\n", "feat: ["+bliID+"] pushed unmerged")
		sha := head(t, local)
		run(t, local, "git", "push", "-u", "origin", "feat/pushed-unmerged")

		_, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/pushed-unmerged",
			CommitHashes:  []string{sha},
		})
		var rej *gitevidence.RejectionError
		if !errors.As(err, &rej) || rej.Reason != gitevidence.RejectNotOnDefaultBranch {
			t.Fatalf("expected RejectNotOnDefaultBranch for pushed-unmerged branch, got %v", err)
		}
	})

	t.Run("merged into origin/main passes", func(t *testing.T) {
		_, local := initRepoWithOrigin(t)
		run(t, local, "git", "checkout", "-b", "feat/merged")
		writeAndCommit(t, local, "pkg/a/d.go", "package a\n", "feat: ["+bliID+"] merged feature")
		featSHA := head(t, local)
		run(t, local, "git", "checkout", "main")
		mergeSHA := mergeNoFF(t, local, "feat/merged", "Merge pull request #77 from org/feat/merged")
		run(t, local, "git", "push", "origin", "main")

		// Citing the feature commit passes because it is now an ancestor of origin/main.
		if _, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/merged",
			CommitHashes:  []string{featSHA},
		}); err != nil {
			t.Fatalf("expected merged feature commit to pass, got %v", err)
		}
		// Citing the merge commit on origin/main also passes.
		if _, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/merged",
			CommitHashes:  []string{mergeSHA},
		}); err != nil {
			t.Fatalf("expected mainline merge commit to pass, got %v", err)
		}
	})

	t.Run("squash-merged into origin/main passes for both squash SHA and pre-squash SHA", func(t *testing.T) {
		_, local := initRepoWithOrigin(t)
		run(t, local, "git", "checkout", "-b", "feat/squashed")
		writeAndCommit(t, local, "pkg/a/e.go", "package a\n", "feat: ["+bliID+"] squash work")
		preSquashSHA := head(t, local)
		run(t, local, "git", "checkout", "main")
		squashSHA := squashOnto(t, local, "feat/squashed", "feat: squash work (#88)\n\nHead-Branch: feat/squashed\n* feat: ["+bliID+"] squash work")
		run(t, local, "git", "push", "origin", "main")

		// Citing the pre-squash commit passes because it is covered by the squash on origin/main.
		if _, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/squashed",
			RecordedText:  []string{"Delivered in PR #88"},
			CommitHashes:  []string{preSquashSHA},
		}); err != nil {
			t.Fatalf("expected pre-squash commit covered by PR #88 on origin/main to pass, got %v", err)
		}
		// Citing the squash commit directly on origin/main also passes.
		if _, err := gitevidence.ValidateEvidence(gitevidence.Evidence{
			RepoRoot:      local,
			BacklogItemID: bliID,
			PlanID:        planID,
			BranchName:    "feat/squashed",
			RecordedText:  []string{"Delivered in PR #88"},
			CommitHashes:  []string{squashSHA},
		}); err != nil {
			t.Fatalf("expected squash commit on origin/main to pass, got %v", err)
		}
	})
}

func TestAuditOffMainEvidence(t *testing.T) {
	_, local := initRepoWithOrigin(t)

	// 1. Local-only commit
	run(t, local, "git", "checkout", "-b", "feat/local-audit")
	writeAndCommit(t, local, "pkg/audit/local.go", "package audit\n", "feat: [BLI-AUDIT-1] local")
	localSHA := head(t, local)

	// 2. Squash-merged commit via PR ref
	run(t, local, "git", "checkout", "main")
	run(t, local, "git", "checkout", "-b", "feat/squash-audit")
	writeAndCommit(t, local, "pkg/audit/squash.go", "package audit\n", "feat: squash audit delivery")
	preSquashSHA := head(t, local)
	run(t, local, "git", "checkout", "main")
	squashOnto(t, local, "feat/squash-audit", "feat: squash audit delivery (#99)")
	run(t, local, "git", "push", "origin", "main")

	items := []gitevidence.AuditItemInput{
		{
			PlanID:       "PRI-AUDIT-1",
			BLIID:        "BLI-AUDIT-1",
			BranchName:   "feat/local-audit",
			CommitHashes: []string{localSHA},
		},
		{
			PlanID:       "PRI-AUDIT-2",
			BLIID:        "BLI-AUDIT-2",
			BranchName:   "feat/squash-audit",
			RecordedText: []string{"PR #99"},
			CommitHashes: []string{preSquashSHA},
		},
	}

	advisories := gitevidence.AuditOffMainEvidence(local, items, gitevidence.AuditOptions{
		MaxItems:    50,
		MaxDuration: 2 * time.Second,
		MaxReported: 10,
	})
	if len(advisories) != 1 {
		t.Fatalf("expected 1 off-main advisory (squash-merged PR #99 should be clean), got %d: %+v", len(advisories), advisories)
	}
	if advisories[0].BLIID != "BLI-AUDIT-1" {
		t.Fatalf("expected BLI-AUDIT-1, got %s", advisories[0].BLIID)
	}
	if !strings.Contains(advisories[0].RecoveryHint, "origin/main") {
		t.Fatalf("expected recovery hint to mention origin/main, got %q", advisories[0].RecoveryHint)
	}

	// Verify bounded MaxReported / MaxItems
	many := []gitevidence.AuditItemInput{items[0], items[0], items[0]}
	bounded := gitevidence.AuditOffMainEvidence(local, many, gitevidence.AuditOptions{MaxReported: 1})
	if len(bounded) != 1 {
		t.Fatalf("expected MaxReported=1 to bound output to 1, got %d", len(bounded))
	}
}
