package agentonboard

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestClaudeHookCommand_ResolvesBinaryFromGitWorktreeCommonDir_1509(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	mainRepo := filepath.Join(tmp, "main-repo")
	wtDir := filepath.Join(tmp, "wt-task-1")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(mainRepo, "bin"), paths.DirPerm755))

	// Initialize main git repo with an initial commit so `git worktree add` works.
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := testkit.ManagedCommand(t, context.Background(), "git", args...)
		cmd.Dir = mainRepo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}
	require.NoError(t, fileutil.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hello\n"), paths.FilePerm644))
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-q", "-m", "init"},
		{"worktree", "add", "-q", "-b", "task/wt1", wtDir},
	} {
		cmd := testkit.ManagedCommand(t, context.Background(), "git", args...)
		cmd.Dir = mainRepo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}

	// Place executable stub binary ONLY in mainRepo/bin/<exe> (absent in wtDir/bin/).
	exe := brand.ExecutableName()
	stubPath := filepath.Join(mainRepo, "bin", exe)
	stubScript := "#!/bin/sh\necho \"HOOK_OK:$*\"\n"
	require.NoError(t, fileutil.WriteFile(stubPath, []byte(stubScript), 0o755))

	hookCmd := claudeHookCommand(mainRepo, "pre-edit", true)
	assert.Contains(t, hookCmd, "rev-parse --git-common-dir")

	// Execute generated hook command with CLAUDE_PROJECT_DIR pointing to the worktree (which has NO bin/<exe>).
	sh := testkit.ManagedCommand(t, context.Background(), "sh", "-c", hookCmd)
	sh.Dir = wtDir
	sh.Env = append(sh.Environ(), "CLAUDE_PROJECT_DIR="+wtDir)
	out, err := sh.CombinedOutput()
	require.NoError(t, err, "worktree hook should resolve main checkout binary via git-common-dir, got: %s", string(out))
	assert.True(t, strings.Contains(string(out), "HOOK_OK:agent hook pre-edit --vendor claude_code"),
		"unexpected hook output: %s", string(out))
}
