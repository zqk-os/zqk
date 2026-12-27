package mcp

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newCov85EnsureProject(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	testutil.RegisterMCPDaemonCleanup(t, projectRoot)
	testutil.IsolateHome(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)))
	return projectRoot
}

func cov85Listen(t *testing.T) (addr, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, ln.Close()) })
	addr = ln.Addr().String()
	_, port, err = net.SplitHostPort(addr)
	require.NoError(t, err)
	return addr, port
}

func TestCov85Ensure_GitignoreUnreadableFailsBeforeProbe(t *testing.T) {
	projectRoot := newCov85EnsureProject(t)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, ".gitignore")))
	addr, port := cov85Listen(t)

	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", addr})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read .gitignore")
	assert.False(t, fileutil.Exists(mcpDaemonPIDPath(projectRoot, port)), "ensure must stop before probing the daemon")
}

func TestCov85Ensure_MalformedWorkspaceIDEConfigFails(t *testing.T) {
	projectRoot := newCov85EnsureProject(t)
	cursorCfg := filepath.Join(projectRoot, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorCfg)))
	require.NoError(t, fileutil.WriteStandardFile(cursorCfg, []byte("{not json")))
	addr, port := cov85Listen(t)

	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", addr})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse IDE MCP config")
	assert.False(t, fileutil.Exists(filepath.Join(projectRoot, ".gitignore")), "gitignore hygiene runs after IDE sync")
	assert.False(t, fileutil.Exists(mcpDaemonPIDPath(projectRoot, port)))
}

func TestCov85StartMCPDaemonProcess_LogDirBlockedAndMissingBinary(t *testing.T) {
	projectRoot := t.TempDir()
	logsDir := paths.LogsDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(logsDir)))
	require.NoError(t, fileutil.WriteStandardFile(logsDir, []byte("not a directory")))
	pidFile := mcpDaemonPIDPath(projectRoot, "59993")

	err := startMCPDaemonProcess(mcpDaemonTarget{
		addr:        "127.0.0.1:59993",
		port:        "59993",
		projectRoot: projectRoot,
		pidFile:     pidFile,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP)),
	}, filepath.Join(projectRoot, "missing-zqk"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start daemon")
	assert.False(t, fileutil.Exists(pidFile))
}

func TestCov85Ensure_StdioTokenFailureStillAdoptsListeningDaemon(t *testing.T) {
	projectRoot := newCov85EnsureProject(t)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(paths.MCPDirPath(projectRoot), "stdio.token")))
	addr, port := cov85Listen(t)

	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", addr})
	require.NoError(t, cmd.Execute())

	assert.True(t, fileutil.Exists(filepath.Join(projectRoot, ".gitignore")))
	tokenInfo, err := os.Stat(filepath.Join(paths.MCPDirPath(projectRoot), "stdio.token"))
	require.NoError(t, err)
	assert.True(t, tokenInfo.IsDir(), "ensure must not replace a stdio.token it cannot write")
	pid, ok := readPIDFile(mcpDaemonPIDPath(projectRoot, port))
	require.True(t, ok, "listening daemon PID should be recorded")
	assert.Equal(t, os.Getpid(), pid)
}
