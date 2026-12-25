package gitplumbing

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runBoundaryGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execwrap.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v, output: %s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initBoundaryHygieneRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runBoundaryGit(t, dir, "init", "-b", "main")
	runBoundaryGit(t, dir, "config", "user.name", "Boundary Agent")
	runBoundaryGit(t, dir, "config", "user.email", "boundary@example.com")
	runBoundaryGit(t, dir, "config", "commit.gpgSign", "false")

	readmePath := filepath.Join(dir, "README.md")
	if err := fileutil.WriteStandardFile(readmePath, []byte("# Boundary Repo\n")); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	runBoundaryGit(t, dir, "add", "README.md")
	runBoundaryGit(t, dir, "commit", "-m", "initial commit")
	return dir
}

func TestBranchHygiene_NonRepoErrors(t *testing.T) {
	ctx := t.Context()
	nonRepo := t.TempDir()

	engine, err := NewBranchHygieneEngine(nonRepo, "origin", "main")
	if err != nil {
		t.Fatalf("NewBranchHygieneEngine: %v", err)
	}

	if branches, err := engine.ListLocalIntegrationBranches(ctx); err == nil || !strings.Contains(err.Error(), "failed to list integration branches") {
		t.Fatalf("expected ListLocalIntegrationBranches error on non-repo, got branches=%v err=%v", branches, err)
	}

	if current, err := engine.CurrentBranch(ctx); err == nil || !strings.Contains(err.Error(), "failed to resolve current branch") {
		t.Fatalf("expected CurrentBranch error on non-repo, got current=%q err=%v", current, err)
	}

	if pruned, err := engine.PruneMergedBranches(ctx, false); err == nil || !strings.Contains(err.Error(), "failed to list integration branches") {
		t.Fatalf("expected PruneMergedBranches error on non-repo, got pruned=%v err=%v", pruned, err)
	}
}

func TestBranchHygiene_RemoteTrackingTrunkAndUnbornHead(t *testing.T) {
	ctx := t.Context()
	bareRemote := t.TempDir()
	runBoundaryGit(t, bareRemote, "init", "--bare")

	repo := initBoundaryHygieneRepo(t)
	runBoundaryGit(t, repo, "remote", "add", "origin", bareRemote)
	runBoundaryGit(t, repo, "push", "-u", "origin", "main")

	runBoundaryGit(t, repo, "checkout", "-b", "integration/remote-tracked")
	featurePath := filepath.Join(repo, "remote_feature.txt")
	if err := fileutil.WriteStandardFile(featurePath, []byte("tracked\n")); err != nil {
		t.Fatalf("write remote_feature.txt: %v", err)
	}
	runBoundaryGit(t, repo, "add", "remote_feature.txt")
	runBoundaryGit(t, repo, "commit", "-m", "add remote tracked feature")
	runBoundaryGit(t, repo, "checkout", "main")
	runBoundaryGit(t, repo, "merge", "--no-ff", "integration/remote-tracked", "-m", "merge remote-tracked")
	runBoundaryGit(t, repo, "push", "origin", "main")

	engine, err := NewBranchHygieneEngine(repo, "origin", "main")
	if err != nil {
		t.Fatalf("NewBranchHygieneEngine: %v", err)
	}

	res, err := engine.EvaluateConvergence(ctx, "integration/remote-tracked")
	if err != nil {
		t.Fatalf("EvaluateConvergence with remote tracking trunk: %v", err)
	}
	if res.TrunkBranch != "origin/main" {
		t.Fatalf("expected TrunkBranch origin/main, got %q", res.TrunkBranch)
	}
	if !res.IsMerged || !res.CanPrune || res.AheadCount != 0 || res.BehindCount != 1 {
		t.Fatalf("unexpected remote convergence result: %+v", res)
	}

	// Point HEAD to an unborn branch so CurrentBranch fails while merge-base and rev-list still succeed.
	runBoundaryGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/unborn-boundary-head")
	resUnborn, err := engine.EvaluateConvergence(ctx, "integration/remote-tracked")
	if err != nil {
		t.Fatalf("EvaluateConvergence with unborn HEAD: %v", err)
	}
	if !resUnborn.IsMerged || !resUnborn.CanPrune {
		t.Fatalf("expected merged and prunable result when CurrentBranch falls back to empty, got %+v", resUnborn)
	}
}

func TestBranchHygiene_PruneEvaluationAndDeleteErrors(t *testing.T) {
	ctx := t.Context()
	repo := initBoundaryHygieneRepo(t)
	runBoundaryGit(t, repo, "branch", "integration/worktree-locked")

	t.Run("evaluate convergence failure during prune", func(t *testing.T) {
		badTrunkEngine, err := NewBranchHygieneEngine(repo, "origin", "nonexistent-trunk")
		if err != nil {
			t.Fatalf("NewBranchHygieneEngine: %v", err)
		}
		if _, err := badTrunkEngine.PruneMergedBranches(ctx, true); err == nil || !strings.Contains(err.Error(), "failed to calculate divergence") {
			t.Fatalf("expected divergence calculation error during prune, got %v", err)
		}
	})

	t.Run("git branch delete failure on worktree-checked-out branch", func(t *testing.T) {
		wtPath := filepath.Join(t.TempDir(), "linked-wt")
		runBoundaryGit(t, repo, "worktree", "add", wtPath, "integration/worktree-locked")
		t.Cleanup(func() {
			cmd := execwrap.CommandContext(context.Background(), "git", "worktree", "remove", "--force", wtPath)
			cmd.Dir = repo
			if out, cleanErr := cmd.CombinedOutput(); cleanErr != nil {
				t.Errorf("cleanup worktree remove failed: %v (%s)", cleanErr, string(out))
			}
		})

		engine, err := NewBranchHygieneEngine(repo, "origin", "main")
		if err != nil {
			t.Fatalf("NewBranchHygieneEngine: %v", err)
		}
		if _, err := engine.PruneMergedBranches(ctx, false); err == nil || !strings.Contains(err.Error(), "failed to delete branch integration/worktree-locked") {
			t.Fatalf("expected branch delete failure for worktree-locked branch, got %v", err)
		}
	})
}

func TestPlumbingEngine_ValidationAndIOBoundaries(t *testing.T) {
	ctx := t.Context()

	t.Run("validateGitArg rejects NUL bytes", func(t *testing.T) {
		if err := validateGitArg("refName", "snap\x00bad"); err == nil || !strings.Contains(err.Error(), "must not contain NUL bytes") {
			t.Fatalf("expected NUL byte rejection, got %v", err)
		}
	})

	t.Run("Snapshot and Restore reject fullRef starting with dash via RefPrefix", func(t *testing.T) {
		repo := initBoundaryHygieneRepo(t)
		engine, err := NewPlumbingEngine(PlumbingOptions{
			RepoRoot:  repo,
			RefPrefix: "-bad-prefix/",
		})
		if err != nil {
			t.Fatalf("NewPlumbingEngine: %v", err)
		}
		if _, err := engine.Snapshot(ctx, "snap1", "msg"); err == nil || !strings.Contains(err.Error(), "git fullRef must not start with '-'") {
			t.Fatalf("expected Snapshot fullRef validation error, got %v", err)
		}
		if err := engine.Restore(ctx, "snap1", t.TempDir()); err == nil || !strings.Contains(err.Error(), "git fullRef must not start with '-'") {
			t.Fatalf("expected Restore fullRef validation error, got %v", err)
		}
	})

	t.Run("Snapshot and Restore fail when filepath.Rel cannot relate paths", func(t *testing.T) {
		absStorage := t.TempDir()
		engine, err := NewPlumbingEngine(PlumbingOptions{
			RepoRoot:   ".",
			StorageDir: absStorage,
		})
		if err != nil {
			t.Fatalf("NewPlumbingEngine: %v", err)
		}
		if _, err := engine.Snapshot(ctx, "rel-fail", "msg"); err == nil || !strings.Contains(err.Error(), "rel storage dir") {
			t.Fatalf("expected Snapshot rel storage dir error, got %v", err)
		}
		if err := engine.Restore(ctx, "rel-fail", t.TempDir()); err == nil || !strings.Contains(err.Error(), "rel storage dir") {
			t.Fatalf("expected Restore rel storage dir error, got %v", err)
		}
	})

	t.Run("removeTempIndexFile handles non-NotExist remove error cleanly", func(t *testing.T) {
		nonEmptyDir := filepath.Join(t.TempDir(), "non-empty-dir")
		if err := fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		childFile := filepath.Join(nonEmptyDir, "keep.txt")
		if err := fileutil.WriteStandardFile(childFile, []byte("keep")); err != nil {
			t.Fatalf("WriteStandardFile: %v", err)
		}

		removeTempIndexFile(nonEmptyDir)

		info, err := fileutil.Stat(nonEmptyDir)
		if err != nil || !info.IsDir() {
			t.Fatalf("expected non-empty directory to remain intact after best-effort remove, info=%v err=%v", info, err)
		}
	})
}

func newBoundaryStorageEngine(t *testing.T) (*PlumbingEngine, string) {
	t.Helper()
	repo := initBoundaryHygieneRepo(t)
	storageDir := filepath.Join(repo, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(storageDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll storageDir: %v", err)
	}
	engine, err := NewPlumbingEngine(PlumbingOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("NewPlumbingEngine: %v", err)
	}
	return engine, storageDir
}

func TestPlumbingEngine_TempIndexCommitTreeAndTimestampParseBoundaries(t *testing.T) {
	ctx := t.Context()

	t.Run("Snapshot fails when temp index directory does not exist", func(t *testing.T) {
		engine, _ := newBoundaryStorageEngine(t)

		missingTmp := filepath.Join(t.TempDir(), "missing-tmpdir")
		t.Setenv("TMPDIR", missingTmp)

		if _, err := engine.Snapshot(ctx, "tmp-fail", "msg"); err == nil || !strings.Contains(err.Error(), "create temp index") {
			t.Fatalf("expected create temp index error, got %v", err)
		}
	})

	t.Run("Snapshot fails on git commit-tree error with invalid committer date", func(t *testing.T) {
		engine, storageDir := newBoundaryStorageEngine(t)
		if err := fileutil.WriteStandardFile(filepath.Join(storageDir, "payload.txt"), []byte("payload")); err != nil {
			t.Fatalf("WriteStandardFile: %v", err)
		}

		t.Setenv("GIT_COMMITTER_DATE", "not-a-valid-git-date")

		if _, err := engine.Snapshot(ctx, "commit-tree-fail", "msg"); err == nil || !strings.Contains(err.Error(), "git commit-tree") {
			t.Fatalf("expected git commit-tree failure, got %v", err)
		}
	})

	t.Run("ListSnapshots handles ref pointing to blob without committer date", func(t *testing.T) {
		repo := initBoundaryHygieneRepo(t)
		blobFile := filepath.Join(repo, "blob_seed.txt")
		if err := fileutil.WriteStandardFile(blobFile, []byte("blob-content")); err != nil {
			t.Fatalf("WriteStandardFile: %v", err)
		}
		blobHash := runBoundaryGit(t, repo, "hash-object", "-w", blobFile)
		runBoundaryGit(t, repo, "update-ref", "refs/zqk/blob-no-date", blobHash)

		engine, err := NewPlumbingEngine(PlumbingOptions{RepoRoot: repo})
		if err != nil {
			t.Fatalf("NewPlumbingEngine: %v", err)
		}

		snaps, err := engine.ListSnapshots(ctx)
		if err != nil {
			t.Fatalf("ListSnapshots: %v", err)
		}
		if len(snaps) != 1 {
			t.Fatalf("expected 1 snapshot entry, got %d", len(snaps))
		}
		if snaps[0].RefName != "refs/zqk/blob-no-date" {
			t.Fatalf("expected ref refs/zqk/blob-no-date, got %q", snaps[0].RefName)
		}
		if snaps[0].CommitHash != blobHash {
			t.Fatalf("expected hash %s, got %s", blobHash, snaps[0].CommitHash)
		}
		if !snaps[0].Timestamp.IsZero() {
			t.Fatalf("expected zero timestamp for non-commit ref, got %v", snaps[0].Timestamp)
		}
	})
}
