package ide

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegister_NilAndDuplicate(t *testing.T) {
	before := len(All())
	Register(nil)
	Register(&CursorAdapter{})
	after := len(All())
	if after != before {
		t.Fatalf("Register(nil) or duplicate altered adapter count: before=%d after=%d", before, after)
	}
}

func TestAllAdapters_EmptyInputsAndPlatformSearchDirs(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	appData := filepath.Join(t.TempDir(), "AppData")

	for _, a := range All() {
		if a.Name() == "" || a.Vendor() == "" {
			t.Errorf("adapter %T returned empty Name or Vendor", a)
		}
		if label, path := a.WorkspaceConfig(""); label != "" || path != "" {
			t.Errorf("%T.WorkspaceConfig(\"\") = (%q, %q), want empty", a, label, path)
		}
		if g := a.GlobalConfigs(""); len(g) != 0 {
			t.Errorf("%T.GlobalConfigs(\"\") = %v, want empty", a, g)
		}
		// Exercise empty, darwin, linux, and windows search-dir branches.
		_ = a.SearchDirs("", "linux", "")
		_ = a.SearchDirs(home, "darwin", "")
		_ = a.SearchDirs(home, "windows", appData)
		_ = a.KnownFiles()
		_ = a.IsForeign("Unknown", "/tmp/other.json")
		_ = a.IsStdioAdapter("Unknown", "/tmp/other.json")
	}

	// Verify Windows SearchDirs explicitly return expected directories where supported.
	if dirs := (&ClaudeAdapter{}).SearchDirs(home, "windows", appData); len(dirs) != 1 || dirs[0] != filepath.Join(appData, "Claude") {
		t.Fatalf("ClaudeAdapter windows SearchDirs = %v", dirs)
	}
	if dirs := (&CursorAdapter{}).SearchDirs(home, "windows", appData); len(dirs) != 1 || dirs[0] != filepath.Join(appData, "Cursor") {
		t.Fatalf("CursorAdapter windows SearchDirs = %v", dirs)
	}
	if dirs := (&GenericAdapter{}).SearchDirs(home, "windows", appData); len(dirs) == 0 || dirs[len(dirs)-1] != filepath.Join(appData, "Code") {
		t.Fatalf("GenericAdapter windows SearchDirs = %v", dirs)
	}
	if dirs := (&WindsurfAdapter{}).SearchDirs(home, "windows", appData); len(dirs) == 0 || dirs[len(dirs)-1] != filepath.Join(appData, "Windsurf") {
		t.Fatalf("WindsurfAdapter windows SearchDirs = %v", dirs)
	}
}

func TestClaudeGlobalConfig_ExistsVsMissing(t *testing.T) {
	home := t.TempDir()
	c := &ClaudeAdapter{}
	if got := c.GlobalConfigs(home); got != nil {
		t.Fatalf("expected nil when .claude.json missing, got %v", got)
	}
	claudeFile := filepath.Join(home, ".claude.json")
	if err := fileutil.WriteFile(claudeFile, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write .claude.json: %v", err)
	}
	got := c.GlobalConfigs(home)
	if got["Claude Code (Global)"] != claudeFile {
		t.Fatalf("expected Claude Code (Global)=%q, got %v", claudeFile, got)
	}
}

func TestAntigravityGlobalConfigs_CLIConfigAndDesktopConfig(t *testing.T) {
	home := t.TempDir()
	a := &AntigravityAdapter{}
	if got := a.GlobalConfigs(home); got != nil {
		t.Fatalf("expected nil when ~/.gemini/config and ~/.gemini/antigravity missing, got %v", got)
	}

	cliCfg := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	if err := fileutil.MkdirAll(filepath.Dir(cliCfg), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .gemini/config: %v", err)
	}
	got := a.GlobalConfigs(home)
	if got["Gemini (Global)"] != cliCfg {
		t.Fatalf("expected Gemini (Global)=%q when ~/.gemini/config exists, got %v", cliCfg, got)
	}

	agyCfg := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	if err := fileutil.MkdirAll(filepath.Dir(agyCfg), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .gemini/antigravity: %v", err)
	}
	if err := fileutil.WriteFile(agyCfg, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write antigravity mcp_config.json: %v", err)
	}
	got = a.GlobalConfigs(home)
	if got["Gemini (Global)"] != cliCfg || got["Antigravity (Global)"] != agyCfg {
		t.Fatalf("expected both Gemini (Global) and Antigravity (Global), got %v", got)
	}
}

func TestFindConfigs_EmptyHomeAndDiscoveryBranches(t *testing.T) {
	projectRoot := t.TempDir()
	// Empty homeDir returns only workspace configs.
	wsOnly := FindConfigs("", projectRoot)
	if len(wsOnly) == 0 {
		t.Fatal("expected workspace configs when homeDir is empty")
	}
	if _, hasGlobal := wsOnly["Cursor (Global)"]; hasGlobal {
		t.Fatalf("unexpected global config when homeDir is empty: %v", wsOnly)
	}

	// Populated homeDir discovers known files in search dirs while filtering foreign workspaces.
	home := t.TempDir()
	geminiCfg := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	if err := fileutil.MkdirAll(filepath.Dir(geminiCfg), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir gemini: %v", err)
	}
	if err := fileutil.WriteFile(geminiCfg, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write gemini cfg: %v", err)
	}

	// Place a foreign workspace config under ~/.config/otherproj/.ide/mcp.json to test skip.
	foreignIDE := filepath.Join(home, ".config", "otherproj", ".ide", "mcp.json")
	if err := fileutil.MkdirAll(filepath.Dir(foreignIDE), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir foreign ide: %v", err)
	}
	if err := fileutil.WriteFile(foreignIDE, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write foreign ide: %v", err)
	}

	// Place a global IDE config at ~/.ide/mcp.json so it is discovered.
	globalIDE := filepath.Join(home, ".ide", "mcp.json")
	if err := fileutil.MkdirAll(filepath.Dir(globalIDE), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir global ide: %v", err)
	}
	if err := fileutil.WriteFile(globalIDE, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write global ide: %v", err)
	}

	found := FindConfigs(home, projectRoot)
	foundPaths := make(map[string]bool, len(found))
	for _, p := range found {
		foundPaths[filepath.Clean(p)] = true
	}
	if !foundPaths[filepath.Clean(geminiCfg)] {
		t.Errorf("expected %q to be discovered in %v", geminiCfg, found)
	}
	if !foundPaths[filepath.Clean(globalIDE)] {
		t.Errorf("expected %q to be discovered in %v", globalIDE, found)
	}
	if foundPaths[filepath.Clean(foreignIDE)] {
		t.Errorf("expected foreign workspace config %q to be skipped", foreignIDE)
	}
}

func TestPredicates_ForeignStdioWorkspaceAndGlobalPaths(t *testing.T) {
	// IsForeignConfig
	if !IsForeignConfig("Aider", "/tmp/x") {
		t.Error("expected Aider to be foreign")
	}
	if !IsForeignConfig("Unknown", "/home/u/.aider.conf.yml") {
		t.Error("expected .aider.conf.yml to be foreign")
	}
	if !IsForeignConfig("AGY Helper", "/tmp/x") || !IsForeignConfig("", "/home/u/.gemini/mcp_config.json") {
		t.Error("expected Antigravity/gemini to be foreign")
	}
	if !IsForeignConfig("Continue (Workspace)", "/tmp/x") || !IsForeignConfig("", "/repo/.continue/config.yaml") {
		t.Error("expected Continue to be foreign")
	}
	if !IsForeignConfig("Windsurf", "/tmp/x") || !IsForeignConfig("", "/home/u/.codeium/windsurf/mcp_config.json") {
		t.Error("expected Windsurf/codeium to be foreign")
	}
	if !IsForeignConfig("Zed", "/tmp/x") || !IsForeignConfig("", "/repo/.zed/settings.json") || !IsForeignConfig("", "/home/u/.config/zed/settings.json") {
		t.Error("expected Zed to be foreign")
	}
	if IsForeignConfig("Cursor (Workspace)", "/repo/.cursor/mcp.json") {
		t.Error("expected Cursor not to be foreign")
	}

	// IsIDEStdioAdapterConfig
	if !IsIDEStdioAdapterConfig("Cursor (Workspace)", "/any/path") {
		t.Error("expected Cursor (Workspace) stdio adapter")
	}
	if !IsIDEStdioAdapterConfig("Custom", "/repo/.cursor/mcp.json") {
		t.Error("expected .cursor/mcp.json stdio adapter")
	}
	if !IsIDEStdioAdapterConfig("IDE (Workspace)", "/any/path") {
		t.Error("expected IDE (Workspace) stdio adapter")
	}
	if !IsIDEStdioAdapterConfig("Custom", "/repo/.ide/mcp.json") {
		t.Error("expected .ide/mcp.json stdio adapter")
	}
	if IsIDEStdioAdapterConfig("Claude", "/repo/.mcp.json") {
		t.Error("expected Claude not to be stdio adapter")
	}

	// IsWorkspaceConfig
	if IsWorkspaceConfig("Cursor (Workspace)", "", "/repo/.cursor/mcp.json") {
		t.Error("expected false when projectRoot is empty")
	}
	if IsWorkspaceConfig("Claude Desktop", "/repo", "/repo/claude.json") {
		t.Error("expected false for Desktop label")
	}
	if IsWorkspaceConfig("Cursor (Global)", "/repo", "/repo/.cursor/mcp.json") {
		t.Error("expected false for Global label")
	}
	if !IsWorkspaceConfig("Cursor (Workspace)", "/repo", "/repo/.cursor/mcp.json") {
		t.Error("expected true for path inside projectRoot")
	}
	if !IsWorkspaceConfig("Cursor (Workspace)", "/repo", "/repo") {
		t.Error("expected true for path equal to projectRoot")
	}
	if IsWorkspaceConfig("Cursor (Workspace)", "/repo", "/other/.cursor/mcp.json") {
		t.Error("expected false for path outside projectRoot")
	}

	// IsForeignWorkspaceConfig
	home := "/Users/alice"
	proj := "/Users/alice/work/proj-a"
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"blank", "   ", false},
		{"dot", ".", false},
		{"inside project", filepath.Join(proj, ".mcp.json"), false},
		{"global cursor", filepath.Join(home, ".cursor", "mcp.json"), false},
		{"global claude", filepath.Join(home, ".claude.json"), false},
		{"global windsurf", filepath.Join(home, ".codeium", "windsurf", "mcp_config.json"), false},
		{"foreign .mcp.json", "/Users/alice/work/proj-b/.mcp.json", true},
		{"foreign .claude.json", "/Users/alice/work/proj-b/.claude.json", true},
		{"foreign .cursor/mcp.json", "/Users/alice/work/proj-b/.cursor/mcp.json", true},
		{"foreign .ide/mcp.json", "/Users/alice/work/proj-b/.ide/mcp.json", true},
		{"foreign .roo/mcp.json", "/Users/alice/work/proj-b/.roo/mcp.json", true},
		{"foreign .cline/mcp_settings.json", "/Users/alice/work/proj-b/.cline/mcp_settings.json", true},
		{"foreign windsurf", "/Users/alice/work/proj-b/.codeium/windsurf/mcp_config.json", true},
		{"unrecognized file", "/Users/alice/work/proj-b/random.json", false},
	}
	for _, tc := range cases {
		if got := IsForeignWorkspaceConfig(home, proj, tc.path); got != tc.want {
			t.Errorf("IsForeignWorkspaceConfig(%s: %q) = %v, want %v", tc.name, tc.path, got, tc.want)
		}
	}

	// AllGlobalConfigPaths
	if got := AllGlobalConfigPaths("   "); len(got) != 0 {
		t.Fatalf("AllGlobalConfigPaths(blank) = %v, want empty", got)
	}
	globals := AllGlobalConfigPaths(home)
	if globals["Claude Code (Global)"] != filepath.Join(home, ".claude.json") {
		t.Errorf("missing Claude Code (Global): %v", globals)
	}
	if globals["IDE (Global)"] != filepath.Join(home, ".ide", "mcp.json") {
		t.Errorf("missing IDE (Global): %v", globals)
	}
	if globals["Cursor (Global)"] != filepath.Join(home, ".cursor", "mcp.json") {
		t.Errorf("missing Cursor (Global): %v", globals)
	}
}
