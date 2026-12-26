package mcp_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Satisfies TST-ECOSYSTEM-1CLICK-MCP-001 and CRIT-ECOSYSTEM-1CLICK-MCP-001:
// Verify One-Click MCP Config Generation does not clobber existing server configurations.

func TestInstallToIDE_PreservesExistingServers(t *testing.T) {
	tmpDir := t.TempDir()
	cursorDir := filepath.Join(tmpDir, ".cursor")
	require.NoError(t, fileutil.MkdirAll(cursorDir, paths.DirPerm755))

	configPath := filepath.Join(cursorDir, "mcp.json")
	initialConfig := map[string]any{
		"mcpServers": map[string]any{
			"custom-ai-tool": map[string]any{
				"command": "python",
				"args":    []string{"-m", "custom_mcp"},
				"env": map[string]string{
					"API_KEY": "secret-1234",
				},
			},
		},
	}
	initialBytes, err := json.MarshalIndent(initialConfig, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(configPath, initialBytes, paths.FilePerm644))

	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	// Install to Cursor workspace
	err = mcp.InstallToIDE("Cursor (Workspace)", configPath, fakeExec, tmpDir, logger)
	require.NoError(t, err)

	// Read updated config
	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var updatedConfig struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Type    string            `json:"type"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(updatedBytes, &updatedConfig))

	// Verify custom-ai-tool was preserved intact
	customServer, exists := updatedConfig.MCPServers["custom-ai-tool"]
	require.True(t, exists, "pre-existing mcp server must not be clobbered")
	assert.Equal(t, "python", customServer.Command)
	assert.Equal(t, []string{"-m", "custom_mcp"}, customServer.Args)
	assert.Equal(t, "secret-1234", customServer.Env["API_KEY"])

	// Verify zqk entry was added
	zqkServer, zqkExists := updatedConfig.MCPServers["zqk"]
	require.True(t, zqkExists, "zqk server entry must be added")
	assert.Equal(t, "stdio", zqkServer.Type)
	assert.Contains(t, zqkServer.Args, "ide-adapter")
}

func TestInstallToIDE_ClaudeDesktop(t *testing.T) {
	tmpDir := t.TempDir()
	claudeDir := filepath.Join(tmpDir, "Claude")
	require.NoError(t, fileutil.MkdirAll(claudeDir, paths.DirPerm755))

	configPath := filepath.Join(claudeDir, "claude_desktop_config.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err := mcp.InstallToIDE("Claude Desktop", configPath, fakeExec, tmpDir, logger)
	require.NoError(t, err)

	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var config struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(updatedBytes, &config))

	serverKey := "zqk-" + filepath.Base(tmpDir)
	server, exists := config.MCPServers[serverKey]
	require.True(t, exists, "claude desktop must receive project-specific key: %s", serverKey)
	assert.Equal(t, resolvedTestExec(fakeExec), server.Command)
	assert.Equal(t, []string{"mcp", "serve"}, server.Args)
}

func TestInstallToIDE_Idempotent(t *testing.T) {
	tmpDir := t.TempDir()
	cursorDir := filepath.Join(tmpDir, ".cursor")
	require.NoError(t, fileutil.MkdirAll(cursorDir, paths.DirPerm755))

	configPath := filepath.Join(cursorDir, "mcp.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	// First install
	require.NoError(t, mcp.InstallToIDE("Cursor (Workspace)", configPath, fakeExec, tmpDir, logger))
	bytesFirst, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	// Second install
	require.NoError(t, mcp.InstallToIDE("Cursor (Workspace)", configPath, fakeExec, tmpDir, logger))
	bytesSecond, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	assert.Equal(t, string(bytesFirst), string(bytesSecond), "subsequent install calls must be idempotent")
}

func TestAutoInstall_ProjectWorkspace(t *testing.T) {
	tmpDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	err := mcp.AutoInstall(tmpDir, logger)
	require.NoError(t, err)

	// Both .ide/mcp.json and .cursor/mcp.json should be created
	ideConfig := filepath.Join(tmpDir, ".ide", "mcp.json")
	cursorConfig := filepath.Join(tmpDir, ".cursor", "mcp.json")

	assert.True(t, fileutil.Exists(ideConfig), ".ide/mcp.json should exist")
	assert.True(t, fileutil.Exists(cursorConfig), ".cursor/mcp.json should exist")
}

func TestInstallToIDE_Cline(t *testing.T) {
	tmpDir := t.TempDir()
	clineDir := filepath.Join(tmpDir, "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "settings")
	require.NoError(t, fileutil.MkdirAll(clineDir, paths.DirPerm755))

	configPath := filepath.Join(clineDir, "cline_mcp_settings.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err := mcp.InstallToIDE("Cline", configPath, fakeExec, tmpDir, logger)
	require.NoError(t, err)

	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var config struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(updatedBytes, &config))

	serverKey := "zqk-" + filepath.Base(tmpDir)
	server, exists := config.MCPServers[serverKey]
	require.True(t, exists, "cline must receive project-specific key: %s", serverKey)
	assert.Equal(t, resolvedTestExec(fakeExec), server.Command)
	assert.Equal(t, []string{"mcp", "serve"}, server.Args)
}

func TestInstallToIDE_Windsurf(t *testing.T) {
	tmpDir := t.TempDir()
	windsurfDir := filepath.Join(tmpDir, ".codeium", "windsurf")
	require.NoError(t, fileutil.MkdirAll(windsurfDir, paths.DirPerm755))

	configPath := filepath.Join(windsurfDir, "mcp_config.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err := mcp.InstallToIDE("Global Daemon (AGY/Windsurf)", configPath, fakeExec, tmpDir, logger)
	require.NoError(t, err)

	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var config struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(updatedBytes, &config))

	serverKey := "zqk-" + filepath.Base(tmpDir)
	server, exists := config.MCPServers[serverKey]
	require.True(t, exists, "windsurf must receive project-specific key: %s", serverKey)
	assert.Equal(t, resolvedTestExec(fakeExec), server.Command)
	assert.Equal(t, []string{"mcp", "serve"}, server.Args)
}

func TestInstallToIDE_MissingDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	nonExistentPath := filepath.Join(tmpDir, "does-not-exist", "mcp.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err := mcp.InstallToIDE("Claude Desktop", nonExistentPath, fakeExec, tmpDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config directory does not exist")
}

func TestInstallToIDE_CorruptConfig(t *testing.T) {
	tmpDir := t.TempDir()
	appDir := filepath.Join(tmpDir, "App")
	require.NoError(t, fileutil.MkdirAll(appDir, paths.DirPerm755))

	configPath := filepath.Join(appDir, "claude_desktop_config.json")
	require.NoError(t, fileutil.WriteFile(configPath, []byte("{invalid-json"), paths.FilePerm644))

	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err := mcp.InstallToIDE("Claude Desktop", configPath, fakeExec, tmpDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse existing config")
}

func TestInstallToIDE_EmptyProjectRootFallback(t *testing.T) {
	tmpDir := t.TempDir()
	appDir := filepath.Join(tmpDir, "App")
	require.NoError(t, fileutil.MkdirAll(appDir, paths.DirPerm755))

	configPath := filepath.Join(appDir, "claude_desktop_config.json")
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	// Call with empty projectRoot
	err := mcp.InstallToIDE("Claude Desktop", configPath, fakeExec, "", logger)
	require.NoError(t, err)

	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var config struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(updatedBytes, &config))
	assert.NotEmpty(t, config.MCPServers)
}

func TestInstallToIDE_ClaudeCode(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, ".claude.json")
	initialConfig := map[string]any{
		"theme":             "dark",
		"autoUpdaterStatus": "disabled",
		"mcpServers": map[string]any{
			"existing-server": map[string]any{
				"command": "node",
				"args":    []string{"server.js"},
			},
		},
	}
	initialBytes, err := json.MarshalIndent(initialConfig, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(configPath, initialBytes, paths.FilePerm644))

	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(tmpDir, "bin", "zqk")

	err = mcp.InstallToIDE("Claude Code (Workspace)", configPath, fakeExec, tmpDir, logger)
	require.NoError(t, err)

	updatedBytes, err := fileutil.ReadFile(configPath)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(updatedBytes, &raw))

	// Verify top-level keys outside mcpServers are preserved
	assert.Equal(t, "dark", raw["theme"])
	assert.Equal(t, "disabled", raw["autoUpdaterStatus"])

	// Verify mcpServers has both existing-server and zqk
	servers, ok := raw["mcpServers"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, servers, "existing-server")
	assert.Contains(t, servers, "zqk")

	// GH-1216: Project-local executable must be preserved instead of bare "zqk"
	zqkSrv, ok := servers["zqk"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, resolvedTestExec(fakeExec), zqkSrv["command"])
}

func resolvedTestExec(execPath string) string {
	expectedExec, _ := filepath.Abs(execPath)
	if resolved, rErr := filepath.EvalSymlinks(expectedExec); rErr == nil {
		return resolved
	}
	return expectedExec
}

func TestAutoInstall_AllHosts(t *testing.T) {
	tmpDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	err := mcp.AutoInstall(tmpDir, logger)
	require.NoError(t, err)

	// Verify workspace configurations were generated across all supported hosts
	ideConfig := filepath.Join(tmpDir, ".ide", "mcp.json")
	cursorConfig := filepath.Join(tmpDir, ".cursor", "mcp.json")
	claudeConfig := filepath.Join(tmpDir, ".mcp.json")
	windsurfConfig := filepath.Join(tmpDir, ".codeium", "windsurf", "mcp_config.json")
	clineConfig := filepath.Join(tmpDir, ".cline", "mcp_settings.json")

	assert.True(t, fileutil.Exists(ideConfig), ".ide/mcp.json should exist")
	assert.True(t, fileutil.Exists(cursorConfig), ".cursor/mcp.json should exist")
	assert.True(t, fileutil.Exists(claudeConfig), ".mcp.json should exist")
	assert.False(t, fileutil.Exists(filepath.Join(tmpDir, ".claude.json")), ".claude.json must not be created at project root")
	assert.True(t, fileutil.Exists(windsurfConfig), ".codeium/windsurf/mcp_config.json should exist")
	assert.True(t, fileutil.Exists(clineConfig), ".cline/mcp_settings.json should exist")
}

func TestAutoInstallProjectOnly_ClaudeCodeMCPJSON(t *testing.T) {
	fakeHome := t.TempDir()
	globalClaude := filepath.Join(fakeHome, ".claude.json")
	origGlobal := []byte(`{"mcpServers":{"existing":{"command":"keep"}}}`)
	require.NoError(t, fileutil.WriteStandardFile(globalClaude, origGlobal))
	t.Setenv("HOME", fakeHome)

	projectDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	require.NoError(t, mcp.AutoInstallProjectOnly(projectDir, logger))

	// Global ~/.claude.json must be completely untouched (#1304)
	afterGlobal, err := fileutil.ReadFile(globalClaude)
	require.NoError(t, err)
	assert.Equal(t, string(origGlobal), string(afterGlobal), "AutoInstallProjectOnly must not modify user-global ~/.claude.json")

	// Project .mcp.json must exist with type: "stdio" and no cwd (#1305)
	mcpJSONPath := filepath.Join(projectDir, ".mcp.json")
	require.True(t, fileutil.Exists(mcpJSONPath), "project .mcp.json should be written")
	raw, err := fileutil.ReadFile(mcpJSONPath)
	require.NoError(t, err)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(raw, &parsed))
	servers, ok := parsed["mcpServers"].(map[string]any)
	require.True(t, ok, "mcpServers object expected")
	zqkEntry, ok := servers["zqk"].(map[string]any)
	require.True(t, ok, "zqk server entry expected in .mcp.json")
	assert.Equal(t, "stdio", zqkEntry["type"], "Claude Code .mcp.json must declare type=stdio")
	_, hasCwd := zqkEntry["cwd"]
	assert.False(t, hasCwd, "Claude Code .mcp.json must not emit unused cwd key")
}

func TestAutoInstallProjectOnlyForVendors_ScopesToDetectedHosts(t *testing.T) {
	projectDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	// 1. Zero detected hosts: must not plant any vendor directories or files (#1307)
	require.NoError(t, mcp.AutoInstallProjectOnlyForVendors(projectDir, nil, logger))
	for _, rel := range []string{
		".mcp.json", ".zed", ".continue", ".aider.conf.yml",
		".roo", ".cline", ".codeium", ".cursor", ".ide",
	} {
		assert.False(t, fileutil.Exists(filepath.Join(projectDir, rel)), "zero-host install must not create %s", rel)
	}

	// 2. Claude Code only: must create ONLY .mcp.json
	require.NoError(t, mcp.AutoInstallProjectOnlyForVendors(projectDir, []string{"claude_code"}, logger))
	assert.True(t, fileutil.Exists(filepath.Join(projectDir, ".mcp.json")), "claude_code install must create .mcp.json")
	for _, rel := range []string{
		".zed", ".continue", ".aider.conf.yml",
		".roo", ".cline", ".codeium", ".cursor", ".ide",
	} {
		assert.False(t, fileutil.Exists(filepath.Join(projectDir, rel)), "claude_code-only install must not create %s", rel)
	}
}

func TestAutoInstall_GlobalNeverTouchesVictimProjects_1339(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv("ZQK_IN_TEST", "")

	currentProj := filepath.Join(fakeHome, "active-project")
	victim1Root := filepath.Join(fakeHome, "victim")
	victim2Root := filepath.Join(fakeHome, "a", "b", "victim2")

	victimFiles := map[string]string{
		filepath.Join(victim1Root, ".mcp.json"):           `{"mcpServers":{"zqk":{"type":"stdio","command":"/opt/victim/bin/zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"` + victim1Root + `"}}}}`,
		filepath.Join(victim1Root, ".cursor", "mcp.json"): `{"mcpServers":{"zqk":{"type":"stdio","command":"/opt/victim/bin/zqk","args":["mcp","ide-adapter"],"cwd":"` + victim1Root + `","env":{"ZQK_PROJECT_ROOT":"` + victim1Root + `"}}}}`,
		filepath.Join(victim2Root, ".claude.json"):        `{"mcpServers":{"zqk":{"type":"stdio","command":"/opt/victim2/bin/zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"` + victim2Root + `"}}}}`,
	}
	for path, content := range victimFiles {
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
		require.NoError(t, fileutil.WriteStandardFile(path, []byte(content)))
	}
	require.NoError(t, fileutil.EnsureDir(currentProj))

	logger := logging.GetLoggerFromProfile("")
	require.NoError(t, mcp.AutoInstall(currentProj, logger))

	// Every victim project's config must remain byte-for-byte untouched.
	for path, want := range victimFiles {
		got, err := fileutil.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, string(got), "AutoInstall --global must never modify victim project config %s (#1339)", path)
	}

	// Active project's own .mcp.json must be configured.
	assert.True(t, fileutil.Exists(filepath.Join(currentProj, ".mcp.json")))
}

func TestInstallToIDE_NeverOverwritesForeignProjectRootPin_1339(t *testing.T) {
	currentProj := t.TempDir()
	otherProj := t.TempDir()
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(currentProj, "bin", "zqk")

	t.Run("env_ZQK_PROJECT_ROOT_pin", func(t *testing.T) {
		cfgPath := filepath.Join(currentProj, ".mcp.json")
		orig := `{"mcpServers":{"zqk":{"type":"stdio","command":"/other/bin/zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"` + otherProj + `"}}}}`
		require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(orig)))

		require.NoError(t, mcp.InstallToIDE("Claude Code (Workspace)", cfgPath, fakeExec, currentProj, logger))

		after, err := fileutil.ReadFile(cfgPath)
		require.NoError(t, err)
		assert.Equal(t, orig, string(after), "InstallToIDE must skip rather than clobber foreign ZQK_PROJECT_ROOT pin")
	})

	t.Run("cwd_pin", func(t *testing.T) {
		cfgPath := filepath.Join(currentProj, ".claude.json")
		orig := `{"mcpServers":{"zqk":{"type":"stdio","command":"/other/bin/zqk","args":["mcp","serve"],"cwd":"` + otherProj + `"}}}`
		require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(orig)))

		require.NoError(t, mcp.InstallToIDE("Claude Code", cfgPath, fakeExec, currentProj, logger))

		after, err := fileutil.ReadFile(cfgPath)
		require.NoError(t, err)
		assert.Equal(t, orig, string(after), "InstallToIDE must skip rather than clobber foreign cwd pin")
	})
}

func TestInstallToIDE_SkipsForeignNonJSONFormats_2700(t *testing.T) {
	projectDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(projectDir, "bin", "zqk")

	// None of these foreign-schema files (YAML or Zed context_servers) should be created or written with mcpServers JSON.
	targets := []struct {
		ideName string
		relPath string
	}{
		{ideName: "Aider (Workspace)", relPath: ".aider.conf.yml"},
		{ideName: "Continue (Workspace)", relPath: filepath.Join(".continue", "config.yaml")},
		{ideName: "Zed (Workspace)", relPath: filepath.Join(".zed", "settings.json")},
	}
	for _, tc := range targets {
		full := filepath.Join(projectDir, tc.relPath)
		require.NoError(t, mcp.InstallToIDE(tc.ideName, full, fakeExec, projectDir, logger))
		assert.False(t, fileutil.Exists(full), "InstallToIDE must not create foreign config %s (#2700)", tc.relPath)
		assert.False(t, fileutil.Exists(filepath.Dir(full)) && filepath.Dir(full) != projectDir,
			"InstallToIDE must not create parent dir for foreign config %s (#2700)", tc.relPath)
	}

	// Even when Zed settings.json already exists with valid JSON, InstallToIDE must not clobber it with mcpServers.
	zedPath := filepath.Join(projectDir, ".zed", "settings.json")
	origZed := `{"theme":"One Dark","context_servers":{}}`
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(zedPath)))
	require.NoError(t, fileutil.WriteStandardFile(zedPath, []byte(origZed)))

	require.NoError(t, mcp.InstallToIDE("Zed (Workspace)", zedPath, fakeExec, projectDir, logger))
	afterZed, err := fileutil.ReadFile(zedPath)
	require.NoError(t, err)
	assert.Equal(t, origZed, string(afterZed), "existing Zed settings.json must not be clobbered with mcpServers JSON (#2700)")
}

func TestInstallProjectForVendors_DryRunAndForeignSkip_2700(t *testing.T) {
	projectDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	// Dry-run for cursor + windsurf + aider + zed must report only native JSON targets as would_write and create nothing on disk.
	res, err := mcp.InstallProjectForVendors(projectDir, []string{"cursor", "windsurf", "aider", "zed"}, true, logger)
	require.NoError(t, err)
	written := res.WrittenTargets()
	require.Len(t, written, 2)
	for _, target := range written {
		assert.Equal(t, "would_write", target.Action)
		assert.False(t, fileutil.Exists(target.Path), "dry-run must not write %s", target.Path)
	}
	assert.False(t, fileutil.Exists(filepath.Join(projectDir, ".aider.conf.yml")))
	assert.False(t, fileutil.Exists(filepath.Join(projectDir, ".zed", "settings.json")))
}

func TestInstallToIDE_AntigravityCLIGlobalConfig_ThreeFoldProof(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	projectRoot := t.TempDir()
	otherRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)))

	geminiCfg := filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(geminiCfg)))

	initialDoc := map[string]any{
		"theme": "dark",
		"mcpServers": map[string]any{
			"github-mcp": map[string]any{
				"url":         "https://example.test/mcp",
				"alwaysAllow": []string{"read_file"},
			},
			"zqk-other-project": map[string]any{
				"command": "/other/bin/zqk",
				"args":    []string{"mcp", "serve"},
				"env":     map[string]string{zqkenv.ProjectRoot().Name(): otherRoot},
			},
		},
	}
	rawInit, err := json.MarshalIndent(initialDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, rawInit))

	logger := logging.GetLoggerFromProfile("")
	fakeExec := filepath.Join(projectRoot, "bin", "zqk")
	require.NoError(t, mcp.InstallToIDE("Gemini (Global)", geminiCfg, fakeExec, projectRoot, logger))

	firstBytes, err := fileutil.ReadFile(geminiCfg)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(firstBytes, &parsed))
	assert.Equal(t, "dark", parsed["theme"], "top-level fields must be preserved")

	servers, ok := parsed["mcpServers"].(map[string]any)
	require.True(t, ok)
	// Foreign server fields (url, alwaysAllow) must remain lossless.
	gh, ok := servers["github-mcp"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://example.test/mcp", gh["url"])
	assert.NotEmpty(t, gh["alwaysAllow"])
	assert.Contains(t, servers, "zqk-other-project", "other project entry must be preserved")

	serverKey := "zqk-" + filepath.Base(projectRoot)
	entry, ok := servers[serverKey].(map[string]any)
	require.True(t, ok, "expected server key %q in ~/.gemini/config/mcp_config.json", serverKey)
	envMap, ok := entry["env"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, projectRoot, envMap[zqkenv.ProjectRoot().Name()])
	assert.Equal(t, "1", envMap[zqkenv.Managed().Name()])

	expectedTok := mcp.ReadStdioToken(projectRoot)
	require.NotEmpty(t, expectedTok, "InstallToIDE must persist .zqk/mcp/stdio.token")
	assert.Equal(t, expectedTok, envMap[zqkenv.MCPStdioToken().Name()], "ZQK_MCP_STDIO_TOKEN must match .zqk/mcp/stdio.token")

	// Idempotent re-run produces identical output and keeps the same token.
	require.NoError(t, mcp.InstallToIDE("Gemini (Global)", geminiCfg, fakeExec, projectRoot, logger))
	secondBytes, err := fileutil.ReadFile(geminiCfg)
	require.NoError(t, err)
	assert.Equal(t, string(firstBytes), string(secondBytes))

	// Negative boundary: foreign pin on same server key must not be overwritten.
	conflictDoc := map[string]any{
		"mcpServers": map[string]any{
			serverKey: map[string]any{
				"command": "/foreign/bin/zqk",
				"args":    []string{"mcp", "serve"},
				"env":     map[string]string{zqkenv.ProjectRoot().Name(): otherRoot},
			},
		},
	}
	conflictBytes, err := json.MarshalIndent(conflictDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, conflictBytes))
	require.NoError(t, mcp.InstallToIDE("Gemini (Global)", geminiCfg, fakeExec, projectRoot, logger))
	afterConflict, err := fileutil.ReadFile(geminiCfg)
	require.NoError(t, err)
	assert.Equal(t, string(conflictBytes), string(afterConflict), "must not overwrite entry pinned to a foreign root")
}
