package mcp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPruneCmd_JSONAndDryRun(t *testing.T) {
	fakeHome := testutil.IsolateHome(t)
	deadRoot := filepath.Join(t.TempDir(), "gone")

	geminiCfg := filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(geminiCfg)))
	doc := `{"mcpServers":{"zqk-stale":{"command":"zqk","args":["mcp","serve"],"env":{"ZQK_MANAGED":"1","ZQK_PROJECT_ROOT":"` + deadRoot + `"}}}}`
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, []byte(doc)))

	var out bytes.Buffer
	cmd := NewPruneCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--global", "--dry-run", "-f", "json"})
	require.NoError(t, cmd.Execute())

	var rep mcppkg.PruneReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &rep), "stdout must be pure valid JSON: %s", out.String())
	assert.True(t, rep.DryRun)
	assert.True(t, rep.Global)
	assert.Equal(t, 1, rep.PrunedCount)
	require.Len(t, rep.Pruned, 1)
	assert.Equal(t, "zqk-stale", rep.Pruned[0].ServerKey)
}
