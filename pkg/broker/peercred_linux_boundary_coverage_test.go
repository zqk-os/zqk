//go:build linux

package broker

import (
	"errors"
	"math"
	"net"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type stubPeerSyscallConn struct {
	fd      uintptr
	ctrlErr error
}

func (s stubPeerSyscallConn) Control(fn func(fd uintptr)) error {
	if s.ctrlErr != nil {
		return s.ctrlErr
	}
	fn(s.fd)
	return nil
}

func TestPeerCredLinux_RawConnBranches(t *testing.T) {
	t.Parallel()

	_, err := peerUIDFromRawConn(
		stubPeerSyscallConn{ctrlErr: errors.New("raw control failed")},
		unix.GetsockoptUcred,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "control raw unix socket conn")

	_, err = peerUIDFromRawConn(
		stubPeerSyscallConn{fd: uintptr(math.MaxInt) + 1},
		func(_, _, _ int) (*unix.Ucred, error) {
			return &unix.Ucred{Uid: 1}, nil
		},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds the int range")

	_, err = peerUIDFromRawConn(
		stubPeerSyscallConn{fd: 7},
		func(_, _, _ int) (*unix.Ucred, error) {
			return nil, errors.New("SO_PEERCRED denied")
		},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "getsockopt SO_PEERCRED")

	_, err = peerUIDFromRawConn(
		stubPeerSyscallConn{fd: 7},
		func(_, _, _ int) (*unix.Ucred, error) {
			return nil, nil
		},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil credentials")

	uid, err := peerUIDFromRawConn(
		stubPeerSyscallConn{fd: 7},
		func(fd, level, opt int) (*unix.Ucred, error) {
			assert.Equal(t, 7, fd)
			assert.Equal(t, unix.SOL_SOCKET, level)
			assert.Equal(t, unix.SO_PEERCRED, opt)
			return &unix.Ucred{Uid: 1234}, nil
		},
	)
	require.NoError(t, err)
	assert.Equal(t, 1234, uid)
}

func TestPeerCredLinux_NonUnixConnReturnsError(t *testing.T) {
	t.Parallel()

	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		if err := c1.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Logf("close pipe c1: %v", err)
		}
		if err := c2.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Logf("close pipe c2: %v", err)
		}
	})

	uid, err := peerUIDFromConn(c1)
	require.Error(t, err)
	assert.Equal(t, -1, uid)
	assert.Contains(t, err.Error(), "*net.UnixConn")
}

func TestPeerCredLinux_RealUnixStreamSocket(t *testing.T) {
	t.Parallel()

	sockPath := resolveShortTestSocketPath(t, "peercred-linux.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Logf("close unix listener: %v", closeErr)
		}
	})

	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := client.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Logf("close unix client: %v", closeErr)
		}
	})

	serverConn, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := serverConn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Logf("close unix server conn: %v", closeErr)
		}
	})

	uid, err := peerUIDFromConn(serverConn)
	require.NoError(t, err)
	assert.Equal(t, os.Getuid(), uid)
}
