package maintenance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestGitMaintenanceServiceNilReceiverGuards(t *testing.T) {
	var svc *GitMaintenanceService
	if _, err := svc.PruneStaleBranches(context.Background(), time.Hour, []string{"main"}); err == nil {
		t.Fatal("expected error for nil receiver in PruneStaleBranches")
	}
	if err := svc.CleanupWorktreeAndBranchForID(context.Background(), "BLI-123"); err == nil {
		t.Fatal("expected error for nil receiver in CleanupWorktreeAndBranchForID")
	}
	if _, err := svc.PruneQuarantinedRefs(context.Background(), time.Hour); err == nil {
		t.Fatal("expected error for nil receiver in PruneQuarantinedRefs")
	}
}

func TestIsSafeGitArg(t *testing.T) {
	cases := []struct {
		arg  string
		want bool
	}{
		{"main", true},
		{"feature/bli-123", true},
		{"refs/archive/old", true},
		{"", false},
		{"-D", false},
		{"--delete", false},
		{"branch\x00evil", false},
		{"branch\nevil", false},
		{"branch\revil", false},
	}
	for _, tc := range cases {
		if got := isSafeGitArg(tc.arg); got != tc.want {
			t.Errorf("isSafeGitArg(%q) = %v, want %v", tc.arg, got, tc.want)
		}
	}
}

func TestCleanupWorktreeAndBranchForID_RejectsEmptyIDAndPreservesProtected(t *testing.T) {
	tmpDir := t.TempDir()
	for _, args := range [][]string{
		{"git", "init"},
		{"git", "config", "user.name", "test"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "checkout", "-b", "main"},
		{"git", "commit", "--allow-empty", "-m", "initial"},
		{"git", "branch", "feature/keep-me"},
		{"git", "branch", "integration/pri-123"},
		{"git", "branch", "bli/bli-target-1"},
	} {
		c := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		c.Dir = tmpDir
		if err := c.Run(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	svc := NewGitMaintenanceService(tmpDir)

	// Empty or whitespace-only ID MUST fail closed and NOT delete any branch.
	if err := svc.CleanupWorktreeAndBranchForID(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty cleanup ID")
	}
	if err := svc.CleanupWorktreeAndBranchForID(context.Background(), "   "); err == nil {
		t.Fatal("expected error for whitespace-only cleanup ID")
	}

	// Protected branch ID match ("pri-123" inside "integration/pri-123") must NOT delete protected branch.
	if err := svc.CleanupWorktreeAndBranchForID(context.Background(), "pri-123"); err != nil {
		t.Fatalf("unexpected error for pri-123 cleanup: %v", err)
	}

	// Targeted non-protected branch SHOULD be deleted while feature/keep-me & integration/pri-123 survive.
	if err := svc.CleanupWorktreeAndBranchForID(context.Background(), "BLI-target-1"); err != nil {
		t.Fatalf("unexpected error for BLI-target-1 cleanup: %v", err)
	}

	out, err := svc.runGitOutput(context.Background(), "branch", "--format=%(refname:short)")
	if err != nil {
		t.Fatalf("list branches: %v", err)
	}
	if !strings.Contains(out, "main") || !strings.Contains(out, "feature/keep-me") || !strings.Contains(out, "integration/pri-123") {
		t.Fatalf("expected protected and unrelated branches to remain, got:\n%s", out)
	}
	if strings.Contains(out, "bli/bli-target-1") {
		t.Fatalf("expected bli/bli-target-1 to be deleted, got:\n%s", out)
	}
}

func TestGetBranchCommitTime_RejectsFlagInjection(t *testing.T) {
	svc := NewGitMaintenanceService(t.TempDir())
	if _, err := svc.getBranchCommitTime(context.Background(), "--all"); err == nil {
		t.Fatal("expected error for flag-like branch name")
	}
}
