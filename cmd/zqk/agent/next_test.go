package agent_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/cmd/zqk/agent"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentNext_FailClosedOnWorktreeExists(t *testing.T) {
	root, store := setupOrchestrateTest(t)

	// Create a dummy ATK task
	taskID := "ATK-TEST-WORKTREE"
	task := map[string]any{
		objects.FieldKeyID:     taskID,
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:  "Test task with un-removed worktree",
	}

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()
	err := store.Create(ctx, secCtx, task)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Create a dummy worktree directory
	worktreeDir := paths.AgentWorktreeDir(root, taskID)
	err = fileutil.MkdirAll(worktreeDir, paths.DirPerm755)
	if err != nil {
		t.Fatalf("failed to create worktree dir: %v", err)
	}

	cmd := agent.NewNextCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{taskID})

	err = cmd.Execute()
	if err == nil {
		t.Fatalf("expected next command to fail when worktree exists, but it succeeded")
	}

	if !strings.Contains(err.Error(), "still exists") {
		t.Errorf("expected error about worktree existing, got: %v", err)
	}
}

func TestAgentNext_FailClosedOnNotMerged(t *testing.T) {
	root, store := setupOrchestrateTest(t)

	// Init a git repo in root
	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	initCmd.Dir = root
	if err := initCmd.Run(); err != nil {
		t.Fatalf("git init failed: %v", err)
	}

	// Create an initial commit
	commitCmd := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "init")
	commitCmd.Dir = root
	commitCmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if err := commitCmd.Run(); err != nil {
		t.Fatalf("git commit failed: %v", err)
	}

	// Create a dummy branch
	branchCmd := testkit.ManagedCommand(t, t.Context(), "git", "branch", "integration/pri-123")
	branchCmd.Dir = root
	if err := branchCmd.Run(); err != nil {
		t.Fatalf("git branch failed: %v", err)
	}

	// Get a commit hash that is NOT in integration/pri-123 or main
	checkoutCmd := testkit.ManagedCommand(t, t.Context(), "git", "checkout", "-b", "feature/unmerged")
	checkoutCmd.Dir = root
	if err := checkoutCmd.Run(); err != nil {
		t.Fatalf("git checkout feature/unmerged failed: %v", err)
	}

	commitCmd2 := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "unmerged")
	commitCmd2.Dir = root
	commitCmd2.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if err := commitCmd2.Run(); err != nil {
		t.Fatalf("git commit 2 failed: %v", err)
	}

	revCmd := testkit.ManagedCommand(t, t.Context(), "git", "rev-parse", "HEAD")
	revCmd.Dir = root
	out, err := revCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse failed: %v", err)
	}
	hash := strings.TrimSpace(string(out))

	// Create a dummy ATK task with priority_plan_ref and commit_hashes
	taskID := "ATK-TEST-NOT-MERGED"
	task := map[string]any{
		objects.FieldKeyID:              taskID,
		objects.FieldKeyKind:            objects.KindAgentTask,
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:           "Test task not merged",
		objects.FieldKeyDescription:     "Test task description for not merged check",
		objects.FieldKeyPriorityPlanRef: "PRI-123",
		objects.FieldKeyCommitHashes:    []any{hash},
	}

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()
	err = store.Create(ctx, secCtx, task)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	cmd := agent.NewNextCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{taskID})

	err = cmd.Execute()
	if err == nil {
		t.Fatalf("expected next command to fail when commit is not merged, but it succeeded")
	}

	if !strings.Contains(err.Error(), "is not merged into") {
		t.Errorf("expected error about not merged, got: %v", err)
	}
}

func TestAgentNext_FailClosedOnMissingPriorityPlanRef(t *testing.T) {
	root, store := setupOrchestrateTest(t)

	taskID := "ATK-TEST-NO-PRI-REF"
	task := map[string]any{
		objects.FieldKeyID:          taskID,
		objects.FieldKeyKind:        objects.KindAgentTask,
		objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:       "Test task without priority_plan_ref",
		objects.FieldKeyDescription: "Test task description without priority_plan_ref",
	}

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()
	err := store.Create(ctx, secCtx, task)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	cmd := agent.NewNextCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{taskID})

	err = cmd.Execute()
	if err == nil {
		t.Fatalf("expected next command to fail when priority_plan_ref is missing, but it succeeded")
	}

	if !strings.Contains(err.Error(), "priority_plan_ref is missing") {
		t.Errorf("expected error about missing priority_plan_ref, got: %v", err)
	}
}

func TestAgentNext_FailClosedOnNotMerged_Lowercase(t *testing.T) {
	root, store := setupOrchestrateTest(t)

	// Init a git repo in root
	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	initCmd.Dir = root
	if err := initCmd.Run(); err != nil {
		t.Fatalf("git init failed: %v", err)
	}

	commitCmd := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "init")
	commitCmd.Dir = root
	commitCmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if err := commitCmd.Run(); err != nil {
		t.Fatalf("git commit failed: %v", err)
	}

	// create unmerged commit on a separate branch
	checkoutCmd := testkit.ManagedCommand(t, t.Context(), "git", "checkout", "-b", "feature/unmerged-lower")
	checkoutCmd.Dir = root
	if err := checkoutCmd.Run(); err != nil {
		t.Fatalf("git checkout feature/unmerged-lower failed: %v", err)
	}

	commitCmd2 := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "unmerged")
	commitCmd2.Dir = root
	commitCmd2.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if err := commitCmd2.Run(); err != nil {
		t.Fatalf("git commit 2 failed: %v", err)
	}

	revCmd := testkit.ManagedCommand(t, t.Context(), "git", "rev-parse", "HEAD")
	revCmd.Dir = root
	out, err := revCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse failed: %v", err)
	}
	hash := strings.TrimSpace(string(out))

	taskID := "ATK-TEST-NOT-MERGED-LOWER"
	task := map[string]any{
		objects.FieldKeyID:              taskID,
		objects.FieldKeyKind:            objects.KindAgentTask,
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:           "Test task not merged lowercase check",
		objects.FieldKeyDescription:     "Test task description for not merged lowercase check",
		objects.FieldKeyPriorityPlanRef: "PRI-ABC",
		objects.FieldKeyCommitHashes:    []any{hash},
	}

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()
	err = store.Create(ctx, secCtx, task)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	cmd := agent.NewNextCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{taskID})

	err = cmd.Execute()
	if err == nil {
		t.Fatalf("expected next command to fail when commit is not merged, but it succeeded")
	}

	if !strings.Contains(err.Error(), "integration/pri-abc") {
		t.Errorf("expected error to check for integration/pri-abc, got: %v", err)
	}
}

func TestAgentNext_TransitionGuidanceAndNoOpPendingVerification(t *testing.T) {
	root, store := setupOrchestrateTest(t)

	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	initCmd.Dir = root
	if err := initCmd.Run(); err != nil {
		t.Fatalf("git init failed: %v", err)
	}

	commitCmd := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "init")
	commitCmd.Dir = root
	commitCmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if err := commitCmd.Run(); err != nil {
		t.Fatalf("git commit failed: %v", err)
	}

	branchCmd := testkit.ManagedCommand(t, t.Context(), "git", "branch", "integration/pri-3864")
	branchCmd.Dir = root
	if err := branchCmd.Run(); err != nil {
		t.Fatalf("git branch failed: %v", err)
	}

	revCmd := testkit.ManagedCommand(t, t.Context(), "git", "rev-parse", "HEAD")
	revCmd.Dir = root
	out, err := revCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse failed: %v", err)
	}
	hash := strings.TrimSpace(string(out))

	taskID := "ATK-TEST-NOOP-3864"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:              "Test task transition and no-op guidance",
		objects.FieldKeyDescription:        "Test task for #3864",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaOrchestratorAlpha,
		objects.FieldKeyPriorityPlanRef:    "PRI-3864",
		objects.FieldKeyCommitHashes:       []any{hash},
	}

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()
	priPlan := map[string]any{
		objects.FieldKeyID:     "PRI-3864",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Priority Plan 3864",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, priPlan, objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, store, ctx, secCtx, task, objects.ObjectStatusInProgress)

	var firstOut bytes.Buffer
	cmd1 := agent.NewNextCmd()
	cmd1.SetOut(&firstOut)
	cli.SetContext(cmd1, cli.ContextForProjectRoot(root))
	cmd1.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &firstOut))
	cmd1.SetArgs([]string{taskID})
	if err := cmd1.Execute(); err != nil {
		t.Fatalf("first agent next failed: %v", err)
	}

	firstStr := firstOut.String()
	if !strings.Contains(firstStr, "Successfully transitioned task "+taskID+" to status: pending_verification") {
		t.Errorf("expected transition message on first call, got: %s", firstStr)
	}
	if !strings.Contains(firstStr, "agent sync-loop "+taskID) {
		t.Errorf("expected sync-loop guidance on first call, got: %s", firstStr)
	}

	var secondOut bytes.Buffer
	cmd2 := agent.NewNextCmd()
	cmd2.SetOut(&secondOut)
	cli.SetContext(cmd2, cli.ContextForProjectRoot(root))
	cmd2.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &secondOut))
	cmd2.SetArgs([]string{taskID})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("second agent next failed: %v", err)
	}

	secondStr := secondOut.String()
	if strings.Contains(secondStr, "Successfully transitioned task") {
		t.Errorf("no-op call must NOT report a transition, got: %s", secondStr)
	}
	if !strings.Contains(secondStr, "already in status: pending_verification") {
		t.Errorf("expected already-in-status message on no-op call, got: %s", secondStr)
	}
	if !strings.Contains(secondStr, "agent sync-loop "+taskID) {
		t.Errorf("expected sync-loop guidance on no-op call, got: %s", secondStr)
	}
}
