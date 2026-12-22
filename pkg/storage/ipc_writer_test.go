package storage

import (
	"context"
	"net"
	"net/rpc"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type mockHangingDaemon struct {
	release chan struct{}
}

func (d *mockHangingDaemon) WriteObject(args *IPCWriterArgs, reply *bool) error {
	<-d.release
	*reply = true
	return nil
}

func TestIPCWriter_ContextCancellation(t *testing.T) {
	// Setup a real Unix domain socket with a hanging RPC receiver in /tmp to satisfy macOS path limit
	sockDir, err := fileutil.MkdirTemp("/tmp", "ipctest*")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	t.Cleanup(func() {
		_ = fileutil.RemoveAll(sockDir)
	})
	sockPath := filepath.Join(sockDir, "mock.sock")

	releaseDaemon := make(chan struct{})
	t.Cleanup(func() { close(releaseDaemon) })

	server := rpc.NewServer()
	if err := server.RegisterName("PrivilegedWriterDaemon", &mockHangingDaemon{release: releaseDaemon}); err != nil {
		t.Fatalf("register mock daemon: %v", err)
	}

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen on unix socket: %v", err)
	}
	defer listener.Close()

	goroutinelabels.NewGoroutine("ipc_writer_test", "mock rpc accept loop").StartSimple(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			goroutinelabels.NewGoroutine("ipc_writer_test", "serve mock rpc conn").StartSimple(func() {
				server.ServeConn(conn)
			})
		}
	})

	writer, err := NewIPCWriter(sockPath)
	if err != nil {
		t.Fatalf("NewIPCWriter: %v", err)
	}
	defer writer.Close()

	// Call WriteObject with a context that times out quickly (50ms)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = writer.WriteObject(ctx, "OBJ-1", "backlog_item", []byte("data"), false)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error due to context timeout, got nil")
	}
	if !strings.Contains(err.Error(), "cancelled or timed out") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if elapsed > 1*time.Second {
		t.Fatalf("call took %v; expected fast timeout cancellation", elapsed)
	}
}

func TestIPCWriter_DialTimeout(t *testing.T) {
	// Attempt to connect to a non-existent socket path
	sockDir := t.TempDir()
	sockPath := filepath.Join(sockDir, "non_existent.sock")

	_, err := NewIPCWriter(sockPath)
	if err == nil {
		t.Fatal("expected dial failure, got nil")
	}
}
