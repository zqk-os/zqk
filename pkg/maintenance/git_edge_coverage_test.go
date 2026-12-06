package maintenance

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initMaintenanceTestRepo(t *testing.T) string {
	t.Helper()
	tmpDir := t.TempDir()
	for _, args := range [][]string{
		{"git", "init"},
		{"git", "config", "user.name", "test"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "checkout", "-b", "main"},
		{"git", "commit", "--allow-empty", "-m", "initial"},
	} {
		c := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		c.Dir = tmpDir
		if err := c.Run(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	return tmpDir
}

func TestMaintenance_CleanupWorktreeAndBranchAndMergedHelpers(t *testing.T) {
	t.Parallel()

	repo := initMaintenanceTestRepo(t)
	ctx := context.Background()
	svc := NewGitMaintenanceService(repo)
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())

	// Create a linked worktree on branch "bli/bli-999" and clean it up via cleanupWorktree.
	wtDir := filepath.Join(t.TempDir(), "wt-bli-999")
	addCmd := testkit.ManagedCommand(t, t.Context(), "git", "worktree", "add", "-b", "bli/bli-999", wtDir, "main")
	addCmd.Dir = repo
	if err := addCmd.Run(); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}
	svc.cleanupWorktree(ctx, "bli/bli-999", logger)

	// Create a branch with a unique file commit and verify hasUniqueDiffs=true vs merged branch=false.
	for _, args := range [][]string{
		{"git", "checkout", "-b", "feat/unique-diff"},
	} {
		c := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		c.Dir = repo
		if err := c.Run(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(repo, "unique.txt"), []byte("hello\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write unique.txt: %v", err)
	}
	for _, args := range [][]string{
		{"git", "add", "unique.txt"},
		{"git", "commit", "-m", "add unique file"},
		{"git", "checkout", "main"},
	} {
		c := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		c.Dir = repo
		if err := c.Run(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	if !svc.hasUniqueDiffs(ctx, "feat/unique-diff") {
		t.Fatal("expected feat/unique-diff to report unique diffs vs main")
	}

	merged := svc.getMergedBranches(ctx, []string{"main"}, logger, time.Now())
	if !merged["main"] {
		t.Fatalf("expected main in merged branches map, got %v", merged)
	}

	// Non-git dir error paths.
	nonGitSvc := NewGitMaintenanceService(t.TempDir())
	if err := nonGitSvc.CleanupWorktreeAndBranchForID(ctx, "RAW-123"); err == nil {
		t.Fatal("expected error from CleanupWorktreeAndBranchForID on non-git dir")
	}
	if _, err := nonGitSvc.getBranchCommitTime(ctx, "main"); err == nil {
		t.Fatal("expected error from getBranchCommitTime on non-git dir")
	}
	nonGitSvc.cleanupWorktree(ctx, "main", logger)
}
