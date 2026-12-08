package mcp

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveMCPInstallVendorIDs_DetectedHostsOnly(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".claude"), paths.DirPerm755))

	assert.Equal(t, []string{"claude_code"}, resolveMCPInstallVendorIDs(root, ""))
}

func TestResolveMCPInstallVendorIDs_ExplicitHostsOverrideDetection(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".claude"), paths.DirPerm755))

	assert.Equal(t, []string{"ide", "windsurf"}, resolveMCPInstallVendorIDs(root, "windsurf, ide,windsurf"))
}
