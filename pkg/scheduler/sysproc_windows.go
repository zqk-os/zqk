//go:build windows

package scheduler

import (
	"os"
	"syscall"
)

type sysProcAttrSetter interface {
	SetSysProcAttr(attr *syscall.SysProcAttr)
}

func setRunWrapperProcessGroup(cmd sysProcAttrSetter) {
	_ = cmd
}

// killPID signals a process on Windows. Package-level var mirrors the unix hook so F-CONC-011
// tests can swap the implementation under -race without build-tag forks in test files.
var killPID = func(pid int, sig syscall.Signal) error {
	_ = sig
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
