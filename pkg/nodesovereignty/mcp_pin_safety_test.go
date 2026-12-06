package nodesovereignty

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsGlobalMCPConfig_DotDotPrefixInsideRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	insideDotDotName := filepath.Join(root, "..workspace", "mcp.json")
	if IsGlobalMCPConfig(root, insideDotDotName) {
		t.Fatalf("expected path inside projectRoot with '..' name prefix to be treated as workspace-local, not global")
	}

	outside := filepath.Join(filepath.Dir(root), "mcp.json")
	if !IsGlobalMCPConfig(root, outside) {
		t.Fatalf("expected mcp.json outside projectRoot to be treated as global")
	}
}

func TestReadGlobalMCPPin_DeterministicServerOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mcp.json")
	content := `{
  "mcpServers": {
    "z-server": { "env": { "ZQK_PROJECT_ROOT": "/tmp/z-root" } },
    "a-server": { "env": { "ZQK_PROJECT_ROOT": "/tmp/a-root" } }
  }
}`
	if err := fileutil.WriteFile(cfgPath, []byte(content), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 20; i++ {
		if got := ReadGlobalMCPPin(cfgPath); got != "/tmp/a-root" {
			t.Fatalf("iter %d: expected deterministic /tmp/a-root, got %q", i, got)
		}
	}
}
