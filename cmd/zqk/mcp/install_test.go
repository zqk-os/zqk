package mcp

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInstallCmd_Metadata(t *testing.T) {
	cmd := NewInstallCmd()
	require.NotNil(t, cmd)
	require.Equal(t, "install", cmd.Use)
	require.NotNil(t, cmd.Flags().Lookup("host"))
	require.NotNil(t, cmd.Flags().Lookup("dry-run"))
	require.NotNil(t, cmd.Flags().Lookup("all"))
}

func TestInstallCmd_RunInProject_ScopesToDetectedHosts_2700(t *testing.T) {
	tempRoot := t.TempDir()
	opts := testkit.TempProjectTeardown(tempRoot, nil)
	opts.SkipWaitWAL = false
	testkit.RegisterStandardTeardown(t, opts)
	t.Setenv(zqkenv.ProjectRoot().Name(), tempRoot)

	// Simulate a Claude Code project (only .claude/ marker present).
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tempRoot, ".claude")))
	detectedBefore := agentonboard.DetectVendors(tempRoot)

	cmd := NewInstallCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)

	err := cmd.Execute()
	require.NoError(t, err)

	out := outBuf.String()
	require.Contains(t, out, ".mcp.json")
	require.Contains(t, out, "✓ ZQK MCP server configuration applied")

	// Only .mcp.json should be created; unused editors must NOT be scaffolded (#2700).
	assert.True(t, fileutil.Exists(filepath.Join(tempRoot, ".mcp.json")))
	for _, stray := range []string{
		".aider.conf.yml",
		filepath.Join(".cline", "mcp_settings.json"),
		filepath.Join(".codeium", "windsurf", "mcp_config.json"),
		filepath.Join(".continue", "config.yaml"),
		filepath.Join(".cursor", "mcp.json"),
		filepath.Join(".ide", "mcp.json"),
		filepath.Join(".roo", "mcp.json"),
		filepath.Join(".zed", "settings.json"),
	} {
		assert.False(t, fileutil.Exists(filepath.Join(tempRoot, stray)), "default mcp install must not create stray %s (#2700)", stray)
	}

	// Vendor detection count must not inflate after `zqk mcp install` (#2700).
	detectedAfter := agentonboard.DetectVendors(tempRoot)
	assert.Equal(t, len(detectedBefore), len(detectedAfter), "mcp install must not inflate detected host count")
}

func TestInstallCmd_HostFlagAndDryRun_2700(t *testing.T) {
	tempRoot := t.TempDir()
	opts := testkit.TempProjectTeardown(tempRoot, nil)
	opts.SkipWaitWAL = false
	testkit.RegisterStandardTeardown(t, opts)
	t.Setenv(zqkenv.ProjectRoot().Name(), tempRoot)

	// 1. Dry-run with --host cursor,windsurf creates nothing on disk and lists both files.
	dryCmd := NewInstallCmd()
	var dryBuf bytes.Buffer
	dryCmd.SetOut(&dryBuf)
	dryCmd.SetErr(&dryBuf)
	dryCmd.SetArgs([]string{"--host", "cursor,windsurf", "--dry-run"})
	require.NoError(t, dryCmd.Execute())

	dryOut := dryBuf.String()
	assert.Contains(t, dryOut, ".cursor/mcp.json")
	assert.Contains(t, dryOut, ".codeium/windsurf/mcp_config.json")
	assert.Contains(t, dryOut, "Dry run:")
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".cursor", "mcp.json")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".codeium", "windsurf", "mcp_config.json")))

	// 2. Real run with --host cursor,windsurf writes only those two files.
	cmd := NewInstallCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"--host", "cursor,windsurf"})
	require.NoError(t, cmd.Execute())

	assert.True(t, fileutil.Exists(filepath.Join(tempRoot, ".cursor", "mcp.json")))
	assert.True(t, fileutil.Exists(filepath.Join(tempRoot, ".codeium", "windsurf", "mcp_config.json")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".mcp.json")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".aider.conf.yml")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".zed", "settings.json")))
}

func TestInstallCmd_ZeroDetectedHostsWritesNothing_2700(t *testing.T) {
	tempRoot := t.TempDir()
	opts := testkit.TempProjectTeardown(tempRoot, nil)
	opts.SkipWaitWAL = false
	testkit.RegisterStandardTeardown(t, opts)
	t.Setenv(zqkenv.ProjectRoot().Name(), tempRoot)
	t.Setenv("CLAUDECODE", "")

	cmd := NewInstallCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	require.NoError(t, cmd.Execute())

	assert.Contains(t, outBuf.String(), "No supported MCP host configurations detected")
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".cursor", "mcp.json")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".ide", "mcp.json")))
	assert.False(t, fileutil.Exists(filepath.Join(tempRoot, ".mcp.json")))
}

func TestInstallCmd_OutsideProject(t *testing.T) {
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	cmd := NewInstallCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)

	emptyDir := t.TempDir()
	origWd, _ := fileutil.Getwd()
	defer func() { _ = fileutil.Chdir(origWd) }()
	_ = fileutil.Chdir(emptyDir)

	err := cmd.Execute()
	if err != nil {
		require.Contains(t, err.Error(), "must be run inside a project")
	}
}
