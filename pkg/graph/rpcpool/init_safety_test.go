package rpcpool

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStartServerAndConnectClient_SafetyGuards(t *testing.T) {
	t.Parallel()

	gp := provider.NewMockGraphProvider()
	pool, err := gp.CreatePool(context.Background(), provider.ConnectionConfig{MaxConns: 2})
	if err != nil {
		t.Fatalf("CreatePool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	if err := StartServer("   ", pool); err == nil {
		t.Fatal("expected error for blank socketPath in StartServer")
	}
	if err := StartServer(filepath.Join(t.TempDir(), "s.sock"), nil); err == nil {
		t.Fatal("expected error for nil pool in StartServer")
	}
	if _, err := ConnectClient("   "); err == nil {
		t.Fatal("expected error for blank socketPath in ConnectClient")
	}

	// Regular file at socketPath must NOT be deleted by StartServer.
	regularFile := filepath.Join(t.TempDir(), "keep.txt")
	if err := fileutil.WriteFile(regularFile, []byte("important"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := StartServer(regularFile, pool); err == nil {
		t.Fatal("expected StartServer to refuse overwriting non-socket regular file")
	}
	data, err := fileutil.ReadFile(regularFile)
	if err != nil || string(data) != "important" {
		t.Fatalf("expected regular file to remain intact, got data=%q err=%v", string(data), err)
	}
}
