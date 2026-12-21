//go:build linux

package broker

import (
	"math"
	"net"

	"golang.org/x/sys/unix"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

func peerUIDFromConn(conn net.Conn) (int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1, errfmt.Errorf("broker socket: peer credential check requires *net.UnixConn, got %T", conn)
	}
	rawConn, err := uc.SyscallConn()
	if err != nil {
		return -1, errfmt.Newf("broker socket: acquire raw unix socket conn").Wrap(err)
	}
	var (
		cred   *unix.Ucred
		getErr error
	)
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		if fd > uintptr(math.MaxInt) {
			getErr = errfmt.Errorf("broker socket: file descriptor %d exceeds the int range", fd)
			return
		}
		cred, getErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); ctrlErr != nil {
		return -1, errfmt.Newf("broker socket: control raw unix socket conn").Wrap(ctrlErr)
	}
	if getErr != nil {
		return -1, errfmt.Newf("broker socket: getsockopt SO_PEERCRED").Wrap(getErr)
	}
	if cred == nil {
		return -1, errfmt.Errorf("broker socket: SO_PEERCRED returned nil credentials")
	}
	return int(cred.Uid), nil
}
