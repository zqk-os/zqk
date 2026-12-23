package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWriteMCPConfigFile_DocumentsIdleTimeoutDefault(t *testing.T) {
	projectRoot := t.TempDir()
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)

	if err := writeMCPConfigFile(projectDataDir, true); err != nil {
		t.Fatalf("writeMCPConfigFile: %v", err)
	}

	cfgPath := paths.MCPConfigPath(projectRoot)
	rawBytes, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", cfgPath, err)
	}
	raw := string(rawBytes)
	if !strings.Contains(raw, `idle_timeout: "0"`) {
		t.Fatalf("generated config.yaml missing idle_timeout: \"0\":\n%s", raw)
	}
	if !strings.Contains(raw, "disables idle eviction") {
		t.Fatalf("generated config.yaml missing inline idle_timeout documentation:\n%s", raw)
	}
	if raw != mcp.DefaultMCPConfigYAML() {
		t.Fatalf("generated config.yaml drifted from mcp.DefaultMCPConfigYAML()")
	}

	cfg, err := mcp.LoadMCPConfig(projectRoot)
	if err != nil {
		t.Fatalf("LoadMCPConfig: %v", err)
	}
	if cfg.MCPServer.IdleTimeout != mcp.DefaultIdleTimeout {
		t.Fatalf("loaded IdleTimeout = %q, want %q", cfg.MCPServer.IdleTimeout, mcp.DefaultIdleTimeout)
	}
	if err := mcp.ValidateIdleTimeout(cfg); err != nil {
		t.Fatalf("ValidateIdleTimeout: %v", err)
	}

	// Non-force call must preserve an existing operator customization.
	custom := "mcp_server:\n  idle_timeout: \"45m\"\n"
	if err := fileutil.WriteFile(cfgPath, []byte(custom), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile custom: %v", err)
	}
	if err := writeMCPConfigFile(projectDataDir, false); err != nil {
		t.Fatalf("writeMCPConfigFile(force=false): %v", err)
	}
	after, err := mcp.LoadMCPConfig(projectRoot)
	if err != nil {
		t.Fatalf("LoadMCPConfig after non-force: %v", err)
	}
	if after.MCPServer.IdleTimeout != "45m" {
		t.Fatalf("non-force writeMCPConfigFile clobbered custom idle_timeout: got %q, want 45m", after.MCPServer.IdleTimeout)
	}
}
