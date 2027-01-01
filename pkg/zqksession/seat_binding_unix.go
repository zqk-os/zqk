//go:build !windows

package zqksession

import (
	"errors"
	"syscall"
)

func currentProcessGroup() int {
	pgrp := syscall.Getpgrp()
	if pgrp <= 1 {
		return 0
	}
	return pgrp
}

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
