package paths_test

import (
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func makeDeepProjectRoot(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	deep := filepath.Join(
		base,
		"very-long-workspace-segment-alpha-0123456789",
		"nested-monorepo-project-root-beta-0123456789",
	)
	require.NoError(t, fileutil.MkdirAll(deep, 0o755))
	require.Greater(t, len(deep), 90, "test project root must exceed 90 bytes")
	return deep
}

func TestResolveUnixSocketPath_ShortPathUnchanged(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	canonical := "/tmp/short-proj/.zqk/state/daemon/overseer.sock"
	require.LessOrEqual(t, len(canonical), paths.MaxUnixSocketPathBytes)

	got := paths.ResolveUnixSocketPath(canonical, "/tmp/short-proj")
	assert.Equal(t, canonical, got)
}

func TestResolveUnixSocketPath_LongPathFallsBackAndBinds(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	deepRoot := makeDeepProjectRoot(t)
	canonical := filepath.Join(deepRoot, ".zqk", "state", "daemon", "overseer.sock")
	require.Greater(t, len(canonical), paths.MaxUnixSocketPathBytes)

	resolved := paths.ResolveUnixSocketPath(canonical, deepRoot)
	t.Cleanup(func() {
		_ = fileutil.Remove(resolved)
		_ = fileutil.Remove(filepath.Dir(resolved))
	})

	assert.NotEqual(t, canonical, resolved)
	assert.LessOrEqual(t, len(resolved), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, "overseer.sock", filepath.Base(resolved))
	assert.True(t, paths.IsShortRuntimeSocketPath(resolved), "expected short runtime socket path, got %s", resolved)

	// Deterministic across repeated calls (server + client agreement)
	assert.Equal(t, resolved, paths.ResolveUnixSocketPath(canonical, deepRoot))

	// Parent dirs created with 0700 permissions
	require.NoError(t, paths.EnsureUnixSocketDir(resolved))
	info, err := fileutil.Stat(filepath.Dir(resolved))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm())

	// Actually bind and dial the resolved Unix socket on macOS/Linux
	ln, err := net.Listen("unix", resolved)
	require.NoError(t, err, "net.Listen must succeed on resolved short socket path")
	defer ln.Close()

	done := make(chan struct{})
	goroutinelabels.NewGoroutine("unix-socket-test-accept", "accept test unix socket connection").StartSimple(func() {
		defer close(done)
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			_ = conn.Close()
		}
	})

	conn, err := net.Dial("unix", resolved)
	require.NoError(t, err, "net.Dial must succeed on resolved short socket path")
	_ = conn.Close()
	<-done
}

func TestResolveUnixSocketPath_RespectsShortXDGRuntimeDir(t *testing.T) {
	shortXDG := filepath.Join("/tmp", fmt.Sprintf("zxdg-%d", time.Now().UnixNano()))
	require.NoError(t, fileutil.MkdirAll(shortXDG, 0o700))
	t.Cleanup(func() { _ = fileutil.RemoveAll(shortXDG) })
	t.Setenv("XDG_RUNTIME_DIR", shortXDG)

	deepRoot := makeDeepProjectRoot(t)
	canonical := filepath.Join(deepRoot, ".zqk", "run", "zqk-privileged-writer.sock")

	resolved := paths.ResolveUnixSocketPath(canonical, deepRoot)
	assert.True(t, strings.HasPrefix(resolved, shortXDG+string(filepath.Separator)), "expected path under XDG_RUNTIME_DIR %s, got %s", shortXDG, resolved)
	assert.LessOrEqual(t, len(resolved), paths.MaxUnixSocketPathBytes)
	assert.True(t, paths.IsShortRuntimeSocketPath(resolved))
}

func TestResolveUnixSocketPath_IgnoresOverlongXDGRuntimeDir(t *testing.T) {
	overlongXDG := filepath.Join(t.TempDir(), strings.Repeat("x", 70))
	t.Setenv("XDG_RUNTIME_DIR", overlongXDG)

	deepRoot := makeDeepProjectRoot(t)
	canonical := filepath.Join(deepRoot, ".zqk", "run", "zqk-privileged-writer.sock")

	resolved := paths.ResolveUnixSocketPath(canonical, deepRoot)
	assert.True(t, strings.HasPrefix(resolved, "/tmp/"), "expected /tmp fallback when XDG_RUNTIME_DIR is too long, got %s", resolved)
	assert.LessOrEqual(t, len(resolved), paths.MaxUnixSocketPathBytes)
}

func TestIsShortRuntimeSocketPath_RejectsGlobalTmpSocket(t *testing.T) {
	assert.False(t, paths.IsShortRuntimeSocketPath("/tmp/zqk-privileged-writer.sock"))
	assert.False(t, paths.IsShortRuntimeSocketPath("/tmp/zqk-501/not-a-hex-hash/zqk-privileged-writer.sock"))
	assert.True(t, paths.IsShortRuntimeSocketPath("/tmp/zqk-501/0123456789abcdef/zqk-privileged-writer.sock"))
}

func TestLivenessAndRPCPoolSocketPaths_LongRoot(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	deepRoot := makeDeepProjectRoot(t)

	liv := paths.LivenessSocketPath(deepRoot)
	assert.LessOrEqual(t, len(liv), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, paths.LivenessSocketFile, filepath.Base(liv))

	rpcSock := paths.RPCPoolSocketPath(deepRoot)
	assert.LessOrEqual(t, len(rpcSock), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, "rpcpool.sock", filepath.Base(rpcSock))
}
