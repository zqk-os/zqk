package rpcpool

import (
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"net/rpc/jsonrpc"
	"os"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func StartServer(socketPath string, pool provider.ConnectionPool) error {
	if err := strutil.ErrorOnBlank(socketPath, "socketPath is required"); err != nil {
		return err
	}
	if pool == nil {
		return fmt.Errorf("connection pool is nil")
	}
	socketPath = strings.TrimSpace(socketPath)

	server := rpc.NewServer()
	graphRPC := NewGraphRPC(pool)
	if err := server.RegisterName("GraphRPC", graphRPC); err != nil {
		return err
	}

	if err := paths.EnsureUnixSocketDir(socketPath); err != nil {
		return err
	}

	if info, err := fileutil.Lstat(socketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("refusing to remove non-socket path %q", socketPath)
		}
		if err := fileutil.Remove(socketPath); err != nil {
			return fmt.Errorf("failed to remove stale socket %q: %w", socketPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to inspect socket path %q: %w", socketPath, err)
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return paths.WrapUnixSocketBindError(socketPath, err)
	}
	if err := fileutil.Chmod(socketPath, paths.FilePerm600); err != nil {
		_ = listener.Close()
		_ = fileutil.Remove(socketPath)
		return fmt.Errorf("failed to set socket permissions on %q: %w", socketPath, err)
	}

	goroutinelabels.NewGoroutine("refactored_worker", "Refactored raw goroutine").
		StartSimple(func() {
			func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					goroutinelabels.NewGoroutine("graph_rpc.serve_codec", "serving RPC codec connection").StartSimple(func() {
						server.ServeCodec(jsonrpc.NewServerCodec(conn))
					})
				}
			}()
		})
	return nil
}

func ConnectClient(socketPath string) (provider.ConnectionPool, error) {
	if err := strutil.ErrorOnBlank(socketPath, "socketPath is required"); err != nil {
		return nil, err
	}
	socketPath = strings.TrimSpace(socketPath)
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	if err != nil {
		return nil, err
	}
	client := rpc.NewClientWithCodec(jsonrpc.NewClientCodec(conn))
	return NewRPCConnectionPool(client), nil
}
