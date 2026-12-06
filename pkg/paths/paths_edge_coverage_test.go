package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPathsEdgeCoverage_ResolvePathAndPrefix(t *testing.T) {
	root := t.TempDir()

	if got := ResolvePath(root, ""); got != "" {
		t.Fatalf("ResolvePath empty = %q, want empty", got)
	}
	if got := ResolvePath("", "relative/path"); got != "relative/path" {
		t.Fatalf("ResolvePath empty root = %q, want relative/path", got)
	}
	if got := ResolvePath("", PathSchemeWeb+"https://example.com"); got != "https://example.com" {
		t.Fatalf("ResolvePath web = %q", got)
	}
	if got := ResolvePath(root, PathSchemeAbs+"/etc/hosts"); got != "/etc/hosts" {
		t.Fatalf("ResolvePath abs = %q", got)
	}
	if got := ResolvePath(root, PathSchemePrefix+"docs/guide.md"); got != filepath.Join(root, "docs/guide.md") {
		t.Fatalf("ResolvePath prefix fallback = %q", got)
	}
	if got := ResolvePath(root, "docs/plain.md"); got != filepath.Join(root, "docs/plain.md") {
		t.Fatalf("ResolvePath default fallback = %q", got)
	}
	// Traversal outside root exercises fallback join branch in resolvePrefix
	if got := resolvePrefix(root, "../outside.yaml"); got == "" {
		t.Fatal("resolvePrefix outside fallback returned empty")
	}
}

func TestPathsEdgeCoverage_FirstProjectYAMLConfig(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, ZqkConfigFileName)
	if err := fileutil.WriteFile(cfgPath, []byte("project:\n  name: test\n"), FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if got := FirstProjectYAMLConfig(root); got != cfgPath {
		t.Fatalf("FirstProjectYAMLConfig(root) = %q, want %q", got, cfgPath)
	}
	if got := FirstProjectYAMLConfig(t.TempDir()); got != "" {
		t.Fatalf("FirstProjectYAMLConfig(empty dir) = %q, want empty", got)
	}

	t.Chdir(root)
	if got := FirstProjectYAMLConfig(""); got == "" {
		t.Fatal("FirstProjectYAMLConfig(\"\") expected match from cwd")
	}
}

func TestPathsEdgeCoverage_ProductCLIAndMCPServeCommandLine(t *testing.T) {
	root := t.TempDir()
	fakeBin := filepath.Join(root, "custom-zqk")
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile fakeBin: %v", err)
	}

	// 1. ZQK_BIN override
	t.Setenv(zqkenv.Bin().Name(), fakeBin)
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	if got := resolveProductCLI(root); got != fakeBin {
		t.Fatalf("resolveProductCLI with BIN = %q, want %q", got, fakeBin)
	}

	// 2. ZQK_STABLE_BINARY_PATH override
	t.Setenv(zqkenv.Bin().Name(), "")
	t.Setenv(zqkenv.StableBinaryPath().Name(), fakeBin)
	if got := resolveProductCLI(root); got != fakeBin {
		t.Fatalf("resolveProductCLI with STABLE_BINARY_PATH = %q, want %q", got, fakeBin)
	}

	// 3. Project-local bin/<exe>
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	localBinDir := filepath.Join(root, RepoBinDir)
	if err := fileutil.MkdirAll(localBinDir, DirPerm755); err != nil {
		t.Fatalf("MkdirAll bin: %v", err)
	}
	localBin := filepath.Join(localBinDir, BrandExecutableName())
	if err := fileutil.WriteFile(localBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile localBin: %v", err)
	}
	if got := resolveProductCLI(root); got != localBin {
		t.Fatalf("resolveProductCLI local bin = %q, want %q", got, localBin)
	}

	// 4. Empty root fallback
	if got := resolveProductCLI(""); got == "" {
		t.Fatal("resolveProductCLI(\"\") returned empty")
	}

	// 5. MCPServeCommandLine with bare binary vs binary+args vs default
	if got := MCPServeCommandLine("/usr/local/bin/zqk", root); got != "/usr/local/bin/zqk" {
		t.Fatalf("MCPServeCommandLine bare = %q", got)
	}
	if got := MCPServeCommandLine("/usr/local/bin/zqk mcp serve --port 9", root); got != "/usr/local/bin/zqk mcp serve --port 9" {
		t.Fatalf("MCPServeCommandLine with args = %q", got)
	}
	if got := MCPServeCommandLine("", root); !strings.Contains(got, "mcp serve") {
		t.Fatalf("MCPServeCommandLine default = %q, want 'mcp serve'", got)
	}
}

func TestPathsEdgeCoverage_ResolveProjectRootAndWorktreeGitFile(t *testing.T) {
	mainRepo := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(mainRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatalf("MkdirAll .zqk: %v", err)
	}

	// Case 1: ZQK_PROJECT_ROOT set
	t.Setenv(zqkenv.ProjectRoot().Name(), mainRepo)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	if got := ResolveProjectRoot("."); got != mainRepo {
		t.Fatalf("ResolveProjectRoot(ZQK_PROJECT_ROOT) = %q, want %q", got, mainRepo)
	}

	// Case 2: ZQK_TEST_ROOT set
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), mainRepo)
	if got := ResolveProjectRoot("."); got != mainRepo {
		t.Fatalf("ResolveProjectRoot(ZQK_TEST_ROOT) = %q, want %q", got, mainRepo)
	}

	// Case 3: Linked worktree .git file with commondir
	t.Setenv(zqkenv.TestRoot().Name(), "")
	gitWorktreeDir := filepath.Join(mainRepo, ".git", "worktrees", "wt1")
	if err := fileutil.MkdirAll(gitWorktreeDir, DirPerm755); err != nil {
		t.Fatalf("MkdirAll gitWorktreeDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(gitWorktreeDir, "commondir"), []byte("../..\n"), FilePerm644); err != nil {
		t.Fatalf("WriteFile commondir: %v", err)
	}
	wtDir := t.TempDir()
	gitFile := filepath.Join(wtDir, ".git")
	if err := fileutil.WriteFile(gitFile, []byte("gitdir: "+gitWorktreeDir+"\n"), FilePerm644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}
	if got := FindNearestProjectRoot(wtDir); got != mainRepo {
		t.Fatalf("FindNearestProjectRoot(commondir wt) = %q, want %q", got, mainRepo)
	}

	// Case 4: Linked worktree .git file without commondir (structural .git/worktrees/<name>)
	gitWorktreeDir2 := filepath.Join(mainRepo, ".git", "worktrees", "wt2")
	if err := fileutil.MkdirAll(gitWorktreeDir2, DirPerm755); err != nil {
		t.Fatalf("MkdirAll gitWorktreeDir2: %v", err)
	}
	wtDir2 := t.TempDir()
	gitFile2 := filepath.Join(wtDir2, ".git")
	if err := fileutil.WriteFile(gitFile2, []byte("gitdir: "+gitWorktreeDir2+"\n"), FilePerm644); err != nil {
		t.Fatalf("WriteFile .git2: %v", err)
	}
	if got := resolveGitWorktreeFile(wtDir2, gitFile2); got != mainRepo {
		t.Fatalf("resolveGitWorktreeFile(structural) = %q, want %q", got, mainRepo)
	}

	// Case 5: Malformed .git file (no gitdir: prefix)
	wtBad := t.TempDir()
	badGit := filepath.Join(wtBad, ".git")
	if err := fileutil.WriteFile(badGit, []byte("not-a-gitdir\n"), FilePerm644); err != nil {
		t.Fatalf("WriteFile bad .git: %v", err)
	}
	if got := resolveGitWorktreeFile(wtBad, badGit); got != "" {
		t.Fatalf("resolveGitWorktreeFile(malformed) = %q, want empty", got)
	}
	if got := resolveGitWorktreeFile(wtBad, filepath.Join(wtBad, "missing")); got != "" {
		t.Fatalf("resolveGitWorktreeFile(missing) = %q, want empty", got)
	}

	// Case 6: Ignored nested project roots
	if IsValidProjectRoot("/") || IsValidProjectRoot("/tmp") {
		t.Fatal("expected / and /tmp to be rejected by IsValidProjectRoot")
	}
	if !isIgnoredNestedProjectRoot("/a/testdata/b") || !isIgnoredNestedProjectRoot("/a/.tmp123/b") {
		t.Fatal("expected testdata and .tmp* to be ignored nested project roots")
	}
	if !isIgnoredNestedProjectRoot("/repo/cmd/zqk/system") {
		t.Fatal("expected cmd/zqk/system to be ignored nested project root")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if !isIgnoredNestedProjectRoot(home) {
			t.Fatal("expected user home dir to be ignored nested project root")
		}
	}
}

func TestPathsEdgeCoverage_CLICommandNameHelpers(t *testing.T) {
	if got := CLIName(); got == "" {
		t.Fatal("CLIName returned empty")
	}
	if got := CLIInvocation(""); got != "" {
		t.Fatalf("CLIInvocation empty = %q", got)
	}
	if got := CLIInvocation("git status && object list"); !strings.Contains(got, "git status") {
		t.Fatalf("CLIInvocation compound = %q", got)
	}
	if got := cliInvocationOne("   "); got != "" {
		t.Fatalf("cliInvocationOne blank = %q", got)
	}
	if got := RewriteCanonicalCLIInvocations(""); got != "" {
		t.Fatalf("RewriteCanonicalCLIInvocations empty = %q", got)
	}
	if !IsProductCLIVerb("object") {
		t.Fatal("expected 'object' to be a product CLI verb")
	}
}
