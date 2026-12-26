package rpcpool

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func createStaleUnixSocket(t *testing.T, sockPath string) {
	t.Helper()
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix socket %s: %v", sockPath, err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close listener: %v", closeErr)
		}
		t.Fatal("expected *net.UnixListener")
	}
	ul.SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatalf("close unix listener: %v", err)
	}
}

func newShortSocketTempDir(t *testing.T) string {
	t.Helper()
	dir, err := fileutil.MkdirTemp("", "rpc")
	if err != nil {
		t.Fatalf("create short temp dir: %v", err)
	}
	t.Cleanup(func() {
		if rmErr := fileutil.RemoveAll(dir); rmErr != nil {
			t.Errorf("cleanup temp dir %s: %v", dir, rmErr)
		}
	})
	return dir
}

func TestStartServer_SocketBoundaryAndStaleCleanup(t *testing.T) {
	ctx := context.Background()
	gp := provider.NewMockGraphProvider()
	pool, err := gp.CreatePool(ctx, provider.ConnectionConfig{MaxConns: 2})
	if err != nil {
		t.Fatalf("create mock pool: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pool.Close(); closeErr != nil {
			t.Errorf("close mock pool: %v", closeErr)
		}
	})

	dir := newShortSocketTempDir(t)
	blocker := filepath.Join(dir, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	roDir := filepath.Join(dir, "ro")
	if err := fileutil.MkdirAll(roDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir roDir: %v", err)
	}
	roSock := filepath.Join(roDir, "r.sock")
	createStaleUnixSocket(t, roSock)
	if err := fileutil.Chmod(roDir, 0o500); err != nil {
		t.Fatalf("chmod roDir 0500: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(roDir, paths.DirPerm755); chErr != nil {
			t.Errorf("restore roDir perms: %v", chErr)
		}
	})

	errorCases := []struct {
		name string
		path string
		pool provider.ConnectionPool
	}{
		{name: "empty_path", path: "   ", pool: pool},
		{name: "nil_pool", path: filepath.Join(dir, "nil.sock"), pool: nil},
		{name: "parent_is_file", path: filepath.Join(blocker, "child.sock"), pool: pool},
		{name: "non_socket_file", path: blocker, pool: pool},
		{name: "remove_stale_denied", path: roSock, pool: pool},
		{name: "invalid_nul_lstat", path: filepath.Join(dir, "bad\x00.sock"), pool: pool},
		{name: "overlong_unix_bind", path: filepath.Join(dir, strings.Repeat("a", 120)+".sock"), pool: pool},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := StartServer(tc.path, tc.pool); err == nil {
				t.Fatalf("expected StartServer error for %s", tc.name)
			}
		})
	}

	staleSock := filepath.Join(dir, "s.sock")
	createStaleUnixSocket(t, staleSock)
	if err := StartServer(staleSock, pool); err != nil {
		t.Fatalf("expected StartServer to remove stale socket and bind, got: %v", err)
	}
	if _, err := ConnectClient("   "); err == nil {
		t.Fatal("expected error for empty ConnectClient socket path")
	}
}
