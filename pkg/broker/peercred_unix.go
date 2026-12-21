//go:build linux || darwin

package broker

import (
	"net"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// unixPeerRawConn returns the raw connection for a Unix socket connection.
func unixPeerRawConn(conn net.Conn) (syscallConn, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errfmt.Errorf("broker socket: peer credential check requires *net.UnixConn, got %T", conn)
	}
	rawConn, err := uc.SyscallConn()
	if err != nil {
		return nil, errfmt.Newf("broker socket: acquire raw unix socket conn").Wrap(err)
	}
	return rawConn, nil
}

type syscallConn interface {
	Control(f func(fd uintptr)) error
}
