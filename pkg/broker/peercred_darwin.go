//go:build darwin

package broker

import (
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
		cred   *unix.Xucred
		getErr error
	)
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		cred, getErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
	}); ctrlErr != nil {
		return -1, errfmt.Newf("broker socket: control raw unix socket conn").Wrap(ctrlErr)
	}
	if getErr != nil {
		return -1, errfmt.Newf("broker socket: getsockopt LOCAL_PEERCRED").Wrap(getErr)
	}
	if cred == nil {
		return -1, errfmt.Errorf("broker socket: LOCAL_PEERCRED returned nil credentials")
	}
	return int(cred.Uid), nil
}
