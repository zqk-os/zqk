package rpcpool

import (
	"fmt"
	"io/fs"
	"net"
	"net/rpc"
	"net/rpc/jsonrpc"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const defaultRPCDialTimeout = 2 * time.Second

func StartServer(socketPath string, pool provider.ConnectionPool) error {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return fmt.Errorf("rpcpool: socket path is empty")
	}
	if pool == nil {
		return fmt.Errorf("rpcpool: connection pool is nil")
	}
	server := rpc.NewServer()
	graphRPC := NewGraphRPC(pool)
	if err := server.RegisterName("GraphRPC", graphRPC); err != nil {
		return err
	}

	if err := paths.EnsureUnixSocketDir(socketPath); err != nil {
		return err
	}

	if fi, statErr := fileutil.Lstat(socketPath); statErr == nil {
		if fi.Mode()&fs.ModeSocket == 0 {
			return fmt.Errorf("rpcpool: refusing to remove non-socket path %q", socketPath)
		}
		if err := fileutil.Remove(socketPath); err != nil {
			return err
		}
	} else if !fileutil.IsNotExist(statErr) {
		return statErr
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return paths.WrapUnixSocketBindError(socketPath, err)
	}
	if chmodErr := fileutil.Chmod(socketPath, paths.FilePerm600); chmodErr != nil {
		logging.LogSwallowedError(chmodErr)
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
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return nil, fmt.Errorf("rpcpool: socket path is empty")
	}
	conn, err := net.DialTimeout("unix", socketPath, defaultRPCDialTimeout)
	if err != nil {
		return nil, err
	}
	client := rpc.NewClientWithCodec(jsonrpc.NewClientCodec(conn))
	return NewRPCConnectionPool(client), nil
}
