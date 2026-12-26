package mcp_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func writeFakeMCPServerScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake MCP server test runs on unix")
	}
	scriptPath := filepath.Join(dir, name)
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(body), 0o755))
	return scriptPath
}

func writeClaudeMCPJSON(t *testing.T, projectRoot, cmdPath, pinnedRoot string, args []string, serverType string) string {
	t.Helper()
	cfgPath := filepath.Join(projectRoot, ".mcp.json")
	doc := map[string]any{
		"mcpServers": map[string]any{
			brand.ExecutableName(): map[string]any{
				"type":    serverType,
				"command": cmdPath,
				"args":    args,
				"env": map[string]any{
					zqkenv.ProjectRoot().Name(): pinnedRoot,
				},
			},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, b))
	return cfgPath
}

func TestRunDoctor_ValidConfigAndPipelinedProbes(t *testing.T) {
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	// Fake MCP server that consumes 3 pipelined JSON-RPC lines and replies to id=1 and id=2.
	script := `#!/bin/sh
read line1
read line2
read line3
printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"test-mcp","version":"0.9.0"},"capabilities":{"tools":{}}}}\n'
printf '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"tool_a"},{"name":"tool_b"}]}}\n'
`
	fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
	writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

	rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		HomeDir:      fakeHome,
		Host:         nodesovereignty.HostClaudeCode,
		Probes:       3,
		ProbesSet:    true,
		ProbeTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	assert.True(t, rep.OK, "expected doctor to pass: %+v", rep)
	assert.Equal(t, nodesovereignty.HostClaudeCode, rep.Host)
	assert.Equal(t, 2, rep.ToolCount)
	assert.Greater(t, rep.SchemaBytes, 0, "expected positive schema_bytes in doctor report")
	assert.Equal(t, rep.SchemaBytes/4, rep.EstimatedTokens, "expected estimated_tokens = schema_bytes / 4")
	assert.Len(t, rep.Probes, 3)
	for i, p := range rep.Probes {
		assert.Equal(t, i+1, p.ProbeIndex)
		assert.True(t, p.OK, "probe %d failed: %s", p.ProbeIndex, p.Error)
		assert.Equal(t, 2, p.ToolCount)
		assert.Greater(t, p.SchemaBytes, 0)
		assert.Equal(t, p.SchemaBytes/4, p.EstimatedTokens)
		assert.Equal(t, "test-mcp", p.ServerName)
	}
}

func TestRunDoctor_FailsClosedOnProbeDropAndPollution(t *testing.T) {
	t.Run("drops_before_tools_list", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		script := `#!/bin/sh
read line1
printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"drop-mcp","version":"0.1.0"}}}\n'
exit 0
`
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:  projectRoot,
			HomeDir:      fakeHome,
			Host:         nodesovereignty.HostClaudeCode,
			Probes:       2,
			ProbesSet:    true,
			ProbeTimeout: 5 * time.Second,
		})
		require.NoError(t, err)
		assert.False(t, rep.OK)
		require.Len(t, rep.Probes, 2)
		assert.False(t, rep.Probes[0].OK)
		assert.Contains(t, rep.Probes[0].Error, "closed stdio")
	})

	t.Run("non_json_stdout_pollution", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		script := `#!/bin/sh
echo "DEBUG banner breaking stdio"
`
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:  projectRoot,
			HomeDir:      fakeHome,
			Host:         nodesovereignty.HostClaudeCode,
			Probes:       1,
			ProbesSet:    true,
			ProbeTimeout: 5 * time.Second,
		})
		require.NoError(t, err)
		assert.False(t, rep.OK)
		require.Len(t, rep.Probes, 1)
		assert.False(t, rep.Probes[0].OK)
		assert.Contains(t, rep.Probes[0].Error, "non-JSON stdout pollution")
	})

	t.Run("interleaved_json_rpc_frames", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		script := `#!/bin/sh
printf '{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"test-mcp","version":"0.9.0"}}}{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}\n'
`
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:  projectRoot,
			HomeDir:      fakeHome,
			Host:         nodesovereignty.HostClaudeCode,
			Probes:       1,
			ProbesSet:    true,
			ProbeTimeout: 5 * time.Second,
		})
		require.NoError(t, err)
		assert.False(t, rep.OK)
		require.Len(t, rep.Probes, 1)
		assert.False(t, rep.Probes[0].OK)
		assert.Contains(t, rep.Probes[0].Error, "interleaved JSON-RPC frames")
		assert.NotContains(t, rep.Probes[0].Error, "non-JSON stdout pollution")
	})

	t.Run("truncated_single_json_object", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		script := `#!/bin/sh
printf '{"jsonrpc":"2.0","id":1,"result":{"serverInfo":\n'
`
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:  projectRoot,
			HomeDir:      fakeHome,
			Host:         nodesovereignty.HostClaudeCode,
			Probes:       1,
			ProbesSet:    true,
			ProbeTimeout: 5 * time.Second,
		})
		require.NoError(t, err)
		assert.False(t, rep.OK)
		require.Len(t, rep.Probes, 1)
		assert.False(t, rep.Probes[0].OK)
		assert.Contains(t, rep.Probes[0].Error, "non-JSON stdout pollution")
		assert.NotContains(t, rep.Probes[0].Error, "interleaved JSON-RPC frames")
	})
}

func TestRunDoctor_ConfigShapeValidation(t *testing.T) {
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	// Bad type, missing binary, wrong args, wrong project root
	writeClaudeMCPJSON(t, projectRoot, "/nonexistent/bin/tool", "/other/project", []string{"mcp", "ide-adapter"}, "http")

	rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot: projectRoot,
		HomeDir:     fakeHome,
		Host:        nodesovereignty.HostClaudeCode,
		Probes:      0,
		ProbesSet:   true,
	})
	require.NoError(t, err)
	assert.False(t, rep.OK)

	failedChecks := make(map[string]bool)
	for _, c := range rep.Checks {
		if c.Status == "fail" {
			failedChecks[c.Name] = true
		}
	}
	assert.True(t, failedChecks["config_type"])
	assert.True(t, failedChecks["config_command"])
	assert.True(t, failedChecks["config_args"])
	assert.True(t, failedChecks["config_project_root_env"])
}

func TestRunDoctor_CrossRootPinAudit(t *testing.T) {
	projectRoot := t.TempDir()
	otherRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), "#!/bin/sh\n")
	writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

	// Plant a foreign pin in project .cursor/mcp.json
	cursorCfg := filepath.Join(projectRoot, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorCfg)))
	require.NoError(t, fileutil.WriteStandardFile(cursorCfg, []byte(`{"mcpServers":{"zqk":{"env":{"ZQK_PROJECT_ROOT":"`+otherRoot+`"}}}}`)))

	// Plant an unrelated global ~/.cursor/mcp.json pinning otherRoot
	globalCursor := filepath.Join(fakeHome, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(globalCursor)))
	require.NoError(t, fileutil.WriteStandardFile(globalCursor, []byte(`{"mcpServers":{"zqk":{"env":{"ZQK_PROJECT_ROOT":"`+otherRoot+`"}}}}`)))

	rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot: projectRoot,
		HomeDir:     fakeHome,
		Host:        nodesovereignty.HostClaudeCode,
		Probes:      0,
		ProbesSet:   true,
	})
	require.NoError(t, err)
	assert.False(t, rep.OK, "foreign pin inside project workspace must fail doctor")
	require.Len(t, rep.CrossRootAudit.ForeignProjectPins, 1)
	assert.Equal(t, cursorCfg, rep.CrossRootAudit.ForeignProjectPins[0].Path)
	require.NotEmpty(t, rep.CrossRootAudit.HostGlobalPins)
}

func TestRunDoctor_SideEffectsGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based side-effects test runs on unix")
	}

	t.Run("clean_command_passes", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)

		globalClaude := filepath.Join(fakeHome, ".claude.json")
		require.NoError(t, fileutil.WriteStandardFile(globalClaude, []byte(`{"mcpServers":{}}`)))

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:   projectRoot,
			HomeDir:       fakeHome,
			SideEffects:   true,
			SideEffectCmd: []string{"sh", "-c", "true"},
		})
		require.NoError(t, err)
		assert.True(t, rep.OK)
		require.NotNil(t, rep.SideEffects)
		assert.True(t, rep.SideEffects.OK)
		assert.Empty(t, rep.SideEffects.Changes)
	})

	t.Run("mutating_command_fails", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)

		globalClaude := filepath.Join(fakeHome, ".claude.json")
		require.NoError(t, fileutil.WriteStandardFile(globalClaude, []byte(`{"mcpServers":{}}`)))

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:   projectRoot,
			HomeDir:       fakeHome,
			SideEffects:   true,
			SideEffectCmd: []string{"sh", "-c", `echo '{"mutated":true}' > "` + globalClaude + `"`},
		})
		require.NoError(t, err)
		assert.False(t, rep.OK)
		require.NotNil(t, rep.SideEffects)
		assert.False(t, rep.SideEffects.OK)
		require.Len(t, rep.SideEffects.Changes, 1)
		assert.Equal(t, "modified", rep.SideEffects.Changes[0].ChangeType)
		assert.Equal(t, filepath.Clean(globalClaude), rep.SideEffects.Changes[0].Path)
	})
}

func TestRunDoctor_ParentDeadlineDuringAndBeforeProbe(t *testing.T) {
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	// Fake MCP server that stalls long enough for the short parent deadline to fire.
	script := `#!/bin/sh
exec sleep 5
`
	fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
	writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

	parentCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	rep, err := mcp.RunDoctor(parentCtx, mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		HomeDir:      fakeHome,
		Host:         nodesovereignty.HostClaudeCode,
		Probes:       3,
		ProbesSet:    true,
		ProbeTimeout: 15 * time.Second,
	})
	require.NoError(t, err)
	assert.False(t, rep.OK)
	require.Len(t, rep.Probes, 3)

	// Probe #1 was in-flight when parent deadline fired: must NOT claim 15s probe timeout.
	assert.False(t, rep.Probes[0].OK)
	assert.Contains(t, rep.Probes[0].Error, "parent deadline exceeded")
	assert.NotContains(t, rep.Probes[0].Error, "probe timed out after 15s")

	// Remaining probes must be cleanly skipped rather than failing with spawn failed: context canceled.
	for _, p := range rep.Probes[1:] {
		assert.False(t, p.OK)
		assert.True(t, p.Skipped, "probe #%d should be marked skipped", p.ProbeIndex)
		assert.Equal(t, "skipped: parent deadline exceeded", p.Error)
		assert.NotContains(t, p.Error, "spawn failed")
	}
}

func TestRunDoctor_PerProbeTimeoutReportedWhenParentActive(t *testing.T) {
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	script := `#!/bin/sh
exec sleep 5
`
	fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
	writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

	rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		HomeDir:      fakeHome,
		Host:         nodesovereignty.HostClaudeCode,
		Probes:       1,
		ProbesSet:    true,
		ProbeTimeout: 150 * time.Millisecond,
	})
	require.NoError(t, err)
	assert.False(t, rep.OK)
	require.Len(t, rep.Probes, 1)
	assert.False(t, rep.Probes[0].Skipped)
	assert.Equal(t, "probe timed out after 150ms", rep.Probes[0].Error)
}

func TestRunDoctor_ClaudeCodeHostArtifacts_2701(t *testing.T) {
	t.Run("fails_when_claude_dir_exists_without_hooks_skills_agents", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, ".claude")))
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), "#!/bin/sh\nexit 0\n")
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot: projectRoot,
			HomeDir:     fakeHome,
			Host:        nodesovereignty.HostClaudeCode,
			Probes:      0,
			ProbesSet:   true,
		})
		require.NoError(t, err)
		assert.False(t, rep.OK, "doctor must fail when .claude exists without hooks/skills/agents (#2701)")

		byName := make(map[string]mcp.DoctorCheck)
		for _, c := range rep.Checks {
			byName[c.Name] = c
		}
		assert.Equal(t, "fail", byName["claude_hooks"].Status)
		assert.Equal(t, "fail", byName["claude_skills"].Status)
		assert.Equal(t, "fail", byName["claude_agents"].Status)
	})

	t.Run("passes_when_claude_hooks_skills_agents_present", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

		claudeDir := filepath.Join(projectRoot, ".claude")
		require.NoError(t, fileutil.EnsureDir(filepath.Join(claudeDir, "skills", "zqk-expert")))
		require.NoError(t, fileutil.EnsureDir(filepath.Join(claudeDir, "agents")))
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"hooks":{"SessionStart":[{"hooks":[]}]}}`)))
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(claudeDir, "agents", "zqk-tpm.md"), []byte("# TPM\n")))
		fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), "#!/bin/sh\nexit 0\n")
		writeClaudeMCPJSON(t, projectRoot, fakeBin, projectRoot, []string{"mcp", "serve"}, "stdio")

		rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot: projectRoot,
			HomeDir:     fakeHome,
			Host:        nodesovereignty.HostClaudeCode,
			Probes:      0,
			ProbesSet:   true,
		})
		require.NoError(t, err)
		assert.True(t, rep.OK, "doctor should pass when Claude hooks/skills/agents are configured: %+v", rep.Checks)

		byName := make(map[string]mcp.DoctorCheck)
		for _, c := range rep.Checks {
			byName[c.Name] = c
		}
		assert.Equal(t, "pass", byName["claude_hooks"].Status)
		assert.Equal(t, "pass", byName["claude_skills"].Status)
		assert.Equal(t, "pass", byName["claude_agents"].Status)
	})
}

func TestRunDoctor_AntigravityCLIGlobalConfig_ThreeFoldProof(t *testing.T) {
	projectRoot := t.TempDir()
	otherRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	script := `#!/bin/sh
read line1
read line2
read line3
printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"agy-mcp","version":"1.0.0"},"capabilities":{"tools":{}}}}\n'
printf '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"tool_a"}]}}\n'
`
	fakeBin := writeFakeMCPServerScript(t, filepath.Join(projectRoot, "bin"), brand.ExecutableName(), script)
	geminiCfg := filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(geminiCfg)))

	projKey := brand.ExecutableName() + "-" + filepath.Base(projectRoot)
	cfgDoc := map[string]any{
		"mcpServers": map[string]any{
			brand.ExecutableName() + "-alpha": map[string]any{
				"command": "/nonexistent/other/zqk",
				"args":    []string{"mcp", "serve"},
				"env":     map[string]any{zqkenv.ProjectRoot().Name(): otherRoot},
			},
			projKey: map[string]any{
				"command": fakeBin,
				"args":    []string{"mcp", "serve"},
				"cwd":     projectRoot,
				"env": map[string]any{
					zqkenv.ProjectRoot().Name(): projectRoot,
					zqkenv.Managed().Name():     "1",
				},
			},
		},
	}
	b, err := json.MarshalIndent(cfgDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, b))

	rep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		HomeDir:      fakeHome,
		Host:         "antigravity-cli",
		Probes:       1,
		ProbesSet:    true,
		ProbeTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	assert.True(t, rep.OK, "expected doctor to pass for ~/.gemini/config/mcp_config.json: %+v", rep)
	assert.Equal(t, nodesovereignty.HostAntigravity, rep.Host)
	assert.Equal(t, geminiCfg, rep.ConfigPath)
	assert.Equal(t, projKey, rep.ServerKey, "must select project-specific key instead of alphabetical zqk-alpha")
	require.Len(t, rep.Probes, 1)
	assert.True(t, rep.Probes[0].OK)

	foundGeminiPin := false
	for _, pin := range rep.CrossRootAudit.HostGlobalPins {
		if pin.Path == geminiCfg && pin.Label == "Gemini (Global)" {
			foundGeminiPin = true
		}
	}
	assert.True(t, foundGeminiPin, "cross-root audit must include ~/.gemini/config/mcp_config.json")

	// Negative boundary: non-stdio transport type fails config_type check.
	cfgDoc["mcpServers"].(map[string]any)[projKey].(map[string]any)["type"] = "http"
	badBytes, err := json.MarshalIndent(cfgDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, badBytes))
	badRep, err := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
		ProjectRoot: projectRoot,
		HomeDir:     fakeHome,
		Host:        "agy",
		Probes:      0,
		ProbesSet:   true,
	})
	require.NoError(t, err)
	assert.False(t, badRep.OK, "non-stdio type in ~/.gemini/config/mcp_config.json must fail closed")

	// Side-effects guard must detect mutations to ~/.gemini/config/mcp_config.json.
	if runtime.GOOS != "windows" {
		seRep, seErr := mcp.RunDoctor(context.Background(), mcp.DoctorOptions{
			ProjectRoot:   projectRoot,
			HomeDir:       fakeHome,
			SideEffects:   true,
			SideEffectCmd: []string{"sh", "-c", `echo '{"mutated":true}' > "` + geminiCfg + `"`},
		})
		require.NoError(t, seErr)
		assert.False(t, seRep.OK)
		require.NotNil(t, seRep.SideEffects)
		require.Len(t, seRep.SideEffects.Changes, 1)
		assert.Equal(t, filepath.Clean(geminiCfg), seRep.SideEffects.Changes[0].Path)
	}
}
