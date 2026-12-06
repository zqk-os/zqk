package swarm

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOpenPrivateMCPLogFile_UsesOwnerOnlyPermissions(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "mcp-stderr.log")
	f, err := openPrivateMCPLogFile(logPath)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	if runtime.GOOS != "windows" {
		info, err := fileutil.Stat(logPath)
		require.NoError(t, err)
		assert.Equal(t, paths.FilePerm600, info.Mode().Perm(), "MCP stderr log must not be group/world readable or writable")
	}
}

func TestResolveMCPLogFiles_PrivateTempDirWhenNoProjectRoot(t *testing.T) {
	t.Parallel()

	traceFile, stderrFile := resolveMCPLogFiles("")
	dir := filepath.Dir(stderrFile)
	defer func() { _ = fileutil.RemoveAll(dir) }()

	assert.Equal(t, dir, filepath.Dir(traceFile))
	assert.True(t, strings.HasPrefix(filepath.Base(dir), "zqk-mcp-logs-"), "expected private temp subdir, got %s", dir)
	if runtime.GOOS != "windows" {
		info, err := fileutil.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, paths.FilePerm700, info.Mode().Perm(), "fallback temp log dir must be owner-only 0700")
	}
}
