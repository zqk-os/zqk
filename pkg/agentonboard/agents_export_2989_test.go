package agentonboard

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExportHostAgents_CollectsAllWriteFailures_2989(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 555 write denials require non-root POSIX")
	}

	root := t.TempDir()
	seedTestProcessPersonasAndSkills(t, root)

	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.MkdirAll(agentsDir, 0o755))
	require.NoError(t, fileutil.Chmod(agentsDir, 0o555))
	t.Cleanup(func() { _ = fileutil.Chmod(agentsDir, 0o755) })

	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.Error(t, err)
	require.NotNil(t, res)
	assert.GreaterOrEqual(t, len(res.Failed), 2, "must collect more than the first blocked agent write")
	assert.Empty(t, res.Written)

	joined := strings.Join(res.Failed, "\n")
	assert.Contains(t, joined, "write agent file")
	// Seeded fixture has four approved personas — every write should be attempted.
	assert.Equal(t, 4, len(res.Failed), "expected one failure per approved persona write")
	assert.Equal(t, strings.Join(res.Failed, "; "), err.Error())
}

func TestLooksLikeSandboxOrEPERM_2989(t *testing.T) {
	t.Parallel()
	assert.True(t, LooksLikeSandboxOrEPERM("open .mcp.json: operation not permitted"))
	assert.True(t, LooksLikeSandboxOrEPERM("EPERM: sandbox denied write"))
	assert.False(t, LooksLikeSandboxOrEPERM("permission denied (.claude/settings.json)"))
	assert.Contains(t, hostIntegrationRecoveryStep("operation not permitted"), paths.CLIUsage("system", "agent-onboard"))
}
