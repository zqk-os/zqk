//go:build unix

package testutil

import "syscall"

func reapIfDirectChild(pid int) bool {
	var ws syscall.WaitStatus
	reapedPID, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
	return err == nil && reapedPID == pid
}
