//go:build !darwin && !linux

package broker

import (
	"net"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

func peerUIDFromConn(_ net.Conn) (int, error) {
	return -1, errfmt.Errorf("broker socket: fail-closed peer credential verification is unsupported on this platform")
}
