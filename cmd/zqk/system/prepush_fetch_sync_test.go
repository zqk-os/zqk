package system

import (
	"os/exec"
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

const prePushFetchCommand = `GIT_TERMINAL_PROMPT=0 git fetch --quiet --no-tags origin "+refs/heads/$DEFAULT_BRANCH:refs/remotes/origin/$DEFAULT_BRANCH"`

type hookVariant struct {
	name  string
	bytes []byte
}

func prePushHookVariants(t *testing.T) []hookVariant {
	t.Helper()
	toolsHook, err := fileutil.ReadFile(filepath.Join(testRepoRootFromCaller(t), "tools", "git-hooks", "pre-push"))
	require.NoError(t, err)
	return []hookVariant{
		{name: "builtin_defaultPrePushHookScript", bytes: []byte(defaultPrePushHookScript)},
		{name: "tools_git_hooks_pre_push", bytes: toolsHook},
	}
}

func TestPrePushHooks_FetchOriginMainBeforeBehindCheck(t *testing.T) {
	t.Parallel()
	for _, hv := range prePushHookVariants(t) {
		script := string(hv.bytes)
		fetchIdx := strings.Index(script, prePushFetchCommand)
		behindIdx := strings.Index(script, `BEHIND_COUNT="$(git rev-list --count "$oid..origin/$DEFAULT_BRANCH"`)
		require.GreaterOrEqual(t, fetchIdx, 0, "%s must fetch origin default branch before the upstream-sync check", hv.name)
		require.GreaterOrEqual(t, behindIdx, 0, "%s must compute BEHIND_COUNT", hv.name)
		assert.Less(t, fetchIdx, behindIdx, "%s must fetch before computing BEHIND_COUNT", hv.name)
		assert.Contains(t, script, "upstream sync check is using the last-fetched origin/$DEFAULT_BRANCH", hv.name)
		assert.Contains(t, script, `if [ "${ZQK_ALLOW_STALE_BASE}" != "1" ]; then`, hv.name)
		assert.Contains(t, script, "git fetch origin && git merge --no-edit origin/$DEFAULT_BRANCH", hv.name)
	}
}

func TestGitHookRemediation_NeverSuggestsRebase(t *testing.T) {
	t.Parallel()
	repoRoot := testRepoRootFromCaller(t)
	scripts := map[string]string{
		"defaultPreCommitHookScript":        defaultPreCommitHookScript,
		"defaultPrePushHookScript":          defaultPrePushHookScript,
		"defaultPrepareCommitMsgHookScript": defaultPrepareCommitMsgHookScript,
		"defaultPostCommitHookScript":       defaultPostCommitHookScript,
	}
	for _, rel := range []string{"tools/git-hooks/pre-commit", "tools/git-hooks/pre-push", "scripts/git-hooks/pre-commit"} {
		data, err := fileutil.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		require.NoError(t, err)
		scripts[rel] = string(data)
	}
	for name, script := range scripts {
		assert.NotContains(t, script, "git rebase", "%s must not advise git rebase (POL-WORKFLOW-003 / #3855)", name)
		assert.NotContains(t, script, "git checkout main", "%s must not advise switching to main (#3855)", name)
		assert.NotContains(t, script, "git checkout master", "%s must not advise switching to master (#3855)", name)
		assert.NotContains(t, script, "git checkout $DEFAULT_BRANCH", "%s must not advise switching to default branch (#3855)", name)
	}
	for _, script := range []string{defaultPreCommitHookScript, defaultPrePushHookScript} {
		assert.Contains(t, script, "merge or rebase, per project policy")
		assert.Contains(t, script, "git fetch origin && git merge --no-edit origin/$DEFAULT_BRANCH")
	}
}

func runPrePushGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(runGitStrict(t, dir, args...))
}

// setupBehindRemoteClone builds a bare origin and a clone on feature/topic whose
// local origin/main is stale: main advanced on the remote through a second clone.
func setupBehindRemoteClone(t *testing.T) (cloneDir, originDir string) {
	t.Helper()
	return setupBehindRemoteCloneWithDefaultBranch(t, "main")
}

func configurePrePushIdentity(t *testing.T, dir string) {
	t.Helper()
	runGitStrict(t, dir, "config", "user.name", "ZQK Test")
	runGitStrict(t, dir, "config", "user.email", "zqk-test@example.invalid")
}

func runPrePushHook(t *testing.T, dir string, hookBytes []byte, url string, extraEnv ...string) (string, error) {
	t.Helper()
	hookPath := filepath.Join(t.TempDir(), "pre-push")
	require.NoError(t, fileutil.WriteFile(hookPath, hookBytes, paths.DirPerm755))
	head := runPrePushGit(t, dir, "rev-parse", "HEAD")
	cmd := execwrap.Command("/bin/sh", hookPath, "origin", url)
	cmd.Dir = dir
	cmd.Env = append(cleanHookEnv(), extraEnv...)
	cmd.Stdin = strings.NewReader("refs/heads/feature/topic " + head + " refs/heads/feature/topic " + strings.Repeat("0", 40) + "\n")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestPrePushHook_FetchesStaleOriginMainAndRefuses(t *testing.T) {
	t.Parallel()
	for _, hv := range prePushHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			cloneDir, originDir := setupBehindRemoteClone(t)
			remoteMain := runPrePushGit(t, originDir, "rev-parse", "refs/heads/main")

			out, err := runPrePushHook(t, cloneDir, hv.bytes, originDir)
			require.Error(t, err, "pre-push must refuse a branch behind the fetched origin/main; output:\n%s", out)
			assert.Contains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
			assert.Contains(t, out, "behind 'origin/main' by 1 commit(s)")
			assert.Contains(t, out, "git merge --no-edit origin/main")
			assert.NotContains(t, out, "last-fetched origin/main")
			assert.Equal(t, remoteMain, runPrePushGit(t, cloneDir, "rev-parse", "refs/remotes/origin/main"))
		})
	}
}

func TestPrePushHook_StaleBaseEscapeHatchStillAllowsPush(t *testing.T) {
	t.Parallel()
	for _, hv := range prePushHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			cloneDir, originDir := setupBehindRemoteClone(t)
			out, err := runPrePushHook(t, cloneDir, hv.bytes, originDir, "ZQK_ALLOW_STALE_BASE=1")
			require.NoError(t, err, "ZQK_ALLOW_STALE_BASE=1 must bypass the sync gate; output:\n%s", out)
			assert.NotContains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
		})
	}
}

func TestPrePushHook_FetchFailureWarnsAndUsesLocalRef(t *testing.T) {
	t.Parallel()
	for _, hv := range prePushHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			cloneDir, _ := setupBehindRemoteClone(t)
			unreachable := filepath.Join(t.TempDir(), "missing.git")
			runGitStrict(t, cloneDir, "remote", "set-url", "origin", unreachable)

			out, err := runPrePushHook(t, cloneDir, hv.bytes, unreachable)
			require.NoError(t, err, "a failed fetch must not block the push; output:\n%s", out)
			assert.Contains(t, out, "could not fetch origin main; upstream sync check is using the last-fetched origin/main")
			assert.NotContains(t, out, "FAIL-CLOSED UPSTREAM SYNC VIOLATION")
		})
	}
}

func setupBehindRemoteCloneWithDefaultBranch(t *testing.T, defaultBranch string) (cloneDir, originDir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not available: %v", err)
	}
	baseDir := t.TempDir()
	originDir = filepath.Join(baseDir, "origin.git")
	seedDir := filepath.Join(baseDir, "seed")
	cloneDir = filepath.Join(baseDir, "clone")
	require.NoError(t, fileutil.EnsureDir(originDir))
	runGitStrict(t, originDir, "init", "--bare", "--initial-branch="+defaultBranch)
	runGitStrict(t, baseDir, "clone", "--quiet", originDir, seedDir)
	configurePrePushIdentity(t, seedDir)
	writeAndCommitFile(t, seedDir, "base.txt", "base\n", "base commit")
	runGitStrict(t, seedDir, "push", "--quiet", "origin", "HEAD:refs/heads/"+defaultBranch)

	runGitStrict(t, baseDir, "clone", "--quiet", originDir, cloneDir)
	configurePrePushIdentity(t, cloneDir)
	runGitStrict(t, cloneDir, "checkout", "--quiet", "-b", "feature/topic")
	writeAndCommitFile(t, cloneDir, "feature.txt", "feature\n", "feature commit")

	writeAndCommitFile(t, seedDir, "upstream.txt", "upstream\n", "upstream commit")
	runGitStrict(t, seedDir, "push", "--quiet", "origin", "HEAD:refs/heads/"+defaultBranch)
	require.Equal(t, "0", runPrePushGit(t, cloneDir, "rev-list", "--count", "HEAD..origin/"+defaultBranch),
		"clone must not have fetched the upstream commit yet")
	return cloneDir, originDir
}

func assertNeutralCustomDefaultBranchRemediation(t *testing.T, out, defaultBranch string) {
	t.Helper()
	assert.Contains(t, out, "behind 'origin/"+defaultBranch+"' by 1 commit(s)")
	assert.Contains(t, out, "merge or rebase, per project policy")
	assert.Contains(t, out, "git fetch origin && git merge --no-edit origin/"+defaultBranch)
	assert.NotContains(t, out, "git rebase")
	assert.NotContains(t, out, "git checkout "+defaultBranch)
	assert.NotContains(t, out, "git checkout main")
}

func TestPrePushHook_CustomDefaultBranchNeutralRemediation(t *testing.T) {
	t.Parallel()
	for _, hv := range prePushHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			cloneDir, originDir := setupBehindRemoteCloneWithDefaultBranch(t, "trunk")
			runGitStrict(t, cloneDir, "remote", "set-head", "origin", "trunk")

			out, err := runPrePushHook(t, cloneDir, hv.bytes, originDir)
			require.Error(t, err, "pre-push must refuse a branch behind origin/trunk; output:\n%s", out)
			assertNeutralCustomDefaultBranchRemediation(t, out, "trunk")
		})
	}
}

func TestPreCommitHook_CustomDefaultBranchNeutralRemediation(t *testing.T) {
	t.Parallel()
	repoRoot := testRepoRootFromCaller(t)
	toolsHook, err := fileutil.ReadFile(filepath.Join(repoRoot, "tools", "git-hooks", "pre-commit"))
	require.NoError(t, err)
	variants := []hookVariant{
		{name: "builtin_defaultPreCommitHookScript", bytes: []byte(defaultPreCommitHookScript)},
		{name: "tools_git_hooks_pre_commit", bytes: toolsHook},
	}
	for _, hv := range variants {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			cloneDir, _ := setupBehindRemoteCloneWithDefaultBranch(t, "trunk")
			runGitStrict(t, cloneDir, "remote", "set-head", "origin", "trunk")
			runGitStrict(t, cloneDir, "fetch", "--quiet", "origin", "trunk")

			require.NoError(t, fileutil.EnsureDir(filepath.Join(cloneDir, paths.ProjectDataDir)))
			binDir := filepath.Join(cloneDir, "bin")
			require.NoError(t, fileutil.EnsureDir(binDir))
			require.NoError(t, fileutil.WriteFile(filepath.Join(binDir, "zqk"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))

			hookPath := filepath.Join(t.TempDir(), "pre-commit")
			require.NoError(t, fileutil.WriteFile(hookPath, hv.bytes, paths.DirPerm755))
			require.NoError(t, fileutil.WriteStandardFile(filepath.Join(cloneDir, "extra.txt"), []byte("change\n")))
			runGitStrict(t, cloneDir, "add", "extra.txt")

			out, hookErr := runGate0bHookClean(t, cloneDir, hookPath)
			require.Error(t, hookErr, "pre-commit must refuse a branch behind origin/trunk; output:\n%s", out)
			assertNeutralCustomDefaultBranchRemediation(t, out, "trunk")
		})
	}
}

func TestPrePushFetchSyncTest_ASTAuditorClean(t *testing.T) {
	t.Parallel()
	target := filepath.Join(testRepoRootFromCaller(t), "cmd", "zqk", "system", "prepush_fetch_sync_test.go")
	violations, err := qa.NewASTAuditor().AuditFile(target)
	require.NoError(t, err)
	for _, v := range violations {
		sev := strings.ToLower(v.Severity)
		if sev == "high" || sev == "medium" || sev == "error" {
			t.Errorf("ASTAuditor violation at %s:%d [%s/%s]: %s", target, v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}
}
