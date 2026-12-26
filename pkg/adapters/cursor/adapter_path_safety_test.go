package cursor_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/adapters/cursor"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsGlobalMCPConfig_SymlinkedWorkspaceNotMisclassifiedAsGlobal(t *testing.T) {
	t.Parallel()

	realRoot := t.TempDir()
	symlinkParent := t.TempDir()
	aliasRoot := filepath.Join(symlinkParent, "proj-link")
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := fileutil.Symlink(realRoot, aliasRoot); err != nil {
		t.Fatalf("symlink creation failed: %v", err)
	}

	// Workspace mcp.json referenced via symlinked alias root (even before .cursor/mcp.json exists)
	// must NOT be classified as host-global ~/.cursor/mcp.json.
	wsViaAlias := filepath.Join(aliasRoot, cursor.ConfigDir, cursor.ConfigFile)
	if cursor.IsGlobalMCPConfig(realRoot, wsViaAlias) {
		t.Fatalf("workspace config via symlinked root (%s vs %s) must not be classified as global", realRoot, wsViaAlias)
	}

	// Reverse direction: projectRoot is the symlinked alias, configPath uses realRoot.
	wsViaReal := filepath.Join(realRoot, cursor.ConfigDir, cursor.ConfigFile)
	if cursor.IsGlobalMCPConfig(aliasRoot, wsViaReal) {
		t.Fatalf("workspace config via real root (%s vs %s) must not be classified as global", aliasRoot, wsViaReal)
	}

	// Distinct directory's .cursor/mcp.json must still be classified as global.
	otherGlobal := filepath.Join(t.TempDir(), cursor.ConfigDir, cursor.ConfigFile)
	if !cursor.IsGlobalMCPConfig(realRoot, otherGlobal) {
		t.Fatalf("distinct .cursor/mcp.json (%s) must still be classified as global", otherGlobal)
	}
}
