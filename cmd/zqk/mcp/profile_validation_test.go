package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpcore "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestServeCmd_RejectsInvalidZQKMCPProfileEnv(t *testing.T) {
	t.Setenv(zqkenv.MCPProfile().Name(), "bogus")

	cmd := NewServeCmd()
	require.NotNil(t, cmd.PreRunE)

	err := cmd.PreRunE(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
	assert.Contains(t, err.Error(), mcpcore.ToolProfileMinimal)
	assert.Contains(t, err.Error(), mcpcore.ToolProfileKernel)
	assert.Contains(t, err.Error(), mcpcore.ToolProfileFull)
}
