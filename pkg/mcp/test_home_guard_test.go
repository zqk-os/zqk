package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMain(m *testing.M) {
	hadNestedDataDir := fileutil.Exists(paths.ProjectDataDir)
	code := m.Run()
	if code == 0 && !hadNestedDataDir && fileutil.Exists(paths.ProjectDataDir) {
		fmt.Fprintf(os.Stderr, "FAIL: pkg/mcp tests created nested %s directory in package dir; isolate server.SetProjectRoot(t.TempDir())\n", paths.ProjectDataDir)
		os.Exit(1)
	}
	os.Exit(code)
}

func TestGuardHostGlobalConfigWrite_BlocksNonTempGlobalPathUnderGoTest(t *testing.T) {
	projectRoot := t.TempDir()
	// Construct a deterministic non-TempDir path outside projectRoot.
	nonTempGlobal := filepath.Join(string(filepath.Separator), "nonexistent-zqk-home-guard-test", ".cursor", "mcp.json")

	err := GuardHostGlobalConfigWrite(projectRoot, nonTempGlobal)
	if err == nil {
		t.Fatalf("expected fail-closed error for non-TempDir global path %q under go test, got nil", nonTempGlobal)
	}
	if !strings.Contains(err.Error(), "refusing to write host-global MCP config") {
		t.Fatalf("expected actionable host-global guard error, got: %v", err)
	}
	if fileutil.Exists(nonTempGlobal) {
		t.Fatalf("blocked path %q must not be created", nonTempGlobal)
	}
}

func TestGuardHostGlobalConfigWrite_AllowsProjectLocalAndTempDirPaths(t *testing.T) {
	projectRoot := t.TempDir()
	projectCfg := filepath.Join(projectRoot, ".mcp.json")
	if err := GuardHostGlobalConfigWrite(projectRoot, projectCfg); err != nil {
		t.Fatalf("expected project-local config %q to be allowed, got: %v", projectCfg, err)
	}

	isolatedHome := t.TempDir()
	isolatedGlobal := filepath.Join(isolatedHome, ".cursor", "mcp.json")
	if err := GuardHostGlobalConfigWrite(projectRoot, isolatedGlobal); err != nil {
		t.Fatalf("expected TempDir-isolated global config %q to be allowed, got: %v", isolatedGlobal, err)
	}
}

func TestInstallToIDE_BlocksNonTempGlobalPathAndAllowsTempDirHome(t *testing.T) {
	projectRoot := t.TempDir()
	logger := testMCPLogger()

	nonTempGlobal := filepath.Join(string(filepath.Separator), "nonexistent-zqk-home-guard-test", ".claude.json")
	if err := InstallToIDE("Claude Code", nonTempGlobal, "/usr/local/bin/zqk", projectRoot, logger); err == nil {
		t.Fatalf("expected InstallToIDE to refuse non-TempDir global config %q under go test", nonTempGlobal)
	}

	isolatedHome := t.TempDir()
	isolatedCfgDir := filepath.Join(isolatedHome, ".cursor")
	if err := fileutil.EnsureDir(isolatedCfgDir); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	isolatedCfg := filepath.Join(isolatedCfgDir, "mcp.json")
	if err := fileutil.WriteFile(isolatedCfg, []byte(`{"mcpServers":{}}`), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := InstallToIDE("Cursor", isolatedCfg, "/usr/local/bin/zqk", projectRoot, logger); err != nil {
		t.Fatalf("expected InstallToIDE to succeed for TempDir-isolated global config %q, got: %v", isolatedCfg, err)
	}
}
