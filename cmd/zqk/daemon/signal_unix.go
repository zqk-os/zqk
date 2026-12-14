//go:build !windows

package daemon

import "syscall"

func terminatePID(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
