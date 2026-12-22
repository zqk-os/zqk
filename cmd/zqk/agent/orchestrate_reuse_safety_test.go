package agent

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEnsureOrchestrationWorktreeRejectsTraversalAndFlags(t *testing.T) {
	root := t.TempDir()
	container := paths.AgentWorktreeContainer(root)
	parentSentinel := filepath.Join(filepath.Dir(container), "do-not-wipe")
	if err := fileutil.MkdirAll(parentSentinel, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir sentinel: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.RemoveAll(parentSentinel) })

	for _, badID := range []string{"", " ", ".", "..", "../do-not-wipe", "sub/task", `..\escape`, "-flag-task", "task with space"} {
		if _, err := ensureOrchestrationWorktree(context.Background(), root, badID); err == nil {
			t.Fatalf("ensureOrchestrationWorktree(%q) expected error, got nil", badID)
		}
	}

	if _, err := fileutil.Stat(parentSentinel); err != nil {
		t.Fatalf("sentinel directory must not be removed: %v", err)
	}
}

func TestOrchestrateReuseRejectsGitFlagInjectionRefs(t *testing.T) {
	root := t.TempDir()

	for _, badRef := range []string{"", " ", "--all", "-q", "HEAD --stat", "HEAD\n--all"} {
		if gitRevExists(context.Background(), root, badRef) {
			t.Fatalf("gitRevExists(%q) expected false", badRef)
		}
		if gitRefExists(context.Background(), root, badRef) {
			t.Fatalf("gitRefExists(%q) expected false", badRef)
		}
	}

	if err := resetOrchestrationWorktree(nilContext, root, "--merge"); err == nil {
		t.Fatalf("resetOrchestrationWorktree(--merge) expected error, got nil")
	}
}
