package rpcpool

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubPool struct{}

func (stubPool) GetConnection(context.Context) (provider.GraphConnection, error) { return nil, nil }
func (stubPool) ReturnConnection(provider.GraphConnection) error                 { return nil }
func (stubPool) Execute(context.Context, func(provider.GraphConnection) error) error {
	return nil
}
func (stubPool) Stats() provider.PoolStats { return provider.PoolStats{} }
func (stubPool) Close() error              { return nil }

func TestStartServerAndConnectClient_InputAndNonSocketGuards(t *testing.T) {
	if err := StartServer("   ", stubPool{}); err == nil {
		t.Fatalf("expected error for blank socketPath")
	}
	if err := StartServer(filepath.Join(t.TempDir(), "s.sock"), nil); err == nil {
		t.Fatalf("expected error for nil connection pool")
	}
	if _, err := ConnectClient("   "); err == nil {
		t.Fatalf("expected error for blank ConnectClient socketPath")
	}

	// Regular file at socketPath must NOT be deleted by StartServer.
	regularFile := filepath.Join(t.TempDir(), "important.txt")
	if err := fileutil.WriteFile(regularFile, []byte("keep-me"), paths.FilePerm600); err != nil {
		t.Fatalf("write regular file: %v", err)
	}
	if err := StartServer(regularFile, stubPool{}); err == nil {
		t.Fatalf("expected StartServer to refuse removing non-socket regular file")
	}
	got, err := fileutil.ReadFile(regularFile)
	if err != nil || string(got) != "keep-me" {
		t.Fatalf("regular file was deleted or altered: got=%q err=%v", string(got), err)
	}
}

func TestRPCClientAndServer_NilAndTypeAssertionGuards(t *testing.T) {
	var nilPool *RPCConnectionPool
	if _, err := nilPool.GetConnection(context.Background()); err == nil {
		t.Fatalf("expected error for nil RPCConnectionPool.GetConnection")
	}
	if err := nilPool.ReturnConnection(nil); err == nil {
		t.Fatalf("expected error for nil RPCConnectionPool.ReturnConnection")
	}
	if err := nilPool.Execute(context.Background(), nil); err == nil {
		t.Fatalf("expected error for nil RPCConnectionPool.Execute")
	}
	_ = nilPool.Stats()
	if err := nilPool.Close(); err != nil {
		t.Fatalf("nil Close returned unexpected error: %v", err)
	}

	zeroPool := NewRPCConnectionPool(nil)
	if err := zeroPool.Execute(context.Background(), nil); err == nil {
		t.Fatalf("expected error for nil Execute callback")
	}
	if _, err := zeroPool.GetConnection(context.Background()); err == nil {
		t.Fatalf("expected error for nil rpc.Client")
	}
	_ = zeroPool.Stats()
	if err := zeroPool.Close(); err != nil {
		t.Fatalf("zeroPool Close returned unexpected error: %v", err)
	}

	var nilConn *RPCConnection
	if _, err := nilConn.BeginNestedTransaction(context.Background(), nil); err == nil {
		t.Fatalf("expected error for nil RPCConnection.BeginNestedTransaction")
	}
	conn := &RPCConnection{}
	if _, err := conn.BeginNestedTransaction(context.Background(), nil); err == nil {
		t.Fatalf("expected error for nil parent transaction instead of panic")
	}

	var nilServer *GraphRPC
	var gcReply GetConnectionReply
	_ = nilServer.GetConnection(&GetConnectionArgs{}, &gcReply)
	if gcReply.ErrStr == "" {
		t.Fatalf("expected ErrStr for nil GraphRPC.GetConnection")
	}
	var rcReply ReturnConnectionReply
	_ = nilServer.ReturnConnection(&ReturnConnectionArgs{}, &rcReply)
	if rcReply.ErrStr == "" {
		t.Fatalf("expected ErrStr for nil GraphRPC.ReturnConnection")
	}
	var stReply StatsReply
	if err := nilServer.Stats(&StatsArgs{}, &stReply); err != nil {
		t.Fatalf("nil GraphRPC.Stats returned unexpected error: %v", err)
	}
}
