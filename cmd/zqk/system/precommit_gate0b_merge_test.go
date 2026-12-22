package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func runGitStrict(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s failed in %s:\n%s", strings.Join(args, " "), dir, string(out))
	return string(out)
}

func cleanHookEnv() []string {
	blockedPrefixes := []string{
		"ZQK_ALLOW_STALE_BASE=",
		"ZQK_ALLOW_MAIN_COMMIT=",
		"ZQK_AGENT_ID=",
		"ZQK_HOST_SESSION_ID=",
		"ZQK_PARENT_SESSION_ID=",
		"ZQK_PROJECT_ROOT=",
	}
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		skip := false
		for _, prefix := range blockedPrefixes {
			if strings.HasPrefix(kv, prefix) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	return env
}

func runGate0bHookClean(t *testing.T, dir, hookPath string) (string, error) {
	t.Helper()
	cmd := execwrap.Command("/bin/sh", hookPath)
	cmd.Dir = dir
	cmd.Env = cleanHookEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func writeAndCommitFile(t *testing.T, repoDir, relPath, content, message string) {
	t.Helper()
	fullPath := filepath.Join(repoDir, relPath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(fullPath)))
	require.NoError(t, fileutil.WriteStandardFile(fullPath, []byte(content)))
	runGitStrict(t, repoDir, "add", relPath)
	runGitStrict(t, repoDir, "commit", "-m", message)
}

// setupStaleBranchRepo constructs a hermetic bare origin + cloned repo where:
// - origin/main is 1 commit ahead of feature/stale
// - feature/unrelated is also branched from the older base (does not contain origin/main)
// - .zqk and a stub bin/zqk exist so Gate 0b executes identically to production repos
func setupStaleBranchRepo(t *testing.T, hookBytes []byte) (repoDir string, hookPath string) {
	t.Helper()
	baseDir := t.TempDir()
	originDir := filepath.Join(baseDir, "origin.git")
	repoDir = filepath.Join(baseDir, "repo")
	require.NoError(t, fileutil.EnsureDir(originDir))
	require.NoError(t, fileutil.EnsureDir(repoDir))

	runGitStrict(t, originDir, "init", "--bare")
	runGitStrict(t, repoDir, "init")
	runGitStrict(t, repoDir, "config", "user.name", "ZQK Test")
	runGitStrict(t, repoDir, "config", "user.email", "zqk-test@example.invalid")
	runGitStrict(t, repoDir, "checkout", "-b", "main")
	runGitStrict(t, repoDir, "remote", "add", "origin", originDir)

	writeAndCommitFile(t, repoDir, "base.txt", "base\n", "base commit")
	runGitStrict(t, repoDir, "push", "-u", "origin", "main")

	runGitStrict(t, repoDir, "checkout", "-b", "feature/unrelated")
	writeAndCommitFile(t, repoDir, "unrelated.txt", "unrelated\n", "unrelated commit")

	runGitStrict(t, repoDir, "checkout", "main")
	runGitStrict(t, repoDir, "checkout", "-b", "feature/stale")
	writeAndCommitFile(t, repoDir, "feature.txt", "feature\n", "feature commit")

	runGitStrict(t, repoDir, "checkout", "main")
	writeAndCommitFile(t, repoDir, "upstream.txt", "upstream\n", "upstream commit")
	runGitStrict(t, repoDir, "push", "origin", "main")

	runGitStrict(t, repoDir, "checkout", "feature/stale")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(repoDir, paths.ProjectDataDir)))
	binDir := filepath.Join(repoDir, "bin")
	require.NoError(t, fileutil.EnsureDir(binDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(binDir, "zqk"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))

	hookPath = filepath.Join(repoDir, ".git", "hooks", preCommitHookName)
	require.NoError(t, fileutil.WriteFile(hookPath, hookBytes, paths.DirPerm755))
	return repoDir, hookPath
}

func runGate0bMergeCases(t *testing.T, hookBytes []byte) {
	t.Run("positive_merge_incorporating_origin_main_passes_gate0b", func(t *testing.T) {
		t.Parallel()
		repoDir, hookPath := setupStaleBranchRepo(t, hookBytes)
		runGitStrict(t, repoDir, "merge", "--no-commit", "--no-ff", "origin/main")

		out, err := runGate0bHookClean(t, repoDir, hookPath)
		require.NoError(t, err, "Gate 0b must allow merge incorporating origin/main; output:\n%s", out)
		assert.Contains(t, out, "Allowing merge commit")
		assert.NotContains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
	})

	t.Run("positive_linked_worktree_merge_incorporating_origin_main_passes_gate0b", func(t *testing.T) {
		t.Parallel()
		repoDir, hookPath := setupStaleBranchRepo(t, hookBytes)
		wtDir := filepath.Join(t.TempDir(), "wt-stale")
		runGitStrict(t, repoDir, "worktree", "add", "-b", "feature/wt-stale", wtDir, "feature/stale")

		require.NoError(t, fileutil.EnsureDir(filepath.Join(wtDir, paths.ProjectDataDir)))
		wtBinDir := filepath.Join(wtDir, "bin")
		require.NoError(t, fileutil.EnsureDir(wtBinDir))
		require.NoError(t, fileutil.WriteFile(filepath.Join(wtBinDir, "zqk"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))

		runGitStrict(t, wtDir, "merge", "--no-commit", "--no-ff", "origin/main")
		out, err := runGate0bHookClean(t, wtDir, hookPath)
		require.NoError(t, err, "Gate 0b must resolve worktree MERGE_HEAD via git-path; output:\n%s", out)
		assert.Contains(t, out, "Allowing merge commit")
	})

	t.Run("negative_normal_commit_behind_origin_main_fails_closed", func(t *testing.T) {
		t.Parallel()
		repoDir, hookPath := setupStaleBranchRepo(t, hookBytes)
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repoDir, "extra.txt"), []byte("change\n")))
		runGitStrict(t, repoDir, "add", "extra.txt")

		out, err := runGate0bHookClean(t, repoDir, hookPath)
		require.Error(t, err, "Gate 0b must fail closed on stale normal commit")
		assert.Contains(t, out, "POL-WORKFLOW-003")
		assert.Contains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
	})

	t.Run("negative_merge_not_incorporating_origin_main_still_fails_closed", func(t *testing.T) {
		t.Parallel()
		repoDir, hookPath := setupStaleBranchRepo(t, hookBytes)
		runGitStrict(t, repoDir, "merge", "--no-commit", "--no-ff", "feature/unrelated")

		out, err := runGate0bHookClean(t, repoDir, hookPath)
		require.Error(t, err, "Gate 0b must fail closed when MERGE_HEAD does not incorporate origin/main")
		assert.Contains(t, out, "POL-WORKFLOW-003")
		assert.Contains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
	})
}

func TestPreCommitHooks_Gate0bMergeAware(t *testing.T) {
	t.Parallel()

	repoRoot := testRepoRootFromCaller(t)
	toolsHook, err := fileutil.ReadFile(filepath.Join(repoRoot, "tools", "git-hooks", "pre-commit"))
	require.NoError(t, err)
	scriptsHook, err := fileutil.ReadFile(filepath.Join(repoRoot, "scripts", "git-hooks", "pre-commit"))
	require.NoError(t, err)

	assert.Equal(t, string(toolsHook), string(scriptsHook), "tools/git-hooks/pre-commit and scripts/git-hooks/pre-commit must remain identical")
	assert.Equal(t, strings.TrimSpace(defaultPreCommitHookScript), strings.TrimSpace(string(toolsHook)), "defaultPreCommitHookScript and tools/git-hooks/pre-commit must remain in sync")

	variants := []struct {
		name  string
		bytes []byte
	}{
		{name: "builtin_defaultPreCommitHookScript", bytes: []byte(defaultPreCommitHookScript)},
		{name: "tools_git_hooks_pre_commit", bytes: toolsHook},
		{name: "scripts_git_hooks_pre_commit", bytes: scriptsHook},
	}

	for _, hv := range variants {
		hv := hv
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			runGate0bMergeCases(t, hv.bytes)
		})
	}
}

func TestPreCommitGate0bTest_ASTAuditorClean(t *testing.T) {
	t.Parallel()

	repoRoot := testRepoRootFromCaller(t)
	target := filepath.Join(repoRoot, "cmd", "zqk", "system", "precommit_gate0b_merge_test.go")

	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile(target)
	require.NoError(t, err)
	for _, v := range violations {
		sev := strings.ToLower(v.Severity)
		if sev == "high" || sev == "medium" || sev == "error" {
			t.Errorf("ASTAuditor violation at %s:%d [%s/%s]: %s", target, v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}
}
