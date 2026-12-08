package paths

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestResolveProjectRoot_EnvWorktreeAndFallback(t *testing.T) {
	base := t.TempDir()
	mainRepo := filepath.Join(base, "main-repo")
	if err := fileutil.MkdirAll(filepath.Join(mainRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatalf("mkdir main repo: %v", err)
	}

	// Agent worktree path under .zqk/worktrees/<id> without settings or gitdir -> returns "".
	wtNoSettings := filepath.Join(mainRepo, ProjectDataDir, "worktrees", "task-no-settings")
	if err := fileutil.MkdirAll(wtNoSettings, DirPerm755); err != nil {
		t.Fatalf("mkdir wtNoSettings: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), wtNoSettings)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	if got := ResolveProjectRoot(base); got != "" {
		t.Fatalf("ResolveProjectRoot(ZQK_PROJECT_ROOT=orphan worktree) = %q, want empty", got)
	}

	// Same path via ZQK_TEST_ROOT.
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), wtNoSettings)
	if got := ResolveProjectRoot(base); got != "" {
		t.Fatalf("ResolveProjectRoot(ZQK_TEST_ROOT=orphan worktree) = %q, want empty", got)
	}

	// Normal non-worktree directory via ZQK_TEST_ROOT.
	t.Setenv(zqkenv.TestRoot().Name(), mainRepo)
	if got := ResolveProjectRoot(base); got != mainRepo {
		t.Fatalf("ResolveProjectRoot(ZQK_TEST_ROOT=mainRepo) = %q, want %q", got, mainRepo)
	}

	// Agent worktree with config/zqk.yaml pointing to mainRepo.
	wtWithSettings := filepath.Join(base, "zqk-worktrees", "repo-key", "task-with-settings")
	cfgPath := filepath.Join(wtWithSettings, ConfigDir, ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), DirPerm755); err != nil {
		t.Fatalf("mkdir wtWithSettings: %v", err)
	}
	cfgYAML := "paths:\n  project_root: \"" + filepath.ToSlash(mainRepo) + "\"\n"
	if err := fileutil.WriteFile(cfgPath, []byte(cfgYAML), FilePerm600); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}
	if IsAgentWorktreePath(wtWithSettings) {
		t.Setenv(zqkenv.ProjectRoot().Name(), wtWithSettings)
		t.Setenv(zqkenv.TestRoot().Name(), "")
		if got := ResolveProjectRoot(base); filepath.Clean(got) != filepath.Clean(mainRepo) {
			t.Fatalf("ResolveProjectRoot(ZQK_PROJECT_ROOT=wtWithSettings) = %q, want %q", got, mainRepo)
		}
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		t.Setenv(zqkenv.TestRoot().Name(), wtWithSettings)
		if got := ResolveProjectRoot(base); filepath.Clean(got) != filepath.Clean(mainRepo) {
			t.Fatalf("ResolveProjectRoot(ZQK_TEST_ROOT=wtWithSettings) = %q, want %q", got, mainRepo)
		}
	}

	// Fallback with empty env vars and isolated directory containing no .zqk.
	emptyDir := filepath.Join(base, "isolated-empty")
	if err := fileutil.MkdirAll(emptyDir, DirPerm755); err != nil {
		t.Fatalf("mkdir emptyDir: %v", err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	if got := ResolveProjectRoot(emptyDir); got != "" {
		t.Fatalf("ResolveProjectRoot(emptyDir) = %q, want empty", got)
	}
}

func TestResolveGitWorktreeFile_EdgeAndStructuralFallback(t *testing.T) {
	base := t.TempDir()

	// Missing .git file.
	if got := resolveGitWorktreeFile(base, filepath.Join(base, "missing-git")); got != "" {
		t.Fatalf("missing .git file = %q, want empty", got)
	}

	// Invalid .git file without gitdir: prefix.
	badGit := filepath.Join(base, "bad.git")
	if err := fileutil.WriteFile(badGit, []byte("not-a-gitdir-pointer\n"), FilePerm600); err != nil {
		t.Fatalf("write bad.git: %v", err)
	}
	if got := resolveGitWorktreeFile(base, badGit); got != "" {
		t.Fatalf("invalid .git file = %q, want empty", got)
	}

	// Structural fallback: relative gitdir pointing to ../main/.git/worktrees/wt1 without commondir.
	mainRepo := filepath.Join(base, "main")
	if err := fileutil.MkdirAll(filepath.Join(mainRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatalf("mkdir main .zqk: %v", err)
	}
	wtMeta := filepath.Join(mainRepo, GitWorktreeMetadataEntry, "worktrees", "wt1")
	if err := fileutil.MkdirAll(wtMeta, DirPerm755); err != nil {
		t.Fatalf("mkdir wtMeta: %v", err)
	}
	wtDir := filepath.Join(base, "wt1")
	if err := fileutil.MkdirAll(wtDir, DirPerm755); err != nil {
		t.Fatalf("mkdir wtDir: %v", err)
	}
	gitFile := filepath.Join(wtDir, GitWorktreeMetadataEntry)
	if err := fileutil.WriteFile(gitFile, []byte("gitdir: ../main/.git/worktrees/wt1\n"), FilePerm600); err != nil {
		t.Fatalf("write wt .git: %v", err)
	}

	if got := resolveGitWorktreeFile(wtDir, gitFile); filepath.Clean(got) != filepath.Clean(mainRepo) {
		t.Fatalf("resolveGitWorktreeFile structural fallback = %q, want %q", got, mainRepo)
	}
	if got := FindNearestProjectRoot(wtDir); filepath.Clean(got) != filepath.Clean(mainRepo) {
		t.Fatalf("FindNearestProjectRoot(wtDir) = %q, want %q", got, mainRepo)
	}
}

func TestResolveProductCLI_EnvOverridesAndMCPServeCommandLine(t *testing.T) {
	base := t.TempDir()
	binFile := filepath.Join(base, "zqk-custom")
	stableFile := filepath.Join(base, "zqk-stable")
	if err := fileutil.WriteFile(binFile, []byte("#!/bin/sh\n"), FilePerm600); err != nil {
		t.Fatalf("write binFile: %v", err)
	}
	if err := fileutil.WriteFile(stableFile, []byte("#!/bin/sh\n"), FilePerm600); err != nil {
		t.Fatalf("write stableFile: %v", err)
	}

	t.Setenv(zqkenv.Bin().Name(), binFile)
	t.Setenv(zqkenv.StableBinaryPath().Name(), stableFile)
	if got := resolveProductCLI(base); got != binFile {
		t.Fatalf("resolveProductCLI with ZQK_BIN = %q, want %q", got, binFile)
	}

	t.Setenv(zqkenv.Bin().Name(), "")
	if got := resolveProductCLI(base); got != stableFile {
		t.Fatalf("resolveProductCLI with ZQK_STABLE_BINARY_PATH = %q, want %q", got, stableFile)
	}

	// Configured relative cli.binary_path inside config/zqk.yaml.
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	relBin := filepath.Join("bin", "zqk-brand")
	absRelBin := filepath.Join(base, relBin)
	if err := fileutil.MkdirAll(filepath.Dir(absRelBin), DirPerm755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := fileutil.WriteFile(absRelBin, []byte("#!/bin/sh\n"), FilePerm600); err != nil {
		t.Fatalf("write relBin: %v", err)
	}
	cfgPath := filepath.Join(base, ConfigDir, ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("cli:\n  binary_path: \""+filepath.ToSlash(relBin)+"\"\n"), FilePerm600); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}
	if got := resolveProductCLI(base); filepath.Clean(got) != filepath.Clean(absRelBin) {
		t.Fatalf("resolveProductCLI with configured relative binary_path = %q, want %q", got, absRelBin)
	}

	if got := MCPServeCommandLine("/usr/local/bin/zqk", base); got != "/usr/local/bin/zqk" {
		t.Fatalf("MCPServeCommandLine(single token) = %q, want /usr/local/bin/zqk", got)
	}
	if got := MCPServeCommandLine("/usr/local/bin/zqk mcp serve --debug", base); got != "/usr/local/bin/zqk mcp serve --debug" {
		t.Fatalf("MCPServeCommandLine(with args) = %q, want full command line", got)
	}
}

func TestResolvePath_SchemesAndFallback(t *testing.T) {
	root := t.TempDir()

	if got := ResolvePath(root, ""); got != "" {
		t.Fatalf("ResolvePath empty ref = %q, want empty", got)
	}
	if got := ResolvePath("", "relative/path"); got != "relative/path" {
		t.Fatalf("ResolvePath empty root = %q, want relative/path", got)
	}
	if got := ResolvePath(root, PathSchemeWeb+"https://zqk.dev"); got != "https://zqk.dev" {
		t.Fatalf("ResolvePath web scheme = %q, want https://zqk.dev", got)
	}
	if got := ResolvePath(root, PathSchemeAbs+"/tmp/example"); got != "/tmp/example" {
		t.Fatalf("ResolvePath abs scheme = %q, want /tmp/example", got)
	}
	wantSub := filepath.Join(root, "uncached/sub")
	if got := ResolvePath(root, PathSchemePrefix+"uncached/sub"); got != wantSub {
		t.Fatalf("ResolvePath prefix fallback = %q, want %q", got, wantSub)
	}
	// Parent-traversal triggers safepath.JoinUnderRoot error fallback in resolvePrefix.
	wantEscape := filepath.Join(root, "../escape")
	if got := ResolvePath(root, "../escape"); got != wantEscape {
		t.Fatalf("ResolvePath escape fallback = %q, want %q", got, wantEscape)
	}
}

func TestFirstProjectYAMLConfigAndWorktreeLocalConfigRelYml(t *testing.T) {
	root := t.TempDir()
	if got := FirstProjectYAMLConfig(root); got != "" {
		t.Fatalf("FirstProjectYAMLConfig(missing) = %q, want empty", got)
	}
	cfgPath := filepath.Join(root, ConfigDir, ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("version: 1\n"), FilePerm600); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}
	if got := FirstProjectYAMLConfig(root); got != cfgPath {
		t.Fatalf("FirstProjectYAMLConfig(present) = %q, want %q", got, cfgPath)
	}

	// Empty projectRoot walks from cwd.
	_ = FirstProjectYAMLConfig("")

	ymlRel := WorktreeLocalConfigRelYml()
	if !strings.HasSuffix(ymlRel, ".yml") {
		t.Fatalf("WorktreeLocalConfigRelYml() = %q, want .yml suffix", ymlRel)
	}
}
