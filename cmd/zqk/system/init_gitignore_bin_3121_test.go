package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestUpdateGitignore_IgnoresGeneratedBinariesAndRoleSymlinks_3121(t *testing.T) {
	root := t.TempDir()
	runGitForKeystoreTest(t, root, "init")

	gitignorePath := filepath.Join(root, ".gitignore")
	initial := "# Project sources\nnode_modules/\n"
	if err := fileutil.WriteFile(gitignorePath, []byte(initial), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write existing .gitignore: %v", err)
	}
	if err := updateGitignore(gitignorePath); err != nil {
		t.Fatalf("updateGitignore failed: %v", err)
	}

	contentBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("failed to read .gitignore: %v", err)
	}
	content := string(contentBytes)
	if !strings.HasPrefix(content, initial) {
		t.Errorf("expected existing .gitignore content to be preserved, got:\n%s", content)
	}

	lines := make(map[string]int)
	for _, line := range strings.Split(content, "\n") {
		lines[strings.TrimSpace(line)]++
	}
	for _, want := range []string{"/bin/zqk", "/bin/zgrep", "/bin/zqk-*"} {
		if lines[want] != 1 {
			t.Errorf("expected %s exactly once in generated .gitignore, got count %d:\n%s", want, lines[want], content)
		}
	}
	for _, broad := range []string{"bin/", "/bin/", "bin", "/bin", "bin/*", "/bin/*"} {
		if lines[broad] != 0 {
			t.Errorf("generated .gitignore must not ignore the whole bin directory with %q:\n%s", broad, content)
		}
	}

	if err := updateGitignore(gitignorePath); err != nil {
		t.Fatalf("second updateGitignore failed: %v", err)
	}
	afterBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("failed to reread .gitignore: %v", err)
	}
	if string(afterBytes) != content {
		t.Errorf("expected repeated updateGitignore to be idempotent:\nBefore:\n%s\nAfter:\n%s", content, string(afterBytes))
	}

	ignored := []string{
		"bin/zqk",
		"bin/zgrep",
		"bin/zqk-vet",
		"bin/zqk-admin",
		"bin/zqk-sched",
		"bin/zqk-amb",
		"bin/zqk-pw",
		"bin/zqk-overseer",
		"bin/zqk-mcp-daemon",
		"bin/zqk-mcp-ide-adapter",
		"bin/zqk-mcp-proxy",
	}
	for _, target := range ignored {
		if !gitCheckIgnoreFor3121(t, root, target) {
			t.Errorf("expected generated .gitignore to ignore %s", target)
		}
	}

	visible := []string{
		"bin/deploy.sh",
		"bin/custom-tool",
		"bin/grep",
		"tools/bin/zqk",
		"pkg/bin/source.go",
		"src/zqk.go",
	}
	for _, target := range visible {
		if gitCheckIgnoreFor3121(t, root, target) {
			t.Errorf("expected generated .gitignore to leave source path %s unignored", target)
		}
	}
}

func gitCheckIgnoreFor3121(t *testing.T, root, target string) bool {
	t.Helper()
	cmd := execwrap.Command("git", "check-ignore", "-q", "--no-index", target)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	err := cmd.Run()
	if err == nil {
		return true
	}
	if code, ok := err.(interface{ ExitCode() int }); ok && code.ExitCode() == 1 {
		return false
	}
	t.Fatalf("git check-ignore %s failed: %v", target, err)
	return false
}
