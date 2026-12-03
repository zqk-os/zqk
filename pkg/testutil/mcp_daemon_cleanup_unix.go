//go:build unix

package testutil

import "syscall"

func reapIfDirectChild(pid int) {
	var ws syscall.WaitStatus
	_, _ = syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
}
