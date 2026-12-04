package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAgentWorktreeDir_defaultOutsideProject(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()
	got := AgentWorktreeDir(proj, "ATK-1")
	rel, err := filepath.Rel(proj, got)
	if err == nil && !strings.HasPrefix(rel, "..") && rel != ".." {
		t.Fatalf("worktree must not live under project root: project=%s wt=%s rel=%s", proj, got, rel)
	}
	if !strings.Contains(got, "ATK-1") {
		t.Fatalf("path should include task id: %s", got)
	}
}

func TestAgentWorktreeDir_envOverride(t *testing.T) {
	base := t.TempDir()
	t.Setenv(zqkenv.AgentWorktreeRoot().Name(), base)
	proj := filepath.Join(base, "proj")
	got := AgentWorktreeDir(proj, "ATK-9")
	want := filepath.Join(base, "ATK-9")
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestAgentWorktreeDir_emptyTask(t *testing.T) {
	t.Parallel()
	got := AgentWorktreeDir(t.TempDir(), "  ")
	if !strings.Contains(got, "unnamed") {
		t.Fatalf("empty task id should use unnamed: %s", got)
	}
}

func TestAgentWorktreeDir_notNestedInProjectEvenIfEnvInside(t *testing.T) {
	proj := t.TempDir()
	inside := filepath.Join(proj, ".zqk", "worktrees")
	t.Setenv(zqkenv.AgentWorktreeRoot().Name(), inside)
	got := AgentWorktreeDir(proj, "ATK-in")
	rel, err := filepath.Rel(proj, got)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatalf("refused in-project override: still under project: %s", got)
	}
}

func TestAgentWorktreeMainRepo_seatedKernelNotParentHops(t *testing.T) {
	t.Parallel()
	studio := t.TempDir()
	wt := filepath.Join(t.TempDir(), agentWorktreeTempBucket, "repo-key", "ATK-1")
	if err := BootstrapWorktreeConfig(wt, studio); err != nil {
		t.Fatal(err)
	}
	got, err := AgentWorktreeMainRepo(wt)
	if err != nil {
		t.Fatal(err)
	}
	if got != studio {
		t.Fatalf("got %q want seated kernel %q", got, studio)
	}
	hop := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
	if got == hop {
		t.Fatalf("must not resolve studio by three Dir hops (%s)", hop)
	}
}

func TestAgentWorktreeMainRepo_refusesUnbondedIsolatedTree(t *testing.T) {
	t.Parallel()
	wt := filepath.Join(t.TempDir(), agentWorktreeTempBucket, "repo-key", "ATK-unbonded")
	if err := fileutil.MkdirAll(wt, DirPerm755); err != nil {
		t.Fatal(err)
	}
	got, err := AgentWorktreeMainRepo(wt)
	if err == nil {
		t.Fatalf("unbonded isolated worktree must not guess a parent; got %q", got)
	}
}

func TestAgentWorktreeMainRepo_gitCommonDir(t *testing.T) {
	t.Parallel()
	studio := t.TempDir()
	initGitRepo(t, studio)
	wt := filepath.Join(t.TempDir(), agentWorktreeTempBucket, "repo-key", "ATK-git")
	cmd := execwrap.Command("git", "worktree", "add", "--detach", wt)
	cmd.Dir = studio
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, out)
	}
	got, err := AgentWorktreeMainRepo(wt)
	if err != nil {
		t.Fatal(err)
	}
	studioAbs, err := filepath.EvalSymlinks(studio)
	if err != nil {
		studioAbs, _ = filepath.Abs(studio)
	}
	gotAbs, err := filepath.EvalSymlinks(got)
	if err != nil {
		gotAbs, _ = filepath.Abs(got)
	}
	if gotAbs != studioAbs {
		t.Fatalf("git common-dir = %q want %q", gotAbs, studioAbs)
	}
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := execwrap.Command("git", "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	for _, args := range [][]string{
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@test.local"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		cmd = execwrap.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
}

func TestBootstrapWorktreeConfig_AssumeUnchanged(t *testing.T) {
	t.Parallel()
	repoDir := t.TempDir()
	seatedRoot := t.TempDir()

	cmd := execwrap.Command("git", "init")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (out: %s)", err, string(out))
	}

	cmd = execwrap.Command("git", "config", "user.name", "Test")
	cmd.Dir = repoDir
	_ = cmd.Run()
	cmd = execwrap.Command("git", "config", "user.email", "test@test.local")
	cmd.Dir = repoDir
	_ = cmd.Run()

	cfgDir := filepath.Join(repoDir, ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, DirPerm755); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(cfgDir, ZqkLocalConfigFileName)
	if err := fileutil.WriteFile(cfgFile, []byte("initial: true\n"), FilePerm600); err != nil {
		t.Fatal(err)
	}

	cmd = execwrap.Command("git", "add", "config/zqk-local.yaml")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v (out: %s)", err, string(out))
	}

	cmd = execwrap.Command("git", "commit", "-m", "init")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (out: %s)", err, string(out))
	}

	if err := BootstrapWorktreeConfig(repoDir, seatedRoot); err != nil {
		t.Fatalf("BootstrapWorktreeConfig failed: %v", err)
	}

	data, err := fileutil.ReadFile(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), seatedRoot) {
		t.Fatalf("expected config to contain seatedRoot %q, got: %s", seatedRoot, string(data))
	}

	cmd = execwrap.Command("git", "status", "--porcelain")
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v (out: %s)", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("expected clean porcelain due to assume-unchanged, got: %q", string(out))
	}
}

func TestIsAgentWorktreePath_LinkedGitWorktreeVendorNeutral(t *testing.T) {
	t.Parallel()
	studio := t.TempDir()
	initGitRepo(t, studio)

	// Primary repo root and nested subdir must NOT be flagged as linked worktrees.
	if IsAgentWorktreePath(studio) {
		t.Fatalf("primary repo root %q must not be detected as an agent worktree", studio)
	}
	nestedPrimary := filepath.Join(studio, "pkg", "sub")
	if err := fileutil.MkdirAll(nestedPrimary, DirPerm755); err != nil {
		t.Fatal(err)
	}
	if IsAgentWorktreePath(nestedPrimary) {
		t.Fatalf("subdir inside primary repo %q must not be detected as an agent worktree", nestedPrimary)
	}

	// Linked git worktree in an arbitrary directory name (no zqk-worktrees or ATK- prefix).
	externalWT := filepath.Join(t.TempDir(), "custom-host-worktrees", "seat-alpha")
	cmd := execwrap.Command("git", "worktree", "add", "--detach", externalWT)
	cmd.Dir = studio
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, out)
	}
	if !IsAgentWorktreePath(externalWT) {
		t.Fatalf("linked git worktree %q should be detected as an agent worktree", externalWT)
	}
	nestedWT := filepath.Join(externalWT, "pkg", "nested")
	if err := fileutil.MkdirAll(nestedWT, DirPerm755); err != nil {
		t.Fatal(err)
	}
	if !IsAgentWorktreePath(nestedWT) {
		t.Fatalf("subdir inside linked git worktree %q should be detected as an agent worktree", nestedWT)
	}

	// Linked git worktree nested inside the primary repo checkout (host-managed layout).
	nestedHostWT := filepath.Join(studio, ".host-isolated", "worktrees", "seat-beta")
	cmd = execwrap.Command("git", "worktree", "add", "--detach", nestedHostWT)
	cmd.Dir = studio
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add (nested): %v (%s)", err, out)
	}
	if !IsAgentWorktreePath(nestedHostWT) {
		t.Fatalf("nested linked worktree %q should be detected as an agent worktree", nestedHostWT)
	}
	if IsAgentWorktreePath(studio) {
		t.Fatalf("primary repo root %q must remain false even with nested linked worktree", studio)
	}
}

func TestIsAgentWorktreePath_SubmoduleGitFileReturnsFalse(t *testing.T) {
	t.Parallel()
	submodDir := filepath.Join(t.TempDir(), "vendor-submod")
	if err := fileutil.MkdirAll(submodDir, DirPerm755); err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(submodDir, GitWorktreeMetadataEntry)
	if err := fileutil.WriteFile(gitFile, []byte("gitdir: ../.git/modules/vendor-submod\n"), FilePerm600); err != nil {
		t.Fatal(err)
	}
	if IsAgentWorktreePath(submodDir) {
		t.Fatalf("git submodule directory %q must not be detected as an agent worktree", submodDir)
	}
}
