package ide

import (
	"path/filepath"
	"testing"
)

func TestIsWorkspaceConfigWhitespaceAndRootHandling(t *testing.T) {
	if IsWorkspaceConfig("Cursor", "   ", "/tmp/proj/.cursor/mcp.json") {
		t.Fatalf("whitespace projectRoot should return false")
	}
	if IsWorkspaceConfig("Cursor", ".", "") {
		t.Fatalf("empty configPath should not match '.' projectRoot")
	}
	if IsWorkspaceConfig("Cursor", ".", "   ") {
		t.Fatalf("whitespace configPath should return false")
	}
	if IsWorkspaceConfig("Cursor", "/tmp/proj", "/tmp/proj-other/.cursor/mcp.json") {
		t.Fatalf("sibling prefix path must not match projectRoot")
	}
	if !IsWorkspaceConfig("Cursor", " /tmp/proj/ ", " /tmp/proj/.cursor/mcp.json ") {
		t.Fatalf("trimmed workspace path should match projectRoot")
	}
	if !IsWorkspaceConfig("Cursor", "/", "/tmp/proj/.cursor/mcp.json") {
		t.Fatalf("filesystem root '/' should contain absolute path")
	}
}

func TestIsForeignWorkspaceConfigWhitespaceProjectRoot(t *testing.T) {
	if IsForeignWorkspaceConfig("/home/user", "   ", "") {
		t.Fatalf("empty configPath should return false")
	}
	if !IsForeignWorkspaceConfig("/home/user", "   ", "/other/proj/.mcp.json") {
		t.Fatalf("whitespace projectRoot must not mask foreign .mcp.json")
	}
	if IsForeignWorkspaceConfig("/home/user", "/", "/other/proj/.mcp.json") {
		t.Fatalf("path under '/' projectRoot should not be treated as foreign")
	}
	if IsForeignWorkspaceConfig("/home/u", "/tmp/proj", "   ") {
		t.Fatalf("expected whitespace configPath to return false")
	}
	if !IsForeignWorkspaceConfig(" /home/u ", "   ", "/other/proj/.mcp.json") {
		t.Fatalf("expected foreign .mcp.json to be flagged when projectRoot is whitespace")
	}
}

func TestFindConfigsWhitespaceInputs(t *testing.T) {
	got := FindConfigs("   ", "   ")
	if len(got) != 0 {
		t.Fatalf("FindConfigs(whitespace, whitespace) = %v, want empty", got)
	}
}

func TestAllGlobalConfigPathsTrimsHomeDir(t *testing.T) {
	got := AllGlobalConfigPaths("  /tmp/home-trim  ")
	want := filepath.Join("/tmp/home-trim", ".claude.json")
	if got["Claude Code (Global)"] != want {
		t.Fatalf("expected %q, got %q", want, got["Claude Code (Global)"])
	}
}

func TestForeignAdaptersMatchRelativePaths(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"aider-rel", ".aider.conf.yml"},
		{"continue-rel", ".continue/config.yaml"},
		{"zed-dot-rel", ".zed/settings.json"},
		{"zed-rel", "zed/settings.json"},
		{"windsurf-rel", ".codeium/windsurf/mcp_config.json"},
		{"agy-rel", ".gemini/antigravity/mcp_config.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !IsForeignConfig("", tc.path) {
				t.Fatalf("IsForeignConfig(%q, %q) = false, want true", "", tc.path)
			}
		})
	}
	if !IsForeignConfig("windsurf", "/tmp/custom.json") {
		t.Fatalf("IsForeignConfig lowercase windsurf should return true")
	}
}
