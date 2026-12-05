package mcp_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInstallToIDE_StampsZQKManaged(t *testing.T) {
	testutil.IsolateHome(t)
	projectRoot := t.TempDir()
	cfgPath := filepath.Join(projectRoot, ".mcp.json")
	logger := logging.GetLoggerFromProfile("system")

	err := mcp.InstallToIDE("Claude Code", cfgPath, "/usr/local/bin/zqk", projectRoot, logger)
	require.NoError(t, err)

	data, err := fileutil.ReadFile(cfgPath)
	require.NoError(t, err)

	var doc struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))
	require.NotEmpty(t, doc.MCPServers)

	for _, entry := range doc.MCPServers {
		assert.Equal(t, "1", entry.Env[zqkenv.Managed().Name()], "expected ZQK_MANAGED=1 stamp")
		assert.Empty(t, entry.Env[zqkenv.ProjectRoot().Name()], "tracked .mcp.json must stay worktree-portable without baked ZQK_PROJECT_ROOT (#1509)")
	}

	// Non-tracked IDE configs (e.g. .cursor/mcp.json) still stamp both ZQK_MANAGED and ZQK_PROJECT_ROOT.
	cursorCfg := filepath.Join(projectRoot, ".cursor", "mcp.json")
	require.NoError(t, mcp.InstallToIDE("Cursor (Workspace)", cursorCfg, "/usr/local/bin/zqk", projectRoot, logger))
	cursorData, err := fileutil.ReadFile(cursorCfg)
	require.NoError(t, err)
	var cursorDoc struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(cursorData, &cursorDoc))
	require.NotEmpty(t, cursorDoc.MCPServers)
	for _, entry := range cursorDoc.MCPServers {
		assert.Equal(t, "1", entry.Env[zqkenv.Managed().Name()], "expected ZQK_MANAGED=1 stamp")
		assert.Equal(t, projectRoot, entry.Env[zqkenv.ProjectRoot().Name()])
	}
}

func TestPruneStaleEntries_PrunesDeadPreservesLiveAndForeign(t *testing.T) {
	fakeHome := testutil.IsolateHome(t)
	liveProject := t.TempDir()
	deadManagedProject := filepath.Join(t.TempDir(), "deleted-managed-project")
	deadLegacyProject := filepath.Join(t.TempDir(), "deleted-legacy-project")
	deadForeignDir := filepath.Join(t.TempDir(), "deleted-foreign-project")

	geminiCfg := filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(geminiCfg)))

	raw := map[string]any{
		"theme": "dark",
		"mcpServers": map[string]any{
			"zqk-live": map[string]any{
				"command": "/usr/local/bin/zqk",
				"args":    []string{"mcp", "serve"},
				"env": map[string]string{
					"ZQK_MANAGED":      "1",
					"ZQK_PROJECT_ROOT": liveProject,
				},
			},
			"zqk-dead-managed": map[string]any{
				"command": "/tmp/TestInit123/zqk",
				"args":    []string{"mcp", "serve"},
				"env": map[string]string{
					"ZQK_MANAGED":      "1",
					"ZQK_PROJECT_ROOT": deadManagedProject,
				},
			},
			"zqk-dead-legacy": map[string]any{
				"command": "/tmp/TestQuickstart456/zqk",
				"args":    []string{"mcp", "ide-adapter", "--tcp", "127.0.0.1:9999"},
				"env": map[string]string{
					"ZQK_PROJECT_ROOT": deadLegacyProject,
				},
			},
			"github-mcp": map[string]any{
				"command": "npx",
				"args":    []string{"-y", "@modelcontextprotocol/server-github"},
				"cwd":     deadForeignDir,
				"env": map[string]string{
					"GITHUB_TOKEN": "redacted",
				},
			},
		},
	}
	b, err := json.MarshalIndent(raw, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, b))

	// 1. Dry-run previews pruned entries without modifying file.
	dryReport, err := mcp.PruneStaleEntries(mcp.PruneOptions{
		Global:  true,
		DryRun:  true,
		HomeDir: fakeHome,
	})
	require.NoError(t, err)
	assert.True(t, dryReport.DryRun)
	assert.Equal(t, 2, dryReport.PrunedCount)
	require.Len(t, dryReport.Pruned, 2)

	afterDry, err := fileutil.ReadFile(geminiCfg)
	require.NoError(t, err)
	assert.Contains(t, string(afterDry), "zqk-dead-managed", "dry-run must not modify file")
	assert.Contains(t, string(afterDry), "zqk-dead-legacy", "dry-run must not modify file")

	// 2. Real prune removes only dead ZQK entries and preserves live + foreign + extra top-level keys.
	report, err := mcp.PruneStaleEntries(mcp.PruneOptions{
		Global:  true,
		DryRun:  false,
		HomeDir: fakeHome,
	})
	require.NoError(t, err)
	assert.False(t, report.DryRun)
	assert.Equal(t, 2, report.PrunedCount)

	var prunedKeys []string
	for _, p := range report.Pruned {
		prunedKeys = append(prunedKeys, p.ServerKey)
	}
	assert.ElementsMatch(t, []string{"zqk-dead-managed", "zqk-dead-legacy"}, prunedKeys)

	afterPrune, err := fileutil.ReadFile(geminiCfg)
	require.NoError(t, err)

	var updated map[string]any
	require.NoError(t, json.Unmarshal(afterPrune, &updated))
	assert.Equal(t, "dark", updated["theme"], "non-mcpServers top-level fields must be preserved")

	servers, ok := updated["mcpServers"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, servers, "zqk-live", "live ZQK project entry must be preserved")
	assert.Contains(t, servers, "github-mcp", "unrelated non-ZQK MCP server must be preserved")
	assert.NotContains(t, servers, "zqk-dead-managed")
	assert.NotContains(t, servers, "zqk-dead-legacy")

	// 3. Second run is an idempotent no-op.
	secondReport, err := mcp.PruneStaleEntries(mcp.PruneOptions{
		Global:  true,
		DryRun:  false,
		HomeDir: fakeHome,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, secondReport.PrunedCount)
}
