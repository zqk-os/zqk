package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestUpdateGitignore_IgnoresMCPDaemonTokenAndPIDs_3160(t *testing.T) {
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
		t.Fatalf("expected existing .gitignore content to be preserved, got:\n%s", content)
	}

	lines := make(map[string]int)
	for _, line := range strings.Split(content, "\n") {
		lines[strings.TrimSpace(line)]++
	}
	for _, want := range []string{
		".zqk/mcp/daemon.token",
		".zqk/mcp/daemon-*.pid",
		".zqk/mcp/*.pid",
	} {
		if lines[want] != 1 {
			t.Errorf("expected %s exactly once in generated .gitignore, got count %d:\n%s", want, lines[want], content)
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
		".zqk/mcp/daemon.token",
		".zqk/mcp/daemon-8443.pid",
		".zqk/mcp/daemon-8444.pid",
		".zqk/mcp/daemon-8444.supervise.pid",
	}
	for _, target := range ignored {
		if !gitCheckIgnoreFor3121(t, root, target) {
			t.Errorf("expected generated .gitignore to ignore %s", target)
		}
	}

	visible := []string{
		".zqk/mcp/config.yaml",
		"pkg/mcp/server.go",
	}
	for _, target := range visible {
		if gitCheckIgnoreFor3121(t, root, target) {
			t.Errorf("expected generated .gitignore to leave %s unignored", target)
		}
	}
}
