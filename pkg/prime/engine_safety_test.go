package prime

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrimeSafety_WorktreeGitAndPorcelainParsing(t *testing.T) {
	t.Parallel()

	// Regular .git directory is recognized.
	repoDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if !isGitRepository(repoDir) {
		t.Fatalf("expected isGitRepository=true for .git directory")
	}

	// Linked git worktree .git file is also recognized.
	wtDir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(wtDir, ".git"), []byte("gitdir: /tmp/main/.git/worktrees/wt\n")); err != nil {
		t.Fatalf("write .git file: %v", err)
	}
	if !isGitRepository(wtDir) {
		t.Fatalf("expected isGitRepository=true for git worktree .git file")
	}

	// Leading space in git porcelain status (" M file.go") is preserved accurately.
	if hasTrackedFileModifications(" M pkg/foo.go\n", " M pkg/foo.go\n") {
		t.Fatalf("expected no modification when porcelain status is unchanged")
	}
	if !hasTrackedFileModifications(" M pkg/foo.go\n", "MM pkg/foo.go\n") {
		t.Fatalf("expected modification when porcelain XY code changed from ' M' to 'MM'")
	}
	if hasTrackedFileModifications("", "?? untracked.txt\n") {
		t.Fatalf("expected untracked files to be ignored")
	}
}
