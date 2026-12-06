package ide

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAdapters_AllPlatformsAndMetadata(t *testing.T) {
	// Register(nil) and duplicate Register are safe no-ops.
	before := len(All())
	Register(nil)
	for _, a := range All() {
		Register(a)
	}
	if got := len(All()); got != before {
		t.Fatalf("duplicate/nil Register changed count: %d -> %d", before, got)
	}

	home := t.TempDir()
	proj := t.TempDir()
	appData := filepath.Join(home, "AppData", "Roaming")

	// Exercise every registered adapter across darwin, linux, windows (with and without appData).
	for _, a := range All() {
		if a.Name() == "" || a.Vendor() == "" {
			t.Fatalf("adapter %T has empty Name/Vendor", a)
		}
		_, _ = a.WorkspaceConfig(proj)
		_, _ = a.WorkspaceConfig("")
		_ = a.GlobalConfigs(home)
		_ = a.GlobalConfigs("")
		_ = a.KnownFiles()
		for _, goos := range []string{"darwin", "linux", "windows"} {
			_ = a.SearchDirs(home, goos, appData)
			_ = a.SearchDirs(home, goos, "")
		}
		_ = a.IsForeign(a.Name(), filepath.Join(proj, ".mcp.json"))
		_ = a.IsStdioAdapter(a.Name(), filepath.Join(proj, ".mcp.json"))
	}
}

func TestFindConfigs_WorkspaceForeignAndGlobalHelpers(t *testing.T) {
	// Empty homeDir returns only workspace configs.
	proj := t.TempDir()
	wsOnly := FindConfigs("", proj)
	if len(wsOnly) == 0 {
		t.Fatal("expected workspace configs when homeDir is empty")
	}

	// AllGlobalConfigPaths empty vs non-empty homeDir.
	if got := AllGlobalConfigPaths("   "); len(got) != 0 {
		t.Fatalf("expected empty map for blank homeDir, got %v", got)
	}
	home := t.TempDir()
	globals := AllGlobalConfigPaths(home)
	if _, ok := globals["Claude Code (Global)"]; !ok {
		t.Fatalf("expected Claude Code (Global) in %v", globals)
	}

	// IsWorkspaceConfig edge cases.
	if IsWorkspaceConfig("Cursor", "", filepath.Join(proj, ".mcp.json")) {
		t.Fatal("expected false for empty projectRoot")
	}
	if IsWorkspaceConfig("Claude Desktop", proj, filepath.Join(proj, ".mcp.json")) {
		t.Fatal("expected false for Desktop label")
	}
	if IsWorkspaceConfig("Cursor (Global)", proj, filepath.Join(proj, ".mcp.json")) {
		t.Fatal("expected false for Global label")
	}
	if !IsWorkspaceConfig("Cursor", proj, filepath.Join(proj, ".cursor", "mcp.json")) {
		t.Fatal("expected true for project workspace config")
	}

	// IsForeignWorkspaceConfig across every switch branch.
	otherProj := filepath.Join(home, "other-repo")
	if IsForeignWorkspaceConfig(home, proj, "") {
		t.Fatal("expected false for empty configPath")
	}
	if IsForeignWorkspaceConfig(home, proj, filepath.Join(proj, ".mcp.json")) {
		t.Fatal("expected false for own project .mcp.json")
	}
	if IsForeignWorkspaceConfig(home, proj, filepath.Join(home, ".claude.json")) {
		t.Fatal("expected false for home-level .claude.json")
	}
	foreignPaths := []string{
		filepath.Join(otherProj, ".mcp.json"),
		filepath.Join(otherProj, ".claude.json"),
		filepath.Join(otherProj, ".cursor", "mcp.json"),
		filepath.Join(otherProj, ".ide", "mcp.json"),
		filepath.Join(otherProj, ".roo", "mcp.json"),
		filepath.Join(otherProj, ".cline", "mcp_settings.json"),
		filepath.Join(otherProj, ".codeium", "windsurf", "mcp_config.json"),
	}
	for _, fp := range foreignPaths {
		if !IsForeignWorkspaceConfig(home, proj, fp) {
			t.Fatalf("expected %s to be classified as foreign workspace config", fp)
		}
	}
	if IsForeignWorkspaceConfig(home, proj, filepath.Join(otherProj, "random.json")) {
		t.Fatal("expected random.json not to be classified as foreign workspace config")
	}

	// FindConfigs walks SearchDirs and discovers non-foreign config files.
	cfgDir := filepath.Join(home, ".config", "zed")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir zed config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write zed settings: %v", err)
	}
	found := FindConfigs(home, proj)
	if len(found) == 0 {
		t.Fatal("expected FindConfigs to return configs")
	}

	// IsForeignConfig & IsIDEStdioAdapterConfig smoke checks.
	_ = IsForeignConfig("Aider", filepath.Join(proj, ".aider.conf.yml"))
	_ = IsForeignConfig("UnknownIDE", filepath.Join(proj, "foo.json"))
	_ = IsIDEStdioAdapterConfig("Cursor", filepath.Join(proj, ".cursor", "mcp.json"))
	_ = IsIDEStdioAdapterConfig("UnknownIDE", filepath.Join(proj, "foo.json"))
}
