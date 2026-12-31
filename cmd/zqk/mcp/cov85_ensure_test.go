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
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// cov85EnsureRun is an isolated project root plus a live TCP listener for `mcp ensure --tcp` to adopt.
type cov85EnsureRun struct {
	root string
	addr string
	port string
}

func newCov85EnsureRun(t *testing.T) cov85EnsureRun {
	t.Helper()
	projectRoot := t.TempDir()
	testutil.RegisterMCPDaemonCleanup(t, projectRoot)
	testutil.IsolateHome(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, ln.Close()) })
	addr := ln.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	return cov85EnsureRun{root: projectRoot, addr: addr, port: port}
}

func (r cov85EnsureRun) execute() error {
	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", r.addr})
	return cmd.Execute()
}

func (r cov85EnsureRun) pidRecorded() bool {
	return fileutil.Exists(mcpDaemonPIDPath(r.root, r.port))
}

func TestCov85Ensure_GitignoreUnreadableFailsBeforeProbe(t *testing.T) {
	r := newCov85EnsureRun(t)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(r.root, ".gitignore")))

	require.ErrorContains(t, r.execute(), "read .gitignore")
	assert.False(t, r.pidRecorded(), "ensure must stop before probing the daemon")
}

func TestCov85Ensure_MalformedWorkspaceIDEConfigFails(t *testing.T) {
	r := newCov85EnsureRun(t)
	cursorCfg := filepath.Join(r.root, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorCfg)))
	require.NoError(t, fileutil.WriteStandardFile(cursorCfg, []byte("{not json")))

	require.ErrorContains(t, r.execute(), "parse IDE MCP config")
	assert.False(t, fileutil.Exists(filepath.Join(r.root, ".gitignore")), "gitignore hygiene runs after IDE sync")
	assert.False(t, r.pidRecorded(), "a failed IDE sync must not record a daemon PID")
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
	r := newCov85EnsureRun(t)
	tokenPath := filepath.Join(paths.MCPDirPath(r.root), "stdio.token")
	require.NoError(t, fileutil.EnsureDir(tokenPath))

	require.NoError(t, r.execute())

	assert.True(t, fileutil.Exists(filepath.Join(r.root, ".gitignore")))
	tokenInfo, err := os.Stat(tokenPath)
	require.NoError(t, err)
	assert.True(t, tokenInfo.IsDir(), "ensure must not replace a stdio.token it cannot write")
	pid, ok := readPIDFile(mcpDaemonPIDPath(r.root, r.port))
	require.True(t, ok, "listening daemon PID should be recorded")
	assert.Equal(t, os.Getpid(), pid)
}

func TestCov85Ensure_InvalidTCPAndSymlinkWarnWithPIDWriteErr(t *testing.T) {
	r := newCov85EnsureRun(t)

	badCmd := NewEnsureCmd()
	badCmd.SetArgs([]string{"--tcp", "not-a-host-port"})
	require.ErrorContains(t, badCmd.Execute(), "invalid --tcp address")

	// Block the role symlink directory with a regular file so EnsureMCPIDERoleSymlinks logs a warning,
	// and block the daemon PID file with a directory so writePIDFile logs a warning.
	require.NoError(t, fileutil.WriteStandardFile(filepath.Dir(mcppkg.MCPRoleBinPath(r.root, mcppkg.MCPRoleIDEAdapter)), []byte("not-a-dir")))
	require.NoError(t, fileutil.EnsureDir(mcpDaemonPIDPath(r.root, r.port)))
	require.NoError(t, r.execute())
}

func TestCov85StartMCPDaemonProcess_RoleSymlinkAndReadyListener(t *testing.T) {
	r := newCov85EnsureRun(t)
	rolePath := mcppkg.MCPRoleBinPath(r.root, mcppkg.MCPRoleDaemon)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(rolePath)))
	require.NoError(t, fileutil.WriteExecutableFile(rolePath, []byte("#!/bin/sh\nexit 0\n")))

	// Block PID file with a directory to exercise the post-start writePIDFile warning path.
	pidFile := mcpDaemonPIDPath(r.root, r.port)
	require.NoError(t, fileutil.EnsureDir(pidFile))

	err := startMCPDaemonProcess(mcpDaemonTarget{
		addr:        r.addr,
		port:        r.port,
		projectRoot: r.root,
		pidFile:     pidFile,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP)),
	}, filepath.Join(r.root, "unused-bin"))
	require.NoError(t, err)
	assert.True(t, fileutil.Exists(mcpDaemonLogPath(r.root, r.port)))
}
