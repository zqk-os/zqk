package paths

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupWorktreeRootTestEnv(t *testing.T) (tempBase, mainRepo string) {
	t.Helper()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	tempBase = t.TempDir()
	mainRepo = filepath.Join(tempBase, "main-repo")
	return tempBase, mainRepo
}

func TestFindWorktreeProjectRoot_SimulatedLinkedWorktree(t *testing.T) {
	tempBase, mainRepo := setupWorktreeRootTestEnv(t)

	// 1. Create main repo with .zqk and .git/worktrees/wt1
	mainZqk := filepath.Join(mainRepo, ProjectDataDir)
	mainGitWorktreeDir := filepath.Join(mainRepo, ".git", "worktrees", "wt1")

	if err := fileutil.MkdirAll(mainZqk, DirPerm755); err != nil {
		t.Fatalf("failed to create main .zqk: %v", err)
	}
	if err := fileutil.MkdirAll(mainGitWorktreeDir, DirPerm755); err != nil {
		t.Fatalf("failed to create main git worktree dir: %v", err)
	}

	// Write commondir in the worktree git dir pointing to ../.. (i.e. mainRepo/.git)
	commondirFile := filepath.Join(mainGitWorktreeDir, "commondir")
	if err := fileutil.WriteFile(commondirFile, []byte("../..\n"), FilePerm644); err != nil {
		t.Fatalf("failed to write commondir: %v", err)
	}

	// 2. Create secondary worktree directory without .zqk
	secondaryWorktree := filepath.Join(tempBase, "linked-worktree")
	worktreeSubDir := filepath.Join(secondaryWorktree, "pkg", "subpkg")
	if err := fileutil.MkdirAll(worktreeSubDir, DirPerm755); err != nil {
		t.Fatalf("failed to create worktree sub dir: %v", err)
	}

	// Write .git file in secondary worktree pointing to mainGitWorktreeDir
	gitFile := filepath.Join(secondaryWorktree, GitWorktreeMetadataEntry)
	gitFileContent := "gitdir: " + mainGitWorktreeDir + "\n"
	if err := fileutil.WriteFile(gitFile, []byte(gitFileContent), FilePerm644); err != nil {
		t.Fatalf("failed to write .git file: %v", err)
	}

	// Test from root of secondary worktree
	resolvedRoot := FindWorktreeProjectRoot(secondaryWorktree)
	if resolvedRoot != mainRepo {
		t.Errorf("FindWorktreeProjectRoot(%s) = %q, want %q", secondaryWorktree, resolvedRoot, mainRepo)
	}

	// Test from deep subdirectory in secondary worktree
	resolvedSub := FindWorktreeProjectRoot(worktreeSubDir)
	if resolvedSub != mainRepo {
		t.Errorf("FindWorktreeProjectRoot(%s) = %q, want %q", worktreeSubDir, resolvedSub, mainRepo)
	}

	// Test FindWorkspaceRoot and ResolveProjectRoot from within the worktree
	wsRoot := FindWorkspaceRoot(worktreeSubDir)
	if wsRoot != mainRepo {
		t.Errorf("FindWorkspaceRoot(%s) = %q, want %q", worktreeSubDir, wsRoot, mainRepo)
	}

	projRoot := ResolveProjectRoot(worktreeSubDir)
	if projRoot != mainRepo {
		t.Errorf("ResolveProjectRoot(%s) = %q, want %q", worktreeSubDir, projRoot, mainRepo)
	}
}

func TestResolveProjectRoot_LinkedGitWorktreeWithOwnKernelAndEnvOverride(t *testing.T) {
	tempBase, mainRepo := setupWorktreeRootTestEnv(t)
	initGitRepoForPathsTest(t, mainRepo, false)
	if err := fileutil.MkdirAll(filepath.Join(mainRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatalf("mkdir main .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(mainRepo, ProjectDataDir, "marker"), []byte("main\n"), FilePerm644); err != nil {
		t.Fatalf("write main marker: %v", err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v (%s)", args, dir, err, string(out))
		}
	}
	runGit(mainRepo, "add", ".zqk/marker")
	runGit(mainRepo, "commit", "-q", "-m", "add kernel marker")

	// Create a real linked git worktree via `git worktree add`.
	wtDir := filepath.Join(tempBase, "feature-wt")
	runGit(mainRepo, "worktree", "add", "-q", "-b", "feat/wt-test", wtDir)

	wtSubDir := filepath.Join(wtDir, "pkg", "nested")
	if err := fileutil.MkdirAll(wtSubDir, DirPerm755); err != nil {
		t.Fatalf("mkdir wtSubDir: %v", err)
	}

	// 1. CWD inside linked worktree that has its own .zqk must resolve to wtDir, not mainRepo.
	if got := FindWorkspaceRoot(wtSubDir); !sameEvalPath(t, got, wtDir) {
		t.Fatalf("FindWorkspaceRoot(%s) = %q, want %q", wtSubDir, got, wtDir)
	}
	if got := FindNearestProjectRoot(wtSubDir); !sameEvalPath(t, got, wtDir) {
		t.Fatalf("FindNearestProjectRoot(%s) = %q, want %q", wtSubDir, got, wtDir)
	}
	if got := ResolveProjectRoot(wtSubDir); !sameEvalPath(t, got, wtDir) {
		t.Fatalf("ResolveProjectRoot(%s) = %q, want %q", wtSubDir, got, wtDir)
	}
	if err := ValidateProjectRootResolution(wtSubDir, wtDir); err != nil {
		t.Fatalf("ValidateProjectRootResolution(wtDir) unexpected error: %v", err)
	}
	if err := ValidateProjectRootResolution(wtSubDir, mainRepo); err == nil || !strings.Contains(err.Error(), "escaped linked git worktree") {
		t.Fatalf("expected escaped linked git worktree error, got %v", err)
	}

	// 2. ZQK_PROJECT_ROOT set to wtDir must unconditionally override even when startPath is mainRepo.
	t.Setenv("ZQK_PROJECT_ROOT", wtDir)
	if got := ResolveProjectRoot(mainRepo); !sameEvalPath(t, got, wtDir) {
		t.Fatalf("ResolveProjectRoot(ZQK_PROJECT_ROOT=wtDir) = %q, want %q", got, wtDir)
	}
	if err := ValidateProjectRootResolution(mainRepo, wtDir); err != nil {
		t.Fatalf("ValidateProjectRootResolution(ZQK_PROJECT_ROOT=wtDir) unexpected error: %v", err)
	}
	if err := ValidateProjectRootResolution(mainRepo, mainRepo); err == nil || !strings.Contains(err.Error(), "does not match ZQK_PROJECT_ROOT") {
		t.Fatalf("expected ZQK_PROJECT_ROOT mismatch error, got %v", err)
	}

	// 3. Even if the linked worktree has no .zqk, ZQK_PROJECT_ROOT still honors wtDir unconditionally.
	wtNoZqk := filepath.Join(tempBase, "wt-no-zqk")
	runGit(mainRepo, "worktree", "add", "-q", "-b", "feat/wt-no-zqk", wtNoZqk)
	if err := fileutil.RemoveAll(filepath.Join(wtNoZqk, ProjectDataDir)); err != nil {
		t.Fatalf("remove .zqk in wtNoZqk: %v", err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", wtNoZqk)
	if got := ResolveProjectRoot(mainRepo); !sameEvalPath(t, got, wtNoZqk) {
		t.Fatalf("ResolveProjectRoot(ZQK_PROJECT_ROOT=wtNoZqk) = %q, want %q", got, wtNoZqk)
	}
	t.Setenv("ZQK_PROJECT_ROOT", "")
	if got := ResolveProjectRoot(wtNoZqk); !sameEvalPath(t, got, mainRepo) {
		t.Fatalf("ResolveProjectRoot(wtNoZqk without env) = %q, want fallback %q", got, mainRepo)
	}
}
