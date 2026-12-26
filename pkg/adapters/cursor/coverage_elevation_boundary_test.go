package cursor_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/adapters/cursor"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestGlobalConfigPath_UnsetHomeReturnsEmpty(t *testing.T) {
	t.Setenv("HOME", "")

	a := cursor.New()
	if got := a.GlobalConfigPath(); got != "" {
		t.Fatalf("GlobalConfigPath() with unset HOME = %q, want empty string", got)
	}
}

func TestIsGlobalMCPConfig_ExistingFileSymlinkAndReadPin(t *testing.T) {
	t.Parallel()

	realRoot := t.TempDir()
	wsConfig := filepath.Join(realRoot, cursor.ConfigDir, cursor.ConfigFile)
	if err := fileutil.MkdirAll(filepath.Dir(wsConfig), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll workspace .cursor: %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"zqk": map[string]any{
				"cwd": realRoot,
				"env": map[string]any{
					zqkenv.ProjectRoot().Name(): realRoot,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal mcp.json: %v", err)
	}
	if err := fileutil.WriteFile(wsConfig, payload, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile workspace mcp.json: %v", err)
	}

	aliasRoot := filepath.Join(t.TempDir(), "workspace-symlink")
	if err := fileutil.Symlink(realRoot, aliasRoot); err != nil {
		t.Fatalf("Symlink workspace alias: %v", err)
	}

	aliasConfig := filepath.Join(aliasRoot, cursor.ConfigDir, cursor.ConfigFile)
	if cursor.IsGlobalMCPConfig(realRoot, aliasConfig) {
		t.Fatalf("existing workspace mcp.json via symlink (%s) must not be classified as global", aliasConfig)
	}
	if got := cursor.DefaultAdapter.ReadPin(aliasConfig); got != realRoot {
		t.Fatalf("ReadPin(%s) = %q, want %q", aliasConfig, got, realRoot)
	}
	if !cursor.IsGlobalMCPConfig("   ", wsConfig) {
		t.Fatalf("whitespace projectRoot must classify .cursor/mcp.json (%s) as global", wsConfig)
	}
}

func TestIsGlobalMCPConfig_DeletedWorkingDirectoryFallback(t *testing.T) {
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("initial Getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore working directory %s: %v", origWD, chErr)
		}
		fileutil.ResetGetwdCache()
	})

	t.Setenv("PWD", "")
	ephemeral := filepath.Join(t.TempDir(), "ephemeral-cwd")
	if err := fileutil.MkdirAll(ephemeral, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll ephemeral: %v", err)
	}
	if err := fileutil.Chdir(ephemeral); err != nil {
		t.Fatalf("Chdir ephemeral: %v", err)
	}
	if err := fileutil.Chmod(ephemeral, 0o000); err != nil {
		t.Fatalf("Chmod ephemeral: %v", err)
	}
	if err := fileutil.Remove(ephemeral); err != nil {
		t.Fatalf("Remove ephemeral: %v", err)
	}
	fileutil.ResetGetwdCache()

	otherRel := filepath.Join("rel-other", cursor.ConfigDir, cursor.ConfigFile)
	if !cursor.IsGlobalMCPConfig("rel-proj", otherRel) {
		t.Fatalf("distinct relative .cursor/mcp.json (%s) must be classified as global when cwd is removed", otherRel)
	}
	sameRel := filepath.Join("rel-proj", cursor.ConfigDir, cursor.ConfigFile)
	if cursor.IsGlobalMCPConfig("rel-proj", sameRel) {
		t.Fatalf("matching relative workspace .cursor/mcp.json (%s) must not be classified as global", sameRel)
	}
}
