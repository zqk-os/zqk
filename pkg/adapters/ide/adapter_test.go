package ide_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/adapters/ide"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIDEAdapters_StaticFloorInvariants(t *testing.T) {
	adapters := ide.All()
	require.NotEmpty(t, adapters, "at least one adapter must be registered")

	expectedVendors := map[string]bool{
		"cursor":    false,
		"anthropic": false,
		"cline":     false,
		"roo_code":  false,
		"zed":       false,
		"continue":  false,
		"aider":     false,
		"codeium":   false,
		"google":    false,
		"generic":   false,
	}

	for _, a := range adapters {
		assert.NotEmpty(t, a.Name(), "adapter name must not be empty")
		assert.NotEmpty(t, a.Vendor(), "adapter vendor must not be empty")
		if _, ok := expectedVendors[a.Vendor()]; ok {
			expectedVendors[a.Vendor()] = true
		}
	}

	for vendor, found := range expectedVendors {
		assert.True(t, found, "expected vendor adapter %s to be registered", vendor)
	}
}

func TestIDEAdapters_WorkspaceAndGlobalConfigs(t *testing.T) {
	tmpDir := t.TempDir()
	configs := ide.FindConfigs(tmpDir, tmpDir)
	require.NotEmpty(t, configs)

	// Workspace configurations should be discovered
	assert.Contains(t, configs, "IDE (Workspace)")
	assert.Contains(t, configs, "Cursor (Workspace)")
	assert.Contains(t, configs, "Claude Code (Workspace)")
	assert.Contains(t, configs, "Windsurf (Workspace)")
	assert.Contains(t, configs, "Cline (Workspace)")
	assert.Contains(t, configs, "Roo Code (Workspace)")
	assert.Contains(t, configs, "Zed (Workspace)")
	assert.Contains(t, configs, "Continue (Workspace)")
	assert.Contains(t, configs, "Aider (Workspace)")

	assert.Equal(t, filepath.Join(tmpDir, ".ide", "mcp.json"), configs["IDE (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".cursor", "mcp.json"), configs["Cursor (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".mcp.json"), configs["Claude Code (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".codeium", "windsurf", "mcp_config.json"), configs["Windsurf (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".cline", "mcp_settings.json"), configs["Cline (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".roo", "mcp.json"), configs["Roo Code (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".zed", "settings.json"), configs["Zed (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".continue", "config.yaml"), configs["Continue (Workspace)"])
	assert.Equal(t, filepath.Join(tmpDir, ".aider.conf.yml"), configs["Aider (Workspace)"])
}

func TestIDEAdapters_IsForeignConfig(t *testing.T) {
	tests := []struct {
		ideName    string
		configPath string
		expected   bool
	}{
		{"Global Daemon (AGY/Windsurf)", "/home/user/.gemini/mcp_config.json", true},
		{"Global Daemon (AGY/Windsurf)", "/home/user/.codeium/mcp_config.json", true},
		{"AGY Host", "/some/path/mcp.json", true},
		{"Windsurf (Workspace)", "/project/.codeium/windsurf/mcp_config.json", true},
		{"Zed (Workspace)", "/project/.zed/settings.json", true},
		{"Continue (Workspace)", "/project/.continue/config.yaml", true},
		{"Aider (Workspace)", "/project/.aider.conf.yml", true},
		{"Cursor (Workspace)", "/project/.cursor/mcp.json", false},
		{"Claude Code (Workspace)", "/project/.claude.json", false},
		{"IDE (Workspace)", "/project/.ide/mcp.json", false},
	}

	for _, tc := range tests {
		t.Run(tc.ideName+"_"+tc.configPath, func(t *testing.T) {
			actual := ide.IsForeignConfig(tc.ideName, tc.configPath)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestIDEAdapters_IsStdioAdapterConfig(t *testing.T) {
	tests := []struct {
		ideName    string
		configPath string
		expected   bool
	}{
		{"Cursor (Workspace)", "/project/.cursor/mcp.json", true},
		{"Cursor (Global)", "/home/user/.cursor/mcp.json", true},
		{"IDE (Workspace)", "/project/.ide/mcp.json", true},
		{"Custom", "/project/.cursor/mcp.json", true},
		{"Custom", "/project/.ide/mcp.json", true},
		{"Claude Code (Workspace)", "/project/.claude.json", false},
		{"Windsurf (Workspace)", "/project/.codeium/windsurf/mcp_config.json", false},
		{"Cline (Workspace)", "/project/.cline/mcp_settings.json", false},
	}

	for _, tc := range tests {
		t.Run(tc.ideName+"_"+tc.configPath, func(t *testing.T) {
			actual := ide.IsIDEStdioAdapterConfig(tc.ideName, tc.configPath)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestIDEAdapters_IsWorkspaceConfig(t *testing.T) {
	root := "/Users/test/workspace"
	assert.True(t, ide.IsWorkspaceConfig("Cursor (Workspace)", root, filepath.Join(root, ".cursor", "mcp.json")))
	assert.False(t, ide.IsWorkspaceConfig("Cursor (Global)", root, "/Users/test/.cursor/mcp.json"))
	assert.False(t, ide.IsWorkspaceConfig("Claude Desktop", root, "/Users/test/Library/Application Support/Claude/claude_desktop_config.json"))
	assert.False(t, ide.IsWorkspaceConfig("", "", "/some/path"))
}

func TestIDEAdapters_SearchDirsNeverReturnHomeDir(t *testing.T) {
	fakeHome := t.TempDir()
	cleanHome := filepath.Clean(fakeHome)
	for _, a := range ide.All() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			for _, dir := range a.SearchDirs(fakeHome, goos, filepath.Join(fakeHome, "AppData")) {
				assert.NotEqual(t, cleanHome, filepath.Clean(dir),
					"adapter %s must never return homeDir from SearchDirs (#1339)", a.Name())
			}
		}
	}
}

func TestFindConfigs_NeverDiscoversForeignVictimProjects(t *testing.T) {
	fakeHome := t.TempDir()
	currentProj := filepath.Join(fakeHome, "current")
	victim1MCP := filepath.Join(fakeHome, "victim", ".mcp.json")
	victim1Cursor := filepath.Join(fakeHome, "victim", ".cursor", "mcp.json")
	victim2Claude := filepath.Join(fakeHome, "a", "b", "victim2", ".claude.json")

	for _, p := range []string{victim1MCP, victim1Cursor, victim2Claude} {
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(p)))
		require.NoError(t, fileutil.WriteStandardFile(p, []byte(`{"mcpServers":{}}`)))
	}
	require.NoError(t, fileutil.EnsureDir(currentProj))

	configs := ide.FindConfigs(fakeHome, currentProj)
	for label, p := range configs {
		clean := filepath.Clean(p)
		assert.NotEqual(t, filepath.Clean(victim1MCP), clean, "label %s must not match victim .mcp.json", label)
		assert.NotEqual(t, filepath.Clean(victim1Cursor), clean, "label %s must not match victim .cursor/mcp.json", label)
		assert.NotEqual(t, filepath.Clean(victim2Claude), clean, "label %s must not match victim2 .claude.json", label)
	}
}

func TestIsForeignWorkspaceConfig(t *testing.T) {
	home := "/Users/dev"
	proj := "/Users/dev/proj-a"
	assert.False(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/proj-a/.mcp.json"))
	assert.False(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/proj-a/.cursor/mcp.json"))
	assert.False(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/.cursor/mcp.json"))
	assert.False(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/.claude.json"))

	assert.True(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/victim/.mcp.json"))
	assert.True(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/victim/.cursor/mcp.json"))
	assert.True(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/a/b/victim2/.claude.json"))
	assert.True(t, ide.IsForeignWorkspaceConfig(home, proj, "/Users/dev/victim/.ide/mcp.json"))
}
