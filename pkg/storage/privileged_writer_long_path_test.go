package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPrivilegedWriter_LongProjectRootShortSocketBindsAndDials(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), "")

	deepRoot := filepath.Join(
		t.TempDir(),
		"very-long-workspace-segment-pw-0123456789",
		"nested-project-root-privileged-writer-0123456789",
	)
	if err := fileutil.MkdirAll(deepRoot, 0o755); err != nil {
		t.Fatalf("mkdir deepRoot: %v", err)
	}
	if len(deepRoot) <= 90 {
		t.Fatalf("expected deepRoot > 90 bytes, got %d", len(deepRoot))
	}

	socketPath := ProjectScopedPrivilegedWriterSocketPath(deepRoot)
	t.Cleanup(func() {
		_ = fileutil.Remove(socketPath)
		if paths.IsShortRuntimeSocketPath(socketPath) {
			_ = fileutil.Remove(filepath.Dir(socketPath))
		}
	})

	if len(socketPath) > paths.MaxUnixSocketPathBytes {
		t.Fatalf("expected resolved socket path <= %d bytes, got %d (%s)", paths.MaxUnixSocketPathBytes, len(socketPath), socketPath)
	}
	if isGlobalTempSocket(socketPath) {
		t.Fatalf("project-scoped short runtime socket must not be classified as global tmp socket: %s", socketPath)
	}

	mock := &mockPrivilegedWriter{}
	daemon := NewPrivilegedWriterDaemon(mock, deepRoot)
	listener, err := StartIPCServer(socketPath, daemon)
	if err != nil {
		t.Fatalf("StartIPCServer failed on deep project root: %v", err)
	}
	defer listener.Close()

	if !PrivilegedWriterSocketReachable(deepRoot) {
		t.Fatalf("expected PrivilegedWriterSocketReachable(%s) to return true", deepRoot)
	}

	client, err := NewIPCWriter(socketPath, deepRoot)
	if err != nil {
		t.Fatalf("NewIPCWriter dial failed: %v", err)
	}
	defer client.Close()

	if err := client.WriteObject(context.Background(), "BLI-LONG-1", "backlog_item", []byte("id: BLI-LONG-1\n"), false); err != nil {
		t.Fatalf("WriteObject over short runtime socket failed: %v", err)
	}
}
